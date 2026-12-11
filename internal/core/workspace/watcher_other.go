//go:build !darwin && !windows && !linux

package workspace

import (
	"time"

	"grove/internal/core/model"
)

type RepoWatcher struct{}

func NewRepoWatcher(time.Duration, func(string)) (*RepoWatcher, error) { return &RepoWatcher{}, nil }
func (*RepoWatcher) SetRepos([]model.RepoSummary)                      {}
func (*RepoWatcher) Close()                                            {}
