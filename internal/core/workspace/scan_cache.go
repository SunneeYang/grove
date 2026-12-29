package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

const (
	sharedScanCacheVersion = 1
	sharedScanCacheTTL     = 5 * time.Second
	sharedScanLockWaitMax  = 15 * time.Second
)

var serviceInstanceSeq atomic.Uint64

func nextServiceInstanceID() string {
	return fmt.Sprintf("%d-%d", os.Getpid(), serviceInstanceSeq.Add(1))
}

type sharedScanCacheCtxKey struct{}
type sameInstanceReuseSinceCtxKey struct{}
type sameInstanceReuseWindowCtxKey struct{}
type sharedScanReuseWindowCtxKey struct{}

// WithSharedScanCache opts a background workspace scan or refresh into
// in-process singleflight and cross-process fresh scan cache reuse.
func WithSharedScanCache(ctx context.Context) context.Context {
	if ctx == nil {
		return context.WithValue(context.Background(), sharedScanCacheCtxKey{}, true)
	}
	if UsesSharedScanCache(ctx) {
		return ctx
	}
	return context.WithValue(ctx, sharedScanCacheCtxKey{}, true)
}

// UsesSharedScanCache reports whether ctx opted into shared scan cache reuse.
func UsesSharedScanCache(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	ok, _ := ctx.Value(sharedScanCacheCtxKey{}).(bool)
	return ok
}

// WithSameInstanceReuseSince allows a shared-cache scan to reuse a completed
// result published by the same Service instance whose FinishedAt is at or
// after since (still bounded by the cache TTL and metadata stamp).
func WithSameInstanceReuseSince(ctx context.Context, since time.Time) context.Context {
	if since.IsZero() {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sameInstanceReuseSinceCtxKey{}, since.UTC())
}

// WithSameInstanceReuseWindow allows a shared-cache scan to reuse a completed
// result published by the same Service instance within maxAge of now (clamped
// to the cache TTL), while cross-instance reuse keeps the full cache TTL.
func WithSameInstanceReuseWindow(ctx context.Context, maxAge time.Duration) context.Context {
	if maxAge <= 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sameInstanceReuseWindowCtxKey{}, maxAge)
}

// WithSharedScanReuseWindow caps both cross-instance and same-instance
// completed-result reuse to maxAge (clamped to the cache TTL).
func WithSharedScanReuseWindow(ctx context.Context, maxAge time.Duration) context.Context {
	if maxAge <= 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sharedScanReuseWindowCtxKey{}, maxAge)
}

type inFlightScan struct {
	done         chan struct{}
	repo         model.RepoSummary
	err          error
	stampDrifted bool
}

type sharedScanEntry struct {
	Version    int               `json:"version"`
	InstanceID string            `json:"instance_id"`
	RepoPath   string            `json:"repo_path"`
	Stamp      string            `json:"stamp"`
	StartedAt  time.Time         `json:"started_at"`
	FinishedAt time.Time         `json:"finished_at"`
	Repo       model.RepoSummary `json:"repo"`
}

func (s *Service) scanCacheDir() string {
	if s.scanCacheDirOverride != "" {
		return s.scanCacheDirOverride
	}
	base, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	return filepath.Join(base, "grove", "scan-cache")
}

func (s *Service) scanCacheTTL() time.Duration {
	if s.scanCacheTTLOverride > 0 {
		return s.scanCacheTTLOverride
	}
	return sharedScanCacheTTL
}

func (s *Service) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

func (s *Service) scanWithCache(ctx context.Context, loc RepoLocation) (model.RepoSummary, error) {
	if !UsesSharedScanCache(ctx) {
		return s.scanFreshAndPublish(ctx, loc)
	}
	retriedDrifted := false
	for {
		s.inFlightMu.Lock()
		if existing, ok := s.inFlight[loc.Path]; ok {
			s.inFlightMu.Unlock()
			select {
			case <-existing.done:
				if existing.err == nil {
					if existing.stampDrifted && !retriedDrifted && ctx.Err() == nil {
						retriedDrifted = true
						continue
					}
					return applyLocation(existing.repo, loc), nil
				}
				// If the leader was cancelled while our context is still active, retry.
				if ctx.Err() == nil && isContextCancelErr(existing.err) {
					continue
				}
				return applyLocation(existing.repo, loc), existing.err
			case <-ctx.Done():
				return model.RepoSummary{}, ctx.Err()
			}
		}
		call := &inFlightScan{done: make(chan struct{})}
		s.inFlight[loc.Path] = call
		s.inFlightMu.Unlock()

		repo, drifted, err := s.scanSharedLocked(ctx, loc)
		call.repo, call.stampDrifted, call.err = repo, drifted, err

		s.inFlightMu.Lock()
		if s.inFlight[loc.Path] == call {
			delete(s.inFlight, loc.Path)
		}
		s.inFlightMu.Unlock()
		close(call.done)
		return repo, err
	}
}

func isContextCancelErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (s *Service) scanFreshAndPublish(ctx context.Context, loc RepoLocation) (model.RepoSummary, error) {
	stampBefore := gitMetadataStamp(loc.Path)
	startedAt := s.now()
	repo, err := s.scan(ctx, loc)
	if err == nil && stampBefore != "" && gitMetadataStamp(loc.Path) == stampBefore {
		s.writeSharedScan(loc.Path, stampBefore, startedAt, s.now(), repo)
	}
	return repo, err
}

func (s *Service) scanSharedLocked(ctx context.Context, loc RepoLocation) (model.RepoSummary, bool, error) {
	cacheDir := s.scanCacheDir()
	stamp := gitMetadataStamp(loc.Path)
	if cacheDir == "" || stamp == "" {
		repo, err := s.scan(ctx, loc)
		return repo, false, err
	}

	jsonPath, lockPath := sharedScanPaths(cacheDir, loc.Path)
	ttl := s.scanCacheTTL()
	if repo, ok := s.tryReadSharedScan(ctx, jsonPath, loc, stamp, ttl, time.Time{}); ok {
		return repo, false, nil
	}

	waitStarted := s.now()
	unlock, locked := acquireScanLock(ctx, lockPath, sharedScanLockWaitMax)
	if locked {
		defer unlock()
	}
	if ctx.Err() != nil {
		return model.RepoSummary{}, false, ctx.Err()
	}

	// Re-check after acquiring lock: a peer instance may have just finished scanning.
	stamp = gitMetadataStamp(loc.Path)
	if stamp != "" {
		if repo, ok := s.tryReadSharedScan(ctx, jsonPath, loc, stamp, ttl, waitStarted); ok {
			return repo, false, nil
		}
	}

	startedAt := s.now()
	repo, err := s.scan(ctx, loc)
	drifted := false
	if err == nil && stamp != "" {
		if gitMetadataStamp(loc.Path) == stamp {
			s.writeSharedScan(loc.Path, stamp, startedAt, s.now(), repo)
		} else {
			drifted = true
		}
	}
	return repo, drifted, err
}

func (s *Service) tryReadSharedScan(ctx context.Context, jsonPath string, loc RepoLocation, stamp string, ttl time.Duration, waitStarted time.Time) (model.RepoSummary, bool) {
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		return model.RepoSummary{}, false
	}
	var entry sharedScanEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return model.RepoSummary{}, false
	}
	if entry.Version != sharedScanCacheVersion || entry.RepoPath != loc.Path || entry.Stamp == "" || entry.Stamp != stamp {
		return model.RepoSummary{}, false
	}
	if entry.Repo.HealthStatus == model.HealthError || entry.Repo.LastError != "" {
		return model.RepoSummary{}, false
	}
	effectiveTTL := ttl
	sharedWindow, _ := ctx.Value(sharedScanReuseWindowCtxKey{}).(time.Duration)
	if sharedWindow > 0 && sharedWindow < effectiveTTL {
		effectiveTTL = sharedWindow
	}
	now := s.now()
	age := now.Sub(entry.FinishedAt)
	if age < -time.Second || age > effectiveTTL {
		return model.RepoSummary{}, false
	}
	// Avoid reusing this same instance's older cache across sequential calls unless
	// another goroutine finished while we were waiting on the lock or the caller
	// opted into a scoped same-instance reuse pass/window.
	if entry.InstanceID == s.instanceID {
		allowed := !waitStarted.IsZero() && !entry.FinishedAt.Before(waitStarted)
		if !allowed {
			if since, ok := ctx.Value(sameInstanceReuseSinceCtxKey{}).(time.Time); ok && !since.IsZero() && !entry.FinishedAt.Before(since) {
				allowed = true
			}
		}
		if !allowed {
			if sameWin, ok := ctx.Value(sameInstanceReuseWindowCtxKey{}).(time.Duration); ok && sameWin > 0 && age <= min(effectiveTTL, sameWin) {
				allowed = true
			}
		}
		if !allowed && sharedWindow > 0 {
			allowed = true
		}
		if !allowed {
			return model.RepoSummary{}, false
		}
	}
	repo := applyLocation(entry.Repo, loc)
	if !entry.FinishedAt.IsZero() {
		repo.ScannedAt = entry.FinishedAt
	} else {
		repo.ScannedAt = now
	}
	return repo, true
}

