//go:build !windows

package gitexec

func defaultFallbackPath() []string {
	return []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}
}
