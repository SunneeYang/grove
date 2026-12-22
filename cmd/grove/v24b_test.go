package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	groveapp "grove/internal/app"
	"grove/internal/config"
	"grove/internal/core/diff"
	"grove/internal/core/gitexec"
	"grove/internal/core/model"
)

func v24DiffApp(t *testing.T, name string) *app {
	t.Helper()
	cfg := config.Default()
	cfg.Roots = []string{"/fixtures"}
	cfg.UI.DiffMode = config.DiffUnified
	m := newApp(t.Context(), cfg, &groveapp.Services{}, nil, "")
	m.busy, m.toastTimer = "", nil
	m.active = repoRow{repo: &model.RepoSummary{Path: "/fixtures/repo", Name: "repo"}}
	m.focus, m.width, m.height = paneStage, 144, 40
	m.stage.mode, m.stage.focus, m.stage.flat = stageChanges, stageDiff, true
	m.stage.files = []model.FileChange{{Path: name, Status: "M", Additions: 2, Deletions: 2}}
	m.stage.fileCursor = 1
	return m
}

func v24TextPatch() model.FileDiff {
	p := model.FileDiff{Kind: model.DiffKindText}
	for line := 1; line <= 100; line++ {
		p.OldLines = append(p.OldLines, fmt.Sprintf("context %03d", line))
		p.NewLines = append(p.NewLines, fmt.Sprintf("context %03d", line))
		p.NewTokens = append(p.NewTokens, []model.HighlightToken{{Text: p.NewLines[line-1], Type: "string"}})
		p.OldTokens = append(p.OldTokens, []model.HighlightToken{{Text: p.OldLines[line-1], Type: "comment"}})
	}
	for _, start := range []int{1, 51} {
		p.Hunks = append(p.Hunks, model.DiffHunk{
			Header:   fmt.Sprintf("@@ -%d +%d @@", start, start),
			Scope:    "func inspect()",
			OldStart: start, NewStart: start, OldCount: 1, NewCount: 1,
			Lines: []model.DiffLine{
				{Kind: model.DiffDeletion, OldLine: start, Text: "oldToken", Tokens: []model.HighlightToken{{Text: "old", Type: "keyword"}, {Text: "Token", Type: "string", Changed: true}}},
				{Kind: model.DiffAddition, NewLine: start, Text: "newValue", Tokens: []model.HighlightToken{{Text: "new", Type: "keyword"}, {Text: "Value", Type: "string", Changed: true}}},
			},
		})
	}
	return p
}

func v24SetPatch(m *app, p model.FileDiff) {
	m.applyPatch(patchMsg{id: m.stage.previewLoad.id, patch: p, images: decodeImagePreviews(m.ctx, p.Image)})
}

