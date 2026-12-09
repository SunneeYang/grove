package views

import (
	"fmt"
	"slices"
	"strconv"

	"grove/cmd/grove-gui/theme"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// HealthModal renders the centered repository health inspection and one-click
// maintenance dialog when vm.HealthModalOpen is true.
func HealthModal(p theme.Palette, vm ViewModel, act Actions) {
	healthModal(func() *ViewModel { return &vm }, func() theme.Palette { return p }, act)
}

func healthModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	windowSize := ui.Current().Size()
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(v, prev bool) {
		if prev && !v {
			safeCall(act.CloseHealthModal)
		}
	})

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(func() s.Color { return palette().Backdrop }), s.Padding(24))
		panel.Style(
			s.Width(560),
			s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(680, max(360, windowSize.Get().Height-48))) }),
			s.Background(func() s.Color { return palette().BgElevated }),
			s.Radius(theme.RadiusModal),
			s.BorderWidth(1),
			s.BorderColor(func() s.Color { return palette().BorderStrong }),
			s.Shadow(func() []s.BoxShadow { return modalShadowFor(palette()) }),
			s.Overflow(s.Clip),
			modalPanelTransition(),
		)

		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			// Modal Header.
			type headerKey struct {
				p        theme.Palette
				repoName string
				status   model.HealthStatus
			}
			ui.DynamicOn(func() headerKey {
				vm := read()
				repoName := ""
				status := model.HealthOK
				if vm.SelectedRepo != nil {
					repoName = vm.SelectedRepo.Name
					status = vm.SelectedRepo.HealthStatus
				}
				if vm.HealthReport != nil {
					if vm.HealthReport.RepoName != "" {
						repoName = vm.HealthReport.RepoName
					}
					status = vm.HealthReport.Status
				}
				return headerKey{p: palette(), repoName: repoName, status: status}
			}, func(k headerKey) {
				p := k.p
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(14, 16),
					s.Gap(8),
					s.Align(s.Center),
					s.NoShrink(true),
				).Children(func() {
					StatusDot(p, k.status)
					title := "Repository Health"
					if k.repoName != "" {
						title = "Repository Health — " + k.repoName
					}
					ui.Text(title).Style(
						s.Grow(1),
						s.MinWidth(0),
						s.FontSize(p.FontModalTitle),
						s.FontWeight(s.Semibold),
						s.TextColor(p.TextPrimary),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
					MiniAction(p, "", "Close health modal", false, act.CloseHealthModal, vecClose)
				})
				HairlineH(p)
			})

			// Scrollable body kept mounted across state updates to preserve scroll position.
			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12)).Children(func() {
					ui.DynamicOn(func() bool {
						vm := read()
						return vm.HealthLoading || vm.HealthReport == nil
					}, func(loading bool) {
						if loading {
							ui.DynamicOn(palette, func(p theme.Palette) {
								ui.Row().Style(s.Width(s.Fill), s.Padding(24, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
									ui.Spinner().Style(s.TextColor(p.Accent))
									ui.Text("Inspecting repository health…").Style(
										s.FontSize(p.FontBodySm),
										s.TextColor(p.TextMuted),
									)
								})
							})
							return
						}

						type reportKey struct {
							p      theme.Palette
							report *model.HealthReport
						}
						ui.DynamicOn(func() reportKey {
							return reportKey{p: palette(), report: read().HealthReport}
						}, func(k reportKey) {
							if k.report == nil {
								return
							}
							p, r := k.p, k.report
							healthMetricsGrid(p, r)

							if len(r.MissingPerfConfig) > 0 {
								ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
									ui.Text("MISSING PERFORMANCE CONFIG").Style(
										s.FontSize(p.FontCaption),
										s.FontWeight(s.Semibold),
										s.LetterSpacing(0.6),
										s.TextColor(p.TextMuted),
									)
									ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
										for _, key := range r.MissingPerfConfig {
											Badge(p, key, p.HealthWarn, p.HealthWarn.Alpha(0.14))
										}
									})
								})
							}

							// Protected refs hardcoded safety callout.
							ui.Column().Style(
								s.Width(s.Fill),
								s.Padding(8, 10),
								s.Gap(3),
								s.Radius(theme.RadiusMd),
								s.Background(p.BgPane),
								s.BorderWidth(1),
								s.BorderColor(p.BorderHairline),
							).Children(func() {
								ui.Text("Protected Refs (Hardcoded Safe List)").Style(
									s.FontSize(p.FontCaption),
									s.FontWeight(s.Semibold),
									s.TextColor(p.TextPrimary),
								)
								ui.Text("Never touched: refs/heads/*, refs/remotes/*, refs/tags/*, refs/stash, refs/orca/*, refs/archive/*").Style(
									s.Font(theme.FontMono),
									s.FontSize(p.FontCaption),
									s.TextColor(p.TextSecondary),
								)
							})
						})

						// Maintenance options checklist.
						type optsKey struct {
							p    theme.Palette
							opts model.MaintenanceOptions
						}
						ui.DynamicOn(func() optsKey {
							return optsKey{p: palette(), opts: read().MaintenanceOpts}
						}, func(k optsKey) {
							healthMaintenanceForm(k.p, k.opts, act)
						})

						// Maintenance execution results summary.
						type resultKey struct {
							p   theme.Palette
							res *model.MaintenanceResult
						}
						ui.DynamicOn(func() resultKey {
							return resultKey{p: palette(), res: read().MaintenanceResult}
						}, func(k resultKey) {
							if k.res != nil {
								healthMaintenanceResults(k.p, k.res)
							}
						})
					})
				})
			})

			// Modal Footer.
			type footerKey struct {
				p       theme.Palette
				dryRun  bool
				running bool
				loading bool
				hasRep  bool
			}
			ui.DynamicOn(func() footerKey {
				vm := read()
				return footerKey{
					p:       palette(),
					dryRun:  vm.MaintenanceOpts.DryRun,
					running: vm.MaintenanceRunning,
					loading: vm.HealthLoading,
					hasRep:  vm.HealthReport != nil,
				}
			}, func(k footerKey) {
				p := k.p
				HairlineH(p)

				runLabel := "Run Maintenance"
				if k.dryRun {
					runLabel = "Preview Maintenance"
				}
				if k.running {
					runLabel = "Running…"
				}
				runDisabled := k.running || k.loading || !k.hasRep

				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(12, 16),
					s.Gap(8),
					s.Align(s.Center),
					s.Background(p.BgPane),
					s.NoShrink(true),
				).Children(func() {
					if k.running {
						ui.Spinner().Style(s.FontSize(p.FontCaption), s.TextColor(p.Accent))
						ui.Text("Running maintenance…").Style(s.FontSize(p.FontCaption), s.TextColor(p.TextMuted))
					}
					ui.Spacer()
					ActionButton(p, "Close", BtnSecondary, false, act.CloseHealthModal)
					ActionButton(p, runLabel, BtnPrimary, runDisabled, act.RunMaintenance)
				})
			})
		})
	})
}

