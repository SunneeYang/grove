package remotepath

import (
	"path"
	"strings"
)

// IsWindowsPath reports whether p uses Windows backslashes or a drive letter prefix.
func IsWindowsPath(p string) bool {
	return hasDrivePrefix(p) || strings.ContainsRune(p, '\\')
}

// NormalizeSep converts path separators in p to sep.
func NormalizeSep(p, sep string) string {
	switch sep {
	case "":
		return p
	case `\`:
		return strings.ReplaceAll(p, "/", `\`)
	case "/":
		return strings.ReplaceAll(p, `\`, "/")
	default:
		p = strings.ReplaceAll(p, "/", sep)
		return strings.ReplaceAll(p, `\`, sep)
	}
}

// Base returns the last element of p across both POSIX and Windows path styles.
func Base(p string) string {
	if p == "" {
		return "."
	}
	if hasDrivePrefix(p) {
		rest := trimTrailingSeps(p[2:])
		if rest == "" {
			if len(p) > 2 {
				return p[:3]
			}
			return p
		}
		if i := lastSep(rest); i >= 0 {
			return rest[i+1:]
		}
		return rest
	}
	trimmed := trimTrailingSeps(p)
	if trimmed == "" {
		return p[:1]
	}
	if i := lastSep(trimmed); i >= 0 {
		return trimmed[i+1:]
	}
	return trimmed
}

// Dir returns all but the last element of p across both POSIX and Windows path styles.
func Dir(p string) string {
	if p == "" {
		return "."
	}
	vol, rest := "", p
	if hasDrivePrefix(p) {
		vol, rest = p[:2], p[2:]
	}
	trimmed := trimTrailingSeps(rest)
	if trimmed == "" {
		if vol != "" {
			if len(p) > 2 {
				return p[:3]
			}
			return vol + "."
		}
		return p[:1]
	}
	i := lastSep(trimmed)
	if i < 0 {
		if vol != "" {
			return vol + "."
		}
		return "."
	}
	dir := trimTrailingSeps(trimmed[:i])
	if dir == "" {
		return vol + trimmed[:1]
	}
	return vol + dir
}

// Join joins base and rel using sep (inferred from base when empty) regardless of host OS.
func Join(sep, base, rel string) string {
	if sep == "" {
		if IsWindowsPath(base) || (base == "" && IsWindowsPath(rel)) {
			sep = `\`
		} else {
			sep = "/"
		}
	}
	if base == "" && rel == "" {
		return ""
	}
	vol, baseRest := splitVolume(base, sep)
	baseSlash := strings.ReplaceAll(baseRest, `\`, "/")
	relSlash := strings.ReplaceAll(rel, `\`, "/")

	var joined string
	switch {
	case baseSlash == "" && relSlash == "":
		joined = ""
	case baseSlash == "":
		joined = path.Clean(relSlash)
	case relSlash == "":
		joined = path.Clean(baseSlash)
	default:
		joined = path.Join(baseSlash, relSlash)
	}
	if vol != "" && joined == "." {
		joined = ""
	}
	return vol + NormalizeSep(joined, sep)
}

func splitVolume(p, sep string) (vol, rest string) {
	if hasDrivePrefix(p) {
		return p[:2], p[2:]
	}
	// Preserve Windows UNC share root (\\server\share) before slash cleaning.
	if strings.HasPrefix(p, `\\`) {
		slash := strings.ReplaceAll(p[2:], `\`, "/")
		server, afterServer, ok := strings.Cut(slash, "/")
		if ok && server != "" {
			share, tail, hasTail := strings.Cut(afterServer, "/")
			if share != "" {
				root := sep + sep + server + sep + share
				if hasTail {
					return root, "/" + tail
				}
				return root, "/"
			}
		}
	}
	return "", p
}

func hasDrivePrefix(p string) bool {
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z'))
}

func trimTrailingSeps(p string) string {
	return strings.TrimRight(p, `/\`)
}

func lastSep(p string) int {
	return strings.LastIndexAny(p, `/\`)
}