func TestV24BPreviewLifecycleAndOriginalHunkStaging(t *testing.T) {
	w := newTestWorkspace(t)
	var before strings.Builder
	before.WriteString("package preview\n")
	for i := range 620 {
		fmt.Fprintf(&before, "var Line%03d = %d\n", i, i)
	}
	writeFile(t, w.clean, "large.go", before.String())
	if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{"large.go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Large text fixture"}); err != nil {
		t.Fatal(err)
	}
	after := strings.NewReplacer("var Line025 = 25", "var FirstEdit = 25 // "+strings.Repeat("x", 120), "var Line500 = 500", "var SecondEdit = 500").Replace(before.String())
	writeFile(t, w.clean, "large.go", after)
	m := v24DiffApp(t, "large.go")
	m.cfg, m.svc = w.cfg, w.svc
	m.active.repo.Path = w.clean
	batch := m.loadPatch(false)().(tea.BatchMsg)
	final := make(chan tea.Msg, 1)
	preview := make(chan tea.Msg, 1)
	go func() { final <- batch[0]() }()
	go func() { preview <- batch[1]() }()
	receive := func(ch <-chan tea.Msg) tea.Msg {
		t.Helper()
		select {
		case msg := <-ch:
			return msg
		case <-time.After(10 * time.Second):
			t.Fatal("patch command did not finish")
			return nil
		}
	}
	first, ok := receive(preview).(patchPreviewMsg)
	if !ok || len(first.patch.Hunks) != 2 || first.patch.OldTokens != nil {
		t.Fatalf("missing raw preview: %+v", first)
	}
	m.Update(first)
	if !m.stage.enhancing || m.stage.patchBusy {
		t.Fatal("preview did not set enhancing state")
	}
	assertContains(t, ansi.Strip(m.patchLines(80, 8)[0]), "⋯")
	m.setPatchOffset(m.stage.marks()[1])
	m.stage.horizontal = 8
	m.stage.expandedGaps = map[int]int{1: 20}
	offset := m.stage.offset
	last := receive(final)
	m.Update(last)
	s := &m.stage
	if s.enhancing || s.previewApplied || s.offset != offset || s.horizontal != 8 || s.hunk != 1 || s.expandedGaps[1] != 20 || len(s.patch.NewTokens) == 0 {
		t.Fatalf("enhancement lost viewport: offset=%d horizontal=%d hunk=%d gaps=%v error=%v", s.offset, s.horizontal, s.hunk, s.expandedGaps, s.patchErr)
	}
	m.Update(first)
	if s.enhancing || len(s.patch.NewTokens) == 0 {
		t.Fatal("a late preview replaced final output")
	}

	// Hide the first original hunk and stage the second while gaps are expanded.
	s.patch.Structure = &model.StructuralDiff{Mode: "structural", FormattingHunks: []int{0}}
	keys(t, m, "f", "+", "-", "space")
	git := gitexec.NewRunner(1)
	staged, err := git.Run(t.Context(), w.clean, "diff", "--cached", "--", "large.go")
	if err != nil || !strings.Contains(staged, "SecondEdit") || strings.Contains(staged, "FirstEdit") {
		t.Fatalf("wrong original hunk staged: %s %v", staged, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	ch := make(chan model.FileDiff, 1)
	wait := make(chan tea.Msg, 1)
	go func() { wait <- listenPatchPreview(ctx, 1, ch)() }()
	cancel()
	if got := receive(wait); got != nil {
		t.Fatalf("stale preview: %+v", got)
	}
	close(ch)
	if got := listenPatchPreview(t.Context(), 2, ch)(); got != nil {
		t.Fatalf("closed preview: %+v", got)
	}

	m.active.repo.Path = filepath.Join(w.clean, "nonexistent")
	m.stage.fileCursor = 1
	m.stage.files = []model.FileChange{{Path: "nonexistent.txt", Status: "M"}}
	batch = m.loadPatch(false)().(tea.BatchMsg)
	// The final command closes the channel even when the service returns early.
	if msg := batch[0]().(patchMsg); msg.err == nil {
		t.Fatal("missing file did not exercise patch error path")
	}
	go func() { wait <- batch[1]() }()
	if got := receive(wait); got != nil {
		t.Fatalf("preview after error: %+v", got)
	}
}

func TestV24BHiddenHunkIsReconciledOnPatchLoad(t *testing.T) {
	for _, phase := range []string{"initial", "enhancement"} {
		t.Run(phase, func(t *testing.T) {
			w := newTestWorkspace(t)
			const name = "filtered.txt"
			contextLines := strings.Repeat("context\n", 15)
			writeFile(t, w.clean, name, "first\n"+contextLines+"second\n")
			if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{name}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Filtered hunk fixture"}); err != nil {
				t.Fatal(err)
			}
			writeFile(t, w.clean, name, "FirstEdit\n"+contextLines+"SecondEdit\n")
			p, err := w.svc.Diff.GetFileDiff(t.Context(), w.clean, name, diff.DiffOptions{})
			if err != nil || len(p.Hunks) != 2 {
				t.Fatalf("expected two hunks, got %d: %v", len(p.Hunks), err)
			}

			m := v24DiffApp(t, name)
			m.svc, m.active.repo.Path = w.svc, w.clean
			m.cfg.UI.HideFormatting = true
			s := &m.stage
			if phase == "enhancement" {
				s.patchBusy = true
				m.Update(patchPreviewMsg{id: s.previewLoad.id, patch: p})
				m.setPatchOffset(1)
			}
			offset := s.offset
			p.Structure = &model.StructuralDiff{Mode: "structural", FormattingHunks: []int{0}}
			m.Update(patchMsg{id: s.previewLoad.id, patch: p})
			if s.offset != offset || s.hunk != 1 || !slices.Equal(s.visibleHunks, []int{1}) {
				t.Fatalf("filtered patch viewport: offset=%d (want %d), hunk=%d, visible=%v", s.offset, offset, s.hunk, s.visibleHunks)
			}
			assertContains(t, ansi.Strip(strings.Join(m.patchLines(80, 16), "\n")), "hunk 1/1", "[Space] Stage Hunk")
			keys(t, m, "space")
			staged, err := gitexec.NewRunner(1).Run(t.Context(), w.clean, "diff", "--cached", "--", name)
			if err != nil || !strings.Contains(staged, "SecondEdit") || strings.Contains(staged, "FirstEdit") {
				t.Fatalf("wrong hunk staged: %s %v", staged, err)
			}
		})
	}
}

func TestV24BDiffHeaderChipFitsAtExactWidth(t *testing.T) {
	m := v24DiffApp(t, "patch.txt")
	v24SetPatch(m, v24TextPatch())
	file, _ := m.stage.file()
	w := lipgloss.Width(modeChip("w Ws", false)) + lipgloss.Width("hunk 1/2 ") + 1
	header, _ := m.diffHeader(file, w)
	assertContains(t, ansi.Strip(header[1]), "w Ws  hunk 1/2")
}

func TestV24BWordDiffProfiles(t *testing.T) {
	previous := lipgloss.DefaultRenderer()
	t.Cleanup(func() { lipgloss.SetDefaultRenderer(previous) })
	for _, env := range []string{"truecolor", "ascii", "NO_COLOR"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("NO_COLOR", "")
			r := lipgloss.NewRenderer(io.Discard)
			r.SetHasDarkBackground(true)
			profile := termenv.TrueColor
			if env == "ascii" {
				profile = termenv.Ascii
			}
			if env == "NO_COLOR" {
				t.Setenv("NO_COLOR", "1")
				profile = termenv.Ascii
			}
			r.SetColorProfile(profile)
			lipgloss.SetDefaultRenderer(r)
			for _, split := range []bool{false, true} {
				m := v24DiffApp(t, "example.go")
				m.stage.split = split
				v24SetPatch(m, v24TextPatch())
				raw := strings.Join(m.patchLines(88, 8), "\n")
				if profile == termenv.Ascii {
					for _, word := range []string{"Value", "Token"} {
						assertContains(t, raw, "\x1b[4m"+word+"\x1b[0m")
					}
					if strings.Contains(raw, "48;") || strings.Contains(raw, "38;") {
						t.Fatalf("color in underline-only output: %q", raw)
					}
					continue
				}
				for _, span := range []struct {
					word string
					bg   lipgloss.AdaptiveColor
				}{{"Value", tuiAddedWordBg}, {"Token", tuiRemovedWordBg}} {
					found := false
					for _, row := range strings.Split(raw, "\n") {
						plain := ansi.Strip(row)
						if i := strings.Index(plain, span.word); i >= 0 {
							at := len([]rune(plain[:i]))
							actual := glyphStyles(row)[at]
							want := glyphStyles(lipgloss.NewStyle().Foreground(m.styles.SyntaxColor("string")).Background(span.bg).Render("x"))[0]
							if actual.fg != want.fg || actual.bg != want.bg {
								t.Fatalf("split=%v %q style=%+v want=%+v", split, span.word, actual, want)
							}
							found = true
						}
					}
					if !found {
						t.Fatalf("missing %q in %q", span.word, raw)
					}
				}
			}
		})
	}
}