func healthMetricsGrid(p theme.Palette, r *model.HealthReport) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Stretch)).Children(func() {
			healthMetricCell(p, ".git/objects", FormatBytes(r.GitObjectsBytes), "", p.TextPrimary)
			healthMetricCell(p, ".git/lfs", FormatBytes(r.LFSBytes), "", p.TextPrimary)
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Stretch)).Children(func() {
			wtCol := p.TextPrimary
			if r.PrunableWorktrees > 0 {
				wtCol = p.HealthWarn
			}
			healthMetricCell(p, "Prunable Worktrees", strconv.Itoa(r.PrunableWorktrees), "", wtCol)

			refCol := p.TextPrimary
			if len(r.CleanableRefs) > 0 {
				refCol = p.HealthWarn
			}
			healthRefsCell(p, len(r.CleanableRefs), r.CleanableRefCounts, refCol)
		})
	})
}

func healthMetricCell(p theme.Palette, label, value, sub string, valCol s.Color) {
	ui.Column().Style(
		s.Grow(1),
		s.Basis(0),
		s.MinWidth(0),
		s.Padding(10, 12),
		s.Gap(4),
		s.Radius(theme.RadiusMd),
		s.Background(p.BgPane),
		s.BorderWidth(1),
		s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(p.FontCaption),
			s.FontWeight(s.Medium),
			s.TextColor(p.TextMuted),
			s.SingleLine(true),
		)
		ui.Text(value).Style(
			s.Font(theme.FontMono),
			s.FontSize(p.FontModalTitle),
			s.FontWeight(s.Semibold),
			s.FontFeatures("tnum"),
			s.TextColor(valCol),
			s.SingleLine(true),
		)
		if sub != "" {
			ui.Text(sub).Style(
				s.FontSize(p.FontCaption),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)
		}
	})
}