func (s *Service) writeSharedScan(repoPath, stamp string, startedAt, finishedAt time.Time, repo model.RepoSummary) {
	if repo.HealthStatus == model.HealthError || repo.LastError != "" {
		return
	}
	cacheDir := s.scanCacheDir()
	if cacheDir == "" {
		return
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return
	}
	jsonPath, _ := sharedScanPaths(cacheDir, repoPath)
	entry := sharedScanEntry{
		Version:    sharedScanCacheVersion,
		InstanceID: s.instanceID,
		RepoPath:   repoPath,
		Stamp:      stamp,
		StartedAt:  startedAt.UTC(),
		FinishedAt: finishedAt.UTC(),
		Repo:       repo,
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(cacheDir, ".scan-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, jsonPath); err != nil {
		_ = os.Remove(tmpPath)
	}
}

func applyLocation(repo model.RepoSummary, loc RepoLocation) model.RepoSummary {
	repo.ID = loc.Path
	repo.Path = loc.Path
	repo.Name = loc.Name
	repo.Group = loc.Group
	repo.Worktrees = slices.Clone(repo.Worktrees)
	return repo
}

func sharedScanPaths(cacheDir, repoPath string) (jsonPath, lockPath string) {
	sum := sha256.Sum256([]byte(repoPath))
	key := hex.EncodeToString(sum[:16])
	return filepath.Join(cacheDir, key+".json"), filepath.Join(cacheDir, key+".lock")
}

func acquireScanLock(ctx context.Context, lockPath string, maxWait time.Duration) (func(), bool) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, false
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	deadline := time.Now().Add(maxWait)
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			_ = f.Close()
			return nil, false
		}
		locked, lockErr := tryLockFile(f)
		if lockErr != nil {
			_ = f.Close()
			return nil, false
		}
		if locked {
			return func() {
				unlockFile(f)
				_ = f.Close()
			}, true
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, false
		}
		wait := 25 * time.Millisecond
		if attempt >= 4 {
			wait = 50 * time.Millisecond
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			return nil, false
		case <-timer.C:
		}
	}
}

// gitMetadataStamp hashes lightweight stat signatures of a repository's .git
// control files and linked worktree metadata so stale cross-process scan cache
// entries are rejected immediately after commits, staging, fetches, or worktree changes.
func gitMetadataStamp(repoPath string) string {
	gitDir, ok := gitexec.ResolveGitDir(repoPath)
	if !ok {
		return ""
	}
	commonDir, ok := gitexec.ResolveCommonDir(repoPath)
	if !ok {
		commonDir = gitDir
	}

	h := sha256.New()
	hashStat(h, "gitdir", gitDir)
	hashStat(h, "HEAD", filepath.Join(gitDir, "HEAD"))
	hashHeadTarget(h, "HEAD-ref", filepath.Join(gitDir, "HEAD"), commonDir)
	hashStat(h, "index", filepath.Join(gitDir, "index"))
	hashStat(h, "FETCH_HEAD", filepath.Join(commonDir, "FETCH_HEAD"))
	hashStat(h, "packed-refs", filepath.Join(commonDir, "packed-refs"))
	hashStat(h, "refs/stash", filepath.Join(commonDir, "refs", "stash"))
	hashStat(h, "refs/heads", filepath.Join(commonDir, "refs", "heads"))
	if commonDir != gitDir {
		hashStat(h, "commondir", commonDir)
	}

	wtRoot := filepath.Join(commonDir, "worktrees")
	hashStat(h, "worktrees", wtRoot)
	if entries, err := os.ReadDir(wtRoot); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			name := entry.Name()
			wtDir := filepath.Join(wtRoot, name)
			prefix := "wt/" + name + "/"
			hashStat(h, prefix, wtDir)
			hashStat(h, prefix+"HEAD", filepath.Join(wtDir, "HEAD"))
			hashHeadTarget(h, prefix+"HEAD-ref", filepath.Join(wtDir, "HEAD"), commonDir)
			hashStat(h, prefix+"index", filepath.Join(wtDir, "index"))
			hashStat(h, prefix+"locked", filepath.Join(wtDir, "locked"))
			hashStat(h, prefix+"gitdir", filepath.Join(wtDir, "gitdir"))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashHeadTarget(h hash.Hash, label, headPath, commonDir string) {
	data, err := os.ReadFile(headPath)
	if err != nil {
		return
	}
	line, _, _ := strings.Cut(string(data), "\n")
	line = strings.TrimRight(line, "\r")
	ref, ok := strings.CutPrefix(line, "ref:")
	if !ok {
		_, _ = h.Write([]byte(label + ":detached:" + strings.TrimSpace(line) + "\x00"))
		return
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.Contains(ref, "..") || filepath.IsAbs(ref) {
		return
	}
	hashStat(h, label+":"+ref, filepath.Join(commonDir, filepath.FromSlash(ref)))
}

func hashStat(h hash.Hash, label, p string) {
	_, _ = h.Write([]byte(label))
	_, _ = h.Write([]byte{0})
	info, err := os.Stat(p)
	if err != nil {
		_, _ = h.Write([]byte{'-'})
		return
	}
	var buf [16]byte
	binary.LittleEndian.PutUint64(buf[0:8], uint64(info.Size()))
	binary.LittleEndian.PutUint64(buf[8:16], uint64(info.ModTime().UnixNano()))
	_, _ = h.Write(buf[:])
}