func TestV24BStructureDrawerAndSettings(t *testing.T) {
	m := v24DiffApp(t, "source.go")
	m.configPath = filepath.Join(t.TempDir(), "grove.toml")
	p := v24TextPatch()
	p.Structure = &model.StructuralDiff{
		Mode: "structural", FormattingOnly: true, FormattingHunks: []int{0}, CommentHunks: []int{1},
		Moves: []model.MovedBlock{
			{Kind: "func", Name: "render", OldStart: 20, OldEnd: 30, NewStart: 50, NewEnd: 60, Modified: true, HunkLines: []model.DiffLine{{Kind: model.DiffAddition, NewLine: 52, Text: "moved body"}}},
			{Kind: "type", Name: "Model", OldStart: 2, OldEnd: 5, NewStart: 12, NewEnd: 15},
		},
	}
	v24SetPatch(m, p)
	plain := func() string { return ansi.Strip(strings.Join(m.patchLines(92, 18), "\n")) }
	assertContains(t, plain(), "Formatting only — no syntax", "func inspect()", "[Space] Stage Hunk", "m ↕ 2 moved")
	m.stage.patch.Structure.FormattingOnly, m.stage.patch.Structure.CommentOnly = false, true
	assertContains(t, plain(), "Comments only — no code changes")
	keys(t, m, "m", "enter")
	assertContains(t, plain(), "Moved func render", "Modified", "moved body", "Pure move")
	keys(t, m, "enter")
	if strings.Contains(plain(), "moved body") {
		t.Fatal("Enter did not collapse moved comparison")
	}
	keys(t, m, "j", "enter")
	if !m.stage.moveExpanded[1] {
		t.Fatal("second move was not selected and expanded")
	}
	keys(t, m, "m")
	first := press(m, "f")
	second := press(m, "#")
	drain(t, m, second)
	drain(t, m, first)
	assertContains(t, plain(), "2 formatting/comment hunk(s) hidden", "All 2 hunk(s) hidden")
	if len(m.stage.visibleHunks) != 0 {
		t.Fatal("filtered hunks remained stageable")
	}
	cfg, err := config.Load(m.configPath)
	if err != nil || !cfg.UI.HideFormatting || !cfg.UI.IgnoreComments {
		t.Fatalf("older write replaced newest preferences: %+v %v", cfg, err)
	}
	keys(t, m, "f")
	if !slices.Equal(m.stage.visibleHunks, []int{0}) {
		t.Fatalf("visible original hunks: %v", m.stage.visibleHunks)
	}
	next := m.cfg.Clone()
	next.UI.DiffMode = config.DiffSideBySide
	drain(t, m, m.saveConfig(next, "Saved"))
	if !m.stage.split {
		t.Fatal("Settings did not apply default diff mode")
	}
}

func TestV24BGapAndMinimapMouse(t *testing.T) {
	for _, split := range []bool{false, true} {
		m := v24DiffApp(t, "file.go")
		m.stage.split = split
		v24SetPatch(m, v24TextPatch())
		s := &m.stage
		gap := m.nearestGap()
		assertContains(t, ansi.Strip(strings.Join(m.patchLines(80, 8), "\n")), "+49 hidden lines (L2–50)")
		m.setPatchOffset(gap)
		keys(t, m, "e")
		if s.offset != gap || s.expandedGaps[1] != 20 {
			t.Fatalf("gap changed scroll anchor: split=%v offset=%d gaps=%v", split, s.offset, s.expandedGaps)
		}
		assertContains(t, ansi.Strip(strings.Join(m.patchLines(80, 8), "\n")), "context 002")
		if split {
			if len(s.splitRows[gap].pair[0].Tokens) == 0 || len(s.splitRows[gap].pair[1].Tokens) == 0 {
				t.Fatal("expanded split gap lost syntax tokens")
			}
		} else if len(s.lines[gap].Tokens) == 0 {
			t.Fatal("expanded unified gap lost syntax tokens")
		}
		keys(t, m, "enter")
		if s.expandedGaps[1] != 40 {
			t.Fatal("Enter did not expand nearest gap")
		}
		keys(t, m, "+")
		if len(s.activeGaps()) != 0 || len(s.visibleHunks) != 2 {
			t.Fatal("expand all lost hunk mapping")
		}
		for i := range m.patchLineCount() {
			if s.isHunkHeaderRow(i) {
				t.Fatalf("expand all kept hunk header at row %d (split=%v)", i, split)
			}
		}
		m.setPatchOffset(s.marks()[0])
		if got := ansi.Strip(m.renderDiffRow(s.marks()[0], 80)); strings.Contains(got, "@@ ") || strings.Contains(got, "Stage Hunk") {
			t.Fatalf("expand all rendered hunk header/hint on code row (split=%v): %q", split, got)
		}
		keys(t, m, "}")
		if s.hunk != 1 || s.offset != s.marks()[1] {
			t.Fatalf("hunk jump in expand-all failed: split=%v hunk=%d offset=%d want=%d", split, s.hunk, s.offset, s.marks()[1])
		}
		r := rect{w: 48, h: 12}
		layout := m.textDiffLayout(r.w, r.h, 2)
		if !layout.minimap || layout.codeW != 47 || m.textDiffLayout(47, r.h, 2).minimap {
			t.Fatal("incorrect minimap geometry at 47/48 columns")
		}
		m.mouseDiff(r, 47, r.h-1, 0)
		if got, want := s.offset, m.patchLineCount()-layout.h; got != want {
			t.Fatalf("minimap offset=%d want=%d", got, want)
		}
		keys(t, m, "-")
		if len(s.expandedGaps) != 0 || len(s.activeGaps()) != 2 {
			t.Fatal("collapse did not restore gaps")
		}
		if !s.isHunkHeaderRow(s.marks()[0]) || !s.isHunkHeaderRow(s.marks()[1]) {
			t.Fatalf("collapse did not restore hunk headers (split=%v)", split)
		}
		m.setPatchOffset(0)
		r.w = 80
		start := m.textDiffLayout(r.w, r.h, 2)
		m.mouseDiff(r, 5, start.y+m.nearestGap()-start.start, 0)
		if s.expandedGaps[1] != 20 {
			t.Fatal("gap click did not expand")
		}
	}
}