func healthRefsCell(p theme.Palette, total int, counts map[string]int, valCol s.Color) {
	prefixes := make([]string, 0, len(counts))
	for k, v := range counts {
		if v > 0 {
			prefixes = append(prefixes, k)
		}
	}
	slices.Sort(prefixes)

	ui.Column().Style(
		s.Grow(1),
		s.Basis(0),
		s.MinWidth(0),
		s.Padding(10, 12),
		s.Gap(4),
		s.Radius(theme.RadiusMd),
		s.Background(p.BgPane),
		s.BorderWidth(1),
		s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Text("Cleanable Agent Refs").Style(
			s.FontSize(p.FontCaption),
			s.FontWeight(s.Medium),
			s.TextColor(p.TextMuted),
			s.SingleLine(true),
		)
		ui.Text(strconv.Itoa(total)).Style(
			s.Font(theme.FontMono),
			s.FontSize(p.FontModalTitle),
			s.FontWeight(s.Semibold),
			s.FontFeatures("tnum"),
			s.TextColor(valCol),
			s.SingleLine(true),
		)
		if len(prefixes) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Wrap(true)).Children(func() {
				for _, pref := range prefixes {
					Badge(p, fmt.Sprintf("%s %d", pref, counts[pref]), p.TextSecondary, p.BgControl)
				}
			})
		}
	})
}

func healthMaintenanceForm(p theme.Palette, opts model.MaintenanceOptions, act Actions) {
	toggle := func(apply func(*model.MaintenanceOptions, bool), current bool, label string) {
		sig := ui.NewSignal(current)
		ui.Checkbox(sig, label).
			OnChange(func() {
				if act.UpdateMaintenanceOpts == nil {
					return
				}
				next := opts
				apply(&next, sig.Get())
				act.UpdateMaintenanceOpts(next)
			}).
			Style(s.FontSize(p.FontBodySm), s.TextColor(p.TextPrimary))
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text("MAINTENANCE ACTIONS").Style(
			s.FontSize(p.FontCaption),
			s.FontWeight(s.Semibold),
			s.LetterSpacing(0.6),
			s.TextColor(p.TextMuted),
		)
		toggle(func(o *model.MaintenanceOptions, v bool) { o.DryRun = v }, opts.DryRun, "Dry run (preview without modifying repository)")
		toggle(func(o *model.MaintenanceOptions, v bool) { o.PruneLFS = v }, opts.PruneLFS, "Prune stale LFS cache (git lfs prune)")
		toggle(func(o *model.MaintenanceOptions, v bool) { o.PruneWorktrees = v }, opts.PruneWorktrees, "Prune zombie worktrees (git worktree prune)")
		toggle(func(o *model.MaintenanceOptions, v bool) { o.CleanAgentRefs = v }, opts.CleanAgentRefs, "Clean legacy agent refs")
		toggle(func(o *model.MaintenanceOptions, v bool) { o.PackRefs = v }, opts.PackRefs, "Pack refs & write commit-graph")
		toggle(func(o *model.MaintenanceOptions, v bool) { o.EnablePerfConfig = v }, opts.EnablePerfConfig, "Enable big-repo speed config")
		toggle(func(o *model.MaintenanceOptions, v bool) { o.GC = v }, opts.GC, "Run git gc --auto")
		toggle(func(o *model.MaintenanceOptions, v bool) { o.FullGC = v }, opts.FullGC, "Full GC (--prune=now, slower)")
	})
}

func healthMaintenanceResults(p theme.Palette, res *model.MaintenanceResult) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(10, 12),
		s.Gap(6),
		s.Radius(theme.RadiusMd),
		s.Background(p.BgPane),
		s.BorderWidth(1),
		s.BorderColor(p.BorderHairline),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text("EXECUTION RESULTS").Style(
				s.FontSize(p.FontCaption),
				s.FontWeight(s.Semibold),
				s.LetterSpacing(0.6),
				s.TextColor(p.TextMuted),
			)
			if res.DryRun {
				Badge(p, "dry-run", p.Accent, p.AccentSubtle)
			}
			if len(res.DeletedRefs) > 0 {
				Badge(p, fmt.Sprintf("%d refs", len(res.DeletedRefs)), p.HealthOK, p.HealthOK.Alpha(0.14))
			}
		})
		for _, step := range res.Steps {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				col := p.HealthOK
				if step.Error != "" {
					col = p.Danger
				}
				ui.Text(step.Action).Style(
					s.Font(theme.FontMono),
					s.FontSize(p.FontCaption),
					s.FontWeight(s.Semibold),
					s.TextColor(col),
				)
				if step.Output != "" {
					ui.Text(step.Output).Style(
						s.Font(theme.FontMono),
						s.FontSize(p.FontCaption),
						s.TextColor(p.TextSecondary),
					)
				}
				if step.Error != "" {
					ui.Text(step.Error).Style(
						s.Font(theme.FontMono),
						s.FontSize(p.FontCaption),
						s.TextColor(p.Danger),
					)
				}
			})
		}
	})
}
