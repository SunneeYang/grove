package views

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"grove/cmd/grove-gui/theme"
)

type directActionRow struct{ label, keys string }

var directActionRows = []directActionRow{
	{"Close sheet, popover, or Compare", "Esc"},
	{"Discard unstaged file / delete selected branch, tag, stash, or worktree", "⌫ / Del"},
	{"Check out a branch or commit", "Double-click"},
	{"Compare", "⇧ + Click"},
	{"Branch → branch to merge or rebase", "Drag"},
}

func shortcutCommandLabel(vm *ViewModel, spec ShortcutSpec) string {
	if vm == nil {
		return spec.Label
	}
	labels := vm.ExternalMenuLabels()
	switch spec.ID {
	case CmdOpenEditor:
		return labels[0]
	case CmdOpenGitGUI:
		return labels[1]
	case CmdOpenTerminal:
		return labels[2]
	default:
		return spec.Label
	}
}

func shortcutMatches(query string, vm *ViewModel, resolved ResolvedShortcuts, spec ShortcutSpec) bool {
	if spec.Global {
		return settingMatches(query, "GLOBAL HOTKEY", spec.Label, "Toggle Grove from any app.",
			resolved.Display(spec.ID), resolved.Accelerator(spec.ID), "keyboard shortcuts", "global")
	}
	return settingMatches(query, strings.ToUpper(spec.Section), shortcutCommandLabel(vm, spec), spec.Label,
		resolved.Display(spec.ID), resolved.Accelerator(spec.ID), "keyboard shortcuts")
}

func directActionMatches(query string, row directActionRow) bool {
	return settingMatches(query, "DIRECT ACTIONS", row.label, row.keys, "keyboard shortcuts")
}

func settingsShortcutsSearchCount(read func() *ViewModel, query string) int {
	vm := read()
	resolved := ResolveShortcutsFor(vm)
	count := 0
	for _, spec := range ShortcutDefs() {
		if shortcutMatches(query, vm, resolved, spec) {
			count++
		}
	}
	for _, row := range directActionRows {
		if directActionMatches(query, row) {
			count++
		}
	}
	return count
}

func settingsShortcuts(read func() *ViewModel, palette settingsPalette, act Actions, recordingShortcut *ui.Signal[bool], query string) {
	vm := ui.Untrack(read)
	resolved := ResolveShortcutsFor(vm)

	if spec, ok := ShortcutDef(CmdGlobalToggleWindow); ok && shortcutMatches(query, vm, resolved, spec) {
		settingsGroup(palette, "GLOBAL HOTKEY", "", func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Wrap(true)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Basis(220), s.MinWidth(180), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(spec.Label).Style(s.FontWeight(s.Medium), palette.style(func(p theme.Palette) s.Attr {
							return s.Of(s.FontSize(p.FontBody), s.TextColor(p.TextPrimary))
						}))
						shortcutOverriddenDot(read, palette, spec.ID)
					})
					settingsCaption(palette, "Toggle Grove from any app.").Style(palette.style(func(p theme.Palette) s.Attr {
						return s.Of(s.FontSize(min(p.FontBodySm, 14)), s.TextColor(p.TextSecondary))
					}))
				})
				ui.Row().Style(s.Align(s.Center), s.Justify(s.End), s.Gap(6), s.NoShrink(true)).Children(func() {
					shortcutRowControls(read, palette, act, recordingShortcut, spec, spec.Label)
				})
			})
			ui.Show(func() bool { return read().GlobalHotkeyError != "" }, func() {
				settingsCaption(palette, func() string { return read().GlobalHotkeyError }).Style(
					s.MarginTop(6),
					s.TextColor(func() s.Color { return palette().Danger }),
				)
			})
		})
	}

	type sectionGroup struct {
		title string
		specs []ShortcutSpec
	}
	var groups []sectionGroup
	groupIdx := make(map[string]int)
	for _, spec := range ShortcutDefs() {
		if spec.Global || !shortcutMatches(query, vm, resolved, spec) {
			continue
		}
		title := strings.ToUpper(spec.Section)
		idx, exists := groupIdx[title]
		if !exists {
			idx = len(groups)
			groupIdx[title] = idx
			groups = append(groups, sectionGroup{title: title})
		}
		groups[idx].specs = append(groups[idx].specs, spec)
	}
	for _, group := range groups {
		var rows []func()
		for _, spec := range group.specs {
			rowLabel := shortcutCommandLabel(vm, spec)
			rows = append(rows, func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Wrap(true)).Children(func() {
					ui.Row().Style(s.Grow(1), s.Basis(220), s.MinWidth(160), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(func() string { return shortcutCommandLabel(read(), spec) }).Style(
							s.FontWeight(s.Medium),
							palette.style(func(p theme.Palette) s.Attr {
								return s.Of(s.FontSize(p.FontBody), s.TextColor(p.TextPrimary))
							}),
						)
						shortcutOverriddenDot(read, palette, spec.ID)
					})
					ui.Row().Style(s.Align(s.Center), s.Justify(s.End), s.Gap(6), s.NoShrink(true)).Children(func() {
						shortcutRowControls(read, palette, act, recordingShortcut, spec, rowLabel)
					})
				})
			})
		}
		settingsGroup(palette, group.title, "", rows...)
	}

	var directRows []func()
	for _, row := range directActionRows {
		if !directActionMatches(query, row) {
			continue
		}
		directRows = append(directRows, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Wrap(true)).Children(func() {
				ui.Text(row.label).Style(s.Grow(1), s.Basis(220), s.MinWidth(160), palette.style(func(p theme.Palette) s.Attr {
					return s.Of(s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary))
				}))
				settingsKeycap(palette, row.keys)
			})
		})
	}
	settingsGroup(palette, "DIRECT ACTIONS", "", directRows...)
}