func TestV24BSemanticFormatsThroughGit(t *testing.T) {
	w := newTestWorkspace(t)
	for _, tc := range []struct{ ext, old, next string }{
		{"json", "{\n  \"weapon\": \"weak\",\n  \"hp\": 5\n}\n", "{\n  \"weapon\": \"strong\",\n  \"hp\": 9\n}\n"},
		{"yaml", "weapon: weak\nhp: 5\n", "weapon: strong\nhp: 9\n"},
		{"toml", "weapon = \"weak\"\nhp = 5\n", "weapon = \"strong\"\nhp = 9\n"},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			name := "balance." + tc.ext
			writeFile(t, w.clean, name, tc.old)
			if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{name}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Semantic fixture"}); err != nil {
				t.Fatal(err)
			}
			writeFile(t, w.clean, name, tc.next)
			m := v24DiffApp(t, name)
			m.svc, m.active.repo.Path = w.svc, w.clean
			drain(t, m, m.loadPatch(false))
			keys(t, m, "t")
			if d := m.stage.patch.SemanticData; tc.ext == "yaml" && d != nil && strings.Contains(d.Error, "requires the bundled YAML grammar") {
				if m.stage.showSemantic() {
					t.Fatal("unsupported YAML did not fall back to text")
				}
				return
			}
			if !m.stage.showSemantic() {
				t.Fatalf("semantic not loaded: %+v", m.stage.patch.SemanticData)
			}
			assertContains(t, ansi.Strip(m.View()), "Semantic · 2", "weapon", "weak", "strong")
			keys(t, m, "/", "strong", "enter")
			if entries := m.stage.semanticEntries(); len(entries) != 1 || entries[0].Path != "weapon" {
				t.Fatalf("semantic value filter: %+v", entries)
			}
			var clipboard bytes.Buffer
			m.output = &clipboard
			keys(t, m, "y")
			assertContains(t, clipboard.String(), base64.StdEncoding.EncodeToString([]byte("weapon")))
			entry := m.stage.semanticEntries()[0]
			keys(t, m, "enter")
			if m.stage.semanticView || m.stage.lines[m.stage.offset].NewLine != entry.NewLine {
				t.Fatalf("semantic jump did not reach line %d, offset=%d", entry.NewLine, m.stage.offset)
			}
		})
	}
}

func TestV24BSemanticMouseDoubleClickInScrolledViewport(t *testing.T) {
	data := &model.SemanticDataDiff{}
	hunk := model.DiffHunk{Header: "@@ -0,0 +1,70 @@", NewStart: 1, NewCount: 70}
	for line := 1; line <= hunk.NewCount; line++ {
		path := fmt.Sprintf("field%02d", line)
		data.Entries = append(data.Entries, model.SemanticDataEntry{Path: path, Status: "A", NewValue: "value", NewLine: line})
		hunk.Lines = append(hunk.Lines, model.DiffLine{Kind: model.DiffAddition, NewLine: line, Text: path})
	}
	for _, test := range []struct {
		name  string
		wheel bool
	}{{"stable click", false}, {"wheel between clicks", true}} {
		t.Run(test.name, func(t *testing.T) {
			m := v24DiffApp(t, "fields.json")
			v24SetPatch(m, model.FileDiff{Kind: model.DiffKindText, Hunks: []model.DiffHunk{hunk}, SemanticData: data})
			keys(t, m, "t")
			s := &m.stage
			s.semanticCursor = 35
			r := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
			file, _ := s.file()
			header, _ := m.diffHeader(file, r.w)
			const row = 2
			y := len(header) + row
			i := visibleStart(s.semanticCursor, len(data.Entries), r.h-len(header)) + row
			mouse := func(button tea.MouseButton) {
				m.Update(tea.MouseMsg{X: r.x + 2, Y: r.y + y, Action: tea.MouseActionPress, Button: button})
			}
			entryAtPointer := func(i int) {
				t.Helper()
				if !s.showSemantic() {
					t.Fatal("view switched before the second click on the same entry")
				}
				assertContains(t, ansi.Strip(m.patchLines(r.w, r.h)[y]), data.Entries[i].Path)
			}
			entryAtPointer(i)
			mouse(tea.MouseButtonLeft)
			entryAtPointer(i)
			if s.semanticCursor != i {
				t.Fatalf("selected entry %d, want %d", s.semanticCursor, i)
			}
			if test.wheel {
				mouse(tea.MouseButtonWheelDown)
				i += 3
				entryAtPointer(i)
				mouse(tea.MouseButtonLeft)
				entryAtPointer(i)
			}
			mouse(tea.MouseButtonLeft)
			if want := data.Entries[i].NewLine; s.showSemantic() || s.lines[s.offset].NewLine != want {
				t.Fatalf("double click did not jump to text line %d, offset=%d", want, s.offset)
			}
		})
	}
}

