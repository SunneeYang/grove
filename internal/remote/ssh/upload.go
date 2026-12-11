package ssh

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"grove/internal/config"
	"grove/internal/remote/rpc"
)

const (
	DefaultReleaseBaseURL = "https://github.com/SunneeYang/grove/releases/download"

	maxSumsDownloadBytes   = 1 << 20   // 1 MiB
	maxBinaryDownloadBytes = 256 << 20 // 256 MiB
)

var (
	ErrSelfCheckFailed = errors.New("uploaded remote grove binary failed self-check")
	ErrArchiveInvalid  = errors.New("invalid Linux release archive")
)

func (b *Bootstrapper) describeUploadSource(cfg config.HostConfig, arch string) string {
	ver := normalizeVersion(b.ClientVersion)
	if src := strings.TrimSpace(cfg.UploadSource); src != "" {
		return src
	}
	if cachePath, err := b.cachedBinaryPath(ver, arch); err == nil {
		if _, statErr := os.Stat(cachePath); statErr == nil {
			return cachePath
		}
	}
	return fmt.Sprintf("%s/v%s/grove-cli-v%s-linux-%s.tar.gz", strings.TrimRight(b.releaseBaseURL(), "/"), ver, ver, arch)
}

// resolveArtifact returns the verified Linux binary bytes for arch from:
// (1) local cache ~/.cache/grove/agents/v<VER>/grove-linux-<arch> (when upload_source is unset),
// (2) local offline file when upload_source is a local path, or
// (3) HTTPS download from GitHub Releases or custom HTTPS mirror with Ed25519 + SHA-256 verification.
func (b *Bootstrapper) resolveArtifact(ctx context.Context, cfg config.HostConfig, arch string) ([]byte, error) {
	if err := ValidateUploadSource(cfg.UploadSource); err != nil {
		return nil, err
	}
	ver, err := validateVersionToken(b.ClientVersion)
	if err != nil {
		return nil, err
	}
	src := strings.TrimSpace(cfg.UploadSource)

	// (1) Local cache when no explicit upload_source overrides it.
	if src == "" {
		if cachePath, err := b.cachedBinaryPath(ver, arch); err == nil {
			if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
				return data, nil
			}
		}
	}

	// (2) Local offline archive or raw binary when upload_source is a local path.
	if src != "" && !isURLSource(src) {
		localPath, err := expandLocalHome(src)
		if err != nil {
			return nil, err
		}
		raw, err := os.ReadFile(localPath)
		if err != nil {
			return nil, fmt.Errorf("read local upload_source %q: %w", localPath, err)
		}
		if len(raw) == 0 {
			return nil, fmt.Errorf("local upload_source %q is empty", localPath)
		}
		return unpackBinaryOrRaw(raw)
	}

	// (3) HTTPS download from GitHub Releases or custom HTTPS mirror with Ed25519 + SHA-256 verification.
	archiveURL, sumsURL, sigURL, archiveName, err := b.buildReleaseURLs(src, ver, arch)
	if err != nil {
		return nil, err
	}

	cacheHint := ""
	if cachePath, cacheErr := b.cachedBinaryPath(ver, arch); cacheErr == nil {
		cacheHint = fmt.Sprintf(" (for local/unreleased builds, place a Linux %s grove binary at %s or set upload_source in Edit Host)", arch, cachePath)
	}

	sumsBytes, err := b.httpsGetBytes(ctx, sumsURL, maxSumsDownloadBytes)
	if err != nil {
		return nil, fmt.Errorf("download SHA256SUMS.txt: %w%s", err, cacheHint)
	}
	sigBytes, err := b.httpsGetBytes(ctx, sigURL, maxSumsDownloadBytes)
	if err != nil {
		return nil, fmt.Errorf("download SHA256SUMS.txt.sig: %w%s", err, cacheHint)
	}
	if err := VerifyChecksumsSignature(sumsBytes, sigBytes, b.releasePublicKey()); err != nil {
		return nil, err
	}

	expectedSHA, err := LookupChecksum(sumsBytes, archiveName)
	if err != nil {
		return nil, err
	}
	archiveBytes, err := b.httpsGetBytes(ctx, archiveURL, maxBinaryDownloadBytes)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w%s", archiveName, err, cacheHint)
	}
	if err := VerifyFileSHA256(archiveBytes, expectedSHA); err != nil {
		return nil, err
	}

	binBytes, err := unpackBinaryOrRaw(archiveBytes)
	if err != nil {
		return nil, err
	}

	// Best-effort atomic cache population for future connects.
	if cachePath, err := b.cachedBinaryPath(ver, arch); err == nil {
		_ = writeFileAtomic(cachePath, binBytes, 0o700)
	}
	return binBytes, nil
}

func (b *Bootstrapper) buildReleaseURLs(customSource, ver, arch string) (archiveURL, sumsURL, sigURL, archiveName string, err error) {
	defaultArchive := fmt.Sprintf("grove-cli-v%s-linux-%s.tar.gz", ver, arch)
	if customSource == "" {
		base := strings.TrimRight(b.releaseBaseURL(), "/") + "/v" + ver
		if err := ValidateUploadSource(base); err != nil {
			return "", "", "", "", err
		}
		return base + "/" + defaultArchive, base + "/SHA256SUMS.txt", base + "/SHA256SUMS.txt.sig", defaultArchive, nil
	}

	u, err := url.Parse(customSource)
	if err != nil {
		return "", "", "", "", fmt.Errorf("%w: %v", ErrInvalidUploadSource, err)
	}
	if strings.HasSuffix(strings.ToLower(u.Path), ".tar.gz") || strings.HasSuffix(strings.ToLower(u.Path), ".tgz") {
		archiveName = path.Base(u.Path)
		dirURL := *u
		dirURL.Path = path.Dir(u.Path)
		base := strings.TrimRight(dirURL.String(), "/")
		return customSource, base + "/SHA256SUMS.txt", base + "/SHA256SUMS.txt.sig", archiveName, nil
	}
	base := strings.TrimRight(customSource, "/")
	return base + "/" + defaultArchive, base + "/SHA256SUMS.txt", base + "/SHA256SUMS.txt.sig", defaultArchive, nil
}

