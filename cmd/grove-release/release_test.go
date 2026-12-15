package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"grove/internal/buildinfo"
	"grove/internal/updater"
)

func testKeypair(t *testing.T) (pubB64, privB64 string, pub ed25519.PublicKey, priv ed25519.PrivateKey) {
	t.Helper()
	var err error
	pub, priv, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv), pub, priv
}

func writeTestKeyFile(t *testing.T, privB64 string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "update.key")
	if err := os.WriteFile(p, []byte(privB64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func tlsUpdaterClient(srv *httptest.Server) *updater.Client {
	return &updater.Client{
		HTTPClient:    srv.Client(),
		UserAgent:     "grove-release-test",
		RetryBackoffs: []time.Duration{},
	}
}

// makeFakeZIPAPK builds a bogus ZIP mimicking an Android APK (with fake PKCS#7
// entries or a fake APK Signing Block) used strictly as a NEGATIVE test fixture
// to prove real apksigner verification rejects structural fakes.
func makeFakeZIPAPK(t *testing.T, includeManifest, fakeV1, fakeV2 bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	addEntry := func(name string, content []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if includeManifest {
		addEntry("AndroidManifest.xml", []byte("<manifest package=\"dev.grove.mobile\"/>"))
	}
	addEntry("classes.dex", makeFakeBinary(4096, 33))
	if fakeV1 {
		addEntry("META-INF/MANIFEST.MF", []byte("Manifest-Version: 1.0\r\n"))
		addEntry("META-INF/CERT.RSA", []byte("fake-pkcs7-cert"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	if !fakeV2 {
		return raw
	}

	const (
		zipEOCDSig       = 0x06054b50
		apkSigBlockMagic = "APK Sig Block 42"
	)
	eocdPos := -1
	for i := len(raw) - 22; i >= 0; i-- {
		if binary.LittleEndian.Uint32(raw[i:i+4]) == zipEOCDSig {
			eocdPos = i
			break
		}
	}
	if eocdPos < 0 {
		t.Fatal("failed to locate ZIP EOCD")
	}
	cdOffset := int(binary.LittleEndian.Uint32(raw[eocdPos+16 : eocdPos+20]))
	payload := make([]byte, 16)
	blockSize := uint64(len(payload) + 8 + len(apkSigBlockMagic))
	var sigBlock bytes.Buffer
	_ = binary.Write(&sigBlock, binary.LittleEndian, blockSize)
	sigBlock.Write(payload)
	_ = binary.Write(&sigBlock, binary.LittleEndian, blockSize)
	sigBlock.WriteString(apkSigBlockMagic)

	out := make([]byte, 0, len(raw)+sigBlock.Len())
	out = append(out, raw[:cdOffset]...)
	out = append(out, sigBlock.Bytes()...)
	out = append(out, raw[cdOffset:]...)
	newEOCD := eocdPos + sigBlock.Len()
	binary.LittleEndian.PutUint32(out[newEOCD+16:newEOCD+20], uint32(cdOffset+sigBlock.Len()))
	return out
}

func findAndroidPlatformJar() string {
	var sdkRoots []string
	addRoot := func(r string) {
		r = strings.TrimSpace(r)
		if r != "" && !slices.Contains(sdkRoots, r) {
			sdkRoots = append(sdkRoots, r)
		}
	}
	addRoot(os.Getenv("ANDROID_SDK_ROOT"))
	addRoot(os.Getenv("ANDROID_HOME"))
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		addRoot(filepath.Join(home, "Library", "Android", "sdk"))
		addRoot(filepath.Join(home, "Android", "Sdk"))
	}
	addRoot("/usr/local/lib/android/sdk")

	for _, root := range sdkRoots {
		entries, err := os.ReadDir(filepath.Join(root, "platforms"))
		if err != nil {
			continue
		}
		var names []string
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		slices.Sort(names)
		for i := len(names) - 1; i >= 0; i-- {
			jar := filepath.Join(root, "platforms", names[i], "android.jar")
			if info, err := os.Stat(jar); err == nil && info.Mode().IsRegular() {
				return jar
			}
		}
	}
	return ""
}

// buildRealSignedAPKWithCode builds a genuine cryptographically signed Android
// APK on the fly using Android SDK aapt2, keytool, and apksigner with the given
// versionCode and signerCount (1 for standard releases, >1 for multi-signer
// negative tests). Returns the signed APK path and Signer #1 SHA-256 hex digest.
func buildRealSignedAPKWithCode(t *testing.T, destPath, pkgName, versionName string, versionCode int, abi string, signerCount int) (string, string) {
	t.Helper()
	aapt2Path, err := findAndroidBuildTool("aapt2")
	if err != nil {
		t.Skipf("aapt2 not installed on host: %v", err)
	}
	apksignerPath, err := findAndroidBuildTool("apksigner")
	if err != nil {
		t.Skipf("apksigner not installed on host: %v", err)
	}
	keytoolPath, err := exec.LookPath("keytool")
	if err != nil {
		t.Skipf("keytool not installed on host: %v", err)
	}
	androidJar := findAndroidPlatformJar()
	if androidJar == "" {
		t.Skip("android.jar platform not installed on host")
	}
	if signerCount < 1 {
		signerCount = 1
	}

	work := t.TempDir()
	manifestXML := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<manifest xmlns:android="http://schemas.android.com/apk/res/android"
    package="%s"
    android:versionCode="%d"
    android:versionName="%s">
  <uses-sdk android:minSdkVersion="24" android:targetSdkVersion="34" />
  <application android:label="Grove" />
</manifest>
`, pkgName, versionCode, versionName)
	manifestPath := filepath.Join(work, "AndroidManifest.xml")
	writeTestFile(t, manifestPath, []byte(manifestXML), 0o644)

	linkedAPK := filepath.Join(work, "linked.apk")
	if out, err := exec.Command(aapt2Path, "link", "-o", linkedAPK, "-I", androidJar, "--manifest", manifestPath).CombinedOutput(); err != nil {
		t.Fatalf("aapt2 link failed: %v\n%s", err, string(out))
	}

	unsignedAPK := linkedAPK
	if abi != "" {
		unsignedAPK = filepath.Join(work, "unsigned-with-abi.apk")
		inZR, err := zip.OpenReader(linkedAPK)
		if err != nil {
			t.Fatal(err)
		}
		outF, err := os.Create(unsignedAPK)
		if err != nil {
			inZR.Close()
			t.Fatal(err)
		}
		zw := zip.NewWriter(outF)
		for _, f := range inZR.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			hdr := f.FileHeader
			w, err := zw.CreateHeader(&hdr)
			if err != nil {
				rc.Close()
				t.Fatal(err)
			}
			if _, err := io.Copy(w, rc); err != nil {
				rc.Close()
				t.Fatal(err)
			}
			rc.Close()
		}
		inZR.Close()

		libHdr := &zip.FileHeader{
			Name:   "lib/" + abi + "/libgrove.so",
			Method: zip.Store,
		}
		lw, err := zw.CreateHeader(libHdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lw.Write([]byte("\x7fELF\x02\x01\x01\x00grove-test-so")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := outF.Close(); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		t.Fatal(err)
	}
	signArgs := []string{"sign"}
	if signerCount > 1 {
		// APK Signature Scheme v3 forbids multiple independent signers without a
		// SigningCertificateLineage; v1+v2 legitimately supports multiple signers.
		signArgs = append(signArgs, "--v3-signing-enabled", "false")
	}
	for i := range signerCount {
		ksPath := filepath.Join(work, fmt.Sprintf("test-%d.keystore", i))
		alias := fmt.Sprintf("testkey%d", i)
		if out, err := exec.Command(keytoolPath,
			"-genkeypair",
			"-keystore", ksPath,
			"-storepass", "testpass",
			"-keypass", "testpass",
			"-alias", alias,
			"-keyalg", "RSA",
			"-keysize", "2048",
			"-validity", "10",
			"-dname", fmt.Sprintf("CN=Grove Release Test %d", i),
		).CombinedOutput(); err != nil {
			t.Fatalf("keytool failed: %v\n%s", err, string(out))
		}
		if i > 0 {
			signArgs = append(signArgs, "--next-signer")
		}
		signArgs = append(signArgs,
			"--ks", ksPath,
			"--ks-pass", "pass:testpass",
			"--ks-key-alias", alias,
			"--key-pass", "pass:testpass",
		)
	}
	signArgs = append(signArgs, "--out", destPath, unsignedAPK)
	if out, err := exec.Command(apksignerPath, signArgs...).CombinedOutput(); err != nil {
		t.Fatalf("apksigner sign failed: %v\n%s", err, string(out))
	}

	verifyOut, err := exec.Command(apksignerPath, "verify", "--print-certs", destPath).CombinedOutput()
	if err != nil {
		t.Fatalf("apksigner verify failed: %v\n%s", err, string(verifyOut))
	}
	digests, err := parseAPKSignerCertSHA256s(string(verifyOut))
	if err != nil || len(digests) != signerCount {
		t.Fatalf("parse cert digests (want %d): digests=%v err=%v\n%s", signerCount, digests, err, string(verifyOut))
	}
	return destPath, digests[0]
}

// buildRealSignedAPK builds a genuine single-signer Android APK using MyGo's
// default versionCode formula for versionName.
func buildRealSignedAPK(t *testing.T, destPath, pkgName, versionName, abi string) (string, string) {
	t.Helper()
	return buildRealSignedAPKWithCode(t, destPath, pkgName, versionName, defaultAndroidVersionCode(versionName), abi, 1)
}

func makeFakeMachOWithType(cpu macho.Cpu, typ macho.Type, size int, seed byte) []byte {
	if size < 64 {
		size = 64
	}
	b := makeFakeBinary(size, seed)
	clear(b[:32])
	binary.LittleEndian.PutUint32(b[0:4], macho.Magic64)
	binary.LittleEndian.PutUint32(b[4:8], uint32(cpu))
	binary.LittleEndian.PutUint32(b[12:16], uint32(typ))
	return b
}

func makeFakeMachO(cpu macho.Cpu, size int, seed byte) []byte {
	return makeFakeMachOWithType(cpu, macho.TypeExec, size, seed)
}

func makeFakeFatMachO(slices []struct {
	cpu macho.Cpu
	typ macho.Type
}) []byte {
	// Fat header (8 bytes) + 20 bytes per FatArch, then 64-byte thin Mach-O slices.
	const sliceSize = 64
	headerLen := 8 + len(slices)*20
	// Align first slice to 64 bytes.
	dataOff := ((headerLen + 63) / 64) * 64
	total := dataOff + len(slices)*sliceSize
	b := make([]byte, total)
	binary.BigEndian.PutUint32(b[0:4], macho.MagicFat)
	binary.BigEndian.PutUint32(b[4:8], uint32(len(slices)))
	for i, s := range slices {
		off := dataOff + i*sliceSize
		ent := 8 + i*20
		binary.BigEndian.PutUint32(b[ent:ent+4], uint32(s.cpu))
		binary.BigEndian.PutUint32(b[ent+8:ent+12], uint32(off))
		binary.BigEndian.PutUint32(b[ent+12:ent+16], sliceSize)
		binary.BigEndian.PutUint32(b[ent+16:ent+20], 6) // 2^6 = 64
		thin := makeFakeMachOWithType(s.cpu, s.typ, sliceSize, byte(i+1))
		copy(b[off:off+sliceSize], thin)
	}
	return b
}

func makeFakePEWithOpts(machine uint16, characteristics uint16, entryPoint uint32, size int, seed byte) []byte {
	// DOS header (64) + PE signature (4) + COFF FileHeader (20) + PE32+ OptionalHeader64 (240) = 328 bytes.
	const peHeaderBytes = 64 + 4 + 20 + 240
	if size < peHeaderBytes {
		size = peHeaderBytes
	}
	b := makeFakeBinary(size, seed)
	clear(b[:peHeaderBytes])
	b[0], b[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(b[0x3c:0x40], 64)
	copy(b[64:68], "PE\x00\x00")
	// COFF FileHeader at offset 68 (20 bytes).
	binary.LittleEndian.PutUint16(b[68:70], machine)
	binary.LittleEndian.PutUint16(b[84:86], 240) // SizeOfOptionalHeader (PE32+)
	binary.LittleEndian.PutUint16(b[86:88], characteristics)
	// PE32+ OptionalHeader64 at offset 88 (240 bytes).
	binary.LittleEndian.PutUint16(b[88:90], 0x20b)        // PE32+ magic
	binary.LittleEndian.PutUint32(b[104:108], entryPoint) // AddressOfEntryPoint
	binary.LittleEndian.PutUint32(b[196:200], 16)         // NumberOfRvaAndSizes
	return b
}

func makeFakePE(machine uint16, size int, seed byte) []byte {
	return makeFakePEWithOpts(machine, pe.IMAGE_FILE_EXECUTABLE_IMAGE, 0x1000, size, seed)
}

func makeFakeCOFFObj(machine uint16, size int) []byte {
	if size < 64 {
		size = 64
	}
	b := make([]byte, size)
	binary.LittleEndian.PutUint16(b[0:2], machine)
	return b
}

type fakeELFOpts struct {
	machine         elf.Machine
	typ             elf.Type
	entry           uint64
	withExecLoad    bool
	execVaddr       uint64
	execFilesz      uint64 // 0 defaults to file size
	withDataLoad    bool
	dataVaddr       uint64
	dataFilesz      uint64
	interp          string
	soname          string
	df1Pie          bool
	withPTDynamic   bool // emit PT_DYNAMIC even when soname=="" && !df1Pie
	stripSections   bool // omit section header table
	shtDynamicSplit bool // emit separate SHT_DYNAMIC table with shtDF1Pie/shtSoname
	shtDF1Pie       bool
	shtSoname       string
	malformedDyn    bool
	size            int
	seed            byte
}

func makeFakeELFCustom(opts fakeELFOpts) []byte {
	const (
		ehdrSize = 64
		phdrSize = 56
		shdrSize = 64
	)
	size := opts.size
	if size < 1024 {
		size = 1024
	}
	b := makeFakeBinary(size, opts.seed)
	clear(b[:1024])
	copy(b[0:4], "\x7fELF")
	b[4] = byte(elf.ELFCLASS64)
	b[5] = byte(elf.ELFDATA2LSB)
	b[6] = byte(elf.EV_CURRENT)
	binary.LittleEndian.PutUint16(b[16:18], uint16(opts.typ))
	binary.LittleEndian.PutUint16(b[18:20], uint16(opts.machine))
	binary.LittleEndian.PutUint32(b[20:24], uint32(elf.EV_CURRENT))
	binary.LittleEndian.PutUint64(b[24:32], opts.entry)
	binary.LittleEndian.PutUint16(b[52:54], ehdrSize)

	type phdrSpec struct {
		typ    elf.ProgType
		flags  elf.ProgFlag
		off    uint64
		vaddr  uint64
		filesz uint64
		memsz  uint64
		align  uint64
	}
	var phdrs []phdrSpec

	if opts.withExecLoad {
		vaddr := opts.execVaddr
		if vaddr == 0 {
			vaddr = 0x400000
		}
		fsz := opts.execFilesz
		if fsz == 0 {
			fsz = uint64(size)
		}
		phdrs = append(phdrs, phdrSpec{
			typ:    elf.PT_LOAD,
			flags:  elf.PF_R | elf.PF_X,
			off:    0,
			vaddr:  vaddr,
			filesz: fsz,
			memsz:  fsz,
			align:  0x1000,
		})
	}
	if opts.withDataLoad {
		vaddr := opts.dataVaddr
		if vaddr == 0 {
			vaddr = 0x600000
		}
		fsz := opts.dataFilesz
		if fsz == 0 {
			fsz = 0x200
		}
		phdrs = append(phdrs, phdrSpec{
			typ:    elf.PT_LOAD,
			flags:  elf.PF_R | elf.PF_W,
			off:    0x100,
			vaddr:  vaddr,
			filesz: fsz,
			memsz:  fsz,
			align:  0x1000,
		})
	}

	const (
		interpOff     = 384
		dynstrOff     = 448
		dynamicOff    = 512
		shtDynamicOff = 576
		shdrOff       = 640
	)
	if opts.interp != "" {
		interpBytes := append([]byte(opts.interp), 0)
		copy(b[interpOff:], interpBytes)
		phdrs = append(phdrs, phdrSpec{
			typ:    elf.PT_INTERP,
			flags:  elf.PF_R,
			off:    interpOff,
			vaddr:  0x400000 + interpOff,
			filesz: uint64(len(interpBytes)),
			memsz:  uint64(len(interpBytes)),
			align:  1,
		})
	}

	writeDynTable := func(startOff int, sonameIdx uint64, hasSoname, hasPie bool) uint64 {
		dynOff := startOff
		putDyn := func(tag elf.DynTag, val uint64) {
			binary.LittleEndian.PutUint64(b[dynOff:dynOff+8], uint64(tag))
			binary.LittleEndian.PutUint64(b[dynOff+8:dynOff+16], val)
			dynOff += 16
		}
		if hasSoname {
			putDyn(elf.DT_SONAME, sonameIdx)
		}
		if hasPie {
			putDyn(elf.DT_FLAGS_1, uint64(elf.DF_1_PIE))
		}
		putDyn(elf.DT_NULL, 0)
		return uint64(dynOff - startOff)
	}

	dynstr := []byte{0}
	addDynStr := func(s string) uint64 {
		idx := uint64(len(dynstr))
		dynstr = append(dynstr, append([]byte(s), 0)...)
		return idx
	}

	var ptDynSize uint64
	if opts.malformedDyn {
		// PT_DYNAMIC with non-multiple-of-16 size (24 bytes) to trigger malformed error.
		phdrs = append(phdrs, phdrSpec{
			typ:    elf.PT_DYNAMIC,
			flags:  elf.PF_R | elf.PF_W,
			off:    dynamicOff,
			vaddr:  0x400000 + dynamicOff,
			filesz: 24,
			memsz:  24,
			align:  8,
		})
	} else if opts.withPTDynamic || opts.soname != "" || opts.df1Pie {
		sonameIdx := uint64(0)
		if opts.soname != "" {
			sonameIdx = addDynStr(opts.soname)
		}
		ptDynSize = writeDynTable(dynamicOff, sonameIdx, opts.soname != "", opts.df1Pie)
		phdrs = append(phdrs, phdrSpec{
			typ:    elf.PT_DYNAMIC,
			flags:  elf.PF_R | elf.PF_W,
			off:    dynamicOff,
			vaddr:  0x400000 + dynamicOff,
			filesz: ptDynSize,
			memsz:  ptDynSize,
			align:  8,
		})
	}

	if !opts.stripSections && (ptDynSize > 0 || opts.shtDynamicSplit) {
		secDynOff := uint64(dynamicOff)
		secDynSize := ptDynSize
		if opts.shtDynamicSplit {
			shtSonameIdx := uint64(0)
			if opts.shtSoname != "" {
				shtSonameIdx = addDynStr(opts.shtSoname)
			}
			secDynOff = shtDynamicOff
			secDynSize = writeDynTable(shtDynamicOff, shtSonameIdx, opts.shtSoname != "", opts.shtDF1Pie)
		}
		copy(b[dynstrOff:], dynstr)

		binary.LittleEndian.PutUint64(b[40:48], shdrOff)  // e_shoff
		binary.LittleEndian.PutUint16(b[58:60], shdrSize) // e_shentsize
		binary.LittleEndian.PutUint16(b[60:62], 3)        // e_shnum (NULL, .dynstr, .dynamic)
		binary.LittleEndian.PutUint16(b[62:64], 0)        // e_shstrndx

		// Section 1: SHT_STRTAB (.dynstr)
		sh1 := shdrOff + shdrSize
		binary.LittleEndian.PutUint32(b[sh1+4:sh1+8], uint32(elf.SHT_STRTAB))
		binary.LittleEndian.PutUint64(b[sh1+24:sh1+32], dynstrOff)
		binary.LittleEndian.PutUint64(b[sh1+32:sh1+40], uint64(len(dynstr)))

		// Section 2: SHT_DYNAMIC (.dynamic) linked to section 1
		sh2 := shdrOff + 2*shdrSize
		binary.LittleEndian.PutUint32(b[sh2+4:sh2+8], uint32(elf.SHT_DYNAMIC))
		binary.LittleEndian.PutUint64(b[sh2+24:sh2+32], secDynOff)
		binary.LittleEndian.PutUint64(b[sh2+32:sh2+40], secDynSize)
		binary.LittleEndian.PutUint32(b[sh2+40:sh2+44], 1)  // sh_link -> .dynstr
		binary.LittleEndian.PutUint64(b[sh2+56:sh2+64], 16) // sh_entsize
	}

	if len(phdrs) > 0 {
		binary.LittleEndian.PutUint64(b[32:40], ehdrSize)           // e_phoff
		binary.LittleEndian.PutUint16(b[54:56], phdrSize)           // e_phentsize
		binary.LittleEndian.PutUint16(b[56:58], uint16(len(phdrs))) // e_phnum
		for i, p := range phdrs {
			ph := ehdrSize + i*phdrSize
			binary.LittleEndian.PutUint32(b[ph:ph+4], uint32(p.typ))
			binary.LittleEndian.PutUint32(b[ph+4:ph+8], uint32(p.flags))
			binary.LittleEndian.PutUint64(b[ph+8:ph+16], p.off)
			binary.LittleEndian.PutUint64(b[ph+16:ph+24], p.vaddr)
			binary.LittleEndian.PutUint64(b[ph+24:ph+32], p.vaddr)
			binary.LittleEndian.PutUint64(b[ph+32:ph+40], p.filesz)
			binary.LittleEndian.PutUint64(b[ph+40:ph+48], p.memsz)
			binary.LittleEndian.PutUint64(b[ph+48:ph+56], p.align)
		}
	}
	return b
}

func makeFakeELFWithOpts(machine elf.Machine, typ elf.Type, entry uint64, withExecLoad bool, soname string, size int, seed byte) []byte {
	return makeFakeELFCustom(fakeELFOpts{
		machine:      machine,
		typ:          typ,
		entry:        entry,
		withExecLoad: withExecLoad,
		soname:       soname,
		size:         size,
		seed:         seed,
	})
}

func makeFakeELF(machine elf.Machine, size int, seed byte) []byte {
	return makeFakeELFCustom(fakeELFOpts{
		machine:      machine,
		typ:          elf.ET_EXEC,
		entry:        0x400100,
		withExecLoad: true,
		size:         size,
		seed:         seed,
	})
}

func makeLinuxCLIArchiveForArch(t *testing.T, destPath, arch string, includeGrove bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(destPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	writeEntry := func(name string, body []byte, mode int64) {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     mode,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if includeGrove {
		machine := elf.EM_X86_64
		if arch == "arm64" {
			machine = elf.EM_AARCH64
		}
		writeEntry("grove", makeFakeELF(machine, 8192, 55), 0o755)
	} else {
		writeEntry("README.txt", []byte("not grove"), 0o644)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

func makeLinuxCLIArchive(t *testing.T, destPath string, includeGrove bool) {
	t.Helper()
	makeLinuxCLIArchiveForArch(t, destPath, "amd64", includeGrove)
}

func TestKeygenAndPubkey(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"keygen"}, &stdout, &stderr); err != nil {
		t.Fatalf("keygen failed: %v (stderr: %s)", err, stderr.String())
	}
	lines := strings.Split(stdout.String(), "\n")
	var pubStr, privStr string
	for i, line := range lines {
		if strings.HasPrefix(line, "PUBLIC KEY") && i+1 < len(lines) {
			pubStr = strings.TrimSpace(lines[i+1])
		}
		if strings.HasPrefix(line, "PRIVATE KEY") && i+1 < len(lines) {
			privStr = strings.TrimSpace(lines[i+1])
		}
	}
	pub, err := updater.ParsePublicKey(pubStr)
	if err != nil {
		t.Fatalf("ParsePublicKey(%q): %v", pubStr, err)
	}
	priv, err := updater.ParsePrivateKey(privStr)
	if err != nil {
		t.Fatalf("ParsePrivateKey: %v", err)
	}
	if !bytes.Equal(pub, priv.Public().(ed25519.PublicKey)) {
		t.Fatalf("keygen public key does not match private key")
	}

	// Verify pubkey subcommand derives identical public key from file.
	keyFile := writeTestKeyFile(t, privStr)
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"pubkey", "--private-key-file", keyFile}, &stdout, &stderr); err != nil {
		t.Fatalf("pubkey failed: %v", err)
	}
	if got := strings.TrimSpace(stdout.String()); got != pubStr {
		t.Fatalf("pubkey = %q, want %q", got, pubStr)
	}

	// Finding #9: plaintext --private-key CLI flag must be removed on both pubkey and package.
	for _, args := range [][]string{
		{"pubkey", "--private-key", privStr},
		{"package", "--private-key", privStr},
	} {
		stdout.Reset()
		stderr.Reset()
		if err := run(args, &stdout, &stderr); err == nil {
			t.Fatalf("expected --private-key flag to be rejected for %v", args[0])
		}
	}
}

func TestParseChangelogAndNotesSince(t *testing.T) {
	md := "# Changelog\n\n" +
		"## 0.8.0\n\n" +
		"- Added signed auto-updates.\n" +
		"```markdown\n## 9.9.9\n- Fake heading inside code fence.\n```\n\n" +
		"## [0.7.0] - 2026-12-13\n\n" +
		"- Added Grove Mobile.\n\n" +
		"## v0.6.1\n\n" +
		"- Redesigned Settings.\n\n" +
		"## 0.6.0\n\n" +
		"- Added multi-host remote control plane.\n"

	notes, history := parseChangelog(md, "0.8.0")
	if !strings.Contains(notes, "Added signed auto-updates.") {
		t.Fatalf("unexpected 0.8.0 notes: %q", notes)
	}
	if !strings.Contains(notes, "## 9.9.9") {
		t.Fatalf("fenced heading should remain inside 0.8.0 body: %q", notes)
	}
	if len(history) != 3 {
		t.Fatalf("history len = %d, want 3 (%+v)", len(history), history)
	}
	wantVersions := []string{"0.7.0", "0.6.1", "0.6.0"}
	for i, want := range wantVersions {
		if history[i].Version != want {
			t.Fatalf("history[%d].Version = %q, want %q", i, history[i].Version, want)
		}
	}

	// Verify compatibility with updater.Manifest.NotesSince when jumping 0.6.0 -> 0.8.0.
	m := updater.Manifest{
		Version:   "0.8.0",
		Notes:     notes,
		Changelog: history,
	}
	combined := m.NotesSince("0.6.0")
	for _, want := range []string{"## 0.8.0", "Added signed auto-updates.", "## 0.7.0", "Added Grove Mobile.", "## 0.6.1", "Redesigned Settings."} {
		if !strings.Contains(combined, want) {
			t.Fatalf("NotesSince(0.6.0) missing %q in:\n%s", want, combined)
		}
	}
	if strings.Contains(combined, "## 0.6.0") {
		t.Fatalf("NotesSince(0.6.0) should not include current version 0.6.0:\n%s", combined)
	}

	// Also verify repo root CHANGELOG.md parses cleanly for current buildinfo.Version.
	rootMD, err := os.ReadFile(filepath.Join("..", "..", "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read repo CHANGELOG.md: %v", err)
	}
	curNotes, curHist := parseChangelog(string(rootMD), buildinfo.NormalizedVersion())
	if curNotes == "" {
		t.Fatalf("repo CHANGELOG.md missing ## %s section", buildinfo.NormalizedVersion())
	}
	if len(curHist) == 0 {
		t.Fatalf("repo CHANGELOG.md should have earlier versions before %s", buildinfo.NormalizedVersion())
	}
}

func TestBsdiffRoundTrip(t *testing.T) {
	pseudoBin := make([]byte, 256<<10)
	for i := range pseudoBin {
		pseudoBin[i] = byte((i*31 + (i >> 8) ^ (i >> 3)) & 0xff)
	}
	editedBin := append([]byte(nil), pseudoBin...)
	for i := 4096; i < 4160; i++ {
		editedBin[i] ^= 0x5a
	}
	editedBin = append(editedBin[:120000], append([]byte("GROVE-PATCH-INSERTION"), editedBin[120000:]...)...)

	movedBin := append(append([]byte(nil), pseudoBin[128<<10:]...), pseudoBin[:128<<10]...)

	cases := []struct {
		name string
		old  []byte
		new  []byte
	}{
		{name: "both-empty", old: []byte{}, new: []byte{}},
		{name: "empty-to-nonempty", old: []byte{}, new: []byte("hello grove")},
		{name: "nonempty-to-empty", old: []byte("hello grove"), new: []byte{}},
		{name: "identical", old: pseudoBin[:32<<10], new: pseudoBin[:32<<10]},
		{name: "small-binary-edit", old: pseudoBin, new: editedBin},
		{name: "moved-blocks", old: pseudoBin, new: movedBin},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			patch := bsdiffDiff(tc.old, tc.new)
			var out bytes.Buffer
			err := bsdiffPatch(&out, int64(len(tc.new)), bytes.NewReader(tc.old), int64(len(tc.old)), bytes.NewReader(patch), int64(len(patch)))
			if err != nil {
				t.Fatalf("bsdiffPatch failed: %v", err)
			}
			if !bytes.Equal(out.Bytes(), tc.new) {
				t.Fatalf("reconstructed %d bytes != expected %d bytes", out.Len(), len(tc.new))
			}
			if tc.name == "small-binary-edit" {
				full := deflateBytes(tc.new)
				if len(patch) >= len(full)/2 {
					t.Fatalf("expected compact binary patch: patch=%d, full_deflate=%d", len(patch), len(full))
				}
			}
		})
	}
}

func makeFakeBinary(size int, seed byte) []byte {
	b := make([]byte, size)
	x := uint32(seed) + 1
	for i := range b {
		// Deterministic xorshift32 for incompressible binary-like payload.
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = byte(x)
	}
	return b
}

func writeTestFile(t *testing.T, path string, data []byte, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func assertDirsIdentical(t *testing.T, wantDir, gotDir string) {
	t.Helper()
	wantEntries := map[string]string{}
	err := filepath.WalkDir(wantDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(wantDir, p)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		gotPath := filepath.Join(gotDir, filepath.FromSlash(rel))
		gotInfo, err := os.Lstat(gotPath)
		if err != nil {
			t.Fatalf("missing %s in reconstructed dir: %v", rel, err)
		}
		wantEntries[rel] = "seen"
		switch {
		case d.IsDir():
			if !gotInfo.IsDir() {
				t.Fatalf("%s: expected dir", rel)
			}
		case d.Type()&fs.ModeSymlink != 0:
			wl, err := os.Readlink(p)
			if err != nil {
				return err
			}
			gl, err := os.Readlink(gotPath)
			if err != nil {
				return err
			}
			if wl != gl {
				t.Fatalf("symlink %s = %q, want %q", rel, gl, wl)
			}
		case d.Type().IsRegular():
			wb, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			gb, err := os.ReadFile(gotPath)
			if err != nil {
				return err
			}
			if !bytes.Equal(wb, gb) {
				t.Fatalf("file %s content mismatch (got %d bytes, want %d bytes)", rel, len(gb), len(wb))
			}
			wi, err := d.Info()
			if err != nil {
				return err
			}
			if wi.Mode().Perm() != gotInfo.Mode().Perm() {
				t.Fatalf("file %s mode = %o, want %o", rel, gotInfo.Mode().Perm(), wi.Mode().Perm())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(gotDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(gotDir, p)
		if err != nil || rel == "." {
			return err
		}
		if _, ok := wantEntries[filepath.ToSlash(rel)]; !ok {
			t.Fatalf("unexpected extra entry %s in reconstructed dir", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEndToEndMacOSDeltaRoundTrip(t *testing.T) {
	_, privB64, pub, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	changelogPath := filepath.Join(tmp, "CHANGELOG.md")
	writeTestFile(t, changelogPath, []byte("## 0.8.0\n\n- Delta release.\n\n## 0.7.0\n\n- Base release.\n"), 0o644)

	// Build v0.7.0 Grove.app with a large binary, unchanged bundled git/, symlink, empty file, and CodeResources.
	appV7 := filepath.Join(tmp, "v7", "Grove.app")
	binV7 := makeFakeMachO(macho.CpuArm64, 192<<10, 7)
	gitBin := makeFakeBinary(128<<10, 42)
	writeTestFile(t, filepath.Join(appV7, "Contents", "MacOS", "Grove"), binV7, 0o755)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Info.plist"), []byte("<plist>0.7.0</plist>"), 0o644)
	writeTestFile(t, filepath.Join(appV7, "Contents", "CodeResources"), []byte("ticket-v7"), 0o644)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Resources", "git", "bin", "git"), gitBin, 0o755)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Resources", "empty.txt"), []byte{}, 0o644)
	if err := os.Symlink("git", filepath.Join(appV7, "Contents", "Resources", "git", "bin", "git-receive-pack")); err != nil {
		t.Fatal(err)
	}

	// Serve release files over strict HTTPS (TLS test server, AllowInsecureLoopback=false).
	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	// Package v0.7.0 with non-existent prev-manifest -> skips deltas gracefully.
	outV7 := filepath.Join(releaseRoot, "v0.7.0")
	var stdout, stderr bytes.Buffer
	err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.7.0",
		Input:          appV7,
		OutDir:         outV7,
		BaseURL:        srv.URL + "/v0.7.0",
		PrevManifest:   srv.URL + "/latest/update-darwin-arm64.json",
		Changelog:      changelogPath,
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("package v0.7.0 failed: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "skipping deltas") {
		t.Fatalf("expected graceful delta skip log, got: %s", stderr.String())
	}

	// Verify detached .sig emitted for v0.7.0.
	v7Raw, err := os.ReadFile(filepath.Join(outV7, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	v7Sig, err := os.ReadFile(filepath.Join(outV7, "update-darwin-arm64.json.sig"))
	if err != nil {
		t.Fatalf("missing detached .sig for v0.7.0: %v", err)
	}
	if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, "darwin-arm64", v7Raw, string(v7Sig)); err != nil {
		t.Fatalf("v0.7.0 detached manifest signature failed: %v", err)
	}

	// Build v0.8.0 Grove.app: small edit to binary, unchanged bundled git/, updated plist & CodeResources, new file.
	appV8 := filepath.Join(tmp, "v8", "Grove.app")
	binV8 := append([]byte(nil), binV7...)
	copy(binV8[8192:], []byte("GROVE-0.8.0-PATCHED-SECTION"))
	writeTestFile(t, filepath.Join(appV8, "Contents", "MacOS", "Grove"), binV8, 0o755)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Info.plist"), []byte("<plist>0.8.0</plist>"), 0o644)
	writeTestFile(t, filepath.Join(appV8, "Contents", "CodeResources"), []byte("ticket-v8"), 0o644)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Resources", "git", "bin", "git"), gitBin, 0o755)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Resources", "empty.txt"), []byte{}, 0o644)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Resources", "new.txt"), []byte("added in 0.8.0"), 0o644)
	if err := os.Symlink("git", filepath.Join(appV8, "Contents", "Resources", "git", "bin", "git-receive-pack")); err != nil {
		t.Fatal(err)
	}

	outV8 := filepath.Join(releaseRoot, "v0.8.0")
	stdout.Reset()
	stderr.Reset()
	err = executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.8.0",
		Input:          appV8,
		OutDir:         outV8,
		BaseURL:        srv.URL + "/v0.8.0",
		PrevManifest:   srv.URL + "/v0.7.0/update-darwin-arm64.json",
		Changelog:      changelogPath,
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("package v0.8.0 failed: %v\nstderr: %s", err, stderr.String())
	}

	// Parse update-darwin-arm64.json and verify detached .sig + signatures & metadata.
	manifestRaw, err := os.ReadFile(filepath.Join(outV8, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifestSig, err := os.ReadFile(filepath.Join(outV8, "update-darwin-arm64.json.sig"))
	if err != nil {
		t.Fatalf("missing detached .sig for v0.8.0: %v", err)
	}
	if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, "darwin-arm64", manifestRaw, string(manifestSig)); err != nil {
		t.Fatalf("v0.8.0 detached manifest signature failed: %v", err)
	}
	var m updater.Manifest
	if err := json.Unmarshal(manifestRaw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.8.0" {
		t.Fatalf("manifest version = %q, want 0.8.0", m.Version)
	}
	if len(m.Deltas) != 1 || m.Deltas[0].From != "0.7.0" {
		t.Fatalf("expected 1 delta from 0.7.0, got %+v", m.Deltas)
	}
	if len(m.Previous) != 1 || m.Previous[0].Version != "0.7.0" {
		t.Fatalf("expected Previous=[0.7.0], got %+v", m.Previous)
	}
	if m.Deltas[0].Size >= m.Size {
		t.Fatalf("delta size %d should be smaller than archive size %d", m.Deltas[0].Size, m.Size)
	}

	// Verify archive Signature & Signature2.
	archiveBytes, err := os.ReadFile(filepath.Join(outV8, "grove-update-v0.8.0-darwin-arm64.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	archiveSum := sha256.Sum256(archiveBytes)
	if err := updater.Verify(pub, archiveSum[:], m.Signature); err != nil {
		t.Fatalf("archive legacy Signature failed: %v", err)
	}
	if err := updater.VerifyFile(pub, updater.File{App: buildinfo.AppIdentifier, Kind: "archive", Target: "darwin-arm64", Version: "0.8.0"}, archiveSum[:], m.Signature2); err != nil {
		t.Fatalf("archive Signature2 failed: %v", err)
	}

	// Verify delta Signature & Signature2.
	deltaPath := filepath.Join(outV8, "grove-update-v0.7.0-to-v0.8.0-darwin-arm64.delta")
	deltaBytes, err := os.ReadFile(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	deltaSum := sha256.Sum256(deltaBytes)
	if err := updater.Verify(pub, deltaSum[:], m.Deltas[0].Signature); err != nil {
		t.Fatalf("delta legacy Signature failed: %v", err)
	}
	if err := updater.VerifyFile(pub, updater.File{App: buildinfo.AppIdentifier, Kind: "delta", Target: "darwin-arm64", Version: "0.8.0", From: "0.7.0"}, deltaSum[:], m.Deltas[0].Signature2); err != nil {
		t.Fatalf("delta Signature2 failed: %v", err)
	}

	// Inspect raw "mygo delta 1\n" header, uvarint index length, and deflated JSON index.
	if !bytes.HasPrefix(deltaBytes, []byte("mygo delta 1\n")) {
		t.Fatalf("delta missing mygo delta 1 header")
	}
	indexLen, n := binary.Uvarint(deltaBytes[len(deltaMagic):])
	if n <= 0 {
		t.Fatal("delta missing valid uvarint index length")
	}
	start := len(deltaMagic) + n
	indexJSON, err := io.ReadAll(flate.NewReader(bytes.NewReader(deltaBytes[start : start+int(indexLen)])))
	if err != nil {
		t.Fatalf("inflate delta index: %v", err)
	}
	var parsedIdx deltaIndex
	if err := json.Unmarshal(indexJSON, &parsedIdx); err != nil {
		t.Fatalf("unmarshal delta index: %v", err)
	}

	byPath := map[string]deltaEntry{}
	for _, e := range parsedIdx.Entries {
		byPath[e.Path] = e
	}
	// Unchanged bundled git binary must be deduped (Data == 0, From != "").
	gitEntry := byPath["Contents/Resources/git/bin/git"]
	if gitEntry.From != "Contents/Resources/git/bin/git" || gitEntry.Data != 0 {
		t.Fatalf("expected unchanged git file to copy without data, got %+v", gitEntry)
	}
	// Modified Grove binary must use a bsdiff patch (From != "", Data > 0, smaller than binary).
	binEntry := byPath["Contents/MacOS/Grove"]
	if binEntry.From != "Contents/MacOS/Grove" || binEntry.Data <= 0 || binEntry.Data >= int64(len(binV8))/2 {
		t.Fatalf("expected compact bsdiff patch for Grove binary, got %+v", binEntry)
	}
	// Contents/CodeResources must NEVER reference old file (included whole).
	crEntry := byPath["Contents/CodeResources"]
	if crEntry.From != "" || crEntry.Data == 0 {
		t.Fatalf("expected Contents/CodeResources to be included whole, got %+v", crEntry)
	}

	// Apply delta to v0.7.0 app bundle and verify byte-for-byte identity with v0.8.0.
	reconstructed := filepath.Join(tmp, "reconstructed", "Grove.app")
	if err := os.MkdirAll(filepath.Dir(reconstructed), 0o755); err != nil {
		t.Fatal(err)
	}
	df, err := os.Open(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	defer df.Close()
	if _, err := applyDelta(df, int64(len(deltaBytes)), "0.7.0", "0.8.0", appV7, reconstructed); err != nil {
		t.Fatalf("applyDelta failed: %v", err)
	}
	assertDirsIdentical(t, appV8, reconstructed)
}

func TestWindowsDeltaAndTamperedBaseRejection(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	winV7 := filepath.Join(tmp, "win7")
	binV7 := makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 160<<10, 11)
	gitV7 := makeFakeBinary(96<<10, 22)
	writeTestFile(t, filepath.Join(winV7, "grove-gui.exe"), binV7, 0o755)
	writeTestFile(t, filepath.Join(winV7, "git", "cmd", "git.exe"), gitV7, 0o755)

	outV7 := filepath.Join(releaseRoot, "out7")
	var stdout, stderr bytes.Buffer
	if err := executePackage(packageOptions{
		Target:         "windows-amd64",
		Version:        "0.7.0",
		Input:          winV7,
		OutDir:         outV7,
		BaseURL:        srv.URL + "/out7",
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package windows v0.7.0: %v", err)
	}

	// Verify archive top-level entries are contents of app dir (no outer wrapper folder).
	f, err := os.Open(filepath.Join(outV7, "grove-update-v0.7.0-windows-amd64.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	unpacked := filepath.Join(tmp, "unpacked7")
	if err := extractArchive(f, unpacked); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	if _, err := os.Stat(filepath.Join(unpacked, "grove-gui.exe")); err != nil {
		t.Fatalf("expected top-level grove-gui.exe in windows archive: %v", err)
	}

	// Now package v0.8.0 against local previous manifest (--prev-manifest-file).
	winV8 := filepath.Join(tmp, "win8")
	binV8 := append([]byte(nil), binV7...)
	copy(binV8[1024:], []byte("WINDOWS-0.8.0"))
	writeTestFile(t, filepath.Join(winV8, "grove-gui.exe"), binV8, 0o755)
	writeTestFile(t, filepath.Join(winV8, "git", "cmd", "git.exe"), gitV7, 0o755)

	outV8 := filepath.Join(releaseRoot, "out8")
	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:           "windows-amd64",
		Version:          "0.8.0",
		Input:            winV8,
		OutDir:           outV8,
		BaseURL:          "https://example.com/v0.8.0",
		PrevManifestFile: filepath.Join(outV7, "update-windows-amd64.json"),
		Changelog:        "",
		ChangelogSet:     true,
		PrivateKeyFile:   keyFile,
		Deltas:           defaultDeltas,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package windows v0.8.0: %v", err)
	}

	deltaPath := filepath.Join(outV8, "grove-update-v0.7.0-to-v0.8.0-windows-amd64.delta")
	df, err := os.Open(deltaPath)
	if err != nil {
		t.Fatalf("expected windows delta: %v", err)
	}
	info, _ := df.Stat()
	recon := filepath.Join(tmp, "win-reconstructed")
	if _, err := applyDelta(df, info.Size(), "0.7.0", "0.8.0", winV7, recon); err != nil {
		df.Close()
		t.Fatalf("applyDelta windows failed: %v", err)
	}
	df.Close()
	assertDirsIdentical(t, winV8, recon)

	// Tamper with v0.7.0 archive and verify delta generation refuses to use it
	// AND does not copy it into m.Previous (Finding #11).
	archPath := filepath.Join(outV7, "grove-update-v0.7.0-windows-amd64.tar.gz")
	archBytes, err := os.ReadFile(archPath)
	if err != nil {
		t.Fatal(err)
	}
	archBytes[len(archBytes)-1] ^= 0xff
	if err := os.WriteFile(archPath, archBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	outV8Tampered := filepath.Join(releaseRoot, "out8-tampered")
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:           "windows-amd64",
		Version:          "0.8.0",
		Input:            winV8,
		OutDir:           outV8Tampered,
		BaseURL:          "https://example.com/v0.8.0",
		PrevManifestFile: filepath.Join(outV7, "update-windows-amd64.json"),
		Changelog:        "",
		ChangelogSet:     true,
		PrivateKeyFile:   keyFile,
		Deltas:           defaultDeltas,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package with tampered base should skip delta gracefully, got err: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(outV8Tampered, "update-windows-amd64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tm updater.Manifest
	if err := json.Unmarshal(raw, &tm); err != nil {
		t.Fatal(err)
	}
	if len(tm.Deltas) != 0 {
		t.Fatalf("tampered base archive must not produce a delta, got %+v", tm.Deltas)
	}
	if len(tm.Previous) != 0 {
		t.Fatalf("tampered base archive must not be carried forward into Previous, got %+v", tm.Previous)
	}
}

func TestAndroidPackageAndUpdaterClientDownloadVerified(t *testing.T) {
	pubB64, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	apkSrc, certSHA256 := buildRealSignedAPK(t, filepath.Join(tmp, "Grove-v0.8.0-android-arm64.apk"), buildinfo.AndroidIdentifier, "0.8.0", "arm64-v8a")
	apkData, err := os.ReadFile(apkSrc)
	if err != nil {
		t.Fatal(err)
	}

	// Format expected cert with colons and uppercase to verify normalization.
	var colonCert strings.Builder
	for i := 0; i < len(certSHA256); i += 2 {
		if i > 0 {
			colonCert.WriteByte(':')
		}
		colonCert.WriteString(strings.ToUpper(certSHA256[i : i+2]))
	}

	changelogPath := filepath.Join(tmp, "CHANGELOG.md")
	writeTestFile(t, changelogPath, []byte("## 0.8.0\n\n- Android auto-update check.\n\n## 0.7.0\n\n- Initial mobile release.\n"), 0o644)

	outDir := filepath.Join(tmp, "release")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(outDir)))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	err = run([]string{
		"package",
		"--target", "android-arm64",
		"--version", "0.8.0",
		"--input", apkSrc,
		"--out-dir", outDir,
		"--base-url", srv.URL,
		"--expected-cert-sha256", colonCert.String(),
		"--changelog", changelogPath,
		"--private-key-file", keyFile,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("package android failed: %v (stderr: %s)", err, stderr.String())
	}

	// Ensure no .tar.gz or .delta artifacts were generated for Android, and .sig exists.
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	hasSig := false
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tar.gz") || strings.HasSuffix(e.Name(), ".delta") {
			t.Fatalf("unexpected desktop artifact for Android: %s", e.Name())
		}
		if e.Name() == updater.ManifestSignatureName("android-arm64") {
			hasSig = true
		}
	}
	if !hasSig {
		t.Fatal("missing detached manifest .sig for android-arm64")
	}

	// End-to-end strict HTTPS verification using internal/updater.Client!
	client := tlsUpdaterClient(srv)
	up, err := client.Check(context.Background(), updater.CheckOptions{
		FeedURL:        srv.URL,
		Target:         "android-arm64",
		CurrentVersion: "0.7.0",
		PublicKey:      pubB64,
		AppID:          buildinfo.AndroidIdentifier,
	})
	if err != nil {
		t.Fatalf("updater.Client.Check failed: %v", err)
	}
	if up == nil || up.Version != "0.8.0" {
		t.Fatalf("unexpected AvailableUpdate: %+v", up)
	}
	if !strings.Contains(up.Notes, "Android auto-update check.") {
		t.Fatalf("unexpected notes: %q", up.Notes)
	}

	destAPK := filepath.Join(tmp, "downloaded", "grove.apk")
	var lastDownloaded, lastTotal int64
	err = client.DownloadVerified(context.Background(), up, buildinfo.AndroidIdentifier, "android-arm64", pubB64, destAPK, func(d, total int64) {
		lastDownloaded, lastTotal = d, total
	})
	if err != nil {
		t.Fatalf("updater.Client.DownloadVerified failed: %v", err)
	}
	if lastDownloaded != int64(len(apkData)) || lastTotal != int64(len(apkData)) {
		t.Fatalf("progress = (%d, %d), want (%d, %d)", lastDownloaded, lastTotal, len(apkData), len(apkData))
	}
	gotAPK, err := os.ReadFile(destAPK)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotAPK, apkData) {
		t.Fatalf("downloaded APK bytes mismatch")
	}
}

func TestAndroidAPKValidationRealTools(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	// Build real signed APKs covering valid + wrong-package + wrong-version + wrong-versionCode + multi-signer + wrong-ABI + no-ABI.
	validAPK, validCert := buildRealSignedAPK(t, filepath.Join(tmp, "valid.apk"), buildinfo.AndroidIdentifier, "0.8.0", "arm64-v8a")
	lowCodeAPK, lowCodeCert := buildRealSignedAPKWithCode(t, filepath.Join(tmp, "low-code.apk"), buildinfo.AndroidIdentifier, "0.8.0", 8, "arm64-v8a", 1)
	multiSignerAPK, multiSignerCert := buildRealSignedAPKWithCode(t, filepath.Join(tmp, "multi-signer.apk"), buildinfo.AndroidIdentifier, "0.8.0", 800, "arm64-v8a", 2)
	wrongPkgAPK, wrongPkgCert := buildRealSignedAPK(t, filepath.Join(tmp, "wrong-pkg.apk"), "com.evil.grove", "0.8.0", "arm64-v8a")
	wrongVerAPK, wrongVerCert := buildRealSignedAPKWithCode(t, filepath.Join(tmp, "wrong-ver.apk"), buildinfo.AndroidIdentifier, "0.7.9", 800, "arm64-v8a", 1)
	wrongABIAPK, wrongABICert := buildRealSignedAPK(t, filepath.Join(tmp, "wrong-abi.apk"), buildinfo.AndroidIdentifier, "0.8.0", "armeabi-v7a")
	noABIAPK, noABICert := buildRealSignedAPK(t, filepath.Join(tmp, "no-abi.apk"), buildinfo.AndroidIdentifier, "0.8.0", "")

	fakeRandom := filepath.Join(tmp, "random.apk")
	writeTestFile(t, fakeRandom, makeFakeBinary(1024, 77), 0o644)
	fakeV1 := filepath.Join(tmp, "fake-v1.apk")
	writeTestFile(t, fakeV1, makeFakeZIPAPK(t, true, true, false), 0o644)
	fakeV2 := filepath.Join(tmp, "fake-v2.apk")
	writeTestFile(t, fakeV2, makeFakeZIPAPK(t, true, false, true), 0o644)

	wrongCert := strings.Repeat("0", 64)
	if wrongCert == validCert {
		wrongCert = strings.Repeat("1", 64)
	}

	cases := []struct {
		name        string
		apkPath     string
		certFlag    string
		certEnv     string
		versionCode string
		wantErr     string
	}{
		{name: "missing-cert-pin", apkPath: validAPK, wantErr: "--expected-cert-sha256 (or GROVE_ANDROID_CERT_SHA256) is required"},
		{name: "random-bytes", apkPath: fakeRandom, certFlag: validCert, wantErr: "apksigner verify failed"},
		{name: "fake-v1-pkcs7-zip-rejected", apkPath: fakeV1, certFlag: validCert, wantErr: "apksigner verify failed"},
		{name: "fake-v2-sig-block-rejected", apkPath: fakeV2, certFlag: validCert, wantErr: "apksigner verify failed"},
		{name: "multi-signer-rejected", apkPath: multiSignerAPK, certFlag: multiSignerCert, wantErr: "expected exactly 1 APK signer certificate SHA-256 digest, found 2"},
		{name: "wrong-cert-flag", apkPath: validAPK, certFlag: wrongCert, wantErr: "certificate SHA-256 mismatch"},
		{name: "wrong-cert-env", apkPath: validAPK, certEnv: wrongCert, wantErr: "certificate SHA-256 mismatch"},
		{name: "malformed-cert-flag", apkPath: validAPK, certFlag: "not-hex", wantErr: "invalid expected Android certificate SHA-256"},
		{name: "wrong-package", apkPath: wrongPkgAPK, certFlag: wrongPkgCert, wantErr: "package name mismatch"},
		{name: "wrong-version", apkPath: wrongVerAPK, certFlag: wrongVerCert, wantErr: "versionName mismatch"},
		{name: "lower-version-code-rejected", apkPath: lowCodeAPK, certFlag: lowCodeCert, wantErr: "versionCode mismatch: got 8, want 800"},
		{name: "wrong-abi", apkPath: wrongABIAPK, certFlag: wrongABICert, wantErr: "missing required native ABI"},
		{name: "missing-abi", apkPath: noABIAPK, certFlag: noABICert, wantErr: "missing required native ABI"},
		{name: "real-signed-valid-apk-with-cert-pin", apkPath: validAPK, certFlag: validCert},
		{name: "real-signed-valid-apk-with-cert-env", apkPath: validAPK, certEnv: validCert},
		{name: "explicit-version-code-override", apkPath: lowCodeAPK, certFlag: lowCodeCert, versionCode: "8"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GROVE_ANDROID_CERT_SHA256", tc.certEnv)
			outDir := filepath.Join(tmp, "out-"+tc.name)
			args := []string{
				"package",
				"--target", "android-arm64",
				"--version", "0.8.0",
				"--input", tc.apkPath,
				"--out-dir", outDir,
				"--base-url", "https://example.com/v0.8.0",
				"--changelog", "",
				"--private-key-file", keyFile,
			}
			if tc.certFlag != "" {
				args = append(args, "--expected-cert-sha256", tc.certFlag)
			}
			if tc.versionCode != "" {
				args = append(args, "--expected-version-code", tc.versionCode)
			}
			var stdout, stderr bytes.Buffer
			err := run(args, &stdout, &stderr)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
					t.Fatalf("failed APK validation must not create output directory")
				}
				return
			}
			if err != nil {
				t.Fatalf("valid APK %s failed: %v", tc.name, err)
			}
			if _, err := os.Stat(filepath.Join(outDir, "update-android-arm64.json.sig")); err != nil {
				t.Fatalf("missing detached .sig: %v", err)
			}
		})
	}
}

func TestAndroidAPKVerifierParsersAndErrorPaths(t *testing.T) {
	// Parser unit tests run everywhere (even without Android SDK installed).
	sampleSigner := "Signer #1 certificate DN: CN=Grove\n" +
		"Signer #1 certificate SHA-256 digest: AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99\n"
	got, err := parseAPKSignerCertSHA256(sampleSigner)
	if err != nil {
		t.Fatalf("parseAPKSignerCertSHA256: %v", err)
	}
	want := "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899"
	if got != want {
		t.Fatalf("digest = %q, want %q", got, want)
	}
	if _, err := parseAPKSignerCertSHA256("no signer line"); err == nil {
		t.Fatal("expected error for missing signer digest")
	}
	multiSignerOut := sampleSigner +
		"Signer #2 certificate SHA-256 digest: 1122334455667788990011223344556677889900112233445566778899001122\n"
	if _, err := parseAPKSignerCertSHA256(multiSignerOut); err == nil || !strings.Contains(err.Error(), "found 2") {
		t.Fatalf("expected multi-signer rejection, got %v", err)
	}
	// Android build-tools 37+ prefixes signer lines with scheme labels (e.g., "V3.0 Signer:").
	v30Signer := "V3.0 Signer: certificate DN: CN=Grove Release Test 0\n" +
		"V3.0 Signer: certificate SHA-256 digest: " + want + "\n" +
		"V3.0 Signer: certificate SHA-1 digest: 59142771aa5d1347322924c641691b2cbeb89946\n" +
		"Source Stamp Signer: certificate SHA-256 digest: 1122334455667788990011223344556677889900112233445566778899001122\n"
	if got, err := parseAPKSignerCertSHA256(v30Signer); err != nil || got != want {
		t.Fatalf("parseAPKSignerCertSHA256(v3.0) = (%q, %v), want (%q, nil)", got, err, want)
	}
	v30RangeSigner := "V3.0 Signer: (minSdkVersion=28, maxSdkVersion=2147483647) certificate SHA-256 digest: " + want + "\n"
	if got, err := parseAPKSignerCertSHA256(v30RangeSigner); err != nil || got != want {
		t.Fatalf("parseAPKSignerCertSHA256(v3.0 range) = (%q, %v), want (%q, nil)", got, err, want)
	}
	v2MultiOut := "V2 Signer #1: certificate SHA-256 digest: " + want + "\n" +
		"V2 Signer #2: certificate SHA-256 digest: 1122334455667788990011223344556677889900112233445566778899001122\n"
	if _, err := parseAPKSignerCertSHA256(v2MultiOut); err == nil || !strings.Contains(err.Error(), "found 2") {
		t.Fatalf("expected v2 multi-signer rejection, got %v", err)
	}
	v31RotatedOut := "V3.1 Signer: (minSdkVersion=33 (dev release=true), maxSdkVersion=2147483647) certificate SHA-256 digest: " + want + "\n" +
		"V3.0 Signer: (minSdkVersion=28, maxSdkVersion=32) certificate SHA-256 digest: 1122334455667788990011223344556677889900112233445566778899001122\n"
	if _, err := parseAPKSignerCertSHA256(v31RotatedOut); err == nil || !strings.Contains(err.Error(), "found 2") {
		t.Fatalf("expected v3.1+v3.0 dual-signer rejection, got %v", err)
	}
	if _, err := parseAPKSignerCertSHA256("Source Stamp Signer: certificate SHA-256 digest: " + want + "\n"); err == nil {
		t.Fatal("expected error when only Source Stamp Signer digest is present")
	}
	if got := defaultAndroidVersionCode("0.7.0"); got != 700 {
		t.Fatalf("defaultAndroidVersionCode(0.7.0) = %d, want 700", got)
	}
	if got := defaultAndroidVersionCode("0.8.0"); got != 800 {
		t.Fatalf("defaultAndroidVersionCode(0.8.0) = %d, want 800", got)
	}
	if got := defaultAndroidVersionCode("1.2.3"); got != 10203 {
		t.Fatalf("defaultAndroidVersionCode(1.2.3) = %d, want 10203", got)
	}
	if got := defaultAndroidVersionCode("0.8.1+build.7"); got != 801 {
		t.Fatalf("defaultAndroidVersionCode(0.8.1+build.7) = %d, want 801", got)
	}
	if got := defaultAndroidVersionCode("v0.8.1-rc.1+build.7"); got != 801 {
		t.Fatalf("defaultAndroidVersionCode(v0.8.1-rc.1+build.7) = %d, want 801", got)
	}

	goodMetaBadging := "package: name='dev.grove.mobile' versionCode='801' versionName='0.8.1+build.7'\nnative-code: 'arm64-v8a'\n"
	if err := verifyAPKBadging(goodMetaBadging, "dev.grove.mobile", "0.8.1+build.7", 801, "arm64-v8a"); err != nil {
		t.Fatalf("verifyAPKBadging +metadata valid: %v", err)
	}
	if err := verifyAPKBadging("package: name='dev.grove.mobile' versionCode='800' versionName='0.8.1+build.7'\nnative-code: 'arm64-v8a'\n", "dev.grove.mobile", "0.8.1+build.7", 801, "arm64-v8a"); err == nil || !strings.Contains(err.Error(), "versionCode mismatch: got 800, want 801") {
		t.Fatalf("expected +metadata versionCode mismatch, got %v", err)
	}

	goodBadging := "package: name='dev.grove.mobile' versionCode='800' versionName='0.8.0'\nnative-code: 'arm64-v8a'\n"
	if err := verifyAPKBadging(goodBadging, "dev.grove.mobile", "0.8.0", 800, "arm64-v8a"); err != nil {
		t.Fatalf("verifyAPKBadging valid: %v", err)
	}
	for _, tc := range []struct {
		name    string
		badging string
		wantErr string
	}{
		{"prefix-spoofed-pkg", "package: name='dev.grove.mobile.evil' versionCode='800' versionName='0.8.0'\nnative-code: 'arm64-v8a'\n", "package name mismatch"},
		{"wrong-version", "package: name='dev.grove.mobile' versionCode='800' versionName='0.8.1'\nnative-code: 'arm64-v8a'\n", "versionName mismatch"},
		{"lower-version-code", "package: name='dev.grove.mobile' versionCode='8' versionName='0.8.0'\nnative-code: 'arm64-v8a'\n", "versionCode mismatch: got 8, want 800"},
		{"missing-version-code", "package: name='dev.grove.mobile' versionName='0.8.0'\nnative-code: 'arm64-v8a'\n", "missing versionCode"},
		{"wrong-abi", "package: name='dev.grove.mobile' versionCode='800' versionName='0.8.0'\nnative-code: 'x86_64'\n", "missing required native ABI"},
		{"missing-abi", "package: name='dev.grove.mobile' versionCode='800' versionName='0.8.0'\n", "missing required native ABI"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyAPKBadging(tc.badging, "dev.grove.mobile", "0.8.0", 800, "arm64-v8a")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}

	// Injectable verifier test verifying exact parameters passed, staged copy path, and no-output on error.
	orig := androidAPKVerifier
	t.Cleanup(func() { androidAPKVerifier = orig })

	var (
		capturedPath string
		capturedApp  string
		capturedVer  string
		capturedCode int
		capturedABI  string
		capturedCert string
	)
	androidAPKVerifier = func(apkPath, appID, version string, versionCode int, abi, cert string) error {
		capturedPath, capturedApp, capturedVer, capturedCode, capturedABI, capturedCert = apkPath, appID, version, versionCode, abi, cert
		return fmt.Errorf("injected rejection: wrong cert")
	}

	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()
	apkPath := filepath.Join(tmp, "grove.apk")
	writeTestFile(t, apkPath, []byte("placeholder"), 0o644)
	outDir := filepath.Join(tmp, "out")
	var stdout, stderr bytes.Buffer
	err = run([]string{
		"package",
		"--target", "android-arm64",
		"--version", "0.8.0",
		"--input", apkPath,
		"--out-dir", outDir,
		"--base-url", "https://example.com/v0.8.0",
		"--expected-cert-sha256", want,
		"--changelog", "",
		"--private-key-file", keyFile,
	}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "injected rejection") {
		t.Fatalf("err = %v, want injected rejection", err)
	}
	if capturedPath == "" || capturedPath == apkPath || filepath.Dir(capturedPath) != outDir {
		t.Fatalf("verifier must inspect private staged copy inside outDir, got %q (orig %q)", capturedPath, apkPath)
	}
	if capturedApp != buildinfo.AndroidIdentifier || capturedVer != "0.8.0" || capturedCode != 800 || capturedABI != "arm64-v8a" || capturedCert != want {
		t.Fatalf("captured verifier args = (%q, %q, %d, %q, %q)", capturedApp, capturedVer, capturedCode, capturedABI, capturedCert)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Fatalf("rejected APK must not create outDir")
	}

	// Verify +metadata tags derive matching versionCode (0.8.1+build.7 -> 801) and accept explicit --expected-version-code.
	androidAPKVerifier = func(apkPath, appID, version string, versionCode int, abi, cert string) error {
		capturedPath, capturedApp, capturedVer, capturedCode, capturedABI, capturedCert = apkPath, appID, version, versionCode, abi, cert
		return nil
	}
	metaOutDir := filepath.Join(tmp, "out-meta")
	if err := run([]string{
		"package",
		"--target", "android-arm64",
		"--version", "0.8.1+build.7",
		"--input", apkPath,
		"--out-dir", metaOutDir,
		"--base-url", "https://example.com/v0.8.1",
		"--expected-cert-sha256", want,
		"--changelog", "",
		"--private-key-file", keyFile,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("+metadata default versionCode failed: %v", err)
	}
	if capturedVer != "0.8.1+build.7" || capturedCode != 801 {
		t.Fatalf("+metadata default verifier args = (%q, %d), want (0.8.1+build.7, 801)", capturedVer, capturedCode)
	}
	metaOverrideDir := filepath.Join(tmp, "out-meta-override")
	if err := run([]string{
		"package",
		"--target", "android-arm64",
		"--version", "0.8.1+build.7",
		"--input", apkPath,
		"--out-dir", metaOverrideDir,
		"--base-url", "https://example.com/v0.8.1",
		"--expected-cert-sha256", want,
		"--expected-version-code", "801",
		"--changelog", "",
		"--private-key-file", keyFile,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("+metadata explicit --expected-version-code failed: %v", err)
	}
	if capturedCode != 801 {
		t.Fatalf("+metadata explicit versionCode = %d, want 801", capturedCode)
	}
}

func TestLinuxCLIPackageAndClientCheck(t *testing.T) {
	pubB64, privB64, pub, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	outDir := filepath.Join(tmp, "release")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(outDir)))
	defer srv.Close()

	for _, arch := range []string{"amd64", "arm64"} {
		target := "linux-" + arch
		archivePath := filepath.Join(outDir, "grove-cli-v0.8.0-"+target+".tar.gz")
		makeLinuxCLIArchiveForArch(t, archivePath, arch, true)

		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package",
			"--target", target,
			"--version", "0.8.0",
			"--input", archivePath,
			"--out-dir", outDir,
			"--base-url", srv.URL,
			"--changelog", "",
			"--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("package %s failed: %v (stderr: %s)", target, err, stderr.String())
		}

		manifestRaw, err := os.ReadFile(filepath.Join(outDir, updater.ManifestName(target)))
		if err != nil {
			t.Fatal(err)
		}
		sigRaw, err := os.ReadFile(filepath.Join(outDir, updater.ManifestSignatureName(target)))
		if err != nil {
			t.Fatal(err)
		}
		if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, target, manifestRaw, string(sigRaw)); err != nil {
			t.Fatalf("manifest sig verify failed for %s: %v", target, err)
		}

		client := tlsUpdaterClient(srv)
		up, err := client.Check(context.Background(), updater.CheckOptions{
			FeedURL:        srv.URL,
			Target:         target,
			CurrentVersion: "0.7.0",
			PublicKey:      pubB64,
			AppID:          buildinfo.AppIdentifier,
		})
		if err != nil {
			t.Fatalf("updater.Client.Check(%s) failed: %v", target, err)
		}
		if up == nil || up.Version != "0.8.0" {
			t.Fatalf("unexpected update for %s: %+v", target, up)
		}
		if len(up.Manifest.Deltas) != 0 {
			t.Fatalf("linux CLI manifest must not include deltas, got %+v", up.Manifest.Deltas)
		}
		archiveBytes, err := os.ReadFile(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(archiveBytes)
		if err := updater.VerifyFile(pub, updater.File{App: buildinfo.AppIdentifier, Kind: "archive", Target: target, Version: "0.8.0"}, sum[:], up.Signature2); err != nil {
			t.Fatalf("linux archive Signature2 failed: %v", err)
		}
	}

	// Invalid Linux inputs must fail cleanly before writing output.
	badGzip := filepath.Join(tmp, "bad.tar.gz")
	writeTestFile(t, badGzip, []byte("not-a-gzip"), 0o644)
	missingGrove := filepath.Join(tmp, "missing-grove.tar.gz")
	makeLinuxCLIArchive(t, missingGrove, false)

	for _, tc := range []struct {
		name    string
		input   string
		wantErr string
	}{
		{"not-gzip", badGzip, "not a valid gzip stream"},
		{"missing-grove", missingGrove, "missing grove binary entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badOut := filepath.Join(tmp, "bad-"+tc.name)
			var stdout, stderr bytes.Buffer
			err := run([]string{
				"package",
				"--target", "linux-amd64",
				"--version", "0.8.0",
				"--input", tc.input,
				"--out-dir", badOut,
				"--base-url", "https://example.com/v0.8.0",
				"--changelog", "",
				"--private-key-file", keyFile,
			}, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
			if _, statErr := os.Stat(badOut); !os.IsNotExist(statErr) {
				t.Fatalf("invalid linux input must not create outDir")
			}
		})
	}
}

func TestTargetAllowlistAndBaseURLValidation(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	validApp := filepath.Join(tmp, "Grove.app")
	writeTestFile(t, filepath.Join(validApp, "Contents", "Info.plist"), []byte("<plist/>"), 0o644)

	// Path traversal and unsupported targets must be rejected before writing anything.
	for _, badTarget := range []string{
		"darwin-arm64/../../evil",
		"darwin-../evil",
		"windows-amd64/../escape",
		"freebsd-amd64",
		"linux-386",
		"android-amd64",
	} {
		outDir := filepath.Join(tmp, "bad-target")
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package",
			"--target", badTarget,
			"--version", "0.8.0",
			"--input", validApp,
			"--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0",
			"--changelog", "",
			"--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "unsupported target") {
			t.Fatalf("target %q: err = %v, want unsupported target", badTarget, err)
		}
		if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
			t.Fatalf("target %q created outDir", badTarget)
		}
	}

	// Non-HTTPS (including loopback HTTP in production!), invalid ports, query, fragment, missing host, userinfo must fail before writing.
	for _, badURL := range []string{
		"http://example.com/releases",
		"http://127.0.0.1:8080/releases",
		"http://localhost:8080/releases",
		"file:///tmp/releases",
		"https://example.com/releases?token=1",
		"https://example.com/releases?",
		"https://example.com/releases#frag",
		"https:///no-host",
		"https://user:pass@example.com/releases",
		"https://example.com:99999/releases",
		"https://example.com:65536/releases",
		"https://example.com:0/releases",
		"https://example.com:/releases",
		"https://[::1]:99999/releases",
	} {
		outDir := filepath.Join(tmp, "bad-url")
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package",
			"--target", "darwin-arm64",
			"--version", "0.8.0",
			"--input", validApp,
			"--out-dir", outDir,
			"--base-url", badURL,
			"--changelog", "",
			"--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("base-url %q unexpectedly succeeded", badURL)
		}
		if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
			t.Fatalf("base-url %q created outDir", badURL)
		}
	}

	// Finding K: colliding reserved basenames & wrong suffixes must fail with zero output.
	linuxFixture := filepath.Join(tmp, "valid-linux.tar.gz")
	makeLinuxCLIArchive(t, linuxFixture, true)
	linuxBytes, err := os.ReadFile(linuxFixture)
	if err != nil {
		t.Fatal(err)
	}

	collisionCases := []struct {
		name     string
		target   string
		filename string
		content  []byte
		wantErr  string
	}{
		{"android-manifest-collision", "android-arm64", "update-android-arm64.json", []byte("x"), "collides with reserved release metadata"},
		{"android-sig-collision", "android-arm64", "update-android-arm64.json.sig", []byte("x"), "collides with reserved release metadata"},
		{"android-other-manifest-collision", "android-arm64", "update-darwin-arm64.json", []byte("x"), "collides with reserved release metadata"},
		{"android-sha256sums-collision", "android-arm64", "SHA256SUMS.txt", []byte("x"), "collides with reserved release metadata"},
		{"android-wrong-suffix", "android-arm64", "grove-mobile.zip", []byte("x"), "must end with .apk"},
		{"linux-manifest-collision", "linux-amd64", "update-linux-amd64.json", linuxBytes, "collides with reserved release metadata"},
		{"linux-sig-collision", "linux-amd64", "update-linux-amd64.json.sig", linuxBytes, "collides with reserved release metadata"},
		{"linux-sha256sums-collision", "linux-amd64", "SHA256SUMS.txt", linuxBytes, "collides with reserved release metadata"},
		{"linux-wrong-suffix", "linux-amd64", "grove-cli.tgz", linuxBytes, "must end with .tar.gz"},
		{"desktop-file-manifest-collision", "darwin-arm64", "update-darwin-arm64.json", linuxBytes, "collides with reserved release metadata"},
		{"desktop-file-wrong-suffix", "darwin-arm64", "Grove.zip", linuxBytes, "must end with .tar.gz"},
	}

	for _, tc := range collisionCases {
		t.Run(tc.name, func(t *testing.T) {
			inPath := filepath.Join(tmp, "in-"+tc.name, tc.filename)
			writeTestFile(t, inPath, tc.content, 0o644)
			outDir := filepath.Join(tmp, "out-"+tc.name)
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			args := []string{
				"package",
				"--target", tc.target,
				"--version", "0.8.0",
				"--input", inPath,
				"--out-dir", outDir,
				"--base-url", "https://example.com/v0.8.0",
				"--changelog", "",
				"--private-key-file", keyFile,
			}
			if tc.target == "android-arm64" {
				args = append(args, "--expected-cert-sha256", strings.Repeat("a", 64))
			}
			err := run(args, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%s: err = %v, want substring %q", tc.name, err, tc.wantErr)
			}
			entries, err := os.ReadDir(outDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("%s: wrote unexpected files into outDir: %v", tc.name, entries)
			}
		})
	}
}

func TestRemotePrevManifestSecurityAndSignature2Enforcement(t *testing.T) {
	_, privB64, _, priv := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	appV8 := filepath.Join(tmp, "v8", "Grove.app")
	writeTestFile(t, filepath.Join(appV8, "Contents", "MacOS", "Grove"), makeFakeMachO(macho.CpuArm64, 64<<10, 8), 0o755)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Info.plist"), []byte("<plist>0.8.0</plist>"), 0o644)

	// 1. Mutually exclusive --prev-manifest and --prev-manifest-file rejected before writing.
	{
		outDir := filepath.Join(tmp, "mutex-out")
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "darwin-arm64", "--version", "0.8.0",
			"--input", appV8, "--out-dir", outDir, "--base-url", "https://example.com/v0.8.0",
			"--prev-manifest", "https://example.com/latest/update-darwin-arm64.json",
			"--prev-manifest-file", filepath.Join(tmp, "local.json"),
			"--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("expected mutually exclusive error, got %v", err)
		}
	}

	// 2. --prev-manifest rejects local paths, plain HTTP (including loopback in production), and invalid ports.
	for _, badPrev := range []string{
		"/etc/passwd",
		"file:///etc/passwd",
		"http://127.0.0.1:9999/update-darwin-arm64.json",
		"http://example.com/update-darwin-arm64.json",
		"https://example.com:99999/update-darwin-arm64.json",
		"https://example.com:0/update-darwin-arm64.json",
		"https://example.com:/update-darwin-arm64.json",
	} {
		outDir := filepath.Join(tmp, "bad-prev")
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "darwin-arm64", "--version", "0.8.0",
			"--input", appV8, "--out-dir", outDir, "--base-url", "https://example.com/v0.8.0",
			"--prev-manifest", badPrev,
			"--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "invalid --prev-manifest") {
			t.Fatalf("--prev-manifest %q: err = %v, want invalid --prev-manifest", badPrev, err)
		}
		if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
			t.Fatalf("--prev-manifest %q created outDir", badPrev)
		}
	}

	// Build a real v0.7.0 archive to serve as a valid base alongside hostile entries.
	appV7 := filepath.Join(tmp, "v7", "Grove.app")
	writeTestFile(t, filepath.Join(appV7, "Contents", "MacOS", "Grove"), makeFakeMachO(macho.CpuArm64, 64<<10, 7), 0o755)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Info.plist"), []byte("<plist>0.7.0</plist>"), 0o644)

	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	// Package legitimate v0.7.0 so we have a real tar.gz + valid Signature & Signature2.
	outV7 := filepath.Join(releaseRoot, "v0.7.0")
	var stdout, stderr bytes.Buffer
	if err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.7.0",
		Input:          appV7,
		OutDir:         outV7,
		BaseURL:        srv.URL + "/v0.7.0",
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	v7Raw, err := os.ReadFile(filepath.Join(outV7, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v7Manifest updater.Manifest
	if err := json.Unmarshal(v7Raw, &v7Manifest); err != nil {
		t.Fatal(err)
	}

	// Helper to publish a signed manifest fixture at releaseRoot/<dir>/update-darwin-arm64.json[.sig].
	publishSigned := func(dir string, m updater.Manifest, emitSig, corruptSig bool) string {
		p := filepath.Join(releaseRoot, dir, "update-darwin-arm64.json")
		raw, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, '\n')
		writeTestFile(t, p, raw, 0o644)
		if emitSig {
			sig := updater.SignManifestBytes(priv, buildinfo.AppIdentifier, "darwin-arm64", raw)
			if corruptSig {
				sig = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
			}
			writeTestFile(t, p+".sig", []byte(sig+"\n"), 0o644)
		}
		return srv.URL + "/" + dir + "/update-darwin-arm64.json"
	}

	// 3. Remote manifest without .sig or with tampered .sig must be rejected (no deltas, no Previous).
	for _, tc := range []struct {
		name       string
		emitSig    bool
		corruptSig bool
	}{
		{"missing-sig", false, false},
		{"corrupt-sig", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := publishSigned("case-"+tc.name, v7Manifest, tc.emitSig, tc.corruptSig)
			outDir := filepath.Join(tmp, "out-"+tc.name)
			stdout.Reset()
			stderr.Reset()
			if err := executePackage(packageOptions{
				Target:         "darwin-arm64",
				Version:        "0.8.0",
				Input:          appV8,
				OutDir:         outDir,
				BaseURL:        srv.URL + "/v0.8.0",
				PrevManifest:   url,
				Changelog:      "",
				ChangelogSet:   true,
				PrivateKeyFile: keyFile,
				Deltas:         defaultDeltas,
				httpClient:     client,
			}, &stdout, &stderr); err != nil {
				t.Fatalf("package failed: %v", err)
			}
			raw, err := os.ReadFile(filepath.Join(outDir, "update-darwin-arm64.json"))
			if err != nil {
				t.Fatal(err)
			}
			var got updater.Manifest
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Deltas) != 0 || len(got.Previous) != 0 {
				t.Fatalf("%s: expected empty Deltas/Previous, got deltas=%+v prev=%+v", tc.name, got.Deltas, got.Previous)
			}
		})
	}

	// 4. Signed remote manifest containing local file paths (file:// and /etc/passwd)
	//    AND legacy-Signature-only entry (missing Signature2) must reject ALL hostile entries
	//    and NEVER copy them into m.Previous!
	localArchive := filepath.Join(outV7, "grove-update-v0.7.0-darwin-arm64.tar.gz")
	hostileManifest := updater.Manifest{
		Version:    "0.7.9",
		URL:        "file://" + localArchive,
		Size:       v7Manifest.Size,
		Signature:  v7Manifest.Signature,
		Signature2: v7Manifest.Signature2,
		Previous: []updater.Archive{
			{
				Version:    "0.7.8",
				URL:        localArchive, // raw local path
				Size:       v7Manifest.Size,
				Signature:  v7Manifest.Signature,
				Signature2: v7Manifest.Signature2,
			},
			{
				Version:   "0.7.7",
				URL:       v7Manifest.URL,
				Size:      v7Manifest.Size,
				Signature: v7Manifest.Signature, // legacy Signature ONLY, empty Signature2!
			},
		},
	}
	hostileURL := publishSigned("case-hostile", hostileManifest, true, false)
	outHostile := filepath.Join(tmp, "out-hostile")
	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.8.0",
		Input:          appV8,
		OutDir:         outHostile,
		BaseURL:        srv.URL + "/v0.8.0",
		PrevManifest:   hostileURL,
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package hostile failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(outHostile, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var gotHostile updater.Manifest
	if err := json.Unmarshal(raw, &gotHostile); err != nil {
		t.Fatal(err)
	}
	if len(gotHostile.Deltas) != 0 {
		t.Fatalf("hostile remote manifest must produce 0 deltas, got %+v", gotHostile.Deltas)
	}
	if len(gotHostile.Previous) != 0 {
		t.Fatalf("hostile remote entries must NOT be copied into Previous, got %+v", gotHostile.Previous)
	}

	// 5. Mixed manifest: hostile top entry + valid HTTPS Signature2 entry in Previous ->
	//    ONLY the validated entry is carried forward into m.Previous!
	mixedManifest := updater.Manifest{
		Version:   "0.7.5",
		URL:       v7Manifest.URL,
		Size:      v7Manifest.Size,
		Signature: v7Manifest.Signature, // missing Signature2 -> must be rejected
		Previous: []updater.Archive{
			{
				Version:    v7Manifest.Version,
				URL:        v7Manifest.URL,
				Size:       v7Manifest.Size,
				Signature:  v7Manifest.Signature,
				Signature2: v7Manifest.Signature2,
			},
		},
	}
	mixedURL := publishSigned("case-mixed", mixedManifest, true, false)
	outMixed := filepath.Join(tmp, "out-mixed")
	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.8.0",
		Input:          appV8,
		OutDir:         outMixed,
		BaseURL:        srv.URL + "/v0.8.0",
		PrevManifest:   mixedURL,
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("package mixed failed: %v", err)
	}
	raw, err = os.ReadFile(filepath.Join(outMixed, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	var gotMixed updater.Manifest
	if err := json.Unmarshal(raw, &gotMixed); err != nil {
		t.Fatal(err)
	}
	if len(gotMixed.Previous) != 1 || gotMixed.Previous[0].Version != "0.7.0" {
		t.Fatalf("expected only validated 0.7.0 in Previous, got %+v", gotMixed.Previous)
	}
}

func TestReleaseInventoryAndBuildScriptAlignment(t *testing.T) {
	root := filepath.Join("..", "..")
	releaseScriptBytes, err := os.ReadFile(filepath.Join(root, "scripts", "package-release.sh"))
	if err != nil {
		t.Fatal(err)
	}
	releaseScript := string(releaseScriptBytes)

	signScriptBytes, err := os.ReadFile(filepath.Join(root, "scripts", "sign-release.sh"))
	if err != nil {
		t.Fatal(err)
	}
	signScript := string(signScriptBytes)

	// Verify target inventory in cmd/grove-release matches build + sign scripts (all 7 targets).
	wantTargets := []string{
		"android-arm64",
		"darwin-amd64",
		"darwin-arm64",
		"linux-amd64",
		"linux-arm64",
		"windows-amd64",
		"windows-arm64",
	}
	var gotTargets []string
	for k := range allowedTargets {
		gotTargets = append(gotTargets, k)
	}
	slices.Sort(gotTargets)
	if !slices.Equal(gotTargets, wantTargets) {
		t.Fatalf("allowedTargets = %v, want %v", gotTargets, wantTargets)
	}
	for _, needle := range []string{
		`build_darwin arm64`,
		`build_darwin amd64`,
		`build_windows amd64`,
		`build_windows arm64`,
		`build_linux amd64`,
		`build_linux arm64`,
		`grove-release" archive`,
		`grove-release" provenance`,
		`BUILD_PROVENANCE.json`,
		`PROVENANCE_SHA256=`,
		`grove-release sign-release`,
		`--changelog /path/to/trusted/CHANGELOG.md`,
		`--prev-manifest-base ${UPDATE_FEED_BASE_URL}`,
		`-X grove/internal/buildinfo.BuildMode=release`,
		`-X github.com/egoist/mygo.packageName=Grove`,
		`-X grove/internal/buildinfo.UpdateFeedBaseURL=${UPDATE_FEED_BASE_URL}`,
		`-X grove/internal/buildinfo.ReleasePageURL=${UPDATE_RELEASE_PAGE_URL}`,
	} {
		if !strings.Contains(releaseScript, needle) {
			t.Errorf("scripts/package-release.sh missing %q", needle)
		}
	}
	if strings.Index(releaseScript, "BUILD_PROVENANCE.json") > strings.Index(releaseScript, "./scripts/package-vscode.sh") {
		t.Errorf("scripts/package-release.sh must emit BUILD_PROVENANCE.json BEFORE running package-vscode.sh")
	}
	for _, forbidden := range []string{`scripts/sign-release.sh`, `--private-key `, `KEY_TMP_FILE`, `SIGN_UPDATES`, `rm -rf "$OUT_DIR" "$STAGE_DIR"`} {
		if strings.Contains(releaseScript, forbidden) {
			t.Errorf("scripts/package-release.sh must not contain %q", forbidden)
		}
	}

	for _, needle := range []string{
		`unset PRIVATE_KEY_FILE MAKEFLAGS MAKEOVERRIDES GROVE_UPDATE_PRIVATE_KEY GROVE_UPDATE_PRIVATE_KEY_FILE`,
		`set -- sign-release`,
		`--private-key-file "$KEY_FILE"`,
		`BUILD_PROVENANCE.json`,
		`PROVENANCE_SNAPSHOT=`,
		`--provenance-sha256`,
		`--signer-bin`,
		`--trusted-source`,
		`--trusted-rev`,
		`--changelog /path/to/trusted/CHANGELOG.md`,
		`--prev-manifest-base`,
		`overlapping --out-dir`,
	} {
		if !strings.Contains(signScript, needle) {
			t.Errorf("scripts/sign-release.sh missing %q", needle)
		}
	}
	for _, forbidden := range []string{`npm `, `npx `, `package-vscode`, `--private-key `, `go build -o "$SIGNER_BIN" ./cmd/grove-release`} {
		if strings.Contains(signScript, forbidden) {
			t.Errorf("scripts/sign-release.sh must not contain %q", forbidden)
		}
	}

	// Verify Makefile ldflags, version defaults, ReleasePageURL, BuildMode, build-signer, Linux host GUI restriction,
	// and that Makefile NEVER invokes a build-checkout signing wrapper or exports PRIVATE_KEY_FILE.
	makefileBytes, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	makefile := string(makefileBytes)
	for _, needle := range []string{
		"VERSION ?= " + buildinfo.Version,
		"BUILD_NUMBER ?= " + buildinfo.BuildNumber,
		`-X grove/internal/buildinfo.BuildMode=`,
		`-X github.com/egoist/mygo.packageName=Grove`,
		`-X grove/internal/buildinfo.UpdateFeedBaseURL=`,
		`-X grove/internal/buildinfo.ReleasePageURL=`,
		`build-signer:`,
		`--changelog /path/to/trusted/CHANGELOG.md`,
		`--prev-manifest-base https://github.com/SunneeYang/grove/releases/latest/download`,
	} {
		if !strings.Contains(makefile, needle) {
			t.Errorf("Makefile missing %q", needle)
		}
	}
	for _, forbidden := range []string{`sign-release:`, `./scripts/sign-release.sh`, `PRIVATE_KEY_FILE`} {
		if strings.Contains(makefile, forbidden) {
			t.Errorf("Makefile must not contain build-checkout signing wrapper or key var %q", forbidden)
		}
	}

	// Exercise real `make -n` to verify Finding J (ReleasePageURL), Finding L (no mygo_updates on Linux host GUI),
	// and Finding E (default dev BuildMode vs explicit release BuildMode).
	if makeBin, err := exec.LookPath("make"); err == nil {
		runMakeDry := func(args ...string) string {
			cmd := exec.Command(makeBin, append([]string{"-C", root, "-n"}, args...)...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("make -n %v failed: %v\n%s", args, err, string(out))
			}
			return string(out)
		}
		defaultDevBuild := runMakeDry("build", "HOST_OS=darwin", "HOST_ARCH=arm64")
		if !strings.Contains(defaultDevBuild, "-X grove/internal/buildinfo.BuildMode=dev") {
			t.Fatalf("default local make build must use BuildMode=dev:\n%s", defaultDevBuild)
		}
		explicitRelBuild := runMakeDry("build", "HOST_OS=darwin", "HOST_ARCH=arm64", "BUILD_MODE=release")
		if !strings.Contains(explicitRelBuild, "-X grove/internal/buildinfo.BuildMode=release") {
			t.Fatalf("BUILD_MODE=release must inject BuildMode=release:\n%s", explicitRelBuild)
		}

		linuxBuild := runMakeDry("build", "HOST_OS=linux", "HOST_ARCH=amd64", "UPDATE_PUBLIC_KEY=testpub", "UPDATE_RELEASE_PAGE_URL=https://staging.example.com/releases/")
		if strings.Contains(linuxBuild, "mygo_updates") || strings.Contains(linuxBuild, "packageUpdateFeed") || strings.Contains(linuxBuild, "packageUpdateKey") {
			t.Fatalf("Linux host GUI build must NOT inject mygo_updates or packageUpdate* ldflags:\n%s", linuxBuild)
		}
		if !strings.Contains(linuxBuild, "-X grove/internal/buildinfo.ReleasePageURL=https://staging.example.com/releases") {
			t.Fatalf("build missing injected ReleasePageURL:\n%s", linuxBuild)
		}
		if !strings.Contains(linuxBuild, "-X grove/internal/buildinfo.BuildMode=release") {
			t.Fatalf("build with UPDATE_PUBLIC_KEY must inject BuildMode=release:\n%s", linuxBuild)
		}

		darwinBuild := runMakeDry("build", "HOST_OS=darwin", "HOST_ARCH=arm64", "UPDATE_PUBLIC_KEY=testpub")
		if !strings.Contains(darwinBuild, "mygo_updates") || !strings.Contains(darwinBuild, "packageUpdateTarget=darwin-arm64") {
			t.Fatalf("Darwin host GUI build missing mygo_updates injection:\n%s", darwinBuild)
		}

		winCrossFromLinux := runMakeDry("build-windows", "HOST_OS=linux", "HOST_ARCH=amd64", "UPDATE_PUBLIC_KEY=testpub")
		if !strings.Contains(winCrossFromLinux, "mygo_updates") || !strings.Contains(winCrossFromLinux, "packageUpdateTarget=windows-amd64") {
			t.Fatalf("Windows cross-build from Linux missing mygo_updates injection:\n%s", winCrossFromLinux)
		}
	}

	// Verify package-vscode.sh injects Version & BuildNumber into bundled grove sidecar.
	vscodeBytes, err := os.ReadFile(filepath.Join(root, "scripts", "package-vscode.sh"))
	if err != nil {
		t.Fatal(err)
	}
	vscode := string(vscodeBytes)
	for _, needle := range []string{
		`-X grove/internal/buildinfo.Version=${VERSION}`,
		`-X grove/internal/buildinfo.BuildNumber=${BUILD_NUMBER}`,
	} {
		if !strings.Contains(vscode, needle) {
			t.Errorf("scripts/package-vscode.sh missing %q", needle)
		}
	}
}

func TestDeltaLimitAndDiscardOversized(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	// Chain 4 prior versions (0.5.0..0.8.0) -> 0.9.0 with --deltas=3 must cap at 3 deltas & 2 Previous.
	sharedGit := makeFakeBinary(96<<10, 5)
	baseBin := makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 96<<10, 6)
	versions := []string{"0.5.0", "0.6.0", "0.7.0", "0.8.0", "0.9.0"}
	var prevManifest string
	for idx, ver := range versions {
		appDir := filepath.Join(tmp, "app-"+ver)
		bin := append([]byte(nil), baseBin...)
		copy(bin[512+idx*32:], []byte("version-"+ver))
		writeTestFile(t, filepath.Join(appDir, "grove-gui.exe"), bin, 0o755)
		writeTestFile(t, filepath.Join(appDir, "git", "git.exe"), sharedGit, 0o755)

		outDir := filepath.Join(releaseRoot, "rel-"+ver)
		var stdout, stderr bytes.Buffer
		opts := packageOptions{
			Target:           "windows-amd64",
			Version:          ver,
			Input:            appDir,
			OutDir:           outDir,
			BaseURL:          srv.URL + "/rel-" + ver,
			PrevManifestFile: prevManifest,
			Changelog:        "",
			ChangelogSet:     true,
			PrivateKeyFile:   keyFile,
			Deltas:           3,
			httpClient:       client,
		}
		if err := executePackage(opts, &stdout, &stderr); err != nil {
			t.Fatalf("package %s: %v (stderr: %s)", ver, err, stderr.String())
		}
		prevManifest = filepath.Join(outDir, "update-windows-amd64.json")
	}

	raw, err := os.ReadFile(prevManifest)
	if err != nil {
		t.Fatal(err)
	}
	var m updater.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Deltas) != 3 {
		t.Fatalf("0.9.0 deltas len = %d, want 3 (%+v)", len(m.Deltas), m.Deltas)
	}
	if m.Deltas[0].From != "0.8.0" || m.Deltas[1].From != "0.7.0" || m.Deltas[2].From != "0.6.0" {
		t.Fatalf("unexpected delta bases: %+v", m.Deltas)
	}
	if len(m.Previous) != 2 || m.Previous[0].Version != "0.8.0" || m.Previous[1].Version != "0.7.0" {
		t.Fatalf("unexpected Previous: %+v", m.Previous)
	}

	// Oversized delta test: tiny completely different file where delta overhead >= full tar.gz size.
	tinyV1 := filepath.Join(tmp, "tiny1")
	tinyV2 := filepath.Join(tmp, "tiny2")
	writeTestFile(t, filepath.Join(tinyV1, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 384, 1), 0o755)
	writeTestFile(t, filepath.Join(tinyV2, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 384, 2), 0o755)
	outTiny1 := filepath.Join(releaseRoot, "out-tiny1")
	outTiny2 := filepath.Join(releaseRoot, "out-tiny2")
	var stdout, stderr bytes.Buffer
	if err := executePackage(packageOptions{
		Target:         "windows-amd64",
		Version:        "1.0.0",
		Input:          tinyV1,
		OutDir:         outTiny1,
		BaseURL:        srv.URL + "/out-tiny1",
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if err := executePackage(packageOptions{
		Target:           "windows-amd64",
		Version:          "1.1.0",
		Input:            tinyV2,
		OutDir:           outTiny2,
		BaseURL:          srv.URL + "/out-tiny2",
		PrevManifestFile: filepath.Join(outTiny1, "update-windows-amd64.json"),
		Changelog:        "",
		ChangelogSet:     true,
		PrivateKeyFile:   keyFile,
		Deltas:           defaultDeltas,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outTiny2, "grove-update-v1.0.0-to-v1.1.0-windows-amd64.delta")); !os.IsNotExist(err) {
		t.Fatalf("expected oversized delta file to be discarded, stat err=%v", err)
	}
}

func TestArchiveSubcommandAndPrebuiltDesktopSigning(t *testing.T) {
	// Ensure `archive` works with zero signing secrets in environment.
	t.Setenv("GROVE_UPDATE_PRIVATE_KEY", "")
	t.Setenv("GROVE_UPDATE_PRIVATE_KEY_FILE", "")

	_, privB64, pub, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	// Build v0.7.0 and v0.8.0 macOS app fixtures.
	appV7 := filepath.Join(tmp, "v7", "Grove.app")
	binV7 := makeFakeMachO(macho.CpuArm64, 128<<10, 71)
	gitBin := makeFakeBinary(64<<10, 72)
	writeTestFile(t, filepath.Join(appV7, "Contents", "MacOS", "Grove"), binV7, 0o755)
	writeTestFile(t, filepath.Join(appV7, "Contents", "Resources", "git"), gitBin, 0o755)

	appV8 := filepath.Join(tmp, "v8", "Grove.app")
	binV8 := append([]byte(nil), binV7...)
	copy(binV8[2048:], []byte("PREBUILT-ARCHIVE-DELTA-V8"))
	writeTestFile(t, filepath.Join(appV8, "Contents", "MacOS", "Grove"), binV8, 0o755)
	writeTestFile(t, filepath.Join(appV8, "Contents", "Resources", "git"), gitBin, 0o755)

	releaseRoot := filepath.Join(tmp, "releases")
	srv := httptest.NewTLSServer(http.FileServer(http.Dir(releaseRoot)))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	// Step 1 (build phase): create unsigned v0.7.0 and v0.8.0 archives without any private key.
	outV7 := filepath.Join(releaseRoot, "v0.7.0")
	outV8 := filepath.Join(releaseRoot, "v0.8.0")
	var stdout, stderr bytes.Buffer
	for _, item := range []struct {
		ver, in, out string
	}{
		{"0.7.0", appV7, outV7},
		{"0.8.0", appV8, outV8},
	} {
		stdout.Reset()
		stderr.Reset()
		if err := run([]string{
			"archive",
			"--target", "darwin-arm64",
			"--version", item.ver,
			"--input", item.in,
			"--out-dir", item.out,
		}, &stdout, &stderr); err != nil {
			t.Fatalf("archive v%s failed: %v (stderr: %s)", item.ver, err, stderr.String())
		}
	}

	archV7 := filepath.Join(outV7, "grove-update-v0.7.0-darwin-arm64.tar.gz")
	archV8 := filepath.Join(outV8, "grove-update-v0.8.0-darwin-arm64.tar.gz")
	v8Before, err := os.ReadFile(archV8)
	if err != nil {
		t.Fatal(err)
	}

	// Step 2 (isolated signing phase): sign prebuilt archives in-place and generate deltas.
	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:         "darwin-arm64",
		Version:        "0.7.0",
		Input:          archV7,
		OutDir:         outV7,
		BaseURL:        srv.URL + "/v0.7.0",
		Changelog:      "",
		ChangelogSet:   true,
		PrivateKeyFile: keyFile,
		Deltas:         defaultDeltas,
		httpClient:     client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("sign prebuilt v0.7.0 failed: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if err := executePackage(packageOptions{
		Target:           "darwin-arm64",
		Version:          "0.8.0",
		Input:            archV8,
		OutDir:           outV8,
		BaseURL:          srv.URL + "/v0.8.0",
		PrevManifestFile: filepath.Join(outV7, "update-darwin-arm64.json"),
		Changelog:        "",
		ChangelogSet:     true,
		PrivateKeyFile:   keyFile,
		Deltas:           defaultDeltas,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("sign prebuilt v0.8.0 failed: %v (stderr: %s)", err, stderr.String())
	}

	// Archive bytes must remain untouched when signed in-place.
	v8After, err := os.ReadFile(archV8)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v8Before, v8After) {
		t.Fatal("in-place prebuilt archive bytes changed during signing")
	}

	manifestRaw, err := os.ReadFile(filepath.Join(outV8, "update-darwin-arm64.json"))
	if err != nil {
		t.Fatal(err)
	}
	sigRaw, err := os.ReadFile(filepath.Join(outV8, "update-darwin-arm64.json.sig"))
	if err != nil {
		t.Fatal(err)
	}
	if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, "darwin-arm64", manifestRaw, string(sigRaw)); err != nil {
		t.Fatalf("manifest sig verify failed: %v", err)
	}
	var m updater.Manifest
	if err := json.Unmarshal(manifestRaw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Deltas) != 1 || m.Deltas[0].From != "0.7.0" {
		t.Fatalf("expected 1 delta from prebuilt archive, got %+v", m.Deltas)
	}
	deltaPath := filepath.Join(outV8, "grove-update-v0.7.0-to-v0.8.0-darwin-arm64.delta")
	df, err := os.Open(deltaPath)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := df.Stat()
	recon := filepath.Join(tmp, "reconstructed", "Grove.app")
	if err := os.MkdirAll(filepath.Dir(recon), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := applyDelta(df, info.Size(), "0.7.0", "0.8.0", appV7, recon); err != nil {
		df.Close()
		t.Fatalf("applyDelta from prebuilt archive failed: %v", err)
	}
	df.Close()
	assertDirsIdentical(t, appV8, recon)
}

func TestScriptPrivateKeyIsolationAndSignReleaseEndToEnd(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	pubB64, privB64, pub, _ := testKeypair(t)
	otherPubB64, _, _, _ := testKeypair(t)
	sentinelKeyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	// Helper to run a shell script with controlled environment (stripping any ambient key vars first).
	cleanEnv := func(extra ...string) []string {
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "GROVE_UPDATE_PRIVATE_KEY=") ||
				strings.HasPrefix(kv, "GROVE_UPDATE_PRIVATE_KEY_FILE=") ||
				strings.HasPrefix(kv, "GROVE_ANDROID_CERT_SHA256=") {
				continue
			}
			env = append(env, kv)
		}
		return append(env, extra...)
	}

	// 1. Finding D: scripts/package-release.sh MUST refuse immediately if either private key var is set.
	for _, tc := range []struct {
		name  string
		extra string
	}{
		{"raw-env-key", "GROVE_UPDATE_PRIVATE_KEY=SENTINEL-DO-NOT-READ"},
		{"key-file-env", "GROVE_UPDATE_PRIVATE_KEY_FILE=" + sentinelKeyFile},
	} {
		t.Run("package-release-refuses-"+tc.name, func(t *testing.T) {
			outDir := filepath.Join(tmp, "refused-release-"+tc.name)
			cmd := exec.Command("sh", filepath.Join(root, "scripts", "package-release.sh"))
			cmd.Dir = root
			cmd.Env = cleanEnv(tc.extra, "VERSION=9.9.9", "OUT_DIR="+outDir)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("package-release.sh unexpectedly succeeded with %s:\n%s", tc.name, string(out))
			}
			if !strings.Contains(string(out), "refuses to run") {
				t.Fatalf("expected clear refusal message, got:\n%s", string(out))
			}
			if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
				t.Fatalf("refused package-release.sh must not create OUT_DIR")
			}
		})
	}

	// 2. Finding D: direct scripts/package-vscode.sh entry point MUST refuse immediately with sentinel key.
	for _, tc := range []struct {
		name  string
		extra string
	}{
		{"raw-env-key", "GROVE_UPDATE_PRIVATE_KEY=SENTINEL-DO-NOT-READ"},
		{"key-file-env", "GROVE_UPDATE_PRIVATE_KEY_FILE=" + sentinelKeyFile},
	} {
		t.Run("package-vscode-refuses-"+tc.name, func(t *testing.T) {
			outDir := filepath.Join(tmp, "refused-vscode-"+tc.name)
			cmd := exec.Command("bash", filepath.Join(root, "scripts", "package-vscode.sh"), "darwin-arm64")
			cmd.Dir = root
			cmd.Env = cleanEnv(tc.extra, "VERSION=9.9.9", "OUT_DIR="+outDir)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("package-vscode.sh unexpectedly succeeded with %s:\n%s", tc.name, string(out))
			}
			if !strings.Contains(string(out), "refuses to run") {
				t.Fatalf("expected clear refusal message, got:\n%s", string(out))
			}
			if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
				t.Fatalf("refused package-vscode.sh must not create OUT_DIR")
			}
		})
	}

	// 3. Build trusted grove-release binary OUTSIDE the build checkout (via make build-signer / go build).
	trustedDir := t.TempDir()
	trustedSignerBin := filepath.Join(trustedDir, "grove-release-signer")
	buildSignerCmd := exec.Command("go", "build", "-trimpath", "-o", trustedSignerBin, "./cmd/grove-release")
	buildSignerCmd.Dir = root
	if out, err := buildSignerCmd.CombinedOutput(); err != nil {
		t.Fatalf("build trusted signer: %v\n%s", err, string(out))
	}

	// Stage valid per-arch fixtures for all 6 desktop + Linux targets and write BUILD_PROVENANCE.json.
	releaseDir := filepath.Join(tmp, "release-v0.8.0")
	macArmApp := filepath.Join(tmp, "arm64", "Grove.app")
	writeTestFile(t, filepath.Join(macArmApp, "Contents", "MacOS", "Grove"), makeFakeMachO(macho.CpuArm64, 4096, 1), 0o755)
	writeTestFile(t, filepath.Join(macArmApp, "Contents", "Info.plist"), []byte("<plist>0.8.0</plist>"), 0o644)
	macAmdApp := filepath.Join(tmp, "amd64", "Grove.app")
	writeTestFile(t, filepath.Join(macAmdApp, "Contents", "MacOS", "Grove"), makeFakeMachO(macho.CpuAmd64, 4096, 2), 0o755)
	writeTestFile(t, filepath.Join(macAmdApp, "Contents", "Info.plist"), []byte("<plist>0.8.0</plist>"), 0o644)
	winAmdDir := filepath.Join(tmp, "win-amd64")
	writeTestFile(t, filepath.Join(winAmdDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 4096, 3), 0o755)
	winArmDir := filepath.Join(tmp, "win-arm64")
	writeTestFile(t, filepath.Join(winArmDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_ARM64, 4096, 4), 0o755)

	var stdout, stderr bytes.Buffer
	for _, item := range []struct {
		target, dir string
	}{
		{"darwin-arm64", macArmApp},
		{"darwin-amd64", macAmdApp},
		{"windows-amd64", winAmdDir},
		{"windows-arm64", winArmDir},
	} {
		if err := run([]string{"archive", "--target", item.target, "--version", "0.8.0", "--input", item.dir, "--out-dir", releaseDir}, &stdout, &stderr); err != nil {
			t.Fatalf("archive %s: %v", item.target, err)
		}
	}
	for _, arch := range []string{"amd64", "arm64"} {
		makeLinuxCLIArchiveForArch(t, filepath.Join(releaseDir, "grove-cli-v0.8.0-linux-"+arch+".tar.gz"), arch, true)
	}

	provPath := filepath.Join(releaseDir, "BUILD_PROVENANCE.json")
	if err := writeBuildProvenance(provPath, "0.8.0", pubB64, releaseDir, []string{
		"grove-update-v0.8.0-darwin-arm64.tar.gz",
		"grove-update-v0.8.0-darwin-amd64.tar.gz",
		"grove-update-v0.8.0-windows-amd64.tar.gz",
		"grove-update-v0.8.0-windows-arm64.tar.gz",
		"grove-cli-v0.8.0-linux-amd64.tar.gz",
		"grove-cli-v0.8.0-linux-arm64.tar.gz",
	}); err != nil {
		t.Fatalf("writeBuildProvenance: %v", err)
	}
	provRawBytes, err := os.ReadFile(provPath)
	if err != nil {
		t.Fatal(err)
	}
	provDigest := sha256.Sum256(provRawBytes)
	provSHA256 := hex.EncodeToString(provDigest[:])

	// Include a real signed Android APK when SDK tools are available on host.
	var androidAPKPath, androidCert string
	hasAndroidTools := false
	if _, err1 := findAndroidBuildTool("aapt2"); err1 == nil {
		if _, err2 := findAndroidBuildTool("apksigner"); err2 == nil {
			if _, err3 := exec.LookPath("keytool"); err3 == nil && findAndroidPlatformJar() != "" {
				androidAPKPath, androidCert = buildRealSignedAPK(t, filepath.Join(tmp, "Grove-v0.8.0-android-arm64.apk"), buildinfo.AndroidIdentifier, "0.8.0", "arm64-v8a")
				hasAndroidTools = true
			}
		}
	}

	isolatedTmp := filepath.Join(tmp, "sign-tmp")
	if err := os.MkdirAll(isolatedTmp, 0o700); err != nil {
		t.Fatal(err)
	}

	// Helper pointing at a nonexistent private key path to prove boundary/provenance failures
	// abort BEFORE accessing any private key.
	nonexistentKey := filepath.Join(tmp, "DO-NOT-OPEN.key")

	// 4. Finding D: Invoking sign-release.sh without --signer-bin / --trusted-source MUST fail closed before accessing key.
	t.Run("sign-release-requires-trusted-signer", func(t *testing.T) {
		cmd := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
			"--provenance-sha256", provSHA256,
			"--private-key-file", nonexistentKey,
			"--out-dir", releaseDir,
			"--version", "0.8.0",
		)
		cmd.Dir = root
		cmd.Env = cleanEnv("TMPDIR="+isolatedTmp, "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "trusted signer required") {
			t.Fatalf("expected trusted signer required error, err=%v out:\n%s", err, string(out))
		}
		if strings.Contains(string(out), "private key file not found") {
			t.Fatalf("sign-release.sh accessed private key before checking signer boundary:\n%s", string(out))
		}
	})

	// 4b. Omitting or passing malformed --provenance-sha256 MUST fail closed before accessing private key.
	t.Run("sign-release-requires-provenance-sha256", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			args    []string
			wantErr string
		}{
			{"omitted", nil, "--provenance-sha256"},
			{"malformed", []string{"--provenance-sha256", "not-64-hex"}, "invalid --provenance-sha256"},
		} {
			args := append([]string{
				filepath.Join(root, "scripts", "sign-release.sh"),
				"--signer-bin", trustedSignerBin,
				"--private-key-file", nonexistentKey,
				"--out-dir", releaseDir,
				"--version", "0.8.0",
			}, tc.args...)
			cmd := exec.Command("sh", args...)
			cmd.Dir = root
			cmd.Env = cleanEnv("TMPDIR="+isolatedTmp, "GROVE_PROVENANCE_SHA256=", "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.wantErr) {
				t.Fatalf("%s: expected %q, err=%v out:\n%s", tc.name, tc.wantErr, err, string(out))
			}
			if strings.Contains(string(out), "private key file not found") {
				t.Fatalf("%s: accessed private key before checking --provenance-sha256:\n%s", tc.name, string(out))
			}
		}
	})

	// 5. Finding D: --signer-bin inside the build checkout (direct OR via symlink) and --trusted-source
	//    pointing at the build checkout MUST fail closed before accessing the private key.
	t.Run("sign-release-refuses-build-checkout-signer", func(t *testing.T) {
		inCheckoutDir, err := os.MkdirTemp(root, ".test-untrusted-signer-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(inCheckoutDir) })
		inCheckoutBin := filepath.Join(inCheckoutDir, "grove-release")
		signerBytes, err := os.ReadFile(trustedSignerBin)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, inCheckoutBin, signerBytes, 0o755)
		symlinkOutside := filepath.Join(trustedDir, "sneaky-link")
		if err := os.Symlink(inCheckoutBin, symlinkOutside); err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			name    string
			args    []string
			wantErr string
		}{
			{"direct-in-checkout", []string{"--signer-bin", inCheckoutBin}, "refusing --signer-bin inside build checkout"},
			{"symlink-into-checkout", []string{"--signer-bin", symlinkOutside}, "refusing --signer-bin inside build checkout"},
			{"trusted-source-is-checkout", []string{"--trusted-source", root, "--trusted-rev", strings.Repeat("a", 40)}, "refusing --trusted-source overlapping build checkout"},
		} {
			cmd := exec.Command("sh", append([]string{
				filepath.Join(root, "scripts", "sign-release.sh"),
				"--provenance-sha256", provSHA256,
				"--private-key-file", nonexistentKey,
				"--out-dir", releaseDir,
				"--version", "0.8.0",
			}, tc.args...)...)
			cmd.Dir = root
			cmd.Env = cleanEnv("TMPDIR="+isolatedTmp, "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.wantErr) {
				t.Fatalf("%s: expected %q, err=%v out:\n%s", tc.name, tc.wantErr, err, string(out))
			}
			if strings.Contains(string(out), "private key file not found") {
				t.Fatalf("%s: accessed private key despite untrusted signer:\n%s", tc.name, string(out))
			}
		}
	})

	// 5b. --trusted-source without --trusted-rev, with mismatched HEAD, or with dirty tree MUST fail closed.
	t.Run("sign-release-trusted-source-requires-clean-pinned-rev", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git not installed on host")
		}
		fakeTrustedRepo := filepath.Join(trustedDir, "fake-trusted-src")
		writeTestFile(t, filepath.Join(fakeTrustedRepo, "cmd", "grove-release", "stub.go"), []byte("package main\n"), 0o644)
		runGit := func(args ...string) string {
			c := exec.Command("git", append([]string{"-C", fakeTrustedRepo}, args...)...)
			c.Env = cleanEnv(
				"GIT_AUTHOR_NAME=Test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			out, err := c.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
			return strings.TrimSpace(string(out))
		}
		runGit("init", "-q")
		runGit("add", ".")
		runGit("commit", "-q", "-m", "init")
		headSHA := runGit("rev-parse", "--verify", "HEAD")

		// Missing --trusted-rev
		cmdNoRev := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
			"--trusted-source", fakeTrustedRepo,
			"--provenance-sha256", provSHA256,
			"--private-key-file", nonexistentKey,
			"--out-dir", releaseDir,
			"--version", "0.8.0",
		)
		cmdNoRev.Dir = root
		cmdNoRev.Env = cleanEnv("TMPDIR="+isolatedTmp, "GROVE_TRUSTED_REV=", "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
		if out, err := cmdNoRev.CombinedOutput(); err == nil || !strings.Contains(string(out), "--trusted-rev") {
			t.Fatalf("missing --trusted-rev: err=%v out:\n%s", err, string(out))
		}

		// Mismatched HEAD
		wrongRev := strings.Repeat("0", 40)
		if wrongRev == headSHA {
			wrongRev = strings.Repeat("1", 40)
		}
		cmdWrongRev := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
			"--trusted-source", fakeTrustedRepo,
			"--trusted-rev", wrongRev,
			"--provenance-sha256", provSHA256,
			"--private-key-file", nonexistentKey,
			"--out-dir", releaseDir,
			"--version", "0.8.0",
		)
		cmdWrongRev.Dir = root
		cmdWrongRev.Env = cleanEnv("TMPDIR="+isolatedTmp, "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
		if out, err := cmdWrongRev.CombinedOutput(); err == nil || !strings.Contains(string(out), "HEAD mismatch") {
			t.Fatalf("mismatched HEAD: err=%v out:\n%s", err, string(out))
		}

		// Dirty working tree with matching HEAD
		writeTestFile(t, filepath.Join(fakeTrustedRepo, "untracked.txt"), []byte("dirty\n"), 0o644)
		cmdDirty := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
			"--trusted-source", fakeTrustedRepo,
			"--trusted-rev", headSHA,
			"--provenance-sha256", provSHA256,
			"--private-key-file", nonexistentKey,
			"--out-dir", releaseDir,
			"--version", "0.8.0",
		)
		cmdDirty.Dir = root
		cmdDirty.Env = cleanEnv("TMPDIR="+isolatedTmp, "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
		if out, err := cmdDirty.CombinedOutput(); err == nil || !strings.Contains(string(out), "refusing dirty --trusted-source") {
			t.Fatalf("dirty tree: err=%v out:\n%s", err, string(out))
		}
	})

	// 6. Finding D: Post-build tampering with an unsigned archive MUST be caught against BUILD_PROVENANCE.json
	//    before accessing the private key or signing anything.
	t.Run("sign-release-detects-tampered-archive", func(t *testing.T) {
		tamperedDir := filepath.Join(tmp, "tampered-release")
		if err := os.MkdirAll(tamperedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(releaseDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			data, err := os.ReadFile(filepath.Join(releaseDir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if e.Name() == "grove-update-v0.8.0-windows-amd64.tar.gz" {
				data[len(data)-1] ^= 0xff
			}
			writeTestFile(t, filepath.Join(tamperedDir, e.Name()), data, 0o644)
		}

		cmd := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
			"--signer-bin", trustedSignerBin,
			"--provenance-sha256", provSHA256,
			"--private-key-file", nonexistentKey,
			"--out-dir", tamperedDir,
			"--version", "0.8.0",
		)
		cmd.Dir = root
		cmd.Env = cleanEnv("TMPDIR="+isolatedTmp, "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "SHA-256 mismatch against build provenance") {
			t.Fatalf("expected provenance SHA-256 mismatch error, err=%v out:\n%s", err, string(out))
		}
		if strings.Contains(string(out), "private key file not found") {
			t.Fatalf("tampered archive should abort before reading private key:\n%s", string(out))
		}
		if _, statErr := os.Stat(filepath.Join(tamperedDir, "update-windows-amd64.json")); !os.IsNotExist(statErr) {
			t.Fatalf("tampered archive must not produce signed manifest")
		}
	})

	// 6b. Mutating BOTH an archive AND the adjacent BUILD_PROVENANCE.json together while passing
	//     the original authenticated --provenance-sha256 MUST fail closed with zero signatures produced.
	t.Run("sign-release-detects-joint-archive-and-provenance-tampering", func(t *testing.T) {
		jointDir := filepath.Join(tmp, "joint-tampered-release")
		if err := os.MkdirAll(jointDir, 0o755); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(releaseDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() == "BUILD_PROVENANCE.json" {
				continue
			}
			data, err := os.ReadFile(filepath.Join(releaseDir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if e.Name() == "grove-cli-v0.8.0-linux-arm64.tar.gz" {
				data[len(data)-1] ^= 0xff
			}
			writeTestFile(t, filepath.Join(jointDir, e.Name()), data, 0o644)
		}
		// Regenerate adjacent BUILD_PROVENANCE.json with the same public key so it matches the mutated archive.
		if err := writeBuildProvenance(filepath.Join(jointDir, "BUILD_PROVENANCE.json"), "0.8.0", pubB64, jointDir, []string{
			"grove-update-v0.8.0-darwin-arm64.tar.gz",
			"grove-update-v0.8.0-darwin-amd64.tar.gz",
			"grove-update-v0.8.0-windows-amd64.tar.gz",
			"grove-update-v0.8.0-windows-arm64.tar.gz",
			"grove-cli-v0.8.0-linux-amd64.tar.gz",
			"grove-cli-v0.8.0-linux-arm64.tar.gz",
		}); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
			"--signer-bin", trustedSignerBin,
			"--provenance-sha256", provSHA256,
			"--private-key-file", sentinelKeyFile,
			"--out-dir", jointDir,
			"--version", "0.8.0",
		)
		cmd.Dir = root
		cmd.Env = cleanEnv("TMPDIR="+isolatedTmp, "UPDATE_PUBLIC_KEY=", "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "BUILD_PROVENANCE.json SHA-256 mismatch") {
			t.Fatalf("expected BUILD_PROVENANCE.json SHA-256 mismatch, err=%v out:\n%s", err, string(out))
		}
		gotEntries, err := os.ReadDir(jointDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range gotEntries {
			if strings.HasSuffix(e.Name(), ".sig") || strings.HasPrefix(e.Name(), "update-") {
				t.Fatalf("joint tampering must produce zero signatures/manifests, found %s", e.Name())
			}
		}
	})

	// 6c. Env-provided private keys and Make key-path variables MUST NOT be visible in child environment.
	t.Run("sign-release-hides-env-private-key-during-provenance", func(t *testing.T) {
		wrapperBin := filepath.Join(trustedDir, "env-audit-signer")
		wrapperSrc := fmt.Sprintf(`#!/bin/sh
set -eu
if [ -n "${GROVE_UPDATE_PRIVATE_KEY:-}" ] || [ -n "${GROVE_UPDATE_PRIVATE_KEY_FILE:-}" ] || [ -n "${PRIVATE_KEY_FILE:-}" ] || [ -n "${MAKEFLAGS:-}" ] || [ -n "${MAKEOVERRIDES:-}" ]; then
    echo "LEAKED_ENV_KEY in child process" >&2
    exit 99
fi
exec %q "$@"
`, trustedSignerBin)
		writeTestFile(t, wrapperBin, []byte(wrapperSrc), 0o755)

		for _, tc := range []struct {
			name   string
			keyEnv string
		}{
			{"raw-key-env", "GROVE_UPDATE_PRIVATE_KEY=" + privB64},
			{"key-file-env", "GROVE_UPDATE_PRIVATE_KEY_FILE=" + sentinelKeyFile},
		} {
			envDir := filepath.Join(tmp, "env-audit-"+tc.name)
			if err := os.MkdirAll(envDir, 0o755); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(releaseDir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				data, err := os.ReadFile(filepath.Join(releaseDir, e.Name()))
				if err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filepath.Join(envDir, e.Name()), data, 0o644)
			}
			cmd := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
				"--signer-bin", wrapperBin,
				"--provenance-sha256", provSHA256,
				"--out-dir", envDir,
				"--version", "0.8.0",
			)
			cmd.Dir = root
			cmd.Env = cleanEnv(
				tc.keyEnv,
				"PRIVATE_KEY_FILE="+sentinelKeyFile,
				"MAKEFLAGS=PRIVATE_KEY_FILE="+sentinelKeyFile,
				"MAKEOVERRIDES=PRIVATE_KEY_FILE="+sentinelKeyFile,
				"TMPDIR="+isolatedTmp,
				"UPDATE_PUBLIC_KEY=",
				"UPDATE_RELEASE_BASE_URL=https://example.com/releases/download/v0.8.0",
				"UPDATE_PREV_FEED_BASE_URL=",
				"CHANGELOG_PATH=",
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: sign-release.sh failed (check for env key leak): %v\n%s", tc.name, err, string(out))
			}
			if _, statErr := os.Stat(filepath.Join(envDir, "update-darwin-arm64.json.sig")); statErr != nil {
				t.Fatalf("%s: missing expected signature: %v", tc.name, statErr)
			}
		}
	})

	// 6d. scripts/sign-release.sh refuses to run when its own repository overlaps --out-dir (e.g. dist/release-v...).
	t.Run("sign-release-wrapper-refuses-overlapping-out-dir", func(t *testing.T) {
		overlapDir, err := os.MkdirTemp(root, ".test-overlap-out-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(overlapDir) })
		cmd := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
			"--signer-bin", trustedSignerBin,
			"--provenance-sha256", provSHA256,
			"--private-key-file", nonexistentKey,
			"--out-dir", overlapDir,
			"--version", "0.8.0",
		)
		cmd.Dir = root
		cmd.Env = cleanEnv("TMPDIR="+isolatedTmp, "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "overlapping --out-dir") {
			t.Fatalf("expected overlapping --out-dir refusal, err=%v out:\n%s", err, string(out))
		}
	})

	// 7. Finding E: Two separate invocations where build recorded key A in BUILD_PROVENANCE.json
	//    and signing tries with key B while UPDATE_PUBLIC_KEY env is UNSET -> MUST FAIL CLOSED!
	t.Run("sign-release-rejects-mismatched-key-even-without-env-pubkey", func(t *testing.T) {
		_, otherPrivB64, _, _ := testKeypair(t)
		otherKeyFile := writeTestKeyFile(t, otherPrivB64)
		cmd := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
			"--signer-bin", trustedSignerBin,
			"--provenance-sha256", provSHA256,
			"--private-key-file", otherKeyFile,
			"--out-dir", releaseDir,
			"--version", "0.8.0",
		)
		cmd.Dir = root
		// Explicitly omit UPDATE_PUBLIC_KEY to verify unconditional BUILD_PROVENANCE.json enforcement.
		cmd.Env = cleanEnv("TMPDIR="+isolatedTmp, "UPDATE_PUBLIC_KEY=", "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "does not match BUILD_PROVENANCE.json") {
			t.Fatalf("expected provenance key mismatch error, err=%v out:\n%s", err, string(out))
		}
		if _, statErr := os.Stat(filepath.Join(releaseDir, "update-darwin-arm64.json")); !os.IsNotExist(statErr) {
			t.Fatalf("mismatched key must not emit manifests")
		}
	})

	// 8. Finding C: sign-release.sh with --android-apk and no cert pin MUST fail fast.
	if hasAndroidTools {
		t.Run("sign-release-android-requires-cert-pin", func(t *testing.T) {
			cmd := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
				"--signer-bin", trustedSignerBin,
				"--provenance-sha256", provSHA256,
				"--private-key-file", sentinelKeyFile,
				"--out-dir", releaseDir,
				"--version", "0.8.0",
				"--android-apk", androidAPKPath,
			)
			cmd.Dir = root
			cmd.Env = cleanEnv("TMPDIR="+isolatedTmp, "UPDATE_PUBLIC_KEY=", "UPDATE_PREV_FEED_BASE_URL=", "CHANGELOG_PATH=")
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "--expected-cert-sha256") {
				t.Fatalf("expected missing android cert pin error, err=%v out:\n%s", err, string(out))
			}
		})
	}

	// 9. Explicit UPDATE_PUBLIC_KEY mismatch also fails closed before signing.
	mismatchCmd := exec.Command("sh", filepath.Join(root, "scripts", "sign-release.sh"),
		"--signer-bin", trustedSignerBin,
		"--provenance-sha256", provSHA256,
		"--private-key-file", sentinelKeyFile,
		"--out-dir", releaseDir,
		"--version", "0.8.0",
	)
	mismatchCmd.Dir = root
	mismatchCmd.Env = cleanEnv(
		"TMPDIR="+isolatedTmp,
		"UPDATE_PUBLIC_KEY="+otherPubB64,
		"UPDATE_PREV_FEED_BASE_URL=",
		"CHANGELOG_PATH=",
	)
	if out, err := mismatchCmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "does not match") {
		t.Fatalf("expected public key mismatch error, err=%v out:\n%s", err, string(out))
	}

	// 10. Matching private key (even with UPDATE_PUBLIC_KEY env UNSET) + trusted --signer-bin SUCCEEDS!
	signArgs := []string{
		filepath.Join(root, "scripts", "sign-release.sh"),
		"--signer-bin", trustedSignerBin,
		"--provenance-sha256", provSHA256,
		"--private-key-file", sentinelKeyFile,
		"--out-dir", releaseDir,
		"--version", "0.8.0",
	}
	if hasAndroidTools {
		signArgs = append(signArgs, "--android-apk", androidAPKPath, "--expected-cert-sha256", androidCert)
	}
	signCmd := exec.Command("sh", signArgs...)
	signCmd.Dir = root
	signCmd.Env = cleanEnv(
		"TMPDIR="+isolatedTmp,
		"UPDATE_PUBLIC_KEY=",
		"UPDATE_RELEASE_BASE_URL=https://example.com/releases/download/v0.8.0",
		"UPDATE_PREV_FEED_BASE_URL=",
		"CHANGELOG_PATH=",
	)
	if out, err := signCmd.CombinedOutput(); err != nil {
		t.Fatalf("sign-release.sh failed: %v\n%s", err, string(out))
	}

	// Verify isolatedTmp is clean after exit (no lingering temp key or stage dir).
	tmpEntries, err := os.ReadDir(isolatedTmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(tmpEntries) != 0 {
		t.Fatalf("sign-release.sh left files in TMPDIR: %v", tmpEntries)
	}

	// Verify all signed manifests + detached .sig files + SHA256SUMS.txt.
	expectedTargets := []string{"darwin-arm64", "darwin-amd64", "windows-amd64", "windows-arm64", "linux-amd64", "linux-arm64"}
	if hasAndroidTools {
		expectedTargets = append(expectedTargets, "android-arm64")
	}
	for _, target := range expectedTargets {
		appID := buildinfo.AppIdentifier
		if target == "android-arm64" {
			appID = buildinfo.AndroidIdentifier
		}
		mRaw, err := os.ReadFile(filepath.Join(releaseDir, updater.ManifestName(target)))
		if err != nil {
			t.Fatalf("missing manifest for %s: %v", target, err)
		}
		sRaw, err := os.ReadFile(filepath.Join(releaseDir, updater.ManifestSignatureName(target)))
		if err != nil {
			t.Fatalf("missing .sig for %s: %v", target, err)
		}
		if err := updater.VerifyManifestBytes(pub, appID, target, mRaw, string(sRaw)); err != nil {
			t.Fatalf("manifest sig verify %s failed: %v", target, err)
		}
	}
	sumsBytes, err := os.ReadFile(filepath.Join(releaseDir, "SHA256SUMS.txt"))
	if err != nil {
		t.Fatalf("missing SHA256SUMS.txt: %v", err)
	}
	if !strings.Contains(string(sumsBytes), "update-darwin-arm64.json.sig") || !strings.Contains(string(sumsBytes), "update-linux-amd64.json.sig") {
		t.Fatalf("SHA256SUMS.txt missing signed manifest entries:\n%s", string(sumsBytes))
	}
}