func shortcutOverriddenDot(read func() *ViewModel, palette settingsPalette, id string) {
	ui.Show(func() bool { return ResolveShortcutsFor(read()).IsOverridden(id) }, func() {
		ui.Box().Tooltip("Modified from default").Style(
			s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
			s.Background(func() s.Color { return palette().Accent }),
		)
	})
}

func shortcutRowControls(read func() *ViewModel, palette settingsPalette, act Actions, recordingShortcut *ui.Signal[bool], spec ShortcutSpec, label string) {
	binding := func() ui.KeyShortcut { return ResolveShortcutsFor(read()).Binding(spec.ID) }
	initial := ui.Untrack(binding)
	sig := ui.NewSignal(initial)
	synced := initial
	ui.Watch(binding, func(v, _ ui.KeyShortcut) {
		synced = v
		if sig.Peek() != v {
			sig.Set(v)
		}
	})
	ui.Watch(sig.Get, func(v, _ ui.KeyShortcut) {
		if v == synced {
			return
		}
		synced = v
		if act.SetShortcut != nil {
			act.SetShortcut(spec.ID, PortableAccelerator(v))
		}
	})

	ui.Show(func() bool { return ResolveShortcutsFor(read()).IsOverridden(spec.ID) }, func() {
		actionButton(palette, "Reset", func() ButtonVariant { return BtnGhost },
			func() bool { return act.ResetShortcut == nil },
			func() { act.ResetShortcut(spec.ID) },
		).Label("Reset " + label).Tooltip("Reset to default").Style(s.Height(28), s.Padding(0, 8))
	})

	ui.ShortcutRecorder(sig).
		Label(label).
		Placeholder("Unbound").
		Validate(func(k ui.KeyShortcut) error {
			if owner, reserved := IsReservedShortcut(k); reserved {
				return fmt.Errorf("Reserved by %s", owner)
			}
			if owner, taken := ResolveShortcutsFor(read()).OwnerOf(k, spec.ID); taken {
				return fmt.Errorf("Used by %s", owner)
			}
			return nil
		}).
		OnRecording(func(recording bool) {
			recordingShortcut.Set(recording)
			if act.PauseGlobalHotkey != nil {
				act.PauseGlobalHotkey(recording)
			}
		}).
		Style(s.MinWidth(168), s.Width(180), s.NoShrink(true), palette.style(func(p theme.Palette) s.Attr {
			return s.Of(s.FontSize(min(p.FontBodySm, 13)))
		}))
}
