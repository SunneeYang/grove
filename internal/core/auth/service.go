package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"grove/internal/core/gitexec"
)

type Service struct {
	runner *gitexec.Runner
}

func NewService(runner *gitexec.Runner) *Service {
	return &Service{runner: runner}
}

type GitIdentity struct {
	Name  string
	Email string
}

func (s *Service) GetGlobalIdentity(ctx context.Context) (GitIdentity, error) {
	if s == nil || s.runner == nil {
		return GitIdentity{}, errors.New("auth service runner is nil")
	}
	name, err := s.getGlobalConfig(ctx, "user.name")
	if err != nil {
		return GitIdentity{}, err
	}
	email, err := s.getGlobalConfig(ctx, "user.email")
	if err != nil {
		return GitIdentity{}, err
	}
	return GitIdentity{Name: name, Email: email}, nil
}

func (s *Service) SetGlobalIdentity(ctx context.Context, id GitIdentity) error {
	if s == nil || s.runner == nil {
		return errors.New("auth service runner is nil")
	}
	name := strings.TrimSpace(id.Name)
	email := strings.TrimSpace(id.Email)
	if hasControlChar(name) {
		return errors.New("git user.name contains invalid control characters")
	}
	if hasControlChar(email) {
		return errors.New("git user.email contains invalid control characters")
	}
	if err := s.setOrUnsetGlobalConfig(ctx, "user.name", name); err != nil {
		return err
	}
	return s.setOrUnsetGlobalConfig(ctx, "user.email", email)
}

func (s *Service) getGlobalConfig(ctx context.Context, key string) (string, error) {
	out, err := s.runner.Run(ctx, "", "config", "--global", "--get", key)
	if err != nil {
		if isGitExitCode(err, 1) {
			return "", nil
		}
		return "", fmt.Errorf("read global git config %s: %w", key, err)
	}
	return strings.TrimSpace(out), nil
}

func (s *Service) setOrUnsetGlobalConfig(ctx context.Context, key, value string) error {
	if value == "" {
		_, err := s.runner.Run(ctx, "", "config", "--global", "--unset-all", key)
		if err != nil && !isGitExitCode(err, 5) {
			return fmt.Errorf("unset global git config %s: %w", key, err)
		}
		return nil
	}
	if _, err := s.runner.Run(ctx, "", "config", "--global", "--", key, value); err != nil {
		return fmt.Errorf("set global git config %s: %w", key, err)
	}
	return nil
}

func isGitExitCode(err error, code int) bool {
	var gitErr *gitexec.GitError
	return errors.As(err, &gitErr) && gitErr.ExitCode == code
}

func hasControlChar(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}
