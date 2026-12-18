package diff

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grove/internal/config"
	"grove/internal/core/model"
)

func TestConflictDiffUURegionsSpacersWordSpansTokensAndMarkerGuard(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	base := strings.Join([]string{
		"package demo",
		"",
		"func greet() string {",
		"\treturn \"hello base\"",
		"}",
		"",
		"const (",
		"\tversion = 1",
		"\tname    = \"grove\"",
		"\tactive  = true",
		")",
		"",
		"func calc(x int) int {",
		"\treturn x + 1",
		"}",
		"",
	}, "\n")
	writeFile(t, repo, "main.go", base)
	git("add", "main.go")
	git("commit", "-m", "base")

	git("switch", "-c", "side")
	theirs := strings.Join([]string{
		"package demo",
		"",
		"func greet() string {",
		"\treturn \"hello theirs\"",
		"\t// extra theirs line",
		"}",
		"",
		"const (",
		"\tversion = 1",
		"\tname    = \"grove\"",
		"\tactive  = true",
		")",
		"",
		"func calc(x int) int {",
		"\treturn x + 42",
		"}",
		"",
	}, "\n")
	writeFile(t, repo, "main.go", theirs)
	git("commit", "-am", "side")

	git("switch", "main")
	ours := strings.Join([]string{
		"package demo",
		"",
		"func greet() string {",
		"\treturn \"hello ours\"",
		"}",
		"",
		"const (",
		"\tversion = 1",
		"\tname    = \"grove\"",
		"\tactive  = true",
		")",
		"",
		"func calc(x int) int {",
		"\treturn x + 99",
		"}",
		"",
	}, "\n")
	writeFile(t, repo, "main.go", ours)
	git("commit", "-am", "main")

	if _, err := service.runner.Run(t.Context(), repo, "merge", "side"); err == nil {
		t.Fatal("expected merge conflict")
	}

	changes, err := service.ListChanges(t.Context(), repo)
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	if len(changes) != 1 || changes[0].Status != "U" || changes[0].ConflictCode != "UU" {
		t.Fatalf("ListChanges = %+v, want single UU unmerged change", changes)
	}

	got, err := service.GetFileDiff(t.Context(), repo, "main.go", DiffOptions{Highlight: true})
	if err != nil {
		t.Fatalf("GetFileDiff: %v", err)
	}
	c := got.Conflict
	if c == nil {
		t.Fatalf("expected Conflict diff, got nil (FileDiff=%+v)", got)
	}
	if c.Code != "UU" || c.SummaryOnly || c.TooLarge {
		t.Fatalf("Conflict meta = %+v", c)
	}
	if c.Ours.Absent || c.Theirs.Absent || c.Ours.BlobOID == "" || c.Theirs.BlobOID == "" || c.Ours.ShortSHA == "" || c.Theirs.ShortSHA == "" {
		t.Fatalf("unexpected sides: ours=%+v theirs=%+v", c.Ours, c.Theirs)
	}
	if c.WorkingMarkers != 2 {
		t.Fatalf("WorkingMarkers = %d, want 2", c.WorkingMarkers)
	}
	if len(c.Regions) != 2 {
		t.Fatalf("Regions = %+v, want 2 regions", c.Regions)
	}
	if c.Regions[0].Index != 1 || c.Regions[0].OursLines != 1 || c.Regions[0].TheirsLines != 2 {
		t.Fatalf("region 1 = %+v, want Index=1 OursLines=1 TheirsLines=2", c.Regions[0])
	}
	if c.Regions[1].Index != 2 || c.Regions[1].OursLines != 1 || c.Regions[1].TheirsLines != 1 {
		t.Fatalf("region 2 = %+v, want Index=2 OursLines=1 TheirsLines=1", c.Regions[1])
	}

	// Verify spacer row in asymmetric region 1, WordSpans on paired lines, and syntax tokens.
	var sawContext, sawSpacer, sawWordSpan, sawTokens bool
	for idx, row := range c.Rows {
		if row.Ours == nil || row.Theirs == nil {
			t.Fatalf("row %d has nil cell: %+v", idx, row)
		}
		if row.Kind == "context" {
			sawContext = true
			if row.RegionIndex != 0 || row.Ours.Text != row.Theirs.Text {
				t.Fatalf("invalid context row %d: %+v", idx, row)
			}
		}
		if row.RegionIndex == 1 && row.Ours.Spacer && !row.Theirs.Spacer && row.Ours.LineNum == 0 {
			sawSpacer = true
		}
		if row.Kind == "conflict" && !row.Ours.Spacer && !row.Theirs.Spacer {
			if len(row.Ours.WordSpans) > 0 && len(row.Theirs.WordSpans) > 0 {
				sawWordSpan = true
				for _, sp := range row.Ours.WordSpans {
					if sp.Start < 0 || sp.End > len(row.Ours.Text) || sp.Start >= sp.End {
						t.Fatalf("invalid ours WordSpan %+v for %q", sp, row.Ours.Text)
					}
				}
				for _, sp := range row.Theirs.WordSpans {
					if sp.Start < 0 || sp.End > len(row.Theirs.Text) || sp.Start >= sp.End {
						t.Fatalf("invalid theirs WordSpan %+v for %q", sp, row.Theirs.Text)
					}
				}
			}
		}
		if !row.Ours.Spacer && len(row.Ours.Tokens) > 0 {
			var joined strings.Builder
			for _, tok := range row.Ours.Tokens {
				joined.WriteString(tok.Text)
			}
			if joined.String() != row.Ours.Text {
				t.Fatalf("ours tokens %q != text %q", joined.String(), row.Ours.Text)
			}
			sawTokens = true
		}
	}
	if !sawContext || !sawSpacer || !sawWordSpan || !sawTokens {
		t.Fatalf("missing expected features: context=%v spacer=%v wordSpan=%v tokens=%v", sawContext, sawSpacer, sawWordSpan, sawTokens)
	}

	// Clean conflict markers on disk -> WorkingMarkers becomes 0.
	writeFile(t, repo, "main.go", ours)
	cleaned, err := service.GetFileDiff(t.Context(), repo, "main.go", DiffOptions{KnownStatus: "U"})
	if err != nil {
		t.Fatalf("GetFileDiff after marker cleanup: %v", err)
	}
	if cleaned.Conflict == nil || cleaned.Conflict.WorkingMarkers != 0 {
		t.Fatalf("WorkingMarkers after cleanup = %+v, want 0", cleaned.Conflict)
	}
}