// TestGoldenMyGoWireCompatibility is an independent, pinned wire-format test
// verifying exact byte statements, deterministic Ed25519 signatures, and raw
// "mygo delta 1\n" + DEFLATE-bsdiff wire layout WITHOUT using decoder_test.go.
func TestGoldenMyGoWireCompatibility(t *testing.T) {
	// 1. Fixed Ed25519 key from deterministic seed -> pinned public key & deterministic signatures.
	seed := bytes.Repeat([]byte{0x42}, ed25519.SeedSize)
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)

	const wantPubB64 = "IVL40Zt5HSRFMkLhXy6rbLfP+ntqXtMAl5YOBpiB2xI="
	if got := base64.StdEncoding.EncodeToString(pub); got != wantPubB64 {
		t.Fatalf("deterministic pubkey = %q, want %q", got, wantPubB64)
	}

	// 2. Fixed deterministic old & new app trees.
	tmp := t.TempDir()
	oldDir := filepath.Join(tmp, "old")
	newDir := filepath.Join(tmp, "new")

	oldBin := makeFakeBinary(32<<10, 9)
	newBin := append([]byte(nil), oldBin...)
	copy(newBin[4096:], []byte("MYGO-GOLDEN-WIRE-PATCH-0.8.0"))
	unchanged := makeFakeBinary(8<<10, 17)
	added := []byte("golden added file\n")

	writeTestFile(t, filepath.Join(oldDir, "Contents", "MacOS", "Grove"), oldBin, 0o755)
	writeTestFile(t, filepath.Join(oldDir, "Contents", "Resources", "unchanged.bin"), unchanged, 0o644)
	writeTestFile(t, filepath.Join(oldDir, "Contents", "CodeResources"), []byte("old-ticket"), 0o644)

	writeTestFile(t, filepath.Join(newDir, "Contents", "MacOS", "Grove"), newBin, 0o755)
	writeTestFile(t, filepath.Join(newDir, "Contents", "Resources", "unchanged.bin"), unchanged, 0o644)
	writeTestFile(t, filepath.Join(newDir, "Contents", "Resources", "added.txt"), added, 0o644)
	writeTestFile(t, filepath.Join(newDir, "Contents", "CodeResources"), []byte("new-ticket"), 0o644)
	if err := os.Symlink("added.txt", filepath.Join(newDir, "Contents", "Resources", "latest.txt")); err != nil {
		t.Fatal(err)
	}

	var deltaBuf bytes.Buffer
	if err := writeDelta(&deltaBuf, "0.7.0", "0.8.0", oldDir, newDir, nil); err != nil {
		t.Fatalf("writeDelta failed: %v", err)
	}
	deltaBytes := deltaBuf.Bytes()

	// 3. Independent raw wire parse of "mygo delta 1\n" (no decoder_test.go helpers!).
	const magic = "mygo delta 1\n"
	if !bytes.HasPrefix(deltaBytes, []byte(magic)) {
		t.Fatalf("delta missing exact magic %q", magic)
	}
	indexLen, varintLen := binary.Uvarint(deltaBytes[len(magic):])
	if varintLen <= 0 {
		t.Fatal("invalid index length uvarint")
	}
	indexStart := len(magic) + varintLen
	indexEnd := indexStart + int(indexLen)
	if indexEnd > len(deltaBytes) {
		t.Fatalf("index end %d exceeds delta length %d", indexEnd, len(deltaBytes))
	}

	indexJSON, err := io.ReadAll(flate.NewReader(bytes.NewReader(deltaBytes[indexStart:indexEnd])))
	if err != nil {
		t.Fatalf("inflate delta index: %v", err)
	}

	// Parse index into untyped map to verify exact MyGo JSON wire keys and omitzero behavior.
	var rawIndex map[string]any
	if err := json.Unmarshal(indexJSON, &rawIndex); err != nil {
		t.Fatalf("unmarshal raw index JSON: %v", err)
	}
	if rawIndex["from"] != "0.7.0" || rawIndex["version"] != "0.8.0" {
		t.Fatalf("unexpected header fields: from=%v version=%v", rawIndex["from"], rawIndex["version"])
	}
	rawEntries, ok := rawIndex["entries"].([]any)
	if !ok || len(rawEntries) == 0 {
		t.Fatalf("missing entries array in delta index: %s", string(indexJSON))
	}

	offset := indexEnd
	seen := map[string]map[string]any{}
	var patchStream, addedStream []byte
	for _, item := range rawEntries {
		entry := item.(map[string]any)
		p := entry["path"].(string)
		seen[p] = entry
		if dataVal, hasData := entry["data"]; hasData {
			n := int(dataVal.(float64))
			if offset+n > len(deltaBytes) {
				t.Fatalf("entry %s data overflows delta stream", p)
			}
			slice := deltaBytes[offset : offset+n]
			offset += n
			if p == "Contents/MacOS/Grove" {
				patchStream = slice
			}
			if p == "Contents/Resources/added.txt" {
				addedStream = slice
			}
		}
	}
	if offset != len(deltaBytes) {
		t.Fatalf("delta stream trailing bytes: consumed %d of %d", offset, len(deltaBytes))
	}

	// Verify zero-byte unchanged copy entry (must have `from`, must OMIT `data`).
	unchangedEntry := seen["Contents/Resources/unchanged.bin"]
	if unchangedEntry["from"] != "Contents/Resources/unchanged.bin" {
		t.Fatalf("unchanged entry missing from: %v", unchangedEntry)
	}
	if _, hasData := unchangedEntry["data"]; hasData {
		t.Fatalf("unchanged entry must omit zero data field: %v", unchangedEntry)
	}

	// Verify CodeResources never sets `from` (must be whole-file deflated).
	crEntry := seen["Contents/CodeResources"]
	if _, hasFrom := crEntry["from"]; hasFrom {
		t.Fatalf("Contents/CodeResources must omit from: %v", crEntry)
	}
	if _, hasData := crEntry["data"]; !hasData {
		t.Fatalf("Contents/CodeResources must include data: %v", crEntry)
	}

	// Verify symlink entry uses `link` and omits `dir`/`size`/`data`/`from`.
	linkEntry := seen["Contents/Resources/latest.txt"]
	if linkEntry["link"] != "added.txt" {
		t.Fatalf("symlink entry = %v, want link=added.txt", linkEntry)
	}
	for _, forbidden := range []string{"dir", "size", "data", "from"} {
		if _, exists := linkEntry[forbidden]; exists {
			t.Fatalf("symlink entry must omit %q: %v", forbidden, linkEntry)
		}
	}

	// Independently decode raw-flate whole-file entry for added.txt.
	gotAdded, err := io.ReadAll(flate.NewReader(bytes.NewReader(addedStream)))
	if err != nil {
		t.Fatalf("inflate added.txt: %v", err)
	}
	if !bytes.Equal(gotAdded, added) {
		t.Fatalf("added.txt = %q, want %q", gotAdded, added)
	}

	// Independently decode 3-stream DEFLATE-bsdiff wire format (blocks, ctrlLen, diffLen)
	// and reconstruct newBin directly without decoder_test.go!
	if len(patchStream) == 0 {
		t.Fatal("missing bsdiff patch stream for Contents/MacOS/Grove")
	}
	pos := 0
	readUV := func(b []byte) uint64 {
		v, n := binary.Uvarint(b[pos:])
		if n <= 0 {
			t.Fatalf("invalid uvarint at offset %d", pos)
		}
		pos += n
		return v
	}
	blocks := readUV(patchStream)
	ctrlLen := int(readUV(patchStream))
	diffLen := int(readUV(patchStream))
	if blocks == 0 || pos+ctrlLen+diffLen > len(patchStream) {
		t.Fatalf("invalid bsdiff 3-stream header: blocks=%d ctrlLen=%d diffLen=%d total=%d", blocks, ctrlLen, diffLen, len(patchStream))
	}
	ctrlReader := bufio.NewReader(flate.NewReader(bytes.NewReader(patchStream[pos : pos+ctrlLen])))
	diffReader := flate.NewReader(bytes.NewReader(patchStream[pos+ctrlLen : pos+ctrlLen+diffLen]))
	extraReader := flate.NewReader(bytes.NewReader(patchStream[pos+ctrlLen+diffLen:]))

	var rebuilt bytes.Buffer
	oldPos := 0
	for range blocks {
		dLen, err := binary.ReadUvarint(ctrlReader)
		if err != nil {
			t.Fatalf("read ctrl diffLen: %v", err)
		}
		eLen, err := binary.ReadUvarint(ctrlReader)
		if err != nil {
			t.Fatalf("read ctrl extraLen: %v", err)
		}
		seek, err := binary.ReadVarint(ctrlReader)
		if err != nil {
			t.Fatalf("read ctrl seek: %v", err)
		}
		if dLen > 0 {
			diffChunk := make([]byte, dLen)
			if _, err := io.ReadFull(diffReader, diffChunk); err != nil {
				t.Fatalf("read diff chunk: %v", err)
			}
			for i := range int(dLen) {
				var ob byte
				if oldPos+i >= 0 && oldPos+i < len(oldBin) {
					ob = oldBin[oldPos+i]
				}
				rebuilt.WriteByte(diffChunk[i] + ob)
			}
			oldPos += int(dLen)
		}
		if eLen > 0 {
			if _, err := io.CopyN(&rebuilt, extraReader, int64(eLen)); err != nil {
				t.Fatalf("read extra chunk: %v", err)
			}
		}
		oldPos += int(seek)
	}
	if !bytes.Equal(rebuilt.Bytes(), newBin) {
		t.Fatalf("independent bsdiff reconstruction mismatch: got %d bytes, want %d", rebuilt.Len(), len(newBin))
	}

	// 4. Verify exact MyGo File Statement & Grove Manifest Statement bytes + Ed25519 verification.
	deltaSum := sha256.Sum256(deltaBytes)
	deltaFile := updater.File{
		App:     "com.grove.gitcontrol",
		Kind:    "delta",
		Target:  "darwin-arm64",
		Version: "0.8.0",
		From:    "0.7.0",
	}
	wantDeltaStmt := fmt.Sprintf("mygo-update-file-2\napp com.grove.gitcontrol\nkind delta\ntarget darwin-arm64\nversion 0.8.0\nfrom 0.7.0\nsha256 %x\n", deltaSum)
	if gotStmt := string(deltaFile.Statement(deltaSum[:])); gotStmt != wantDeltaStmt {
		t.Fatalf("delta statement mismatch:\ngot:  %q\nwant: %q", gotStmt, wantDeltaStmt)
	}
	deltaSig2 := updater.SignFile(priv, deltaFile, deltaSum[:])
	rawSig2, err := base64.StdEncoding.DecodeString(deltaSig2)
	if err != nil || !ed25519.Verify(pub, []byte(wantDeltaStmt), rawSig2) {
		t.Fatalf("independent ed25519.Verify failed for mygo-update-file-2 statement")
	}

	fixedManifest := updater.Manifest{
		Version:    "0.8.0",
		Date:       "2026-01-02T03:04:05Z",
		URL:        "https://example.com/releases/download/v0.8.0/grove-update-v0.8.0-darwin-arm64.tar.gz",
		Size:       12345,
		Signature:  updater.Sign(priv, deltaSum[:]),
		Signature2: deltaSig2,
	}
	manifestBytes, err := marshalUpdateManifest(fixedManifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestBytes = append(manifestBytes, '\n')
	manifestSum := sha256.Sum256(manifestBytes)
	wantManifestStmt := fmt.Sprintf("grove-update-manifest-1\napp com.grove.gitcontrol\ntarget darwin-arm64\nsha256 %x\n", manifestSum)
	if gotStmt := string(updater.ManifestStatement("com.grove.gitcontrol", "darwin-arm64", manifestSum[:])); gotStmt != wantManifestStmt {
		t.Fatalf("manifest statement mismatch:\ngot:  %q\nwant: %q", gotStmt, wantManifestStmt)
	}
	manifestSig := updater.SignManifestBytes(priv, "com.grove.gitcontrol", "darwin-arm64", manifestBytes)
	rawManifestSig, err := base64.StdEncoding.DecodeString(manifestSig)
	if err != nil || !ed25519.Verify(pub, []byte(wantManifestStmt), rawManifestSig) {
		t.Fatalf("independent ed25519.Verify failed for grove-update-manifest-1 statement")
	}

	// 5. Pinned golden digests & deterministic signatures (catches any accidental wire drift).
	const (
		wantIndexSHA256 = "309780602c2cf001eb1775dbf4d7c16b719ca3c8525ccb95414dc4a88a84d233"
		wantPatchSHA256 = "8ba7c8230ab99a6c23fd952d317c21c089dd93dcf4b45c09473eaf82d22898ed"
		wantDeltaSHA256 = "a4cf7f6d786adfe38c0480d8b2bb3245ba013461c4b2f141a4df52119d5813bb"
		wantDeltaSig2   = "ZqrQQif/wPNIGWXNNiwfbHfQTAs5T0bF2ydkYYgz1cLaRRH5M8kInpqJi1oA381hMLJM5uxo29eCH+nndaOkBA=="
		wantManifestSig = "L+sMaYKQBXBOuYC246KgElLmJr00B0VfowpyXsyKknIIXjU1lFQ191lRBx3n86trSJKL4f7//fwflQiK8uJoAA=="
	)
	indexSum := sha256.Sum256(indexJSON)
	patchSum := sha256.Sum256(patchStream)
	if got := hex.EncodeToString(indexSum[:]); got != wantIndexSHA256 {
		t.Fatalf("delta index JSON SHA-256 = %s, want %s\nindexJSON: %s", got, wantIndexSHA256, string(indexJSON))
	}
	if got := hex.EncodeToString(patchSum[:]); got != wantPatchSHA256 {
		t.Fatalf("bsdiff patch SHA-256 = %s, want %s", got, wantPatchSHA256)
	}
	if got := hex.EncodeToString(deltaSum[:]); got != wantDeltaSHA256 {
		t.Fatalf("full delta stream SHA-256 = %s, want %s", got, wantDeltaSHA256)
	}
	if deltaSig2 != wantDeltaSig2 {
		t.Fatalf("delta Signature2 = %q, want %q", deltaSig2, wantDeltaSig2)
	}
	if manifestSig != wantManifestSig {
		t.Fatalf("manifest detached .sig = %q, want %q", manifestSig, wantManifestSig)
	}
}

