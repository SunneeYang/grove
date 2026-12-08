package diff

import (
	"strings"
	"testing"

	"grove/internal/core/model"
)

func TestV23SemanticData(t *testing.T) {
	for _, test := range []struct {
		format, old, next, path, oldValue, newValue string
		oldLine, newLine                            int
	}{
		{"json", "{\n \"items\": [{\"n\": 9007199254740993}], \"ok\": true\n}\n", "{\n \"ok\": true,\n \"items\": [{\"n\": 9007199254740992}]\n}", "items[0].n", "9007199254740993", "9007199254740992", 2, 3},
		{"toml", "title = 'settings'\n[server]\ntimeout = 10\n", "title = \"settings\"\n\n[server]\ntimeout = 20\n", "server.timeout", "10", "20", 0, 0},
	} {
		t.Run(test.format, func(t *testing.T) {
			got := compareData(t.Context(), test.format, []byte(test.old), []byte(test.next), true, true, 512<<10)
			if got.Error != "" || got.FormattingOnly || got.Added != 0 || got.Removed != 0 || got.Modified != 1 || len(got.Entries) != 1 {
				t.Fatalf("unexpected data diff: %+v", got)
			}
			e := got.Entries[0]
			if e.Path != test.path || e.OldValue != test.oldValue || e.NewValue != test.newValue || e.Status != "M" ||
				test.oldLine > 0 && (e.OldLine != test.oldLine || e.NewLine != test.newLine) {
				t.Fatalf("unexpected entry: %+v", e)
			}
		})
	}
	same := compareData(t.Context(), "json", []byte("{\"b\": true, \"a\": []}"), []byte("{ \"a\": [], \"b\":true }"), true, true, 512<<10)
	if !same.FormattingOnly || len(same.Entries) != 0 || same.Error != "" {
		t.Fatalf("key reordering = %+v", same)
	}
	for _, bad := range []string{"{\"a\":1} true", "{\"a\":1,\"a\":2}", ""} {
		got := compareData(t.Context(), "json", []byte("{}"), []byte(bad), true, true, 512<<10)
		if got.Error == "" || got.FormattingOnly {
			t.Fatalf("invalid JSON %q = %+v", bad, got)
		}
	}
	add := compareData(t.Context(), "json", nil, []byte("{\"a.b\": [null, \"x\"]}"), false, true, 512<<10)
	if add.Added != 2 || add.Entries[0].Path != "[\"a.b\"][0]" || add.Entries[0].NewValue != "null" {
		t.Fatalf("added file = %+v", add)
	}
	replacement := compareData(t.Context(), "json", []byte(`{"ui":1}`), []byte(`{"ui":{"a":[true,false]}}`), true, true, 512<<10)
	if replacement.Modified != 1 || replacement.Entries[0].NewValue != `{"a":[true,false]}` {
		t.Fatalf("container replacement = %+v", replacement)
	}
	large := "[" + strings.Repeat("0,", semanticEntryLimit) + "0]"
	if got := compareData(t.Context(), "json", nil, []byte(large), false, true, 512<<10); got.Error == "" || len(got.Entries) != 0 {
		t.Fatalf("entry cap: error=%q, entries=%d", got.Error, len(got.Entries))
	}
}

func TestV23RawPreviewForLargeDocumentWithTinyPatch(t *testing.T) {
	repo, git, svc := testRepo(t, nil)
	old := "package p\n" + strings.Repeat("// unchanged line\n", 510) + "var n = 1\n"
	writeFile(t, repo, "long.go", old)
	git("add", "long.go")
	git("commit", "-m", "old")
	writeFile(t, repo, "long.go", strings.Replace(old, "n = 1", "n = 2", 1))
	var previews []int
	got, err := svc.GetFileDiff(t.Context(), repo, "long.go", DiffOptions{Highlight: true, PublishPreview: func(d model.FileDiff) {
		if len(d.NewLines) != 0 || d.Structure != nil {
			t.Error("raw preview published Phase 2 data")
		}
		previews = append(previews, d.TotalLines)
	}})
	if err != nil || len(previews) != 1 || previews[0] >= 500 || len(got.NewLines) != 512 || len(got.NewTokens) < len(got.NewLines) {
		t.Fatalf("preview=%v, new lines/tokens=%d/%d, err=%v", previews, len(got.NewLines), len(got.NewTokens), err)
	}
}