func TestConflictDiffCodesAADUUDDDAndBinary(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	writeFile(t, repo, "du.txt", "base du\n")
	writeFile(t, repo, "ud.txt", "base ud\n")
	writeFile(t, repo, "dd.txt", "base dd\n")
	writeFile(t, repo, "bin.dat", "base\x00bin")
	git("add", ".")
	git("commit", "-m", "base")

	git("switch", "-c", "side")
	writeFile(t, repo, "aa.txt", "side added line 1\nside added line 2\n")
	writeFile(t, repo, "du.txt", "side du line 1\nside du line 2\n")
	git("rm", "ud.txt")
	git("rm", "dd.txt")
	writeFile(t, repo, "bin.dat", "side\x00binary\x01payload")
	git("add", "-A")
	git("commit", "-m", "side")

	git("switch", "main")
	writeFile(t, repo, "aa.txt", "main added line 1\n")
	git("rm", "du.txt")
	writeFile(t, repo, "ud.txt", "main ud line 1\nmain ud line 2\n")
	git("rm", "dd.txt")
	writeFile(t, repo, "bin.dat", "main\x00binary\x02payload")
	git("add", "-A")
	git("commit", "-m", "main")

	if _, err := service.runner.Run(t.Context(), repo, "merge", "side"); err == nil {
		t.Fatal("expected merge conflict")
	}

	// Inject a deterministic DD index entry (stage 1 only) since modern merge-ort auto-resolves DD.
	ddOID := strings.TrimSpace(git("rev-parse", "HEAD~1:dd.txt"))
	if _, err := service.runner.RunBytesWithStdin(t.Context(), repo, []byte("100644 "+ddOID+" 1\tdd.txt\n"), "update-index", "--index-info"); err != nil {
		t.Fatalf("inject DD entry: %v", err)
	}

	changes, err := service.ListChanges(t.Context(), repo)
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	byPath := make(map[string]model.FileChange, len(changes))
	for _, ch := range changes {
		byPath[ch.Path] = ch
	}
	for path, wantCode := range map[string]string{
		"aa.txt":  "AA",
		"du.txt":  "DU",
		"ud.txt":  "UD",
		"dd.txt":  "DD",
		"bin.dat": "UU",
	} {
		ch, ok := byPath[path]
		if !ok || ch.Status != "U" || ch.ConflictCode != wantCode {
			t.Fatalf("change[%s] = %+v, want Status=U ConflictCode=%s", path, ch, wantCode)
		}
	}

	// AA
	aaDiff, err := service.GetFileDiff(t.Context(), repo, "aa.txt", DiffOptions{KnownStatus: "U"})
	if err != nil || aaDiff.Conflict == nil || aaDiff.Conflict.Code != "AA" || aaDiff.Conflict.Ours.Absent || aaDiff.Conflict.Theirs.Absent || len(aaDiff.Conflict.Regions) != 1 {
		t.Fatalf("AA diff = %+v, err = %v", aaDiff.Conflict, err)
	}

	// DU (ours absent, theirs present)
	duDiff, err := service.GetFileDiff(t.Context(), repo, "du.txt", DiffOptions{KnownStatus: "U"})
	if err != nil || duDiff.Conflict == nil {
		t.Fatalf("DU diff err=%v conflict=%+v", err, duDiff.Conflict)
	}
	if duDiff.Conflict.Code != "DU" || !duDiff.Conflict.Ours.Absent || duDiff.Conflict.Theirs.Absent || len(duDiff.Conflict.Rows) != 2 || !duDiff.Conflict.Rows[0].Ours.Spacer || duDiff.Conflict.Rows[0].Theirs.LineNum != 1 {
		t.Fatalf("DU conflict = %+v", duDiff.Conflict)
	}

	// UD (ours present, theirs absent)
	udDiff, err := service.GetFileDiff(t.Context(), repo, "ud.txt", DiffOptions{KnownStatus: "U"})
	if err != nil || udDiff.Conflict == nil {
		t.Fatalf("UD diff err=%v conflict=%+v", err, udDiff.Conflict)
	}
	if udDiff.Conflict.Code != "UD" || udDiff.Conflict.Ours.Absent || !udDiff.Conflict.Theirs.Absent || len(udDiff.Conflict.Rows) != 2 || udDiff.Conflict.Rows[0].Ours.LineNum != 1 || !udDiff.Conflict.Rows[0].Theirs.Spacer {
		t.Fatalf("UD conflict = %+v", udDiff.Conflict)
	}

	// DD (both absent -> SummaryOnly, WorkingMarkers == -1 because absent on disk)
	ddDiff, err := service.GetFileDiff(t.Context(), repo, "dd.txt", DiffOptions{KnownStatus: "U"})
	if err != nil || ddDiff.Conflict == nil {
		t.Fatalf("DD diff err=%v conflict=%+v", err, ddDiff.Conflict)
	}
	if ddDiff.Conflict.Code != "DD" || !ddDiff.Conflict.Ours.Absent || !ddDiff.Conflict.Theirs.Absent || !ddDiff.Conflict.SummaryOnly || ddDiff.Conflict.WorkingMarkers != -1 {
		t.Fatalf("DD conflict = %+v", ddDiff.Conflict)
	}

	// Binary unmerged file -> SummaryOnly, IsBinary on both sides, WorkingMarkers == -1
	binDiff, err := service.GetFileDiff(t.Context(), repo, "bin.dat", DiffOptions{KnownStatus: "U"})
	if err != nil || binDiff.Conflict == nil {
		t.Fatalf("bin diff err=%v conflict=%+v", err, binDiff.Conflict)
	}
	if !binDiff.Conflict.Ours.IsBinary || !binDiff.Conflict.Theirs.IsBinary || !binDiff.Conflict.SummaryOnly || binDiff.Conflict.WorkingMarkers != -1 || binDiff.Conflict.Ours.ByteSize == 0 || binDiff.Conflict.Theirs.ByteSize == 0 {
		t.Fatalf("binary conflict = %+v", binDiff.Conflict)
	}
}