func TestSingleCopyAtomicStagingAndHardLinkProtection(t *testing.T) {
	_, privB64, pub, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	// 1. Hard-link alias in outDir for a real signed APK must NEVER truncate the input
	//    to 0 bytes and must sign the exact verified APK bytes.
	t.Run("hard-link-android-apk", func(t *testing.T) {
		outDir := filepath.Join(tmp, "out-hardlink-apk")
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		origPath := filepath.Join(tmp, "Grove-v0.8.0-android-arm64.apk")
		apkSrc, certSHA := buildRealSignedAPK(t, origPath, buildinfo.AndroidIdentifier, "0.8.0", "arm64-v8a")
		origBytes, err := os.ReadFile(apkSrc)
		if err != nil {
			t.Fatal(err)
		}
		aliasInOut := filepath.Join(outDir, filepath.Base(apkSrc))
		if err := os.Link(apkSrc, aliasInOut); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		err = run([]string{
			"package",
			"--target", "android-arm64",
			"--version", "0.8.0",
			"--input", apkSrc,
			"--out-dir", outDir,
			"--base-url", "https://example.com/releases/v0.8.0",
			"--expected-cert-sha256", certSHA,
			"--changelog", "",
			"--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("package hard-linked APK failed: %v (stderr: %s)", err, stderr.String())
		}

		gotOrig, err := os.ReadFile(apkSrc)
		if err != nil {
			t.Fatal(err)
		}
		gotOut, err := os.ReadFile(aliasInOut)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gotOrig, origBytes) || !bytes.Equal(gotOut, origBytes) {
			t.Fatalf("hard-linked APK corrupted: orig=%d out=%d want=%d", len(gotOrig), len(gotOut), len(origBytes))
		}
		mRaw, err := os.ReadFile(filepath.Join(outDir, updater.ManifestName("android-arm64")))
		if err != nil {
			t.Fatal(err)
		}
		var m updater.Manifest
		if err := json.Unmarshal(mRaw, &m); err != nil {
			t.Fatal(err)
		}
		if m.Size != int64(len(origBytes)) || m.Size == 0 {
			t.Fatalf("manifest size = %d, want %d", m.Size, len(origBytes))
		}
		sum := sha256.Sum256(origBytes)
		if err := updater.VerifyFile(pub, updater.File{App: buildinfo.AndroidIdentifier, Kind: "archive", Target: "android-arm64", Version: "0.8.0"}, sum[:], m.Signature2); err != nil {
			t.Fatalf("Signature2 mismatch on hard-linked APK: %v", err)
		}
	})

	// 2. Hard-link alias and identical path for prebuilt desktop .tar.gz preserve exact bytes.
	t.Run("hard-link-and-inplace-desktop-archive", func(t *testing.T) {
		winDir := filepath.Join(tmp, "win-hl")
		writeTestFile(t, filepath.Join(winDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 4096, 19), 0o755)
		srcDir := filepath.Join(tmp, "src-hl")
		var stdout, stderr bytes.Buffer
		if err := run([]string{"archive", "--target", "windows-amd64", "--version", "0.8.0", "--input", winDir, "--out-dir", srcDir}, &stdout, &stderr); err != nil {
			t.Fatal(err)
		}
		srcArchive := filepath.Join(srcDir, "grove-update-v0.8.0-windows-amd64.tar.gz")
		origBytes, err := os.ReadFile(srcArchive)
		if err != nil {
			t.Fatal(err)
		}
		outDir := filepath.Join(tmp, "out-hl-win")
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		dstArchive := filepath.Join(outDir, filepath.Base(srcArchive))
		if err := os.Link(srcArchive, dstArchive); err != nil {
			t.Fatal(err)
		}

		// Package via hard-linked srcArchive -> dstArchive.
		if err := run([]string{
			"package", "--target", "windows-amd64", "--version", "0.8.0",
			"--input", srcArchive, "--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr); err != nil {
			t.Fatalf("hard-linked desktop package failed: %v", err)
		}
		gotOut, err := os.ReadFile(dstArchive)
		if err != nil || !bytes.Equal(gotOut, origBytes) {
			t.Fatalf("hard-linked desktop archive corrupted: err=%v len=%d want=%d", err, len(gotOut), len(origBytes))
		}

		// Now package in-place with identical input and output path.
		if err := run([]string{
			"package", "--target", "windows-amd64", "--version", "0.8.0",
			"--input", dstArchive, "--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr); err != nil {
			t.Fatalf("in-place desktop package failed: %v", err)
		}
		gotInPlace, err := os.ReadFile(dstArchive)
		if err != nil || !bytes.Equal(gotInPlace, origBytes) {
			t.Fatalf("in-place desktop archive corrupted: err=%v len=%d want=%d", err, len(gotInPlace), len(origBytes))
		}
	})

	// 3. Failed verification preserves pre-existing output file, manifest, and .sig completely untouched.
	t.Run("preserve-existing-output-on-failure", func(t *testing.T) {
		outDir := filepath.Join(tmp, "out-preserve")
		priorArchive := filepath.Join(outDir, "grove-update-v0.8.0-windows-amd64.tar.gz")
		priorManifest := filepath.Join(outDir, updater.ManifestName("windows-amd64"))
		priorSig := filepath.Join(outDir, updater.ManifestSignatureName("windows-amd64"))
		writeTestFile(t, priorArchive, []byte("PRIOR-GOOD-ARCHIVE"), 0o644)
		writeTestFile(t, priorManifest, []byte("PRIOR-GOOD-MANIFEST"), 0o644)
		writeTestFile(t, priorSig, []byte("PRIOR-GOOD-SIG"), 0o644)

		badLinuxArchive := filepath.Join(tmp, "wrong-target.tar.gz")
		makeLinuxCLIArchiveForArch(t, badLinuxArchive, "amd64", true)

		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "windows-amd64", "--version", "0.8.0",
			"--input", badLinuxArchive, "--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil {
			t.Fatal("expected invalid windows archive to fail")
		}
		for p, want := range map[string]string{
			priorArchive:  "PRIOR-GOOD-ARCHIVE",
			priorManifest: "PRIOR-GOOD-MANIFEST",
			priorSig:      "PRIOR-GOOD-SIG",
		} {
			got, readErr := os.ReadFile(p)
			if readErr != nil || string(got) != want {
				t.Fatalf("existing file %s altered on failure: got=%q err=%v want=%q", p, string(got), readErr, want)
			}
		}
		entries, err := os.ReadDir(outDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 3 {
			t.Fatalf("leftover staging files in outDir on failure: %v", entries)
		}
	})

	// 4. Input replacement during verification cannot swap bytes signed/published (single-copy TOCTOU protection).
	t.Run("input-replaced-during-verification-does-not-affect-signed-bytes", func(t *testing.T) {
		origVerifier := androidAPKVerifier
		t.Cleanup(func() { androidAPKVerifier = origVerifier })

		origPayload := []byte("ORIGINAL-VERIFIED-APK-BYTES-0.8.0")
		evilPayload := []byte("EVIL-SWAPPED-APK-BYTES-POST-OPEN!")
		inAPK := filepath.Join(tmp, "toctou-Grove-v0.8.0-android-arm64.apk")
		writeTestFile(t, inAPK, origPayload, 0o644)

		androidAPKVerifier = func(stagedPath, appID, version string, versionCode int, abi, cert string) error {
			// Verify staged copy has original bytes, then swap the caller's original path on disk!
			stagedBytes, err := os.ReadFile(stagedPath)
			if err != nil {
				return err
			}
			if !bytes.Equal(stagedBytes, origPayload) {
				return fmt.Errorf("staged bytes did not match original")
			}
			return os.WriteFile(inAPK, evilPayload, 0o644)
		}

		outDir := filepath.Join(tmp, "out-toctou")
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "android-arm64", "--version", "0.8.0",
			"--input", inAPK, "--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0",
			"--expected-cert-sha256", strings.Repeat("a", 64),
			"--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("package failed: %v", err)
		}

		publishedBytes, err := os.ReadFile(filepath.Join(outDir, filepath.Base(inAPK)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(publishedBytes, origPayload) {
			t.Fatalf("published bytes = %q, want original verified bytes %q", publishedBytes, origPayload)
		}
		mRaw, err := os.ReadFile(filepath.Join(outDir, updater.ManifestName("android-arm64")))
		if err != nil {
			t.Fatal(err)
		}
		var m updater.Manifest
		if err := json.Unmarshal(mRaw, &m); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(origPayload)
		if err := updater.VerifyFile(pub, updater.File{App: buildinfo.AndroidIdentifier, Kind: "archive", Target: "android-arm64", Version: "0.8.0"}, sum[:], m.Signature2); err != nil {
			t.Fatalf("manifest Signature2 does not match original verified bytes: %v", err)
		}
	})

	// 5. Late publication rename failure on the final .sig leaves prior .sig untouched in place
	//    and rolls back earlier replaced files byte-identically with no leftover .grove-bak-* files.
	t.Run("atomic-publish-rollback-on-last-rename-failure", func(t *testing.T) {
		outDir := filepath.Join(tmp, "out-rollback-rename")
		priorArchive := filepath.Join(outDir, "grove-update-v0.8.0-windows-amd64.tar.gz")
		priorManifest := filepath.Join(outDir, updater.ManifestName("windows-amd64"))
		priorSig := filepath.Join(outDir, updater.ManifestSignatureName("windows-amd64"))
		writeTestFile(t, priorArchive, []byte("PRIOR-GEN-ARCHIVE-BYTES"), 0o644)
		writeTestFile(t, priorManifest, []byte("PRIOR-GEN-MANIFEST-BYTES"), 0o644)
		writeTestFile(t, priorSig, []byte("PRIOR-GEN-SIG-BYTES"), 0o644)

		winDir := filepath.Join(tmp, "win-rollback-src")
		writeTestFile(t, filepath.Join(winDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 4096, 21), 0o755)

		sigPresentAtFailure := false
		origRename := renameFile
		t.Cleanup(func() { renameFile = origRename })
		renameFile = func(oldpath, newpath string) error {
			if filepath.Clean(newpath) == filepath.Clean(priorSig) {
				if raw, rerr := os.ReadFile(priorSig); rerr == nil && string(raw) == "PRIOR-GEN-SIG-BYTES" {
					sigPresentAtFailure = true
				}
				return fmt.Errorf("injected rename failure on %s", filepath.Base(newpath))
			}
			return origRename(oldpath, newpath)
		}

		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "windows-amd64", "--version", "0.8.0",
			"--input", winDir, "--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "injected rename failure") {
			t.Fatalf("expected injected rename failure, got %v", err)
		}
		if !sigPresentAtFailure {
			t.Fatalf("prior .sig must stay in place until its own replacement succeeds")
		}
		for p, want := range map[string]string{
			priorArchive:  "PRIOR-GEN-ARCHIVE-BYTES",
			priorManifest: "PRIOR-GEN-MANIFEST-BYTES",
			priorSig:      "PRIOR-GEN-SIG-BYTES",
		} {
			got, readErr := os.ReadFile(p)
			if readErr != nil || string(got) != want {
				t.Fatalf("prior file %s not restored byte-identically: got=%q err=%v want=%q", p, string(got), readErr, want)
			}
		}
		entries, err := os.ReadDir(outDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 3 {
			t.Fatalf("leftover staging or backup files in outDir after rollback: %v", entries)
		}
	})

	// 5b. Forced rollback failure joins original publish error + restore error naming the retained .grove-bak-* path.
	t.Run("publish-rollback-reports-joined-restore-error-and-retains-backup", func(t *testing.T) {
		outDir := filepath.Join(tmp, "out-rollback-restore-fail")
		priorArchive := filepath.Join(outDir, "grove-update-v0.8.0-windows-amd64.tar.gz")
		priorManifest := filepath.Join(outDir, updater.ManifestName("windows-amd64"))
		priorSig := filepath.Join(outDir, updater.ManifestSignatureName("windows-amd64"))
		writeTestFile(t, priorArchive, []byte("PRIOR-GEN-ARCHIVE-BYTES"), 0o644)
		writeTestFile(t, priorManifest, []byte("PRIOR-GEN-MANIFEST-BYTES"), 0o644)
		writeTestFile(t, priorSig, []byte("PRIOR-GEN-SIG-BYTES"), 0o644)

		winDir := filepath.Join(tmp, "win-rollback-restore-fail-src")
		writeTestFile(t, filepath.Join(winDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 4096, 23), 0o755)

		origRename := renameFile
		t.Cleanup(func() { renameFile = origRename })
		renameFile = func(oldpath, newpath string) error {
			if filepath.Clean(newpath) == filepath.Clean(priorSig) {
				return fmt.Errorf("injected publish failure on %s", filepath.Base(newpath))
			}
			if filepath.Clean(newpath) == filepath.Clean(priorManifest) && strings.HasPrefix(filepath.Base(oldpath), ".grove-bak-") {
				return fmt.Errorf("injected restore failure on %s", filepath.Base(newpath))
			}
			return origRename(oldpath, newpath)
		}

		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "windows-amd64", "--version", "0.8.0",
			"--input", winDir, "--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected joined publish + restore error, got nil")
		}
		errMsg := err.Error()
		for _, wantSub := range []string{
			"injected publish failure",
			"injected restore failure",
			"restore " + priorManifest + " from backup ",
			".grove-bak-",
		} {
			if !strings.Contains(errMsg, wantSub) {
				t.Fatalf("returned error missing %q:\n%s", wantSub, errMsg)
			}
		}

		// Prior archive was restored and prior .sig was never moved aside.
		for p, want := range map[string]string{
			priorArchive: "PRIOR-GEN-ARCHIVE-BYTES",
			priorSig:     "PRIOR-GEN-SIG-BYTES",
		} {
			got, readErr := os.ReadFile(p)
			if readErr != nil || string(got) != want {
				t.Fatalf("file %s: got=%q err=%v want=%q", p, string(got), readErr, want)
			}
		}

		// Exactly one retained backup file exists for the failed manifest restore and holds original bytes.
		entries, err := os.ReadDir(outDir)
		if err != nil {
			t.Fatal(err)
		}
		var retainedBackups []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".grove-stage-") {
				t.Fatalf("leftover staged temp file %s", e.Name())
			}
			if strings.HasPrefix(e.Name(), ".grove-bak-") {
				retainedBackups = append(retainedBackups, filepath.Join(outDir, e.Name()))
			}
		}
		if len(retainedBackups) != 1 {
			t.Fatalf("expected exactly 1 retained backup file, got %v", retainedBackups)
		}
		if !strings.Contains(errMsg, retainedBackups[0]) {
			t.Fatalf("error %q does not identify retained backup path %q", errMsg, retainedBackups[0])
		}
		bakBytes, err := os.ReadFile(retainedBackups[0])
		if err != nil || string(bakBytes) != "PRIOR-GEN-MANIFEST-BYTES" {
			t.Fatalf("retained backup bytes = %q err=%v, want PRIOR-GEN-MANIFEST-BYTES", string(bakBytes), err)
		}
	})

	// 5c. Copy-fallback backup aborts before any replacement if chmod fails on the copied backup,
	//     leaving all prior files untouched with original bytes & permissions and zero .grove-bak-* leftovers.
	t.Run("copy-backup-chmod-failure-aborts-before-replacement", func(t *testing.T) {
		outDir := filepath.Join(tmp, "out-copy-backup-chmod-fail")
		priorArchive := filepath.Join(outDir, "grove-update-v0.8.0-windows-amd64.tar.gz")
		priorManifest := filepath.Join(outDir, updater.ManifestName("windows-amd64"))
		priorSig := filepath.Join(outDir, updater.ManifestSignatureName("windows-amd64"))
		writeTestFile(t, priorArchive, []byte("PRIOR-GEN-ARCHIVE-BYTES"), 0o644)
		writeTestFile(t, priorManifest, []byte("PRIOR-GEN-MANIFEST-BYTES"), 0o644)
		writeTestFile(t, priorSig, []byte("PRIOR-GEN-SIG-BYTES"), 0o644)

		winDir := filepath.Join(tmp, "win-copy-backup-chmod-fail-src")
		writeTestFile(t, filepath.Join(winDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 4096, 24), 0o755)

		origLink := linkFile
		origChmod := chmodFile
		origRename := renameFile
		t.Cleanup(func() {
			linkFile = origLink
			chmodFile = origChmod
			renameFile = origRename
		})
		linkFile = func(_, _ string) error {
			return fmt.Errorf("injected hard-link unsupported")
		}
		chmodCalls := 0
		chmodFile = func(name string, mode os.FileMode) error {
			chmodCalls++
			if chmodCalls == 2 {
				return fmt.Errorf("injected backup chmod failure on %s", filepath.Base(name))
			}
			return origChmod(name, mode)
		}
		renameCalled := false
		renameFile = func(oldpath, newpath string) error {
			renameCalled = true
			return origRename(oldpath, newpath)
		}

		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "windows-amd64", "--version", "0.8.0",
			"--input", winDir, "--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "injected backup chmod failure") {
			t.Fatalf("expected injected backup chmod failure, got %v", err)
		}
		if renameCalled {
			t.Fatalf("publishStagedFiles must not rename any destination after backup chmod failure")
		}
		for p, want := range map[string]string{
			priorArchive:  "PRIOR-GEN-ARCHIVE-BYTES",
			priorManifest: "PRIOR-GEN-MANIFEST-BYTES",
			priorSig:      "PRIOR-GEN-SIG-BYTES",
		} {
			got, readErr := os.ReadFile(p)
			if readErr != nil || string(got) != want {
				t.Fatalf("prior file %s altered: got=%q err=%v want=%q", p, string(got), readErr, want)
			}
			info, statErr := os.Stat(p)
			if statErr != nil || info.Mode().Perm() != 0o644 {
				t.Fatalf("prior file %s mode = %v err=%v, want 0644", p, info.Mode().Perm(), statErr)
			}
		}
		entries, err := os.ReadDir(outDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 3 {
			t.Fatalf("leftover staging or backup files in outDir after backup chmod failure: %v", entries)
		}
	})

	// 5d. Copy-fallback happy rollback restores original bytes AND 0644 permissions atomically.
	t.Run("copy-backup-rollback-preserves-original-mode", func(t *testing.T) {
		outDir := filepath.Join(tmp, "out-copy-backup-rollback-ok")
		priorArchive := filepath.Join(outDir, "grove-update-v0.8.0-windows-amd64.tar.gz")
		priorManifest := filepath.Join(outDir, updater.ManifestName("windows-amd64"))
		priorSig := filepath.Join(outDir, updater.ManifestSignatureName("windows-amd64"))
		writeTestFile(t, priorArchive, []byte("PRIOR-GEN-ARCHIVE-BYTES"), 0o644)
		writeTestFile(t, priorManifest, []byte("PRIOR-GEN-MANIFEST-BYTES"), 0o644)
		writeTestFile(t, priorSig, []byte("PRIOR-GEN-SIG-BYTES"), 0o644)

		winDir := filepath.Join(tmp, "win-copy-backup-rollback-ok-src")
		writeTestFile(t, filepath.Join(winDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 4096, 25), 0o755)

		origLink := linkFile
		origRename := renameFile
		t.Cleanup(func() {
			linkFile = origLink
			renameFile = origRename
		})
		linkFile = func(_, _ string) error {
			return fmt.Errorf("injected hard-link unsupported")
		}
		renameFile = func(oldpath, newpath string) error {
			if filepath.Clean(newpath) == filepath.Clean(priorSig) {
				return fmt.Errorf("injected late rename failure on %s", filepath.Base(newpath))
			}
			return origRename(oldpath, newpath)
		}

		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "windows-amd64", "--version", "0.8.0",
			"--input", winDir, "--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "injected late rename failure") {
			t.Fatalf("expected injected late rename failure, got %v", err)
		}
		for p, want := range map[string]string{
			priorArchive:  "PRIOR-GEN-ARCHIVE-BYTES",
			priorManifest: "PRIOR-GEN-MANIFEST-BYTES",
			priorSig:      "PRIOR-GEN-SIG-BYTES",
		} {
			got, readErr := os.ReadFile(p)
			if readErr != nil || string(got) != want {
				t.Fatalf("prior file %s not restored byte-identically: got=%q err=%v want=%q", p, string(got), readErr, want)
			}
			info, statErr := os.Stat(p)
			if statErr != nil || info.Mode().Perm() != 0o644 {
				t.Fatalf("restored file %s mode = %04o err=%v, want 0644", p, info.Mode().Perm(), statErr)
			}
		}
		entries, err := os.ReadDir(outDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 3 {
			t.Fatalf("leftover staging or backup files in outDir after copy-fallback rollback: %v", entries)
		}
	})

	// 6. Pre-existing directory at final .sig destination is rejected in preflight before touching any prior file.
	t.Run("atomic-publish-preflight-rejects-directory-at-sig", func(t *testing.T) {
		outDir := filepath.Join(tmp, "out-preflight-dir")
		priorArchive := filepath.Join(outDir, "grove-update-v0.8.0-windows-amd64.tar.gz")
		priorManifest := filepath.Join(outDir, updater.ManifestName("windows-amd64"))
		sigDir := filepath.Join(outDir, updater.ManifestSignatureName("windows-amd64"))
		writeTestFile(t, priorArchive, []byte("PRIOR-PREFLIGHT-ARCHIVE"), 0o644)
		writeTestFile(t, priorManifest, []byte("PRIOR-PREFLIGHT-MANIFEST"), 0o644)
		if err := os.MkdirAll(sigDir, 0o755); err != nil {
			t.Fatal(err)
		}

		winDir := filepath.Join(tmp, "win-preflight-src")
		writeTestFile(t, filepath.Join(winDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 4096, 22), 0o755)

		var stdout, stderr bytes.Buffer
		err := run([]string{
			"package", "--target", "windows-amd64", "--version", "0.8.0",
			"--input", winDir, "--out-dir", outDir,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("expected preflight non-regular file error, got %v", err)
		}
		for p, want := range map[string]string{
			priorArchive:  "PRIOR-PREFLIGHT-ARCHIVE",
			priorManifest: "PRIOR-PREFLIGHT-MANIFEST",
		} {
			got, readErr := os.ReadFile(p)
			if readErr != nil || string(got) != want {
				t.Fatalf("prior file %s altered despite preflight failure: got=%q err=%v want=%q", p, string(got), readErr, want)
			}
		}
		entries, err := os.ReadDir(outDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 3 {
			t.Fatalf("leftover staging files in outDir after preflight failure: %v", entries)
		}
	})
}

func TestExecutableAndArchitectureValidation(t *testing.T) {
	_, privB64, _, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	// Build valid archives for each target to use in cross-target negative cases.
	linuxAmd := filepath.Join(tmp, "grove-cli-v0.8.0-linux-amd64.tar.gz")
	makeLinuxCLIArchiveForArch(t, linuxAmd, "amd64", true)
	linuxArm := filepath.Join(tmp, "grove-cli-v0.8.0-linux-arm64.tar.gz")
	makeLinuxCLIArchiveForArch(t, linuxArm, "arm64", true)

	macArmApp := filepath.Join(tmp, "mac-arm64", "Grove.app")
	writeTestFile(t, filepath.Join(macArmApp, "Contents", "MacOS", "Grove"), makeFakeMachO(macho.CpuArm64, 1024, 1), 0o755)
	macAmdApp := filepath.Join(tmp, "mac-amd64", "Grove.app")
	writeTestFile(t, filepath.Join(macAmdApp, "Contents", "MacOS", "Grove"), makeFakeMachO(macho.CpuAmd64, 1024, 2), 0o755)
	macMissingBinApp := filepath.Join(tmp, "mac-nobin", "Grove.app")
	writeTestFile(t, filepath.Join(macMissingBinApp, "Contents", "Info.plist"), []byte("<plist/>"), 0o644)

	winAmdDir := filepath.Join(tmp, "win-amd64")
	writeTestFile(t, filepath.Join(winAmdDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 1024, 3), 0o755)
	winArmDir := filepath.Join(tmp, "win-arm64")
	writeTestFile(t, filepath.Join(winArmDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_ARM64, 1024, 4), 0o755)
	winMissingExeDir := filepath.Join(tmp, "win-noexe")
	writeTestFile(t, filepath.Join(winMissingExeDir, "README.md"), []byte("no exe"), 0o644)
	winJunkExeDir := filepath.Join(tmp, "win-junk")
	writeTestFile(t, filepath.Join(winJunkExeDir, "grove-gui.exe"), []byte("not-a-pe-executable"), 0o755)

	stageDir := filepath.Join(tmp, "valid-prebuilt")
	var stdout, stderr bytes.Buffer
	for _, item := range []struct{ target, dir string }{
		{"darwin-arm64", macArmApp},
		{"darwin-amd64", macAmdApp},
		{"windows-amd64", winAmdDir},
		{"windows-arm64", winArmDir},
	} {
		if err := run([]string{"archive", "--target", item.target, "--version", "0.8.0", "--input", item.dir, "--out-dir", stageDir}, &stdout, &stderr); err != nil {
			t.Fatalf("archive %s: %v", item.target, err)
		}
	}
	macArmTar := filepath.Join(stageDir, "grove-update-v0.8.0-darwin-arm64.tar.gz")
	winArmTar := filepath.Join(stageDir, "grove-update-v0.8.0-windows-arm64.tar.gz")

	cases := []struct {
		name    string
		target  string
		input   string
		wantErr string
	}{
		{"linux-tar-to-windows-amd64", "windows-amd64", linuxAmd, "missing required executable \"grove-gui.exe\""},
		{"linux-tar-to-darwin-arm64", "darwin-arm64", linuxAmd, "top-level entry"},
		{"darwin-arm64-tar-to-darwin-amd64", "darwin-amd64", macArmTar, "Mach-O CPU"},
		{"darwin-arm64-dir-to-darwin-amd64", "darwin-amd64", macArmApp, "Mach-O CPU"},
		{"darwin-missing-exec-dir", "darwin-arm64", macMissingBinApp, "missing required executable \"Grove.app/Contents/MacOS/Grove\""},
		{"windows-arm64-tar-to-windows-amd64", "windows-amd64", winArmTar, "PE machine"},
		{"windows-arm64-dir-to-windows-amd64", "windows-amd64", winArmDir, "PE machine"},
		{"windows-missing-exec-dir", "windows-amd64", winMissingExeDir, "missing required executable \"grove-gui.exe\""},
		{"windows-corrupt-pe-dir", "windows-amd64", winJunkExeDir, "not a valid PE binary"},
		{"linux-arm64-tar-to-linux-amd64", "linux-amd64", linuxArm, "ELF machine"},
		{"linux-amd64-tar-to-linux-arm64", "linux-arm64", linuxAmd, "ELF machine"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outDir := filepath.Join(tmp, "out-"+tc.name)
			stdout.Reset()
			stderr.Reset()
			err := run([]string{
				"package",
				"--target", tc.target,
				"--version", "0.8.0",
				"--input", tc.input,
				"--out-dir", outDir,
				"--base-url", "https://example.com/v0.8.0",
				"--changelog", "",
				"--private-key-file", keyFile,
			}, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%s: err = %v, want substring %q", tc.name, err, tc.wantErr)
			}
			if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
				t.Fatalf("%s: rejected input must not create outDir", tc.name)
			}
		})
	}

	// Archive subcommand also rejects wrong-arch desktop directory with zero outputs.
	t.Run("archive-rejects-wrong-arch-and-missing-exec", func(t *testing.T) {
		outDir := filepath.Join(tmp, "archive-bad")
		stdout.Reset()
		stderr.Reset()
		err := run([]string{"archive", "--target", "darwin-amd64", "--version", "0.8.0", "--input", macArmApp, "--out-dir", outDir}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "Mach-O CPU") {
			t.Fatalf("archive wrong arch err = %v, want Mach-O CPU", err)
		}
		if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
			t.Fatalf("failed archive must not create outDir")
		}
	})

	// Helper to build a single-entry .tar.gz with explicit file content and Unix mode.
	writeSingleEntryTarGz := func(destPath, entryName string, body []byte, mode int64) string {
		t.Helper()
		f, err := os.Create(destPath)
		if err != nil {
			t.Fatal(err)
		}
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&tar.Header{
			Name:     entryName,
			Mode:     mode,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return destPath
	}

	// Positive cases: PIE ELF (static PIE via DF_1_PIE and dynamic PIE via PT_INTERP, both with Entry inside
	// file-backed executable PT_LOAD) and universal Mach-O with TypeExec slice.
	t.Run("accepts-elf-pie-and-universal-macho-exec", func(t *testing.T) {
		staticPieArchive := writeSingleEntryTarGz(
			filepath.Join(tmp, "grove-cli-v0.8.0-linux-amd64-static-pie.tar.gz"),
			"grove",
			makeFakeELFCustom(fakeELFOpts{
				machine:      elf.EM_X86_64,
				typ:          elf.ET_DYN,
				entry:        0x400100,
				withExecLoad: true,
				df1Pie:       true,
				size:         1024,
				seed:         9,
			}),
			0o755,
		)
		outStaticPie := filepath.Join(tmp, "out-elf-static-pie")
		stdout.Reset()
		stderr.Reset()
		if err := run([]string{
			"package", "--target", "linux-amd64", "--version", "0.8.0",
			"--input", staticPieArchive, "--out-dir", outStaticPie,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr); err != nil {
			t.Fatalf("valid static ELF PIE rejected: %v", err)
		}

		strippedPieArchive := writeSingleEntryTarGz(
			filepath.Join(tmp, "grove-cli-v0.8.0-linux-amd64-stripped-pie.tar.gz"),
			"grove",
			makeFakeELFCustom(fakeELFOpts{
				machine:       elf.EM_X86_64,
				typ:           elf.ET_DYN,
				entry:         0x400100,
				withExecLoad:  true,
				df1Pie:        true,
				stripSections: true,
				size:          1024,
				seed:          15,
			}),
			0o755,
		)
		outStrippedPie := filepath.Join(tmp, "out-elf-stripped-pie")
		stdout.Reset()
		stderr.Reset()
		if err := run([]string{
			"package", "--target", "linux-amd64", "--version", "0.8.0",
			"--input", strippedPieArchive, "--out-dir", outStrippedPie,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr); err != nil {
			t.Fatalf("valid stripped ELF PIE (PT_DYNAMIC DF_1_PIE, no section headers) rejected: %v", err)
		}

		dynPieArchive := writeSingleEntryTarGz(
			filepath.Join(tmp, "grove-cli-v0.8.0-linux-amd64-dyn-pie.tar.gz"),
			"grove",
			makeFakeELFCustom(fakeELFOpts{
				machine:      elf.EM_X86_64,
				typ:          elf.ET_DYN,
				entry:        0x400100,
				withExecLoad: true,
				interp:       "/lib64/ld-linux-x86-64.so.2",
				size:         1024,
				seed:         10,
			}),
			0o755,
		)
		outDynPie := filepath.Join(tmp, "out-elf-dyn-pie")
		stdout.Reset()
		stderr.Reset()
		if err := run([]string{
			"package", "--target", "linux-amd64", "--version", "0.8.0",
			"--input", dynPieArchive, "--out-dir", outDynPie,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr); err != nil {
			t.Fatalf("valid dynamic ELF PIE (PT_INTERP) rejected: %v", err)
		}

		fatBin := makeFakeFatMachO([]struct {
			cpu macho.Cpu
			typ macho.Type
		}{
			{macho.CpuAmd64, macho.TypeExec},
			{macho.CpuArm64, macho.TypeExec},
		})
		fatArchive := writeSingleEntryTarGz(
			filepath.Join(tmp, "grove-update-v0.8.0-darwin-arm64-fat.tar.gz"),
			"Grove.app/Contents/MacOS/Grove",
			fatBin,
			0o755,
		)
		outFat := filepath.Join(tmp, "out-macho-fat")
		stdout.Reset()
		stderr.Reset()
		if err := run([]string{
			"package", "--target", "darwin-arm64", "--version", "0.8.0",
			"--input", fatArchive, "--out-dir", outFat,
			"--base-url", "https://example.com/v0.8.0", "--changelog", "", "--private-key-file", keyFile,
		}, &stdout, &stderr); err != nil {
			t.Fatalf("valid universal Mach-O rejected: %v", err)
		}
	})

	// Negative cases: non-executable object files, DLLs/shared libraries, zero entry points, and missing Unix +x bit.
	macObjTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "macho-obj.tar.gz"),
		"Grove.app/Contents/MacOS/Grove",
		makeFakeMachOWithType(macho.CpuArm64, macho.TypeObj, 512, 1),
		0o755,
	)
	macDylibTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "macho-dylib.tar.gz"),
		"Grove.app/Contents/MacOS/Grove",
		makeFakeMachOWithType(macho.CpuArm64, macho.TypeDylib, 512, 2),
		0o755,
	)
	macFatDylibTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "macho-fat-dylib.tar.gz"),
		"Grove.app/Contents/MacOS/Grove",
		makeFakeFatMachO([]struct {
			cpu macho.Cpu
			typ macho.Type
		}{
			{macho.CpuArm64, macho.TypeDylib},
		}),
		0o755,
	)
	macNoExecBitTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "macho-0644.tar.gz"),
		"Grove.app/Contents/MacOS/Grove",
		makeFakeMachO(macho.CpuArm64, 512, 3),
		0o644,
	)
	winCOFFObjTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "win-coff-obj.tar.gz"),
		"grove-gui.exe",
		makeFakeCOFFObj(pe.IMAGE_FILE_MACHINE_AMD64, 512),
		0o755,
	)
	winDLLTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "win-dll.tar.gz"),
		"grove-gui.exe",
		makeFakePEWithOpts(pe.IMAGE_FILE_MACHINE_AMD64, pe.IMAGE_FILE_EXECUTABLE_IMAGE|pe.IMAGE_FILE_DLL, 0x1000, 512, 4),
		0o755,
	)
	winZeroEntryTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "win-zero-entry.tar.gz"),
		"grove-gui.exe",
		makeFakePEWithOpts(pe.IMAGE_FILE_MACHINE_AMD64, pe.IMAGE_FILE_EXECUTABLE_IMAGE, 0, 512, 5),
		0o755,
	)
	elfRelObjTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-rel.tar.gz"),
		"grove",
		makeFakeELFWithOpts(elf.EM_AARCH64, elf.ET_REL, 0x1000, true, "", 512, 6),
		0o755,
	)
	elfShlibZeroEntryTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-so-zero-entry.tar.gz"),
		"grove",
		makeFakeELFWithOpts(elf.EM_AARCH64, elf.ET_DYN, 0, true, "", 512, 7),
		0o755,
	)
	elfShlibSonameTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-so-soname.tar.gz"),
		"grove",
		makeFakeELFCustom(fakeELFOpts{
			machine:      elf.EM_AARCH64,
			typ:          elf.ET_DYN,
			entry:        0x400100,
			withExecLoad: true,
			soname:       "libgrove.so.1",
			df1Pie:       true,
			size:         1024,
			seed:         8,
		}),
		0o755,
	)
	elfShlibNoSonameNoPieTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-so-no-soname-no-pie.tar.gz"),
		"grove",
		makeFakeELFCustom(fakeELFOpts{
			machine:      elf.EM_X86_64,
			typ:          elf.ET_DYN,
			entry:        0x400100,
			withExecLoad: true,
			size:         1024,
			seed:         11,
		}),
		0o755,
	)
	elfPieEntryInDataTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-pie-entry-in-data.tar.gz"),
		"grove",
		makeFakeELFCustom(fakeELFOpts{
			machine:      elf.EM_X86_64,
			typ:          elf.ET_DYN,
			entry:        0x600050,
			withExecLoad: true,
			execVaddr:    0x400000,
			execFilesz:   0x200,
			withDataLoad: true,
			dataVaddr:    0x600000,
			dataFilesz:   0x200,
			df1Pie:       true,
			size:         1024,
			seed:         12,
		}),
		0o755,
	)
	elfExecEntryOutsideLoadTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-exec-entry-outside-load.tar.gz"),
		"grove",
		makeFakeELFCustom(fakeELFOpts{
			machine:      elf.EM_X86_64,
			typ:          elf.ET_EXEC,
			entry:        0x400500,
			withExecLoad: true,
			execVaddr:    0x400000,
			execFilesz:   0x200,
			size:         1024,
			seed:         13,
		}),
		0o755,
	)
	elfMalformedDynTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-malformed-pt-dynamic.tar.gz"),
		"grove",
		makeFakeELFCustom(fakeELFOpts{
			machine:      elf.EM_X86_64,
			typ:          elf.ET_DYN,
			entry:        0x400100,
			withExecLoad: true,
			interp:       "/lib64/ld-linux-x86-64.so.2",
			malformedDyn: true,
			size:         1024,
			seed:         14,
		}),
		0o755,
	)
	elfConflictingShtPieTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-conflicting-sht-dynamic-pie.tar.gz"),
		"grove",
		makeFakeELFCustom(fakeELFOpts{
			machine:         elf.EM_X86_64,
			typ:             elf.ET_DYN,
			entry:           0x400100,
			withExecLoad:    true,
			withPTDynamic:   true, // runtime PT_DYNAMIC has no DF_1_PIE and no DT_SONAME
			shtDynamicSplit: true, // separate conflicting SHT_DYNAMIC sets DF_1_PIE
			shtDF1Pie:       true,
			size:            1024,
			seed:            16,
		}),
		0o755,
	)
	elfShtOnlyPieTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-sht-only-dynamic-pie.tar.gz"),
		"grove",
		makeFakeELFCustom(fakeELFOpts{
			machine:         elf.EM_X86_64,
			typ:             elf.ET_DYN,
			entry:           0x400100,
			withExecLoad:    true,
			shtDynamicSplit: true, // no PT_DYNAMIC and no PT_INTERP; SHT_DYNAMIC alone claims DF_1_PIE
			shtDF1Pie:       true,
			size:            1024,
			seed:            17,
		}),
		0o755,
	)
	elfNoExecBitTar := writeSingleEntryTarGz(
		filepath.Join(tmp, "elf-0644.tar.gz"),
		"grove",
		makeFakeELF(elf.EM_AARCH64, 512, 9),
		0o644,
	)

	strictCases := []struct {
		name    string
		target  string
		input   string
		wantErr string
	}{
		{"macho-object-file", "darwin-arm64", macObjTar, "Mach-O type"},
		{"macho-dylib", "darwin-arm64", macDylibTar, "Mach-O type"},
		{"macho-fat-dylib", "darwin-arm64", macFatDylibTar, "want executable"},
		{"macho-missing-exec-bit-0644", "darwin-arm64", macNoExecBitTar, "lacks Unix execute permission"},
		{"windows-raw-coff-obj", "windows-amd64", winCOFFObjTar, "not a valid PE binary"},
		{"windows-pe-dll", "windows-amd64", winDLLTar, "PE DLL"},
		{"windows-pe-zero-entry", "windows-amd64", winZeroEntryTar, "zero PE AddressOfEntryPoint"},
		{"elf-relocatable-obj", "linux-arm64", elfRelObjTar, "ELF type"},
		{"elf-shlib-zero-entry", "linux-arm64", elfShlibZeroEntryTar, "zero ELF entry point"},
		{"elf-shlib-dt-soname", "linux-arm64", elfShlibSonameTar, "DT_SONAME"},
		{"elf-shlib-no-soname-no-pie", "linux-amd64", elfShlibNoSonameNoPieTar, "lacks affirmative PIE evidence"},
		{"elf-pie-entry-in-data-load", "linux-amd64", elfPieEntryInDataTar, "does not fall within a file-backed executable PT_LOAD"},
		{"elf-exec-entry-outside-load", "linux-amd64", elfExecEntryOutsideLoadTar, "does not fall within a file-backed executable PT_LOAD"},
		{"elf-malformed-pt-dynamic", "linux-amd64", elfMalformedDynTar, "malformed ELF PT_DYNAMIC"},
		{"elf-conflicting-sht-dynamic-pie", "linux-amd64", elfConflictingShtPieTar, "contradictory ELF PT_DYNAMIC and SHT_DYNAMIC"},
		{"elf-sht-only-dynamic-pie", "linux-amd64", elfShtOnlyPieTar, "contradictory ELF SHT_DYNAMIC metadata without PT_DYNAMIC"},
		{"elf-missing-exec-bit-0644", "linux-arm64", elfNoExecBitTar, "lacks Unix execute permission"},
	}
	for _, tc := range strictCases {
		t.Run(tc.name, func(t *testing.T) {
			outDir := filepath.Join(tmp, "out-strict-"+tc.name)
			stdout.Reset()
			stderr.Reset()
			err := run([]string{
				"package",
				"--target", tc.target,
				"--version", "0.8.0",
				"--input", tc.input,
				"--out-dir", outDir,
				"--base-url", "https://example.com/v0.8.0",
				"--changelog", "",
				"--private-key-file", keyFile,
			}, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%s: err = %v, want substring %q", tc.name, err, tc.wantErr)
			}
			if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
				t.Fatalf("%s: rejected binary must not create outDir", tc.name)
			}
		})
	}
}

