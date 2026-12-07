package views

import (
	"testing"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	"github.com/egoist/mygo/ui"
)

func TestComponentsRenderAndInteract(t *testing.T) {
	p := theme.Dark()
	clicked := false
	toggled := false
	hunkClicked := false

	tester := ui.NewTester(func() {
		ui.Themed(p.UITheme()).Children(func() {
			ui.Column().Children(func() {
				StatusDot(p, model.HealthOK)
				StatusDot(p, model.HealthWarn)
				StatusDot(p, model.HealthError)
				Badge(p, "2wt", p.WorktreeBadge, p.WorktreeBadgeBg)
				GitStatusBadge(p, "M")
				GitStatusBadge(p, "A")
				GitStatusBadge(p, "D")
				FilterChip(p, "Dirty", true, 4, func() { clicked = true })
				SectionHeader(p, "pineapple", 8, true, func() { toggled = true }, func() {
					HunkActionPill(p, "Stage Hunk", false, func() { hunkClicked = true })
				})
				HairlineH(p)
				ActionButton(p, "Commit", BtnPrimary, false, nil)
				ActionButton(p, "Discard", BtnDanger, true, nil)
				DiffLineView(p, model.DiffLine{
					Kind:    model.DiffAddition,
					Text:    "return nil",
					NewLine: 42,
					Tokens: []model.HighlightToken{
						{Text: "return", Type: "Keyword"},
						{Text: " ", Type: "Text"},
						{Text: "nil", Type: "KeywordConstant"},
					},
				}, true)
				DiffLineView(p, model.DiffLine{
					Kind:    model.DiffDeletion,
					Text:    "return err",
					OldLine: 41,
				}, true)
				EmptyState(p, "Working tree clean", "No unstaged changes")
			})
		})
	}, 640, 480)

	if !tester.HasText("PINEAPPLE") {
		t.Error("expected uppercase section header PINEAPPLE")
	}
	if !tester.HasText("Working tree clean") {
		t.Error("expected EmptyState title")
	}
	if !tester.HasText("return") {
		t.Error("expected diff token text")
	}

	if err := tester.Click("Dirty"); err != nil {
		t.Fatalf("click FilterChip: %v", err)
	}
	if !clicked {
		t.Error("FilterChip onClick did not fire")
	}

	if err := tester.Click("PINEAPPLE"); err != nil {
		t.Fatalf("click SectionHeader: %v", err)
	}
	if !toggled {
		t.Error("SectionHeader onToggle did not fire")
	}

	if err := tester.Click("Stage Hunk"); err != nil {
		t.Fatalf("click HunkActionPill: %v", err)
	}
	if !hunkClicked {
		t.Error("HunkActionPill onClick did not fire")
	}
}