func TestConflictDiffTooLargeAndMarkerScanCap(t *testing.T) {
	cfg := config.Default()
	cfg.Diff.MaxFileBytes = 64
	repo, git, service := testRepo(t, cfg)

	writeFile(t, repo, "big.txt", strings.Repeat("base-line\n", 10))
	git("add", "big.txt")
	git("commit", "-m", "base")

	git("switch", "-c", "side")
	writeFile(t, repo, "big.txt", strings.Repeat("side-line\n", 10))
	git("commit", "-am", "side")

	git("switch", "main")
	writeFile(t, repo, "big.txt", strings.Repeat("main-line\n", 10))
	git("commit", "-am", "main")

	if _, err := service.runner.Run(t.Context(), repo, "merge", "side"); err == nil {
		t.Fatal("expected merge conflict")
	}

	got, err := service.GetFileDiff(t.Context(), repo, "big.txt", DiffOptions{KnownStatus: "U"})
	if err != nil || got.Conflict == nil {
		t.Fatalf("GetFileDiff(big.txt) err=%v conflict=%+v", err, got.Conflict)
	}
	c := got.Conflict
	if !c.TooLarge || !c.SummaryOnly || c.WorkingMarkers != -1 {
		t.Fatalf("large conflict = %+v, want TooLarge=true SummaryOnly=true WorkingMarkers=-1", c)
	}
	if c.Ours.ByteSize <= 64 || c.Theirs.ByteSize <= 64 || c.Ours.BlobOID == "" || c.Theirs.BlobOID == "" {
		t.Fatalf("large conflict metadata missing: ours=%+v theirs=%+v", c.Ours, c.Theirs)
	}
	if len(c.Rows) != 0 {
		t.Fatalf("expected no rows for TooLarge conflict, got %d", len(c.Rows))
	}

	// Verify symlink working file also returns -1 without following symlink.
	if err := os.Remove(filepath.Join(repo, "big.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(repo, "big.txt")); err == nil {
		if m := scanWorkingMarkers(repo, "big.txt", 1<<20); m != -1 {
			t.Fatalf("symlink marker scan = %d, want -1", m)
		}
	}
}

func TestCountConflictMarkerBlocks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		data string
		want int
	}{
		{
			name: "standard two blocks",
			data: "a\n<<<<<<< HEAD\nours1\n=======\ntheirs1\n>>>>>>> side\nb\n<<<<<<< HEAD\nours2\n=======\ntheirs2\n>>>>>>> side\n",
			want: 2,
		},
		{
			name: "diff3 block with crlf",
			data: "<<<<<<< HEAD\r\nours\r\n||||||| base\r\norig\r\n=======\r\ntheirs\r\n>>>>>>> side\r\n",
			want: 1,
		},
		{
			name: "custom marker length 9",
			data: "<<<<<<<<< HEAD\nours\n=========\ntheirs\n>>>>>>>>> side\n",
			want: 1,
		},
		{
			name: "markdown setext heading is not a conflict",
			data: "Title\n=======\nbody\n",
			want: 0,
		},
		{
			name: "unclosed block returns -1",
			data: "<<<<<<< HEAD\nours\n=======\ntheirs\n",
			want: -1,
		},
		{
			name: "standalone start marker returns -1",
			data: "<<<<<<< HEAD\nours\n",
			want: -1,
		},
		{
			name: "orphaned end marker returns -1",
			data: "body\n>>>>>>> side\n",
			want: -1,
		},
		{
			name: "orphaned diff3 base marker returns -1",
			data: "body\n||||||| base\n",
			want: -1,
		},
		{
			name: "mismatched marker length returns -1",
			data: "<<<<<<< HEAD\nours\n=========\ntheirs\n>>>>>>> side\n",
			want: -1,
		},
	}
	for _, tc := range cases {
		if got := countConflictMarkerBlocks([]byte(tc.data)); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestScanWorkingMarkersRejectsIntermediateSymlink(t *testing.T) {
	repo := t.TempDir()
	realDir := filepath.Join(repo, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, "real/f", "clean content\n")
	if err := os.Symlink("real", filepath.Join(repo, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if got := scanWorkingMarkers(repo, "real/f", 1<<20); got != 0 {
		t.Fatalf("scanWorkingMarkers(real/f) = %d, want 0", got)
	}
	if got := scanWorkingMarkers(repo, "link/f", 1<<20); got != -1 {
		t.Fatalf("scanWorkingMarkers(link/f) = %d, want -1", got)
	}
}

func TestConflictDiffTrailingNewlineOnlyDifference(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	writeFile(t, repo, "init.txt", "init\n")
	git("add", "init.txt")
	git("commit", "-m", "init")

	git("switch", "-c", "side")
	writeFile(t, repo, "eof.txt", "x\n")
	git("add", "eof.txt")
	git("commit", "-m", "side eof")

	git("switch", "main")
	writeFile(t, repo, "eof.txt", "x")
	git("add", "eof.txt")
	git("commit", "-m", "main eof")

	if _, err := service.runner.Run(t.Context(), repo, "merge", "side"); err == nil {
		t.Fatal("expected merge conflict")
	}

	got, err := service.GetFileDiff(t.Context(), repo, "eof.txt", DiffOptions{KnownStatus: "U"})
	if err != nil || got.Conflict == nil {
		t.Fatalf("GetFileDiff(eof.txt) err=%v conflict=%+v", err, got.Conflict)
	}
	c := got.Conflict
	if !c.Ours.NoTrailingNewline || c.Theirs.NoTrailingNewline {
		t.Fatalf("NoTrailingNewline = (ours=%v, theirs=%v), want (true, false)", c.Ours.NoTrailingNewline, c.Theirs.NoTrailingNewline)
	}
	if len(c.Regions) != 1 || len(c.Rows) != 1 || c.Rows[0].Kind != "conflict" || c.Rows[0].RegionIndex != 1 {
		t.Fatalf("trailing-newline conflict = regions:%+v rows:%+v, want 1 conflict region", c.Regions, c.Rows)
	}
}

func TestConflictDiffDensePayloadBudgetSkipAndForceCap(t *testing.T) {
	repo, git, service := testRepo(t, nil)
	writeFile(t, repo, "init.txt", "init\n")
	git("add", "init.txt")
	git("commit", "-m", "init")

	oursLine := strings.Repeat("a+", 49) + "a\n"
	theirsLine := strings.Repeat("b+", 49) + "b\n"

	git("switch", "-c", "side")
	writeFile(t, repo, "dense.go", strings.Repeat(theirsLine, 4900))
	writeFile(t, repo, "huge.txt", strings.Repeat("s", conflictHardMaxSideBytes+1024))
	git("add", "dense.go", "huge.txt")
	git("commit", "-m", "side dense")

	git("switch", "main")
	writeFile(t, repo, "dense.go", strings.Repeat(oursLine, 4900))
	writeFile(t, repo, "huge.txt", strings.Repeat("m", conflictHardMaxSideBytes+1024))
	git("add", "dense.go", "huge.txt")
	git("commit", "-m", "main dense")

	if _, err := service.runner.Run(t.Context(), repo, "merge", "side"); err == nil {
		t.Fatal("expected merge conflict")
	}

	got, err := service.GetFileDiff(t.Context(), repo, "dense.go", DiffOptions{KnownStatus: "U", Highlight: true})
	if err != nil || got.Conflict == nil {
		t.Fatalf("GetFileDiff(dense.go) err=%v conflict=%+v", err, got.Conflict)
	}
	payload, err := json.Marshal(got.Conflict)
	if err != nil {
		t.Fatalf("json.Marshal(Conflict): %v", err)
	}
	if len(payload) > 8<<20 {
		t.Fatalf("dense Conflict JSON = %d bytes, want <= %d bytes", len(payload), 8<<20)
	}

	// SkipConflictComparison (used by ReviewChanges) skips Conflict construction while preserving hunks.
	skipped, err := service.GetFileDiff(t.Context(), repo, "dense.go", DiffOptions{KnownStatus: "U", SkipConflictComparison: true})
	if err != nil {
		t.Fatalf("GetFileDiff(SkipConflictComparison): %v", err)
	}
	if skipped.Conflict != nil || skipped.Status != "U" {
		t.Fatalf("expected nil Conflict with Status=U when SkipConflictComparison=true, got conflict=%v status=%q", skipped.Conflict != nil, skipped.Status)
	}

	// Force=true still respects the hard per-side byte ceiling.
	forced, err := service.GetFileDiff(t.Context(), repo, "huge.txt", DiffOptions{KnownStatus: "U", Force: true})
	if err != nil || forced.Conflict == nil {
		t.Fatalf("GetFileDiff(huge.txt, Force) err=%v conflict=%+v", err, forced.Conflict)
	}
	if !forced.Conflict.TooLarge || !forced.Conflict.SummaryOnly || len(forced.Conflict.Rows) != 0 {
		t.Fatalf("expected Force=true to honor hard cap -> SummaryOnly+TooLarge, got %+v", forced.Conflict)
	}
}