func TestPackageReleaseSafeOutDirAndAbsoluteWindowsZips(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("zip"); err != nil {
		t.Skip("zip not installed on host")
	}
	if _, err := exec.LookPath("shasum"); err != nil {
		t.Skip("shasum not installed on host")
	}

	pubB64, _, _, _ := testKeypair(t)
	tmp := t.TempDir()

	cleanEnv := func(extra ...string) []string {
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "GROVE_UPDATE_PRIVATE_KEY=") ||
				strings.HasPrefix(kv, "GROVE_UPDATE_PRIVATE_KEY_FILE=") ||
				strings.HasPrefix(kv, "UPDATE_PUBLIC_KEY=") ||
				strings.HasPrefix(kv, "OUT_DIR=") ||
				strings.HasPrefix(kv, "ALLOW_UNSIGNED_RELEASE=") {
				continue
			}
			env = append(env, kv)
		}
		return append(env, extra...)
	}

	// 1. Pre-existing sentinel in custom OUT_DIR survives untouched (refused immediately!).
	t.Run("refuses-non-empty-custom-out-dir", func(t *testing.T) {
		outDir := filepath.Join(tmp, "existing-out")
		sentinel := filepath.Join(outDir, "sentinel.txt")
		writeTestFile(t, sentinel, []byte("DO-NOT-DELETE"), 0o644)

		cmd := exec.Command("sh", filepath.Join(root, "scripts", "package-release.sh"))
		cmd.Dir = root
		cmd.Env = cleanEnv(
			"VERSION=0.8.0",
			"OUT_DIR="+outDir,
			"UPDATE_PUBLIC_KEY="+pubB64,
			"INCLUDE_VSCODE=0",
			"BUNDLE_GIT=0",
		)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "refusing to overwrite non-empty OUT_DIR") {
			t.Fatalf("expected non-empty OUT_DIR refusal, err=%v out:\n%s", err, string(out))
		}
		got, readErr := os.ReadFile(sentinel)
		if readErr != nil || string(got) != "DO-NOT-DELETE" {
			t.Fatalf("sentinel in OUT_DIR was modified or deleted: got=%q err=%v", string(got), readErr)
		}
	})

	copyRepoFile := func(t *testing.T, dstRoot, rel string, mode os.FileMode) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		writeTestFile(t, filepath.Join(dstRoot, rel), raw, mode)
	}

	// 2. Failing first Go command against an isolated default dist/release-v... destination
	//    reaches the Go stub and leaves pre-existing sentinel in dist/release-v... untouched.
	t.Run("failed-first-go-command-preserves-sentinel", func(t *testing.T) {
		failBin := filepath.Join(tmp, "fail-bin")
		writeTestFile(t, filepath.Join(failBin, "go"), []byte("#!/bin/sh\necho 'simulated go failure' >&2\nexit 1\n"), 0o755)

		isoRepo := filepath.Join(tmp, "iso-repo-fail-go")
		copyRepoFile(t, isoRepo, "Makefile", 0o644)
		copyRepoFile(t, isoRepo, filepath.Join("scripts", "package-release.sh"), 0o755)

		sentinel := filepath.Join(isoRepo, "dist", "release-v0.8.0", "keep-me.txt")
		writeTestFile(t, sentinel, []byte("STILL-HERE"), 0o644)

		cmd := exec.Command("sh", filepath.Join(isoRepo, "scripts", "package-release.sh"))
		cmd.Dir = isoRepo
		cmd.Env = cleanEnv(
			"PATH="+failBin+":"+os.Getenv("PATH"),
			"VERSION=0.8.0",
			"UPDATE_PUBLIC_KEY="+pubB64,
			"INCLUDE_VSCODE=0",
			"BUNDLE_GIT=0",
		)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected failure, got success:\n%s", string(out))
		}
		if !strings.Contains(string(out), "simulated go failure") {
			t.Fatalf("expected Go stub diagnostic in output (not early guard), got:\n%s", string(out))
		}
		got, readErr := os.ReadFile(sentinel)
		if readErr != nil || string(got) != "STILL-HERE" {
			t.Fatalf("sentinel in default dist/release-v0.8.0 lost on failed build: got=%q err=%v", string(got), readErr)
		}
	})

	// 3. Missing or malformed UPDATE_PUBLIC_KEY fails closed before touching OUT_DIR.
	for _, tc := range []struct {
		name, pub, wantErr string
	}{
		{"missing-pubkey", "", "UPDATE_PUBLIC_KEY is required"},
		{"malformed-pubkey", "not-a-valid-key", "invalid UPDATE_PUBLIC_KEY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outDir := filepath.Join(tmp, "out-"+tc.name)
			cmd := exec.Command("sh", filepath.Join(root, "scripts", "package-release.sh"))
			cmd.Dir = root
			cmd.Env = cleanEnv("VERSION=0.8.0", "OUT_DIR="+outDir, "UPDATE_PUBLIC_KEY="+tc.pub)
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.wantErr) {
				t.Fatalf("%s: err=%v out:\n%s", tc.name, err, string(out))
			}
			if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
				t.Fatalf("%s: must not create OUT_DIR", tc.name)
			}
		})
	}

	// 4. Full scripts/package-release.sh run with an ABSOLUTE OUT_DIR produces valid
	//    Windows .zip files, BUILD_PROVENANCE.json (including --provenance-out),
	//    and injects BuildMode=release into Go builds.
	t.Run("absolute-out-dir-windows-zips-and-provenance", func(t *testing.T) {
		realArchiver := filepath.Join(tmp, "real-grove-release")
		buildCmd := exec.Command("go", "build", "-o", realArchiver, "./cmd/grove-release")
		buildCmd.Dir = root
		if out, err := buildCmd.CombinedOutput(); err != nil {
			t.Fatalf("build grove-release: %v\n%s", err, string(out))
		}

		fixtureDir := filepath.Join(tmp, "bin-fixtures")
		writeTestFile(t, filepath.Join(fixtureDir, "darwin-arm64"), makeFakeMachO(macho.CpuArm64, 512, 1), 0o755)
		writeTestFile(t, filepath.Join(fixtureDir, "darwin-amd64"), makeFakeMachO(macho.CpuAmd64, 512, 2), 0o755)
		writeTestFile(t, filepath.Join(fixtureDir, "windows-amd64"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 512, 3), 0o755)
		writeTestFile(t, filepath.Join(fixtureDir, "windows-arm64"), makeFakePE(pe.IMAGE_FILE_MACHINE_ARM64, 512, 4), 0o755)
		writeTestFile(t, filepath.Join(fixtureDir, "linux-amd64"), makeFakeELF(elf.EM_X86_64, 512, 5), 0o755)
		writeTestFile(t, filepath.Join(fixtureDir, "linux-arm64"), makeFakeELF(elf.EM_AARCH64, 512, 6), 0o755)

		stubBin := filepath.Join(tmp, "stub-bin")
		goLog := filepath.Join(tmp, "go-invocations.log")
		// Stub `go` copies our prebuilt real grove-release for ./cmd/grove-release, and copies
		// real minimal Mach-O/PE/ELF headers for ./cmd/grove and ./cmd/grove-gui while logging ldflags.
		stubGo := fmt.Sprintf(`#!/bin/sh
set -eu
printf '%%s\n' "$*" >> %q
out=""
pkg=""
while [ "$#" -gt 0 ]; do
    case "$1" in
        -o) out="$2"; shift 2 ;;
        *) pkg="$1"; shift ;;
    esac
done
mkdir -p "$(dirname "$out")"
if [ "$pkg" = "./cmd/grove-release" ]; then
    cp %q "$out"
    chmod 755 "$out"
    exit 0
fi
cp %q/"${GOOS}-${GOARCH}" "$out"
chmod 755 "$out"
`, goLog, realArchiver, fixtureDir)
		writeTestFile(t, filepath.Join(stubBin, "go"), []byte(stubGo), 0o755)
		writeTestFile(t, filepath.Join(stubBin, "codesign"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
		writeTestFile(t, filepath.Join(stubBin, "ditto"), []byte("#!/bin/sh\ncp -R \"$1\" \"$2\"\n"), 0o755)
		writeTestFile(t, filepath.Join(stubBin, "hdiutil"), []byte("#!/bin/sh\nwhile [ \"$#\" -gt 1 ]; do shift; done\nprintf 'FAKE-DMG' > \"$1\"\n"), 0o755)

		// Run in an isolated repo copy with Grove.icns explicitly newer than Grove.svg so
		// Ubuntu CI never triggers macOS scripts/build-icon.sh due to git checkout mtimes.
		isoRepo := filepath.Join(tmp, "iso-repo-pack")
		copyRepoFile(t, isoRepo, "Makefile", 0o644)
		copyRepoFile(t, isoRepo, "LICENSE", 0o644)
		copyRepoFile(t, isoRepo, "README.md", 0o644)
		copyRepoFile(t, isoRepo, filepath.Join("scripts", "package-release.sh"), 0o755)
		copyRepoFile(t, isoRepo, filepath.Join("scripts", "package-app.sh"), 0o755)
		copyRepoFile(t, isoRepo, filepath.Join("scripts", "package-dmg.sh"), 0o755)
		copyRepoFile(t, isoRepo, filepath.Join("assets", "icon", "Grove.svg"), 0o644)
		copyRepoFile(t, isoRepo, filepath.Join("assets", "icon", "Grove.icns"), 0o644)
		now := time.Now()
		if err := os.Chtimes(filepath.Join(isoRepo, "assets", "icon", "Grove.svg"), now.Add(-10*time.Second), now.Add(-10*time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(isoRepo, "assets", "icon", "Grove.icns"), now, now); err != nil {
			t.Fatal(err)
		}

		absOutDir := filepath.Join(tmp, "abs-release-out")
		extProv := filepath.Join(tmp, "external-provenance", "BUILD_PROVENANCE.json")
		cmd := exec.Command("sh", filepath.Join(isoRepo, "scripts", "package-release.sh"), "--provenance-out", extProv)
		cmd.Dir = isoRepo
		cmd.Env = cleanEnv(
			"PATH="+stubBin+":"+os.Getenv("PATH"),
			"VERSION=0.8.0",
			"OUT_DIR="+absOutDir,
			"UPDATE_PUBLIC_KEY="+pubB64,
			"INCLUDE_VSCODE=0",
			"BUNDLE_GIT=0",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("package-release.sh with absolute OUT_DIR failed: %v\n%s", err, string(out))
		}

		// Verify BuildMode=release was injected into Go builds.
		logBytes, err := os.ReadFile(goLog)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(logBytes), "-X grove/internal/buildinfo.BuildMode=release") {
			t.Fatalf("package-release.sh did not pass BuildMode=release:\n%s", string(logBytes))
		}

		// Verify all 4 Windows ZIPs exist in absOutDir and are valid ZIP archives with expected files.
		for _, tc := range []struct {
			zipName  string
			wantFile string
		}{
			{"Grove-v0.8.0-windows-amd64.zip", "Grove-v0.8.0-windows-amd64/grove-gui.exe"},
			{"grove-cli-v0.8.0-windows-amd64.zip", "grove.exe"},
			{"Grove-v0.8.0-windows-arm64.zip", "Grove-v0.8.0-windows-arm64/grove-gui.exe"},
			{"grove-cli-v0.8.0-windows-arm64.zip", "grove.exe"},
		} {
			zr, err := zip.OpenReader(filepath.Join(absOutDir, tc.zipName))
			if err != nil {
				t.Fatalf("open %s: %v", tc.zipName, err)
			}
			found := false
			for _, f := range zr.File {
				if f.Name == tc.wantFile {
					found = true
					break
				}
			}
			zr.Close()
			if !found {
				t.Fatalf("%s missing expected entry %q", tc.zipName, tc.wantFile)
			}
		}

		// Verify BUILD_PROVENANCE.json in absOutDir and --provenance-out match and verify cleanly.
		provInOut := filepath.Join(absOutDir, "BUILD_PROVENANCE.json")
		inOutBytes, err := os.ReadFile(provInOut)
		if err != nil {
			t.Fatal(err)
		}
		extBytes, err := os.ReadFile(extProv)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(inOutBytes, extBytes) {
			t.Fatalf("--provenance-out differs from OUT_DIR/BUILD_PROVENANCE.json")
		}
		provSum := sha256.Sum256(extBytes)
		wantProvLine := "PROVENANCE_SHA256=" + hex.EncodeToString(provSum[:])
		if !strings.Contains(string(out), wantProvLine) {
			t.Fatalf("package-release.sh output missing %q:\n%s", wantProvLine, string(out))
		}
		gotPub, err := verifyBuildProvenance(extProv, "0.8.0", pubB64, absOutDir, []string{
			"grove-update-v0.8.0-darwin-arm64.tar.gz",
			"grove-update-v0.8.0-darwin-amd64.tar.gz",
			"grove-update-v0.8.0-windows-amd64.tar.gz",
			"grove-update-v0.8.0-windows-arm64.tar.gz",
			"grove-cli-v0.8.0-linux-amd64.tar.gz",
			"grove-cli-v0.8.0-linux-arm64.tar.gz",
		})
		if err != nil || gotPub != pubB64 {
			t.Fatalf("verifyBuildProvenance failed: gotPub=%q err=%v", gotPub, err)
		}
	})
}

func TestSignReleaseSubcommandOutsideBuildCheckout(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	pubB64, privB64, pub, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)

	// Build a trusted external grove-release binary into a separate temp dir.
	trustedDir := t.TempDir()
	trustedSignerBin := filepath.Join(trustedDir, "grove-release")
	buildCmd := exec.Command("go", "build", "-trimpath", "-o", trustedSignerBin, "./cmd/grove-release")
	buildCmd.Dir = root
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build trusted grove-release: %v\n%s", err, string(out))
	}

	// Simulate an untrusted build checkout with a trap scripts/sign-release.sh marker wrapper.
	buildCheckout := t.TempDir()
	markerSentinel := filepath.Join(buildCheckout, "WRAPPER_EXECUTED_SENTINEL")
	markerScript := fmt.Sprintf("#!/bin/sh\necho EXECUTED > %q\nexit 99\n", markerSentinel)
	writeTestFile(t, filepath.Join(buildCheckout, "scripts", "sign-release.sh"), []byte(markerScript), 0o755)

	releaseDir := filepath.Join(buildCheckout, "dist", "release-v0.8.0")
	stageTmp := t.TempDir()
	macArmApp := filepath.Join(stageTmp, "arm64", "Grove.app")
	writeTestFile(t, filepath.Join(macArmApp, "Contents", "MacOS", "Grove"), makeFakeMachO(macho.CpuArm64, 4096, 1), 0o755)
	macAmdApp := filepath.Join(stageTmp, "amd64", "Grove.app")
	writeTestFile(t, filepath.Join(macAmdApp, "Contents", "MacOS", "Grove"), makeFakeMachO(macho.CpuAmd64, 4096, 2), 0o755)
	winAmdDir := filepath.Join(stageTmp, "win-amd64")
	writeTestFile(t, filepath.Join(winAmdDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 4096, 3), 0o755)
	winArmDir := filepath.Join(stageTmp, "win-arm64")
	writeTestFile(t, filepath.Join(winArmDir, "grove-gui.exe"), makeFakePE(pe.IMAGE_FILE_MACHINE_ARM64, 4096, 4), 0o755)

	var stdout, stderr bytes.Buffer
	for _, item := range []struct{ target, dir string }{
		{"darwin-arm64", macArmApp},
		{"darwin-amd64", macAmdApp},
		{"windows-amd64", winAmdDir},
		{"windows-arm64", winArmDir},
	} {
		if err := run([]string{"archive", "--target", item.target, "--version", "0.8.0", "--input", item.dir, "--out-dir", releaseDir}, &stdout, &stderr); err != nil {
			t.Fatalf("archive %s: %v", item.target, err)
		}
	}
	for _, arch := range []string{"amd64", "arm64"} {
		makeLinuxCLIArchiveForArch(t, filepath.Join(releaseDir, "grove-cli-v0.8.0-linux-"+arch+".tar.gz"), arch, true)
	}

	artifacts := []string{
		"grove-update-v0.8.0-darwin-arm64.tar.gz",
		"grove-update-v0.8.0-darwin-amd64.tar.gz",
		"grove-update-v0.8.0-windows-amd64.tar.gz",
		"grove-update-v0.8.0-windows-arm64.tar.gz",
		"grove-cli-v0.8.0-linux-amd64.tar.gz",
		"grove-cli-v0.8.0-linux-arm64.tar.gz",
	}
	provPath := filepath.Join(trustedDir, "BUILD_PROVENANCE.json")
	if err := writeBuildProvenance(provPath, "0.8.0", pubB64, releaseDir, artifacts); err != nil {
		t.Fatalf("writeBuildProvenance: %v", err)
	}
	provBytes, err := os.ReadFile(provPath)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(releaseDir, "BUILD_PROVENANCE.json"), provBytes, 0o644)
	provSum := sha256.Sum256(provBytes)
	provSHA256 := hex.EncodeToString(provSum[:])

	// (a) Run external trusted grove-release sign-release against <build-checkout>/dist/release-v0.8.0
	//     with explicit offline --deltas 0.
	signCmd := exec.Command(trustedSignerBin,
		"sign-release",
		"--out-dir", releaseDir,
		"--provenance", provPath,
		"--provenance-sha256", provSHA256,
		"--deltas", "0",
		"--private-key-file", keyFile,
	)
	signCmd.Dir = trustedDir
	if out, err := signCmd.CombinedOutput(); err != nil {
		t.Fatalf("trusted grove-release sign-release failed: %v\n%s", err, string(out))
	}

	// Verify all 6 targets produced valid signed manifests + detached .sig files and SHA256SUMS.txt.
	allTargets := []string{"darwin-arm64", "darwin-amd64", "windows-amd64", "windows-arm64", "linux-amd64", "linux-arm64"}
	for _, target := range allTargets {
		mRaw, err := os.ReadFile(filepath.Join(releaseDir, updater.ManifestName(target)))
		if err != nil {
			t.Fatalf("missing manifest for %s: %v", target, err)
		}
		sRaw, err := os.ReadFile(filepath.Join(releaseDir, updater.ManifestSignatureName(target)))
		if err != nil {
			t.Fatalf("missing .sig for %s: %v", target, err)
		}
		if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, target, mRaw, string(sRaw)); err != nil {
			t.Fatalf("manifest sig verify %s failed: %v", target, err)
		}
	}
	sumsBytes, err := os.ReadFile(filepath.Join(releaseDir, "SHA256SUMS.txt"))
	if err != nil {
		t.Fatalf("missing SHA256SUMS.txt: %v", err)
	}
	for _, wantName := range []string{"update-darwin-arm64.json.sig", "update-windows-amd64.json.sig", "update-linux-arm64.json.sig"} {
		if !strings.Contains(string(sumsBytes), wantName) {
			t.Fatalf("SHA256SUMS.txt missing %q:\n%s", wantName, string(sumsBytes))
		}
	}

	// (b) The build-checkout marker wrapper MUST NEVER have executed.
	if _, statErr := os.Stat(markerSentinel); !os.IsNotExist(statErr) {
		t.Fatalf("build-checkout marker wrapper was executed (sentinel exists at %s)", markerSentinel)
	}

	// (c) Mutating BOTH an archive AND the adjacent BUILD_PROVENANCE.json still fails closed via --provenance-sha256
	//     BEFORE opening --private-key-file, producing zero manifests or signatures.
	jointDir := filepath.Join(t.TempDir(), "joint-tampered")
	for _, name := range artifacts {
		data, err := os.ReadFile(filepath.Join(releaseDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if name == "grove-cli-v0.8.0-linux-arm64.tar.gz" {
			data[len(data)-1] ^= 0xff
		}
		writeTestFile(t, filepath.Join(jointDir, name), data, 0o644)
	}
	if err := writeBuildProvenance(filepath.Join(jointDir, "BUILD_PROVENANCE.json"), "0.8.0", pubB64, jointDir, artifacts); err != nil {
		t.Fatal(err)
	}
	nonexistentKey := filepath.Join(trustedDir, "DO-NOT-OPEN.key")
	jointCmd := exec.Command(trustedSignerBin,
		"sign-release",
		"--out-dir", jointDir,
		"--provenance-sha256", provSHA256,
		"--private-key-file", nonexistentKey,
	)
	jointCmd.Dir = trustedDir
	jointOut, jointErr := jointCmd.CombinedOutput()
	if jointErr == nil || !strings.Contains(string(jointOut), "BUILD_PROVENANCE.json SHA-256 mismatch") {
		t.Fatalf("expected BUILD_PROVENANCE.json SHA-256 mismatch, err=%v out:\n%s", jointErr, string(jointOut))
	}
	if strings.Contains(string(jointOut), "DO-NOT-OPEN.key") {
		t.Fatalf("sign-release opened private key before authenticating provenance:\n%s", string(jointOut))
	}
	entries, err := os.ReadDir(jointDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sig") || strings.HasPrefix(e.Name(), "update-") {
			t.Fatalf("joint tampering emitted %s", e.Name())
		}
	}

	// (d) Makefile contains no build-checkout sign-release wrapper invocation or PRIVATE_KEY_FILE.
	makefileBytes, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	makefile := string(makefileBytes)
	for _, forbidden := range []string{"sign-release:", "./scripts/sign-release.sh", "PRIVATE_KEY_FILE"} {
		if strings.Contains(makefile, forbidden) {
			t.Fatalf("Makefile must not contain %q", forbidden)
		}
	}
}

