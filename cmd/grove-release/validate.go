package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"grove/internal/updater"
)

type execExpectation struct {
	entryPath string
	format    string // "macho", "pe", or "elf"
	machoCPU  macho.Cpu
	peMachine uint16
	elfMach   elf.Machine
}

func targetExecExpectation(target string) (execExpectation, error) {
	switch target {
	case "darwin-arm64":
		return execExpectation{entryPath: "Grove.app/Contents/MacOS/Grove", format: "macho", machoCPU: macho.CpuArm64}, nil
	case "darwin-amd64":
		return execExpectation{entryPath: "Grove.app/Contents/MacOS/Grove", format: "macho", machoCPU: macho.CpuAmd64}, nil
	case "windows-amd64":
		return execExpectation{entryPath: "grove-gui.exe", format: "pe", peMachine: pe.IMAGE_FILE_MACHINE_AMD64}, nil
	case "windows-arm64":
		return execExpectation{entryPath: "grove-gui.exe", format: "pe", peMachine: pe.IMAGE_FILE_MACHINE_ARM64}, nil
	case "linux-amd64":
		return execExpectation{entryPath: "grove", format: "elf", elfMach: elf.EM_X86_64}, nil
	case "linux-arm64":
		return execExpectation{entryPath: "grove", format: "elf", elfMach: elf.EM_AARCH64}, nil
	default:
		return execExpectation{}, fmt.Errorf("no executable validation rule for target %q", target)
	}
}

// validateTargetArchive verifies gzip/tar integrity, safe archive paths and
// symlinks, bundle layout, and that the required executable exists as a single
// regular file with the exact binary format and CPU architecture for target.
func validateTargetArchive(archivePath, target string) error {
	kind, ok := allowedTargets[target]
	if !ok {
		return fmt.Errorf("unsupported target %q", target)
	}
	want, err := targetExecExpectation(target)
	if err != nil {
		return err
	}

	label := "desktop archive"
	if kind == targetLinuxCLI {
		label = "linux archive"
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open %s: %w", label, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat %s: %w", label, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s %q must be a regular .tar.gz file", label, archivePath)
	}
	if info.Size() <= 0 || info.Size() > updater.MaxArchiveSize {
		return fmt.Errorf("invalid %s %q size %d", label, archivePath, info.Size())
	}

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("invalid %s %q: not a valid gzip stream: %w", label, archivePath, err)
	}
	tr := tar.NewReader(gz)

	topLevel := map[string]struct{}{}
	entryCount := 0
	execMatches := 0
	var execValidated bool
	var unpackedBytes int64

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = gz.Close()
			return fmt.Errorf("invalid %s %q: corrupt tar stream: %w", label, archivePath, err)
		}
		name := path.Clean(hdr.Name)
		if name == "." {
			if kind == targetLinuxCLI && hdr.Typeflag == tar.TypeDir {
				continue
			}
			_ = gz.Close()
			return fmt.Errorf("invalid %s %q: unsafe entry path %q", label, archivePath, hdr.Name)
		}
		if !fs.ValidPath(name) {
			_ = gz.Close()
			return fmt.Errorf("invalid %s %q: unsafe entry path %q", label, archivePath, hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
		case tar.TypeReg:
			if hdr.Size < 0 || hdr.Size > maxUnpackedSize-unpackedBytes {
				_ = gz.Close()
				return fmt.Errorf("invalid %s %q: unpacked size exceeds limit", label, archivePath)
			}
			unpackedBytes += hdr.Size
		case tar.TypeSymlink:
			resolved := path.Join(path.Dir(name), hdr.Linkname)
			if path.IsAbs(hdr.Linkname) || !fs.ValidPath(resolved) {
				_ = gz.Close()
				return fmt.Errorf("invalid %s %q: symlink %q escapes archive", label, archivePath, hdr.Name)
			}
		default:
			_ = gz.Close()
			return fmt.Errorf("invalid %s %q: unsupported entry type %q for %q", label, archivePath, hdr.Typeflag, hdr.Name)
		}

		top, _, _ := strings.Cut(name, "/")
		topLevel[top] = struct{}{}
		entryCount++

		if name == want.entryPath {
			execMatches++
			if execMatches > 1 {
				_ = gz.Close()
				return fmt.Errorf("invalid %s %q: duplicate executable entry %q", label, archivePath, want.entryPath)
			}
			if hdr.Typeflag != tar.TypeReg {
				_ = gz.Close()
				return fmt.Errorf("invalid %s %q: %q must be a regular file", label, archivePath, want.entryPath)
			}
			if (kind == targetDesktopDarwin || kind == targetLinuxCLI) && hdr.Mode&0o111 == 0 {
				_ = gz.Close()
				return fmt.Errorf("invalid %s %q for %s: executable %q lacks Unix execute permission (mode %04o)", label, archivePath, target, want.entryPath, hdr.Mode&0o7777)
			}
			if hdr.Size <= 0 {
				_ = gz.Close()
				return fmt.Errorf("invalid %s %q: executable %q is empty", label, archivePath, want.entryPath)
			}
			if err := validateExecutableStream(tr, hdr.Size, want, target); err != nil {
				_ = gz.Close()
				return fmt.Errorf("invalid %s %q for %s: %w", label, archivePath, target, err)
			}
			execValidated = true
		}
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("invalid %s %q: %w", label, archivePath, err)
	}
	if entryCount == 0 {
		return fmt.Errorf("invalid %s %q: archive is empty", label, archivePath)
	}
	if kind == targetDesktopDarwin {
		if len(topLevel) != 1 {
			return fmt.Errorf("invalid macOS desktop archive %q: expected a single top-level .app bundle", archivePath)
		}
		for top := range topLevel {
			if top != "Grove.app" {
				return fmt.Errorf("invalid macOS desktop archive %q: top-level entry %q must be Grove.app", archivePath, top)
			}
		}
	}
	if !execValidated {
		if kind == targetLinuxCLI {
			return fmt.Errorf("invalid linux archive %q: missing grove binary entry", archivePath)
		}
		return fmt.Errorf("invalid %s %q for %s: missing required executable %q", label, archivePath, target, want.entryPath)
	}
	return nil
}