func v24Workbook(t *testing.T, weapon string) string {
	t.Helper()
	var buf bytes.Buffer
	book := zip.NewWriter(&buf)
	sheet := func(name string) string {
		return `<worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>id</t></is></c><c r="B1" t="inlineStr"><is><t>name</t></is></c></row><row r="2"><c r="A2"><v>42</v></c><c r="B2" t="inlineStr"><is><t>` + name + `</t></is></c></row></sheetData></worksheet>`
	}
	for name, data := range map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="rel"><sheets><sheet name="Armor" sheetId="1" r:id="a"/><sheet name="Weapons" sheetId="2" r:id="w"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="a" Target="worksheets/armor.xml"/><Relationship Id="w" Target="worksheets/weapons.xml"/></Relationships>`,
		"xl/worksheets/armor.xml":    sheet("Shield"),
		"xl/worksheets/weapons.xml":  sheet(weapon),
	} {
		f, err := book.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestV24BTableFormatsThroughGit(t *testing.T) {
	w := newTestWorkspace(t)
	for _, fixture := range []struct{ name, old, next string }{
		{"items.csv", "id,name,attack,tier\n42,Blade,10,common\n43,Staff,5,rare\n", "id,name,attack,tier\n42,Sword,15,epic\n43,Staff,5,rare\n"},
		{"items.xlsx", v24Workbook(t, "Blade"), v24Workbook(t, "Sword")},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			writeFile(t, w.clean, fixture.name, fixture.old)
			if err := w.svc.Diff.StageFiles(t.Context(), w.clean, []string{fixture.name}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.Diff.Commit(t.Context(), w.clean, diff.CommitOptions{Message: "Table fixture"}); err != nil {
				t.Fatal(err)
			}
			writeFile(t, w.clean, fixture.name, fixture.next)
			m := v24DiffApp(t, fixture.name)
			m.svc, m.active.repo.Path = w.svc, w.clean
			drain(t, m, m.loadPatch(false))
			s := &m.stage
			if !s.showTable() || !s.changedOnly || len(s.tableRows) != 1 {
				t.Fatalf("table default: %+v", s.patch.Table)
			}
			plain := func() string { return ansi.Strip(strings.Join(m.patchLines(88, 16), "\n")) }
			assertContains(t, plain(), "42", "Blade → Sword", "Old: Blade", "New: Sword", "Row 1/1")
			if fixture.name == "items.xlsx" {
				if s.tableSheet().Name != "Weapons" || s.hasRawTable() {
					t.Fatal("XLSX did not open first changed sheet")
				}
				keys(t, m, "{")
				if s.tableSheet().Name != "Armor" || s.changedOnly {
					t.Fatal("unchanged worksheet not selected")
				}
				_, cols := m.tableTabs(88)
				x := slices.Index(cols, 1)
				if x < 0 {
					t.Fatal("second tab missing")
				}
				m.mouseDiff(rect{w: 88, h: 16}, x, 1, 0)
				if s.tableSheet().Name != "Weapons" {
					t.Fatal("sheet click did not select second tab")
				}
				keys(t, m, "{", "}")
			} else {
				keys(t, m, "d")
				if len(s.tableRows) != 2 {
					t.Fatal("changed-only toggle did not reveal unchanged row")
				}
				special(m, tea.KeyRight)
				assertContains(t, plain(), "42", "15", "Cols 2–3/3")
				if s.colOffset != 1 {
					t.Fatal("table column pan did not reach table state")
				}
				keys(t, m, "^", "t")
				if s.showTable() || !s.tableRaw {
					t.Fatal("CSV raw toggle failed")
				}
				assertContains(t, plain(), "@@", "Sword")
				keys(t, m, "t")
			}
			keys(t, m, "f")
			view := ansi.Strip(m.View())
			assertContains(t, view, "Table Format", "Mova 4-row", "Headerless")
			if strings.Count(view, "[Enter] Apply") != 1 {
				t.Fatalf("duplicate or missing picker footer: %s", view)
			}
			keys(t, m, "j", "enter")
			if s.tableOpts.Format != "standard" || s.tableSheet().HeaderMode != "standard" {
				t.Fatal("format did not reach diff service")
			}
			keys(t, m, "K")
			view = ansi.Strip(m.View())
			assertContains(t, view, "[Space] Toggle", "[Enter] Apply", "[Esc] Cancel")
			if strings.Count(view, "[Enter] Apply") != 1 {
				t.Fatalf("duplicate key picker footer: %s", view)
			}
			keys(t, m, "j", "enter")
			if !s.tableOpts.AlignByRow || s.tableSheet().KeyColumn != "" {
				t.Fatal("Row # did not reach diff service")
			}
			keys(t, m, "K", "j", "space", "j", "space", "enter")
			if !slices.Equal(s.tableOpts.Keys, []string{"id", "name"}) || s.tableSheet().KeyColumn != "id + name" {
				t.Fatalf("composite table key: %+v / %+v", s.tableOpts, s.tableSheet())
			}
		})
	}
}

func TestV24BTableCopyDeletedCellAndNarrowToolbar(t *testing.T) {
	m := v24DiffApp(t, "items.csv")
	p := v24TextPatch()
	p.Kind, p.Table = model.DiffKindTable, &model.TableDiff{Sheets: []model.TableSheetDiff{{
		Name: "items.csv", HeaderMode: "standard", KeyColumn: "id", Status: "M", Removed: 1, Modified: 1,
		Columns: []model.TableColumn{{Name: "id"}, {Name: "name"}},
		Rows: []model.TableRow{
			{Status: "D", Key: "1", Cells: []model.TableCell{{Old: "1"}, {Old: "Blade", Changed: true}}},
			{Status: "M", Key: "2", Cells: []model.TableCell{{Old: "2", New: "2"}, {Old: "Staff", Changed: true}}},
		},
	}}}
	v24SetPatch(m, p)
	t.Run("copy", func(t *testing.T) {
		var clipboard bytes.Buffer
		m.output = &clipboard
		keys(t, m, "y")
		if want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("Blade")) + "\x07"; clipboard.String() != want {
			t.Fatalf("deleted cell clipboard = %q, want %q", clipboard.String(), want)
		}
		clipboard.Reset()
		keys(t, m, "j", "y")
		if got := clipboard.String(); got != "\x1b]52;c;\x07" {
			t.Fatalf("cleared cell clipboard = %q, want empty value", got)
		}
	})
	t.Run("toolbar", func(t *testing.T) {
		r := m.stageRects(m.layoutRects().panes[paneStage].inner()).diff
		if r.w != 58 {
			t.Fatalf("expected 58-column diff at 144×40, got %d", r.w)
		}
		lines := m.patchLines(r.w, r.h)
		assertContains(t, ansi.Strip(lines[0]), "Table", "Raw")
		for _, name := range []string{"id", "an unusually wide CSV key column name"} {
			p.Table.Sheets[0].KeyColumn = name
			toolbar := ansi.Strip(m.patchLines(r.w, r.h)[2])
			assertContains(t, toolbar, "d Changed Only", "f Standard", "+0 −1 ~1 ↕0")
			if strings.Contains(toolbar, "…") || strings.Contains(toolbar, "Raw") || lipgloss.Width(toolbar) != r.w {
				t.Fatalf("unexpected toolbar at %d columns: %q", r.w, toolbar)
			}
			if strings.Contains(toolbar, "K Key: "+name) != (name == "id") {
				t.Fatalf("key chip did not fit or drop as a unit: %q", toolbar)
			}
		}
	})
}

func v24ImagePatch(t *testing.T) model.FileDiff {
	t.Helper()
	pngBytes := func(fill color.NRGBA) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, 32, 16))
		for y := range 16 {
			for x := range 32 {
				if x+y > 4 {
					img.SetNRGBA(x, y, fill)
				}
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	old, next, pixels := pngBytes(color.NRGBA{R: 240, A: 255}), pngBytes(color.NRGBA{G: 210, A: 180}), pngBytes(color.NRGBA{B: 255, A: 255})
	return model.FileDiff{Kind: model.DiffKindImage, IsBinary: true, Image: &model.ImageDiff{
		Old:     &model.ImageSide{Data: old, Format: "png", Width: 32, Height: 16, ByteSize: int64(len(old))},
		New:     &model.ImageSide{Data: next, Format: "png", Width: 32, Height: 16, ByteSize: int64(len(next))},
		DiffPNG: pixels, ChangedPercent: 12.50, ChangedPixels: 64, TotalPixels: 512,
	}}
}

func TestV24BImageThumbnailAndFallback(t *testing.T) {
	useDarkTrueColor(t)
	t.Setenv("NO_COLOR", "")
	m := v24DiffApp(t, "icon.png")
	p := v24ImagePatch(t)
	v24SetPatch(m, p)
	imageAt := func(w, h int) string { return strings.Join(m.patchLines(w, h), "\n") }
	plain := ansi.Strip(imageAt(72, 18))
	assertContains(t, plain, "PNG · Modified", "32×16", "12.50%", "64 / 512 px", "OLD", "NEW", "▀")
	assertContains(t, imageAt(72, 18), "38;2", "48;2")
	keys(t, m, "v")
	assertContains(t, ansi.Strip(imageAt(72, 18)), "PIXEL DIFF", "▀")
	for _, bounds := range [][2]int{{43, 18}, {72, 13}} {
		if strings.Contains(imageAt(bounds[0], bounds[1]), "▀") {
			t.Fatal("thumbnail shown below minimum dimensions")
		}
	}
	t.Setenv("NO_COLOR", "1")
	if strings.Contains(imageAt(72, 18), "▀") {
		t.Fatal("thumbnail shown in NO_COLOR")
	}
	t.Setenv("NO_COLOR", "")
	r := lipgloss.NewRenderer(io.Discard)
	r.SetColorProfile(termenv.ANSI256)
	lipgloss.SetDefaultRenderer(r)
	if strings.Contains(imageAt(72, 18), "▀") {
		t.Fatal("thumbnail shown in ANSI-256")
	}
	r.SetColorProfile(termenv.TrueColor)
	p.Image.Old.Format, p.Image.New.Format, p.Image.DiffPNG = "svg", "svg", nil
	v24SetPatch(m, p)
	plain = ansi.Strip(imageAt(72, 18))
	assertContains(t, plain, "SVG · Modified", "32×16")
	if strings.Contains(plain, "▀") {
		t.Fatal("SVG should use metadata")
	}
}

func TestV24BDiffGeometryMatrix(t *testing.T) {
	previous := lipgloss.DefaultRenderer()
	t.Cleanup(func() { lipgloss.SetDefaultRenderer(previous) })
	img := v24ImagePatch(t)
	for _, appearance := range []string{"dark", "light", "NO_COLOR"} {
		t.Run(appearance, func(t *testing.T) {
			t.Setenv("NO_COLOR", "")
			r := lipgloss.NewRenderer(io.Discard)
			r.SetHasDarkBackground(appearance == "dark")
			if appearance == "NO_COLOR" {
				t.Setenv("NO_COLOR", "1")
				r.SetColorProfile(termenv.Ascii)
			} else {
				r.SetColorProfile(termenv.TrueColor)
			}
			lipgloss.SetDefaultRenderer(r)
			for _, size := range [][2]int{{80, 24}, {104, 30}, {120, 36}, {140, 38}, {144, 40}, {160, 48}} {
				t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
					for _, mode := range []string{"text", "split", "ast", "semantic", "table", "image"} {
						t.Run(mode, func(t *testing.T) {
							m := v24DiffApp(t, "目录/长名字-"+strings.Repeat("wide", 12)+".go")
							m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
							p := v24TextPatch()
							s := &m.stage
							switch mode {
							case "split":
								s.split = true
							case "ast":
								p.Structure = &model.StructuralDiff{Mode: "structural", CommentOnly: true, Moves: []model.MovedBlock{{Kind: "func", Name: "Render", Modified: true, HunkLines: p.Hunks[0].Lines}}}
								s.movesOpen, s.moveExpanded = true, map[int]bool{0: true}
							case "semantic":
								p.SemanticData = &model.SemanticDataDiff{Entries: []model.SemanticDataEntry{{Path: "value.字符串", Status: "M", OldValue: strings.Repeat("全", 60), NewValue: "new"}}}
								s.semanticView = true
							case "table":
								p.Kind = model.DiffKindTable
								p.Table = &model.TableDiff{Sheets: []model.TableSheetDiff{{Name: "Items", HeaderMode: "mova", KeyColumn: "id", Status: "M", Modified: 1, SkippedBlankRows: 2, Columns: []model.TableColumn{{Name: "id"}, {Name: "larger field"}}, Rows: []model.TableRow{{Key: "42", Status: "M", Cells: []model.TableCell{{Old: "42", New: "42"}, {Old: strings.Repeat("宽", 100), New: "VALUE", Changed: true}}}}}}}
							case "image":
								p = img
							}
							v24SetPatch(m, p)
							for _, zoom := range []bool{false, true} {
								m.zoom = zoom
								view := m.View()
								assertViewSize(t, view, size[0], size[1])
								if strings.Contains(ansi.Strip(m.footer()), "…") {
									t.Fatalf("clipped footer: %s", m.footer())
								}
							}
							if mode == "table" {
								for _, key := range []string{"f", "K", "enter"} {
									m.tableKey(key)
									assertViewSize(t, m.View(), size[0], size[1])
									m.dialog = nil
								}
							}
						})
					}
				})
			}
		})
	}
}

func TestV24BWhitespaceAndDiffActions(t *testing.T) {
	w := newTestWorkspace(t)
	writeFile(t, w.clean, "baseline.go", "package baseline   \n")
	m := v24DiffApp(t, "baseline.go")
	m.cfg, m.svc, m.active.repo.Path = w.cfg, w.svc, w.clean
	m.configPath = w.configPath
	drain(t, m, m.loadPatch(false))
	if len(m.stage.patch.Hunks) != 1 {
		t.Fatal("fixture should contain a whitespace hunk")
	}
	actions := m.diffActions()
	i := slices.IndexFunc(actions, func(a paletteAction) bool { return a.key == "w" })
	if i < 0 {
		t.Fatal("palette missing whitespace action")
	}
	drain(t, m, m.runPaletteAction(actions[i]))
	if !m.cfg.UI.IgnoreWhitespace || len(m.stage.patch.Hunks) != 0 {
		t.Fatal("whitespace preference did not reload patch")
	}
	r := rect{w: 80, h: 16}
	file, _ := m.stage.file()
	_, buttons := m.diffHeader(file, r.w)
	i = slices.IndexFunc(buttons, func(b diffButton) bool { return b.key == "w" })
	if i < 0 {
		t.Fatal("missing active whitespace chip on empty patch")
	}
	b := buttons[i]
	drain(t, m, m.mouseDiff(r, b.x, b.y, 0))
	if m.cfg.UI.IgnoreWhitespace || len(m.stage.patch.Hunks) != 1 {
		t.Fatal("whitespace chip failed to restore patch")
	}
	cfg, err := config.Load(m.configPath)
	if err != nil || cfg.UI.IgnoreWhitespace {
		t.Fatalf("whitespace save failed: %v, %v", cfg, err)
	}
	m.stage.oldPtr = &model.LFSPointer{OID: strings.Repeat("a", 64), SizeBytes: 1024}
	keys(t, m, "w")
	if !m.stage.raw || m.cfg.UI.IgnoreWhitespace || m.textDiffLayout(80, 16, 1).minimap {
		t.Fatal("LFS raw pointer collided with whitespace or minimap")
	}
	keys(t, m, "w")
	if m.stage.raw {
		t.Fatal("LFS pointer card did not return")
	}

	p := v24TextPatch()
	p.Structure = &model.StructuralDiff{Mode: "structural", Moves: []model.MovedBlock{{Kind: "func", Name: "compare", HunkLines: p.Hunks[0].Lines}}}
	v24SetPatch(m, p)
	actions = m.diffActions()
	for _, key := range []string{"V", "w", "f", "I", "m", "e", "+"} {
		if !slices.ContainsFunc(actions, func(a paletteAction) bool { return a.key == key }) {
			t.Errorf("missing %q palette action", key)
		}
	}
	_, buttons = m.diffHeader(file, r.w)
	for _, b := range buttons {
		if b.key == "m" {
			m.mouseDiff(r, b.x, b.y, 0)
		}
	}
	if !m.stage.movesOpen {
		t.Fatal("moved chip did not open drawer")
	}
	header, _ := m.diffHeader(file, r.w)
	m.mouseDiff(r, 5, len(header), 0)
	if !m.stage.moveExpanded[0] {
		t.Fatal("moved card click did not toggle compare")
	}
}

func TestV24BLongCellAndProtectionCards(t *testing.T) {
	m := v24DiffApp(t, "items.xlsx")
	old, next := strings.Repeat("旧", 130), strings.Repeat("新", 130)
	p := model.FileDiff{Kind: model.DiffKindTable, Table: &model.TableDiff{Sheets: []model.TableSheetDiff{{
		Name: "Sheet", Status: "M", Modified: 1, Columns: []model.TableColumn{{Name: "message"}},
		Rows: []model.TableRow{{Status: "M", Key: "1", Cells: []model.TableCell{{Old: old, New: next, Changed: true}}}},
	}}}}
	v24SetPatch(m, p)
	assertContains(t, ansi.Strip(strings.Join(m.patchLines(68, 12), "\n")), "Old: 旧", "New: 新")
	keys(t, m, "enter")
	if m.dialog == nil || m.dialog.kind != "table-cell" {
		t.Fatal("missing full cell inspection")
	}
	_, _, lines, _, _ := m.tableDialogContent(m.dialog, 35)
	raw := ansi.Strip(strings.Join(lines, ""))
	assertContains(t, raw, old, next)
	var clipboard bytes.Buffer
	m.output = &clipboard
	keys(t, m, "y")
	assertContains(t, clipboard.String(), base64.StdEncoding.EncodeToString([]byte(next)))
	keys(t, m, "esc")
	p.Table.TooLarge = true
	v24SetPatch(m, p)
	assertContains(t, ansi.Strip(strings.Join(m.patchLines(68, 12), "\n")), "Table exceeds 16 MiB", "[o] Open In")
	p.Table.TooLarge, p.Table.Error = false, "Invalid workbook"
	v24SetPatch(m, p)
	assertContains(t, ansi.Strip(strings.Join(m.patchLines(68, 12), "\n")), "Invalid workbook")
}

func TestTUIMovaTableHeadersWidthsStackingAndChangedCols(t *testing.T) {
	m := v24DiffApp(t, "loot.xlsx")
	oldLoot := "2_800003_20|2_800004_10"
	newLoot := "2_300161_500|2_9900411_12000|2_9900412_800"
	p := model.FileDiff{Kind: model.DiffKindTable, Table: &model.TableDiff{Sheets: []model.TableSheetDiff{{
		Name: "Loot", HeaderMode: "mova", HeaderNameRow: 2, KeyColumn: "id", Status: "M", Modified: 1,
		Columns: []model.TableColumn{
			{Name: "id", HeaderRows: []string{"all", "int", "id", "编号"}},
			{Name: "qty", HeaderRows: []string{"all", "int", "qty", "数量"}},
			{Name: "rewards", HeaderRows: []string{"all", "Array(LootConfig)", "rewards", "奖励"}},
			{Name: "unused", HeaderRows: []string{"server", "int", "unused", "保留"}},
		},
		Rows: []model.TableRow{{
			Key: "1001", OldRow: 5, NewRow: 5, Status: "M",
			Cells: []model.TableCell{
				{Old: "1001", New: "1001"},
				{Old: "1", New: "2", Changed: true},
				{Old: oldLoot, New: newLoot, Changed: true},
				{Old: "0", New: "0"},
			},
		}},
	}}}}
	v24SetPatch(m, p)
	render := func() string { return ansi.Strip(strings.Join(m.patchLines(100, 18), "\n")) }

	// Content-aware column widths allocate more space to long rewards than short qty.
	grid := m.stage.tableGrid(100)
	if len(grid.colW) < 2 || grid.colW[1] <= grid.colW[0] {
		t.Fatalf("expected rewards column wider than qty: cols=%v colW=%v", grid.cols, grid.colW)
	}

	// Default view shows Mova H1/H2/H4 header rows + stacked −/+ lines for long modified cell.
	out := render()
	assertContains(t, out, "H1", "H2", "H4", "Array(LootConfig)", "rewards", "奖励", "− "+oldLoot, "+ 2_300161_500")

	// Pressing m hides extra header rows and shows compact subtitle in header; pressing m restores them.
	keys(t, m, "m")
	out = render()
	if strings.Contains(out, " H2 ") || strings.Contains(out, " H4 ") {
		t.Fatalf("m did not collapse multi-row headers:\n%s", out)
	}
	assertContains(t, out, "rewards · 奖励")
	keys(t, m, "m")
	assertContains(t, render(), "H1", "H2", "H4")

	// Pressing D hides untouched column (unused / 保留) and keeps changed columns.
	keys(t, m, "D")
	out = render()
	if strings.Contains(out, "unused") || strings.Contains(out, "保留") {
		t.Fatalf("D did not filter unchanged columns:\n%s", out)
	}
	assertContains(t, out, "qty", "rewards")
	keys(t, m, "D")
	assertContains(t, render(), "unused")

	// Enter opens full cell inspector with all 4 Mova header rows; Y copies Old, y copies New.
	special(m, tea.KeyRight)
	keys(t, m, "enter")
	if m.dialog == nil || m.dialog.kind != "table-cell" {
		t.Fatal("Enter did not open table-cell inspector")
	}
	_, _, lines, _, _ := m.tableDialogContent(m.dialog, 60)
	dialogText := ansi.Strip(strings.Join(lines, "\n"))
	assertContains(t, dialogText, "H1: all", "H2: Array(LootConfig)", "H3: rewards", "H4: 奖励", oldLoot, newLoot)

	var clipboard bytes.Buffer
	m.output = &clipboard
	keys(t, m, "Y")
	if want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(oldLoot)) + "\x07"; clipboard.String() != want {
		t.Fatalf("Y in table-cell did not copy Old value: got %q, want %q", clipboard.String(), want)
	}
	clipboard.Reset()
	keys(t, m, "y")
	if want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(newLoot)) + "\x07"; clipboard.String() != want {
		t.Fatalf("y in table-cell did not copy New value: got %q, want %q", clipboard.String(), want)
	}
}
