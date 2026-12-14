package main

import (
	"slices"
	"strings"

	"grove/internal/updater"
)

const maxReleaseHistory = 20

// parseChangelog extracts the Markdown notes for version and up to 20 earlier
// releases from a Keep a Changelog / "## <version>" document, matching mygo's
// internal/update.ReleaseNotes behavior.
func parseChangelog(changelog, version string) (notes string, history []updater.ReleaseNote) {
	changelog = strings.ReplaceAll(changelog, "\r\n", "\n")
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	collectHistory := isReleaseVersion(version)

	var section string
	start, pos := 0, 0
	found := false
	save := func(end int) {
		if section == "" {
			return
		}
		body := strings.TrimSpace(changelog[start:end])
		if section == version && !found {
			notes, found = body, true
		} else if collectHistory && body != "" && isEarlierRelease(section, version) {
			history = append(history, updater.ReleaseNote{Version: section, Notes: body})
		}
	}

	var fence byte
	var width int
	for line := range strings.Lines(changelog) {
		mark, count, tail := changelogFence(line)
		switch {
		case width > 0:
			if mark == fence && count >= width && strings.TrimSpace(tail) == "" {
				width = 0
			}
		case count >= 3 && (mark != '`' || !strings.Contains(tail, "`")):
			fence, width = mark, count
		case strings.HasPrefix(line, "## "):
			save(pos)
			section = ""
			if fields := strings.Fields(line[3:]); len(fields) != 0 {
				section = strings.TrimPrefix(headingVersion(fields[0]), "v")
			}
			start = pos + len(line)
		}
		pos += len(line)
	}
	save(pos)
	return notes, recentReleaseNotes(history)
}

func changelogFence(line string) (mark byte, width int, tail string) {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 || len(rest) == 0 || (rest[0] != '`' && rest[0] != '~') {
		return 0, 0, ""
	}
	mark = rest[0]
	for width < len(rest) && rest[width] == mark {
		width++
	}
	return mark, width, rest[width:]
}

func headingVersion(s string) string {
	if rest, ok := strings.CutPrefix(s, "["); ok {
		s, _, _ = strings.Cut(rest, "]")
	}
	return s
}

func isReleaseVersion(v string) bool {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	base, build, hasBuild := strings.Cut(v, "+")
	core, pre, hasPre := strings.Cut(base, "-")
	if !strings.Contains(core, ".") || (hasPre && !versionIdentifiers(pre)) || (hasBuild && !versionIdentifiers(build)) {
		return false
	}
	for part := range strings.SplitSeq(core, ".") {
		if part == "" || strings.ContainsFunc(part, func(r rune) bool { return r < '0' || r > '9' }) {
			return false
		}
	}
	return true
}

func versionIdentifiers(v string) bool {
	for part := range strings.SplitSeq(v, ".") {
		if part == "" || strings.ContainsFunc(part, func(r rune) bool {
			return r != '-' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
		}) {
			return false
		}
	}
	return true
}

func isEarlierRelease(v, target string) bool {
	base, _, _ := strings.Cut(v, "+")
	targetBase, _, _ := strings.Cut(target, "+")
	return isReleaseVersion(v) && updater.CompareSemver(v, target) < 0 &&
		(!strings.Contains(base, "-") || strings.Contains(targetBase, "-"))
}

func recentReleaseNotes(notes []updater.ReleaseNote) []updater.ReleaseNote {
	slices.SortStableFunc(notes, func(a, b updater.ReleaseNote) int {
		return updater.CompareSemver(b.Version, a.Version)
	})
	notes = slices.CompactFunc(notes, func(a, b updater.ReleaseNote) bool {
		return updater.CompareSemver(a.Version, b.Version) == 0
	})
	return notes[:min(len(notes), maxReleaseHistory)]
}
