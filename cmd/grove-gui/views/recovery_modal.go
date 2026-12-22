package views

import (
	"cmp"
	"fmt"
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func recoveryDialogTitle(diag app.GitErrorDiagnosis) string {
	switch diag.Kind {
	case app.GitErrorPushRemoteAhead:
		return "Push rejected"
	case app.GitErrorPullDiverged:
		return "Branches diverged"
	case app.GitErrorDirtyWorkingTree:
		return "Uncommitted changes"
	case app.GitErrorNoUpstream:
		return "No upstream branch"
	case app.GitErrorAuthFailed:
		return "Authentication failed"
	case app.GitErrorIdentityMissing:
		return "Git author not configured"
	case app.GitErrorHookFailed:
		return "Git hook blocked operation"
	case app.GitErrorPushProtectedBranch:
		return "Remote rejected push"
	default:
		return cmp.Or(diag.Summary, "Git action failed")
	}
}

func splitRecoveryActions(actions []app.GitErrorAction) (primary, secondary []app.GitErrorAction) {
	for _, a := range actions {
		if a.Secondary {
			secondary = append(secondary, a)
		} else {
			primary = append(primary, a)
		}
	}
	return primary, secondary
}

func initialRecoveryChoice(vm *ViewModel, diag app.GitErrorDiagnosis, primary []app.GitErrorAction) app.GitErrorActionKind {
	if len(primary) == 0 {
		return ""
	}
	if len(primary) == 1 {
		return primary[0].Kind
	}
	hasRebase, hasMerge := false, false
	for _, a := range primary {
		if a.Kind == app.ErrorActionPullRebase {
			hasRebase = true
		}
		if a.Kind == app.ErrorActionPullMerge {
			hasMerge = true
		}
	}
	if hasRebase && hasMerge {
		switch vm.defaultPullStrategy() {
		case model.PullMerge:
			return app.ErrorActionPullMerge
		case model.PullFFOnly:
			// Never silently pre-select Rebase/Merge when the user opted into FF-only.
			return ""
		default:
			return app.ErrorActionPullRebase
		}
	}
	return primary[0].Kind
}

func recoveryDrifted(vm *ViewModel, d *RecoveryDialogState) bool {
	if vm == nil || d == nil {
		return true
	}
	if d.Diagnosis.Kind == app.GitErrorAuthFailed || d.Diagnosis.Kind == app.GitErrorIdentityMissing {
		return false
	}
	if d.HostID != "" && vm.ActiveHostID() != d.HostID {
		return true
	}
	if d.WorktreePath != "" && vm.SelectedWorktreePath != d.WorktreePath {
		return true
	}
	if d.Branch != "" {
		if cur := checkedOutBranch(*vm); cur != "" && cur != d.Branch {
			return true
		}
	}
	if d.HeadSHA != "" {
		var curHead string
		if vm.SelectedWorktree != nil && vm.SelectedWorktree.HeadSHA != "" {
			curHead = vm.SelectedWorktree.HeadSHA
		} else if vm.SelectedRepo != nil {
			curHead = vm.SelectedRepo.HeadSHA
		}
		if curHead != "" && !strings.HasPrefix(curHead, d.HeadSHA) && !strings.HasPrefix(d.HeadSHA, curHead) {
			return true
		}
	}
	return false
}

func recoveryCopyText(d *RecoveryDialogState) string {
	if d == nil {
		return ""
	}
	var parts []string
	if d.Diagnosis.Summary != "" {
		parts = append(parts, d.Diagnosis.Summary)
	}
	if d.Diagnosis.Hint != "" {
		parts = append(parts, d.Diagnosis.Hint)
	}
	if d.Diagnosis.Detail != "" {
		parts = append(parts, d.Diagnosis.Detail)
	}
	return strings.Join(parts, "\n\n")
}

func recoveryModal(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	initial := ui.Untrack(read)
	if initial == nil || initial.RecoveryDialog == nil || !initial.RecoveryDialog.Open {
		return
	}
	d := *initial.RecoveryDialog
	primaryOpts, secondaryOpts := splitRecoveryActions(d.Diagnosis.Actions)
	selected := ui.NewSignal(initialRecoveryChoice(initial, d.Diagnosis, primaryOpts))
	detailsOpen := ui.NewSignal(d.Diagnosis.ExpandDetail)
	copied := ui.NewSignal(false)

	open := ui.NewSignal(true)
	closeDialog := func() { open.Set(false) }
	ui.Watch(open.Get, func(active, _ bool) {
		if !active {
			safeCall(act.CloseRecoveryDialog)
		}
	})

	runKind := func(kind app.GitErrorActionKind) {
		if kind == "" || act.RunRecoveryAction == nil {
			return
		}
		act.RunRecoveryAction(d.ID, kind)
	}

	size := ui.Current().Size()
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))
		panel.Label(recoveryDialogTitle(d.Diagnosis)).Style(
			s.Width(520), s.MaxWidth(s.Fill),
			s.MaxHeight(func() s.Length { return s.Px(min(580, max(320, size.Get().Height-48))) }),
			modalPanelChrome(palette),
		)
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(palette, func(p theme.Palette) {
				tone := toneWarn
				if d.Diagnosis.Severity == "danger" {
					tone = toneDanger
				}
				dialogHeader(p, recoveryDialogTitle(d.Diagnosis), d.RepoName, tone, vecWarnTriangle, false, closeDialog)
				ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(2, 20, 16, 20), s.Gap(12)).Children(func() {
						// Target & Cause Card
						dialogTargetCard(p, func() {
							if (d.HostKind != app.HostKindLocal && d.HostName != "") || d.WorktreePath != "" {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
									if d.HostKind != app.HostKindLocal && d.HostName != "" {
										prefix := "Remote · "
										if d.HostKind == app.HostKindSSH {
											prefix = "SSH · "
										}
										Badge(p, prefix+d.HostName, p.HostRemote, p.HostRemoteSubtle)
									}
									if wt := remotepath.Base(d.WorktreePath); wt != "" {
										ui.Text(wt).Style(s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
									}
								})
							}
							srcRef := cmp.Or(d.Diagnosis.TargetBranch, d.Branch)
							dstRef := cmp.Or(d.Diagnosis.TargetDestination(), d.Upstream)
							if srcRef != "" {
								refLine := srcRef
								if dstRef != "" {
									refLine = srcRef + "  →  " + dstRef
								}
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
									vecBranch(p.Accent)
									ui.Text(refLine).Tooltip(refLine).Style(s.Grow(1), s.MinWidth(0), s.Font(theme.FontMono),
										s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
								})
							}
							cause := cmp.Or(d.Diagnosis.Hint, d.Diagnosis.Summary)
							ui.Text(cause).Style(s.Width(s.Fill), s.FontSize(p.FontBodySm), s.TextColor(p.TextSecondary))
						})

						// Structured radio option list when multiple mutually-exclusive strategies apply.
						if len(primaryOpts) >= 2 {
							sheetFieldLabel(p, "Next step")
							defaultPref := ui.Untrack(read).defaultPullStrategy()
							ui.RadioGroup(func() {
								for _, opt := range primaryOpts {
									option := opt
									isSel := func() bool { return selected.Get() == option.Kind }
									showDefault := (option.Kind == app.ErrorActionPullRebase && defaultPref == model.PullRebase) ||
										(option.Kind == app.ErrorActionPullMerge && defaultPref == model.PullMerge)
									ui.RadioBase(selected, option.Kind).Label(option.Label).
										Style(s.Width(s.Fill), s.Direction(s.Vertical), s.Align(s.Start), s.Gap(3), s.Padding(10, 12), s.Radius(8), s.BorderWidth(1),
											s.Cursor(s.CursorPointer), controlTransition(),
											s.BorderColor(p.BorderHairline), s.Hover(s.Background(p.BgHover), s.BorderColor(p.BorderStrong)),
											s.Checked(s.BorderColor(p.Accent), s.Background(p.AccentSubtle))).
										Children(func() {
											ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
												ui.DynamicOn(isSel, func(on bool) {
													ring, fill := p.BorderStrong, s.Transparent
													if on {
														ring, fill = p.Accent, p.Accent
													}
													ui.Box().Style(s.Width(13), s.Height(13), s.Radius(6.5), s.NoShrink(true), s.BorderWidth(1.5),
														s.BorderColor(ring), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
														if on {
															ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(fill))
														}
													})
												})
												ui.Text(option.Label).Style(s.FontSize(p.FontBodySm), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary))
												if showDefault {
													Badge(p, "Default", p.Accent, p.AccentSubtle)
												}
												ui.Spacer()
												if option.CommandHint != "" {
													Badge(p, option.CommandHint, p.TextMuted, p.BgControl)
												}
											})
											if option.Description != "" {
												ui.Text(option.Description).Style(s.Margin(0, 0, 0, 21), s.FontSize(p.FontCaption), s.TextColor(p.TextSecondary))
											}
										})
								}
							}).Style(s.Direction(s.Vertical), s.Gap(6))
						} else if len(primaryOpts) == 1 && primaryOpts[0].Description != "" {
							dialogNote(p, primaryOpts[0].Description)
						}

						// Contextual callouts: drift, FF-only explicit pick, dirty working tree autostash/merge notice.
						ui.Dynamic(func() {
							vm := read()
							curSel := selected.Get()
							switch {
							case recoveryDrifted(vm, &d):
								dialogCallout(p, toneWarn, "Repository state changed while this dialog was open. Close and check current status before retrying.")
							case len(primaryOpts) >= 2 && curSel == "" && vm.defaultPullStrategy() == model.PullFFOnly:
								dialogCallout(p, toneWarn, "Your default Pull strategy is Fast-Forward Only. Pick Rebase or Merge for this pull, or use Fetch only.")
							case (curSel == app.ErrorActionPullRebase || curSel == app.ErrorActionPullMerge) && (len(vm.Changes) > 0 || checkedOutDirty(*vm)):
								if curSel == app.ErrorActionPullRebase {
									dialogCallout(p, toneWarn, "Local changes detected. Rebase uses --autostash and restores your edits afterward (resolve conflicts if they overlap).")
								} else {
									dialogCallout(p, toneWarn, "Local changes detected. Merge may stop if incoming files overlap — consider saving a stash first.")
								}
							}
						})

						// Collapsible Technical Details + inline Copy
						if d.Diagnosis.Detail != "" {
							copyText := recoveryCopyText(&d)
							ctx := ui.Current()
							ui.Column().Style(s.Width(s.Fill), s.Radius(8), s.Background(p.BgInset),
								s.BorderWidth(1), s.BorderColor(p.BorderHairline), s.Overflow(s.Clip)).Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Align(s.Center), s.Gap(8)).Children(func() {
									ui.ButtonBase().Label("Technical details").OnClick(func() {
										detailsOpen.Set(!detailsOpen.Peek())
									}).Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer)).Children(func() {
										ui.DynamicOn(detailsOpen.Get, func(exp bool) {
											caret := "▸ Technical details"
											if exp {
												caret = "▾ Technical details"
											}
											ui.Text(caret).Style(s.FontSize(p.FontCaption), s.FontWeight(s.Medium), s.TextColor(p.TextSecondary), s.SingleLine(true))
										})
									})
									ui.DynamicOn(copied.Get, func(isCopied bool) {
										lbl := "Copy"
										if isCopied {
											lbl = "Copied"
										}
										ActionButton(p, lbl, BtnSecondary, false, func() {
											ctx.WriteClipboard(copyText)
											copied.Set(true)
										}).Style(s.Height(22), s.Padding(0, 8))
									})
								})
								ui.Show(detailsOpen.Get, func() {
									ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline)).Children(func() {
										ui.Text(d.Diagnosis.Detail).Selectable().Style(s.Width(s.Fill), s.BreakAll(true),
											s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta), s.TextColor(p.TextSecondary))
									})
								})
							})
						}
					})
				})

				// Footer: read-only secondary action on left, Cancel + dynamic primary CTA on right.
				ui.Row().Style(s.Width(s.Fill), s.Padding(12, 20), s.Gap(8), s.Wrap(true), s.Align(s.Center),
					s.NoShrink(true), s.Background(modalFooterBg(p)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(p.BorderHairline)).Children(func() {
					ui.Dynamic(func() {
						vm := read()
						blocked := vm.BusyMessage != "" || recoveryDrifted(vm, &d)
						for _, sec := range secondaryOpts {
							secOpt := sec
							modalActionButton(p, secOpt.Label, BtnSecondary, blocked || act.RunRecoveryAction == nil, func() {
								runKind(secOpt.Kind)
							})
						}
						ui.Spacer()
						modalActionButton(p, "Cancel", BtnSecondary, false, closeDialog)
						if len(primaryOpts) > 0 {
							cur := selected.Get()
							label := "Choose a strategy…"
							for _, o := range primaryOpts {
								if o.Kind == cur {
									label = o.Label
									break
								}
							}
							disabled := blocked || cur == "" || act.RunRecoveryAction == nil
							modalActionButton(p, label, BtnPrimary, disabled, func() {
								runKind(cur)
							})
						}
					})
				})
			})
		})
	})
}

