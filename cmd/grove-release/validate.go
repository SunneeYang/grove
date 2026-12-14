package main

import (
	"archive/tar"
	"compress/gzip"
	"debug/elf"
	"debug/macho"
	"debug/pe"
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
				return nil
			}
		}
		return fmt.Errorf("%s universal Mach-O missing required slice %s for %s", want.entryPath, want.machoCPU, target)

	case "pe":
		pf, err := pe.NewFile(tmp)
		if err != nil {
			return fmt.Errorf("%s is not a valid PE binary: %w", want.entryPath, err)
		}
		defer pf.Close()
		if pf.Machine != want.peMachine {
			return fmt.Errorf("%s has PE machine 0x%x, want 0x%x for %s", want.entryPath, pf.Machine, want.peMachine, target)
		}
		return nil

	case "elf":
		ef, err := elf.NewFile(tmp)
		if err != nil {
			return fmt.Errorf("%s is not a valid ELF binary: %w", want.entryPath, err)
		}
		defer ef.Close()
		if ef.Machine != want.elfMach {
			return fmt.Errorf("%s has ELF machine %s, want %s for %s", want.entryPath, ef.Machine, want.elfMach, target)
		}
		return nil

	default:
		return fmt.Errorf("unknown executable format %q", want.format)
	}
}