func TestSignReleaseProductionChangelogAndPrevManifestDeltas(t *testing.T) {
	pubB64, privB64, pub, _ := testKeypair(t)
	keyFile := writeTestKeyFile(t, privB64)
	tmp := t.TempDir()

	trustedChangelog := filepath.Join(tmp, "trusted", "CHANGELOG.md")
	writeTestFile(t, trustedChangelog, []byte("## 0.8.0\n\n- Production changelog note for v0.8.0.\n\n## 0.7.0\n\n- Initial signed release v0.7.0.\n"), 0o644)

	releaseRoot := filepath.Join(tmp, "releases")
	var reqMu sync.Mutex
	requestedPaths := make(map[string]int)
	fileServer := http.FileServer(http.Dir(releaseRoot))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqMu.Lock()
		requestedPaths[r.URL.Path]++
		reqMu.Unlock()
		fileServer.ServeHTTP(w, r)
	}))
	defer srv.Close()
	client := tlsUpdaterClient(srv)

	// Shared large baseline binaries per target so v0.7.0 -> v0.8.0 deltas stay compact and emitted.
	baseBins := map[string][]byte{
		"darwin-arm64":  makeFakeMachO(macho.CpuArm64, 128<<10, 11),
		"darwin-amd64":  makeFakeMachO(macho.CpuAmd64, 128<<10, 12),
		"windows-amd64": makeFakePE(pe.IMAGE_FILE_MACHINE_AMD64, 128<<10, 13),
		"windows-arm64": makeFakePE(pe.IMAGE_FILE_MACHINE_ARM64, 128<<10, 14),
	}
	sharedGit := makeFakeBinary(96<<10, 55)

	stageReleaseVersion := func(ver string, patchTag string) (string, string, string) {
		outDir := filepath.Join(releaseRoot, "v"+ver)
		stageDir := filepath.Join(tmp, "stage-"+ver)
		var stdout, stderr bytes.Buffer
		for _, target := range desktopReleaseTargets {
			bin := append([]byte(nil), baseBins[target]...)
			if patchTag != "" {
				copy(bin[8192:], []byte(patchTag))
			}
			var inDir string
			if strings.HasPrefix(target, "darwin-") {
				inDir = filepath.Join(stageDir, target, "Grove.app")
				writeTestFile(t, filepath.Join(inDir, "Contents", "MacOS", "Grove"), bin, 0o755)
				writeTestFile(t, filepath.Join(inDir, "Contents", "Resources", "git"), sharedGit, 0o755)
			} else {
				inDir = filepath.Join(stageDir, target)
				writeTestFile(t, filepath.Join(inDir, "grove-gui.exe"), bin, 0o755)
				writeTestFile(t, filepath.Join(inDir, "git.bin"), sharedGit, 0o755)
			}
			if err := run([]string{"archive", "--target", target, "--version", ver, "--input", inDir, "--out-dir", outDir}, &stdout, &stderr); err != nil {
				t.Fatalf("archive %s v%s: %v", target, ver, err)
			}
		}
		for _, arch := range []string{"amd64", "arm64"} {
			makeLinuxCLIArchiveForArch(t, filepath.Join(outDir, "grove-cli-v"+ver+"-linux-"+arch+".tar.gz"), arch, true)
		}
		artifacts := []string{
			desktopArchiveName(ver, "darwin-arm64"),
			desktopArchiveName(ver, "darwin-amd64"),
			desktopArchiveName(ver, "windows-amd64"),
			desktopArchiveName(ver, "windows-arm64"),
			fmt.Sprintf("grove-cli-v%s-linux-amd64.tar.gz", ver),
			fmt.Sprintf("grove-cli-v%s-linux-arm64.tar.gz", ver),
		}
		provPath := filepath.Join(outDir, "BUILD_PROVENANCE.json")
		if err := writeBuildProvenance(provPath, ver, pubB64, outDir, artifacts); err != nil {
			t.Fatalf("writeBuildProvenance v%s: %v", ver, err)
		}
		provBytes, err := os.ReadFile(provPath)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(provBytes)
		return outDir, provPath, hex.EncodeToString(sum[:])
	}

	// Sign v0.7.0 baseline (explicit --deltas 0, with trusted changelog).
	outV7, provV7, provV7SHA := stageReleaseVersion("0.7.0", "")
	var stdout, stderr bytes.Buffer
	if err := executeSignRelease(signReleaseOptions{
		OutDir:           outV7,
		Provenance:       provV7,
		ProvenanceSHA256: provV7SHA,
		PrivateKeyFile:   keyFile,
		BaseURL:          srv.URL + "/v0.7.0",
		Changelog:        trustedChangelog,
		Deltas:           0,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("sign-release v0.7.0 failed: %v\nstderr: %s", err, stderr.String())
	}

	// Sign v0.8.0 with production-style --changelog and --prev-manifest-base pointing to the TLS v0.7.0 feed.
	outV8, provV8, provV8SHA := stageReleaseVersion("0.8.0", "GROVE-0.8.0-DELTA-PATCH")
	stdout.Reset()
	stderr.Reset()
	if err := executeSignRelease(signReleaseOptions{
		OutDir:           outV8,
		Provenance:       provV8,
		ProvenanceSHA256: provV8SHA,
		PrivateKeyFile:   keyFile,
		BaseURL:          srv.URL + "/v0.8.0",
		Changelog:        trustedChangelog,
		PrevManifestBase: srv.URL + "/v0.7.0",
		Deltas:           defaultDeltas,
		httpClient:       client,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("sign-release v0.8.0 failed: %v\nstderr: %s", err, stderr.String())
	}

	sumsBytes, err := os.ReadFile(filepath.Join(outV8, "SHA256SUMS.txt"))
	if err != nil {
		t.Fatalf("missing v0.8.0 SHA256SUMS.txt: %v", err)
	}
	sums := string(sumsBytes)

	// 1. All 6 signed manifests verify and include the trusted CHANGELOG.md release notes.
	allTargets := append(append([]string(nil), desktopReleaseTargets...), linuxReleaseTargets...)
	for _, target := range allTargets {
		mRaw, err := os.ReadFile(filepath.Join(outV8, updater.ManifestName(target)))
		if err != nil {
			t.Fatalf("missing manifest for %s: %v", target, err)
		}
		sRaw, err := os.ReadFile(filepath.Join(outV8, updater.ManifestSignatureName(target)))
		if err != nil {
			t.Fatalf("missing .sig for %s: %v", target, err)
		}
		if err := updater.VerifyManifestBytes(pub, buildinfo.AppIdentifier, target, mRaw, string(sRaw)); err != nil {
			t.Fatalf("VerifyManifestBytes %s: %v", target, err)
		}
		var m updater.Manifest
		if err := json.Unmarshal(mRaw, &m); err != nil {
			t.Fatalf("unmarshal manifest %s: %v", target, err)
		}
		if !strings.Contains(m.Notes, "Production changelog note for v0.8.0.") {
			t.Fatalf("%s manifest Notes = %q, want trusted v0.8.0 changelog note", target, m.Notes)
		}
		if slices.Contains(desktopReleaseTargets, target) {
			if len(m.Deltas) != 1 || m.Deltas[0].From != "0.7.0" {
				t.Fatalf("%s manifest Deltas = %+v, want 1 delta from 0.7.0", target, m.Deltas)
			}
			deltaName := filepath.Base(m.Deltas[0].URL)
			deltaBytes, err := os.ReadFile(filepath.Join(outV8, deltaName))
			if err != nil {
				t.Fatalf("missing emitted delta %s for %s: %v", deltaName, target, err)
			}
			dSum := sha256.Sum256(deltaBytes)
			if err := updater.VerifyFile(pub, updater.File{App: buildinfo.AppIdentifier, Kind: "delta", Target: target, Version: "0.8.0", From: "0.7.0"}, dSum[:], m.Deltas[0].Signature2); err != nil {
				t.Fatalf("delta Signature2 verification failed for %s: %v", target, err)
			}
			if !strings.Contains(sums, deltaName) {
				t.Fatalf("SHA256SUMS.txt missing delta %q", deltaName)
			}
		}
	}

	// 2. Verify the signer requested the previous manifest feed for every desktop target.
	reqMu.Lock()
	defer reqMu.Unlock()
	for _, target := range desktopReleaseTargets {
		wantManifestPath := "/v0.7.0/" + updater.ManifestName(target)
		wantSigPath := "/v0.7.0/" + updater.ManifestSignatureName(target)
		if requestedPaths[wantManifestPath] == 0 {
			t.Fatalf("signer did not request previous manifest %q (requested: %v)", wantManifestPath, requestedPaths)
		}
		if requestedPaths[wantSigPath] == 0 {
			t.Fatalf("signer did not request previous manifest signature %q (requested: %v)", wantSigPath, requestedPaths)
		}
	}
}