func validateExecutableStream(r io.Reader, size int64, want execExpectation, target string) error {
	// Stream to a private temporary file so large binaries can be inspected with
	// ReaderAt without buffering tens of megabytes in memory.
	tmp, err := os.CreateTemp("", ".grove-exec-check-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()

	n, err := io.Copy(tmp, io.LimitReader(r, size+1))
	if err != nil {
		return fmt.Errorf("read %s: %w", want.entryPath, err)
	}
	if n != size {
		return fmt.Errorf("truncated %s: read %d of %d bytes", want.entryPath, n, size)
	}

	switch want.format {
	case "macho":
		if mf, err := macho.NewFile(tmp); err == nil {
			defer mf.Close()
			if mf.Type != macho.TypeExec {
				return fmt.Errorf("%s has Mach-O type %s, want executable (%s) for %s", want.entryPath, mf.Type, macho.TypeExec, target)
			}
			if mf.Cpu != want.machoCPU {
				return fmt.Errorf("%s has Mach-O CPU %s, want %s for %s", want.entryPath, mf.Cpu, want.machoCPU, target)
			}
			return nil
		}
		ff, err := macho.NewFatFile(tmp)
		if err != nil {
			return fmt.Errorf("%s is not a valid Mach-O binary: %w", want.entryPath, err)
		}
		defer ff.Close()
		for _, arch := range ff.Arches {
			if arch.Cpu == want.machoCPU {
				if arch.Type != macho.TypeExec {
					return fmt.Errorf("%s universal Mach-O slice %s has type %s, want executable (%s) for %s", want.entryPath, arch.Cpu, arch.Type, macho.TypeExec, target)
				}
				return nil
			}
		}
		return fmt.Errorf("%s universal Mach-O missing required executable slice %s for %s", want.entryPath, want.machoCPU, target)

	case "pe":
		var dosHdr [64]byte
		if _, err := tmp.ReadAt(dosHdr[:], 0); err != nil || dosHdr[0] != 'M' || dosHdr[1] != 'Z' {
			return fmt.Errorf("%s is not a valid PE binary: missing MZ DOS header", want.entryPath)
		}
		peOff := int64(binary.LittleEndian.Uint32(dosHdr[0x3c:0x40]))
		if peOff < 0x40 || peOff+4 > size {
			return fmt.Errorf("%s is not a valid PE binary: invalid PE header offset %d", want.entryPath, peOff)
		}
		var peSig [4]byte
		if _, err := tmp.ReadAt(peSig[:], peOff); err != nil || string(peSig[:]) != "PE\x00\x00" {
			return fmt.Errorf("%s is not a valid PE binary: missing PE signature", want.entryPath)
		}
		pf, err := pe.NewFile(tmp)
		if err != nil {
			return fmt.Errorf("%s is not a valid PE binary: %w", want.entryPath, err)
		}
		defer pf.Close()
		if pf.Machine != want.peMachine {
			return fmt.Errorf("%s has PE machine 0x%x, want 0x%x for %s", want.entryPath, pf.Machine, want.peMachine, target)
		}
		if pf.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 {
			return fmt.Errorf("%s is not a PE executable image (characteristics 0x%x) for %s", want.entryPath, pf.Characteristics, target)
		}
		if pf.Characteristics&pe.IMAGE_FILE_DLL != 0 {
			return fmt.Errorf("%s is a PE DLL, not an executable, for %s", want.entryPath, target)
		}
		opt, ok := pf.OptionalHeader.(*pe.OptionalHeader64)
		if !ok || opt == nil {
			return fmt.Errorf("%s missing PE32+ optional header for %s", want.entryPath, target)
		}
		if opt.Magic != 0x20b {
			return fmt.Errorf("%s has PE optional header magic 0x%x, want 0x20b (PE32+) for %s", want.entryPath, opt.Magic, target)
		}
		if opt.AddressOfEntryPoint == 0 {
			return fmt.Errorf("%s has zero PE AddressOfEntryPoint for %s", want.entryPath, target)
		}
		return nil

	case "elf":
		return validateELFExecutable(tmp, size, want, target)

	default:
		return fmt.Errorf("unknown executable format %q", want.format)
	}
}

func validateELFExecutable(r io.ReaderAt, size int64, want execExpectation, target string) error {
	ef, err := elf.NewFile(r)
	if err != nil {
		return fmt.Errorf("%s is not a valid ELF binary: %w", want.entryPath, err)
	}
	defer ef.Close()
	if ef.Class != elf.ELFCLASS64 {
		return fmt.Errorf("%s has ELF class %s, want %s for %s", want.entryPath, ef.Class, elf.ELFCLASS64, target)
	}
	if ef.Machine != want.elfMach {
		return fmt.Errorf("%s has ELF machine %s, want %s for %s", want.entryPath, ef.Machine, want.elfMach, target)
	}
	if ef.Entry == 0 {
		return fmt.Errorf("%s has zero ELF entry point for %s", want.entryPath, target)
	}
	if ef.Type != elf.ET_EXEC && ef.Type != elf.ET_DYN {
		return fmt.Errorf("%s has ELF type %s, want executable (%s or PIE %s) for %s", want.entryPath, ef.Type, elf.ET_EXEC, elf.ET_DYN, target)
	}

	entryMapped := false
	for _, p := range ef.Progs {
		if p.Type != elf.PT_LOAD || p.Flags&elf.PF_X == 0 || p.Filesz == 0 {
			continue
		}
		if p.Off > uint64(size) || p.Filesz > uint64(size)-p.Off {
			continue
		}
		if ef.Entry >= p.Vaddr && ef.Entry-p.Vaddr < p.Filesz {
			entryMapped = true
			break
		}
	}
	if !entryMapped {
		return fmt.Errorf("%s ELF entry point 0x%x does not fall within a file-backed executable PT_LOAD segment for %s", want.entryPath, ef.Entry, target)
	}
	if ef.Type == elf.ET_EXEC {
		return nil
	}

	// For ET_DYN, require affirmative PIE evidence (PT_DYNAMIC DF_1_PIE or valid
	// PT_INTERP) and explicitly reject DT_SONAME or contradictory/malformed
	// dynamic/interpreter metadata.
	const maxDynamicBytes = 16 << 20
	hasValidInterp := false
	hasPTDynamic := false
	ptHasSONAME := false
	ptHasDF1PIE := false

	for _, p := range ef.Progs {
		switch p.Type {
		case elf.PT_INTERP:
			if p.Filesz <= 1 || p.Filesz > 4096 || p.Off > uint64(size) || p.Filesz > uint64(size)-p.Off {
				return fmt.Errorf("%s has malformed ELF PT_INTERP segment for %s", want.entryPath, target)
			}
			buf := make([]byte, p.Filesz)
			if _, err := r.ReadAt(buf, int64(p.Off)); err != nil {
				return fmt.Errorf("%s has unreadable ELF PT_INTERP segment for %s: %w", want.entryPath, target, err)
			}
			if !isValidELFInterp(buf) {
				return fmt.Errorf("%s has invalid ELF PT_INTERP path for %s", want.entryPath, target)
			}
			hasValidInterp = true
		case elf.PT_DYNAMIC:
			if p.Filesz == 0 || p.Filesz%16 != 0 || p.Filesz > maxDynamicBytes || p.Off > uint64(size) || p.Filesz > uint64(size)-p.Off {
				return fmt.Errorf("%s has malformed ELF PT_DYNAMIC segment for %s", want.entryPath, target)
			}
			dynBuf := make([]byte, p.Filesz)
			if _, err := r.ReadAt(dynBuf, int64(p.Off)); err != nil {
				return fmt.Errorf("%s has unreadable ELF PT_DYNAMIC segment for %s: %w", want.entryPath, target, err)
			}
			soname, pie, err := parseELF64Dynamic(dynBuf, ef.ByteOrder)
			if err != nil {
				return fmt.Errorf("%s has malformed ELF PT_DYNAMIC segment for %s: %w", want.entryPath, target, err)
			}
			hasPTDynamic = true
			ptHasSONAME = ptHasSONAME || soname
			ptHasDF1PIE = ptHasDF1PIE || pie
		}
	}

	// PT_DYNAMIC is the sole authority for DF_1_PIE; cross-check every
	// SHT_DYNAMIC section and reject malformed or contradictory metadata.
	for _, ds := range ef.Sections {
		if ds.Type != elf.SHT_DYNAMIC {
			continue
		}
		if ds.Size == 0 || ds.Size%16 != 0 || ds.Size > maxDynamicBytes || ds.Offset > uint64(size) || ds.Size > uint64(size)-ds.Offset {
			return fmt.Errorf("%s has malformed ELF SHT_DYNAMIC section for %s", want.entryPath, target)
		}
		dynBuf, err := ds.Data()
		if err != nil {
			return fmt.Errorf("%s has unreadable ELF SHT_DYNAMIC section for %s: %w", want.entryPath, target, err)
		}
		shtHasSONAME, shtHasDF1PIE, err := parseELF64Dynamic(dynBuf, ef.ByteOrder)
		if err != nil {
			return fmt.Errorf("%s has malformed ELF SHT_DYNAMIC section for %s: %w", want.entryPath, target, err)
		}
		if hasPTDynamic {
			if shtHasDF1PIE != ptHasDF1PIE || shtHasSONAME != ptHasSONAME {
				return fmt.Errorf("%s has contradictory ELF PT_DYNAMIC and SHT_DYNAMIC metadata for %s", want.entryPath, target)
			}
		} else if shtHasDF1PIE || shtHasSONAME {
			return fmt.Errorf("%s has contradictory ELF SHT_DYNAMIC metadata without PT_DYNAMIC for %s", want.entryPath, target)
		}
	}

	if ptHasSONAME {
		if sonames, err := ef.DynString(elf.DT_SONAME); err == nil && len(sonames) > 0 {
			return fmt.Errorf("%s is an ELF shared library (DT_SONAME %q), not an executable for %s", want.entryPath, sonames[0], target)
		}
		return fmt.Errorf("%s is an ELF shared library (DT_SONAME present), not an executable for %s", want.entryPath, target)
	}
	if !ptHasDF1PIE && !hasValidInterp {
		return fmt.Errorf("%s ELF ET_DYN binary lacks affirmative PIE evidence (missing DF_1_PIE and PT_INTERP) for %s", want.entryPath, target)
	}
	return nil
}

func parseELF64Dynamic(data []byte, bo binary.ByteOrder) (hasSONAME, hasDF1PIE bool, err error) {
	if len(data) == 0 || len(data)%16 != 0 {
		return false, false, fmt.Errorf("invalid dynamic table length %d", len(data))
	}
	for off := 0; off < len(data); off += 16 {
		tag := elf.DynTag(bo.Uint64(data[off : off+8]))
		val := bo.Uint64(data[off+8 : off+16])
		if tag == elf.DT_NULL {
			return hasSONAME, hasDF1PIE, nil
		}
		switch tag {
		case elf.DT_SONAME:
			hasSONAME = true
		case elf.DT_FLAGS_1:
			if val&uint64(elf.DF_1_PIE) != 0 {
				hasDF1PIE = true
			}
		}
	}
	return false, false, fmt.Errorf("missing DT_NULL terminator")
}

func isValidELFInterp(buf []byte) bool {
	nul := bytes.IndexByte(buf, 0)
	if nul <= 0 {
		return false
	}
	for _, b := range buf[nul:] {
		if b != 0 {
			return false
		}
	}
	interp := buf[:nul]
	if interp[0] != '/' {
		return false
	}
	for _, b := range interp {
		if b < 0x21 || b > 0x7e {
			return false
		}
	}
	return true
}
