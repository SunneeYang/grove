package app

import (
	"sync"
	"sync/atomic"

	"grove/internal/config"
)

// ConfigSaver serializes atomic config writes and drops stale revisions so
// out-of-order concurrent saves can never overwrite newer settings.
type ConfigSaver struct {
	rev       atomic.Uint64
	mu        sync.Mutex
	lastSaved uint64
}

func NewConfigSaver() *ConfigSaver {
	return &ConfigSaver{}
}

func (s *ConfigSaver) NextRevision() uint64 {
	return s.rev.Add(1)
}

func (s *ConfigSaver) Save(rev uint64, path string, cfg *config.Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rev <= s.lastSaved {
		return nil
	}
	if path == "" {
		s.lastSaved = rev
		return nil
	}
	if err := config.Save(path, cfg); err != nil {
		return err
	}
	s.lastSaved = rev
	return nil
}

func (s *ConfigSaver) SaveNow(path string, cfg *config.Config) error {
	return s.Save(s.NextRevision(), path, cfg)
}