func (b *Bootstrapper) httpsGetBytes(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	if err := ValidateUploadSource(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	client := b.httpClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	limited := io.LimitReader(resp.Body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download from %s exceeded %d bytes", rawURL, maxBytes)
	}
	return data, nil
}

// uploadAndSelfCheck atomically uploads binBytes over SSH stdin to ~/.grove/bin/grove-v<VER>
// and verifies it via `<bin> remote-serve --protocol-info` BEFORE touching any running daemon.
func (b *Bootstrapper) uploadAndSelfCheck(ctx context.Context, target string, binBytes []byte) (string, rpc.ProtocolInfo, error) {
	if len(binBytes) == 0 {
		return "", rpc.ProtocolInfo{}, fmt.Errorf("%w: empty binary payload", ErrSelfCheckFailed)
	}
	ver, err := validateVersionToken(b.ClientVersion)
	if err != nil {
		return "", rpc.ProtocolInfo{}, err
	}
	dest := remoteBinPath(ver)
	uploadCmd := fmt.Sprintf(
		"mkdir -p ~/.grove/bin && cat > ~/.grove/bin/.grove-v%s.tmp.$$ && chmod 700 ~/.grove/bin/.grove-v%s.tmp.$$ && mv -f ~/.grove/bin/.grove-v%s.tmp.$$ ~/.grove/bin/grove-v%s",
		ver, ver, ver, ver,
	)
	args, err := sshArgs(probeSSHOpts, target, uploadCmd)
	if err != nil {
		return "", rpc.ProtocolInfo{}, err
	}
	res, err := b.runner().Run(ctx, b.sshBin(), args, bytes.NewReader(binBytes))
	if err != nil {
		return "", rpc.ProtocolInfo{}, formatSSHError("atomic upload remote binary", err, res.Stderr)
	}

	info, err := b.selfCheckRemoteBinary(ctx, target, dest)
	if err != nil {
		return "", rpc.ProtocolInfo{}, err
	}
	return dest, info, nil
}

func (b *Bootstrapper) selfCheckRemoteBinary(ctx context.Context, target, binPath string) (rpc.ProtocolInfo, error) {
	cmd := shellQuotePath(binPath) + " remote-serve --protocol-info"
	args, err := sshArgs(probeSSHOpts, target, cmd)
	if err != nil {
		return rpc.ProtocolInfo{}, err
	}
	res, err := b.runner().Run(ctx, b.sshBin(), args, nil)
	if err != nil {
		return rpc.ProtocolInfo{}, fmt.Errorf("%w: %v", ErrSelfCheckFailed, formatSSHError("protocol-info", err, res.Stderr))
	}
	info, err := parseProtocolInfoOutput(res.Stdout)
	if err != nil {
		return rpc.ProtocolInfo{}, fmt.Errorf("%w: decode protocol-info: %v", ErrSelfCheckFailed, err)
	}
	wantProto := b.clientProtocol()
	if wantProto > 0 && info.ProtocolVersion != wantProto {
		return rpc.ProtocolInfo{}, fmt.Errorf("%w: protocol version %d != expected %d", ErrSelfCheckFailed, info.ProtocolVersion, wantProto)
	}
	if info.Version == "" || CompareSemver(info.Version, b.ClientVersion) < 0 {
		return rpc.ProtocolInfo{}, fmt.Errorf("%w: reported version %q < expected %q", ErrSelfCheckFailed, info.Version, b.ClientVersion)
	}
	return info, nil
}

func unpackBinaryOrRaw(raw []byte) ([]byte, error) {
	// Gzip magic header (0x1f, 0x8b) indicates a .tar.gz release archive.
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		return extractGroveFromTarGz(raw)
	}
	return raw, nil
}

func extractGroveFromTarGz(archive []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("%w: open gzip: %v", ErrArchiveInvalid, err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: read tar: %v", ErrArchiveInvalid, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if path.Base(hdr.Name) != "grove" {
			continue
		}
		limited := io.LimitReader(tr, maxBinaryDownloadBytes+1)
		data, err := io.ReadAll(limited)
		if err != nil {
			return nil, fmt.Errorf("%w: extract grove: %v", ErrArchiveInvalid, err)
		}
		if int64(len(data)) > maxBinaryDownloadBytes {
			return nil, fmt.Errorf("%w: grove binary exceeds limit", ErrArchiveInvalid)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("%w: grove binary is empty", ErrArchiveInvalid)
		}
		return data, nil
	}
	return nil, fmt.Errorf("%w: grove binary not found in archive", ErrArchiveInvalid)
}

func (b *Bootstrapper) cachedBinaryPath(ver, arch string) (string, error) {
	base := b.CacheDir
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".cache", "grove", "agents")
	}
	return filepath.Join(base, "v"+ver, "grove-linux-"+arch), nil
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".grove-agent-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, dst)
}

func expandLocalHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, "~"+string(filepath.Separator)) {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return home + filepath.FromSlash(p[1:]), nil
}

func defaultSecureHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("%w: redirect downgraded to %s", ErrInsecureUploadSource, req.URL.Scheme)
			}
			return nil
		},
	}
}