// worktreeFeedbackStrip renders either a dismissed Recovery Dialog reopen strip,
// a contextual expandable diagnostic error strip (e.g. hook failed / protected branch),
// or a post-pull "ready to push" strip bound to the current worktree.
func worktreeFeedbackStrip(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	type stripKey struct {
		palette     theme.Palette
		mode        string // "", "reopen", "banner", "postpull"
		id          uint64
		summary     string
		hint        string
		detail      string
		expand      bool
		severity    string
		actionsSig  string
		dest        string
		ahead       int
	}
	expanded := ui.NewSignal(false)
	var lastBannerID uint64
	ui.DynamicOn(func() stripKey {
		vm := read()
		if vm == nil || vm.OperationState.InProgress || vm.OperationState.HasConflicts {
			return stripKey{}
		}
		p := palette()
		if r := vm.RecoveryDialog; r != nil && !r.Open {
			if (r.HostID == "" || r.HostID == vm.ActiveHostID()) &&
				(r.WorktreePath == "" || r.WorktreePath == vm.SelectedWorktreePath) {
				mode := "banner"
				if r.Diagnosis.Presentation == app.ErrorPresentationDialog {
					mode = "reopen"
				}
				var sig strings.Builder
				for _, a := range r.Diagnosis.Actions {
					sig.WriteString(string(a.Kind))
					sig.WriteByte('|')
				}
				return stripKey{
					palette: p, mode: mode, id: r.ID,
					summary: r.Diagnosis.Summary, hint: r.Diagnosis.Hint, detail: r.Diagnosis.Detail,
					expand: r.Diagnosis.ExpandDetail, severity: r.Diagnosis.Severity, actionsSig: sig.String(),
					dest: cmp.Or(r.Diagnosis.TargetDestination(), r.Upstream),
				}
			}
		}
		if pp := vm.PostPullNotice; pp != nil && pp.Ahead > 0 {
			if (pp.HostID == "" || pp.HostID == vm.ActiveHostID()) &&
				(pp.WorktreePath == "" || pp.WorktreePath == vm.SelectedWorktreePath) {
				return stripKey{
					palette: p, mode: "postpull", id: pp.ID, dest: pp.Destination, ahead: pp.Ahead,
				}
			}
		}
		return stripKey{}
	}, func(key stripKey) {
		if key.mode == "" {
			return
		}
		p := key.palette
		switch key.mode {
		case "reopen":
			ui.Row().Style(
				s.Width(s.Fill), s.MinHeight(36), s.Padding(6, 14), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
				s.Background(p.BannerWarnBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.BannerWarnBorder),
			).Children(func() {
				vecWarnTriangle(p.HealthWarn)
				msg := key.summary
				if key.dest != "" {
					msg += " (" + key.dest + ")"
				}
				ui.Text(msg).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
					s.TextColor(p.BannerWarnText), s.SingleLine(true), s.Ellipsis("…"))
				ActionButton(p, "Review options…", BtnSecondary, act.ReopenRecoveryDialog == nil, func() {
					safeCall(act.ReopenRecoveryDialog)
				}).Style(s.Height(24), s.Padding(0, 9))
				toolbarButton(p, "", vecClose, p.BannerWarnText, false, func() {
					safeCall(act.DismissRecoveryNotice)
				}).Style(s.Width(22), s.Height(22), s.Padding(0)).Label("Dismiss notice")
			})

		case "banner":
			if lastBannerID != key.id {
				lastBannerID = key.id
				expanded.Set(key.expand)
			}
			vm := ui.Untrack(read)
			r := vm.RecoveryDialog
			bg, border, iconCol := p.BannerWarnBg, p.BannerWarnBorder, p.HealthWarn
			if key.severity == "danger" {
				bg, border, iconCol = p.DangerBg, p.Danger.Alpha(0.30), p.Danger
			}
			ctx := ui.Current()
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(7, 14), s.Gap(6), s.NoShrink(true),
				s.Background(bg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(border),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					vecWarnTriangle(iconCol)
					text := key.summary
					if key.hint != "" {
						text += " — " + key.hint
					}
					ui.Text(text).Tooltip(text).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption),
						s.FontWeight(s.Medium), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
					if r != nil {
						for _, a := range r.Diagnosis.Actions {
							action := a
							ActionButton(p, action.Label, BtnSecondary, act.RunRecoveryAction == nil, func() {
								act.RunRecoveryAction(r.ID, action.Kind)
							}).Style(s.Height(24), s.Padding(0, 9))
						}
					}
					if key.detail != "" {
						ui.DynamicOn(expanded.Get, func(isExp bool) {
							lbl := "Details"
							if isExp {
								lbl = "Hide details"
							}
							ActionButton(p, lbl, BtnSecondary, false, func() {
								expanded.Set(!expanded.Peek())
							}).Style(s.Height(24), s.Padding(0, 8))
						})
						ActionButton(p, "Copy", BtnSecondary, false, func() {
							ctx.WriteClipboard(recoveryCopyText(r))
						}).Style(s.Height(24), s.Padding(0, 8))
					}
					toolbarButton(p, "", vecClose, p.TextSecondary, false, func() {
						safeCall(act.DismissRecoveryNotice)
					}).Style(s.Width(22), s.Height(22), s.Padding(0)).Label("Dismiss error")
				})
				if key.detail != "" {
					ui.Show(expanded.Get, func() {
						preview := compactDiagnosticPreview(key.detail, 6)
						ui.Box().Style(s.Width(s.Fill), s.Padding(7, 10), s.Radius(6),
							s.Background(p.BgInset), s.BorderWidth(1), s.BorderColor(p.BorderHairline)).Children(func() {
							ui.Text(preview).Selectable().Style(s.Width(s.Fill), s.BreakAll(true),
								s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta), s.TextColor(p.TextPrimary))
						})
					})
				}
			})

		case "postpull":
			commitWord := "commits"
			if key.ahead == 1 {
				commitWord = "commit"
			}
			msg := fmt.Sprintf("Pulled · %d %s ready to push", key.ahead, commitWord)
			pushLabel := "Push"
			if key.dest != "" {
				pushLabel = "Push to " + key.dest
			}
			ui.Row().Style(
				s.Width(s.Fill), s.MinHeight(36), s.Padding(6, 14), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
				s.Background(p.AddedBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.Added.Alpha(0.28)),
			).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.Background(p.HealthOK), s.NoShrink(true))
				ui.Text(msg).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontCaption), s.FontWeight(s.Medium),
					s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
				ActionButton(p, pushLabel, BtnPrimary, act.PushPostPull == nil, func() {
					act.PushPostPull(key.id)
				}).Style(s.Height(24), s.Padding(0, 10))
				toolbarButton(p, "", vecClose, p.TextSecondary, false, func() {
					safeCall(act.DismissPostPull)
				}).Style(s.Width(22), s.Height(22), s.Padding(0)).Label("Dismiss push prompt")
			})
		}
	})
}

func compactDiagnosticPreview(detail string, maxLines int) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(detail, "\r", "\n")), "\n")
	if len(lines) <= maxLines {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[:maxLines], "\n") + fmt.Sprintf("\n… (%d more lines — click Copy for full output)", len(lines)-maxLines)
}
