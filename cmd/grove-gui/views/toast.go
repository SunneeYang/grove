package views

import (
	"strings"

	"grove/cmd/grove-gui/theme"
	"grove/internal/app"
	"grove/internal/core/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func notificationOverlays(read func() *ViewModel, palette func() theme.Palette, act Actions) {
	type notification struct {
		toast *ToastMessage
		batch *model.BatchResult
	}
	type toastKey struct {
		palette     theme.Palette
		hasToast    bool
		id          uint64
		kind        ToastKind
		text        string
		hint        string
		detail      string
		actionsSig  string
		batchReport bool
		hasBatch    bool
	}
	selected := ui.NewSignal(notification{})
	ui.DynamicOn(func() toastKey {
		vm := read()
		if vm.Toast == nil {
			return toastKey{}
		}
		var actionSig strings.Builder
		for _, a := range vm.Toast.Actions {
			actionSig.WriteString(string(a.Kind))
			actionSig.WriteByte(':')
			actionSig.WriteString(a.Label)
			actionSig.WriteByte('|')
		}
		return toastKey{
			palette:     palette(),
			hasToast:    true,
			id:          vm.Toast.ID,
			kind:        vm.Toast.Kind,
			text:        vm.Toast.Text,
			hint:        vm.Toast.Hint,
			detail:      vm.Toast.Detail,
			actionsSig:  actionSig.String(),
			batchReport: vm.Toast.BatchReport,
			hasBatch:    vm.LastBatch != nil,
		}
	}, func(key toastKey) {
		if !key.hasToast {
			return
		}
		vm := ui.Untrack(read)
		toast := vm.Toast
		if toast == nil {
			return
		}
		batch := vm.LastBatch
		hasBanner := func() bool {
			cur := read()
			if cur == nil {
				return false
			}
			if cur.OperationState.InProgress || cur.OperationState.HasConflicts {
				return true
			}
			if r := cur.RecoveryDialog; r != nil && !r.Open &&
				(r.HostID == "" || r.HostID == cur.ActiveHostID()) &&
				(r.WorktreePath == "" || r.WorktreePath == cur.SelectedWorktreePath) {
				return true
			}
			if pp := cur.PostPullNotice; pp != nil && pp.Ahead > 0 &&
				(pp.HostID == "" || pp.HostID == cur.ActiveHostID()) &&
				(pp.WorktreePath == "" || pp.WorktreePath == cur.SelectedWorktreePath) {
				return true
			}
			return false
		}
		var onAction func(app.GitErrorActionKind)
		if act.RunToastAction != nil {
			toastID := toast.ID
			onAction = func(kind app.GitErrorActionKind) { act.RunToastAction(toastID, kind) }
		}
		toastOverlay(key.palette, toast, hasBanner, act.DismissToast, func() { selected.Set(notification{toast, batch}) }, onAction)
	})
	ui.DynamicOn(selected.Get, func(n notification) {
		if n.toast == nil {
			return
		}
		open := ui.NewSignal(true)
		ui.Watch(open.Get, func(active, _ bool) {
			if !active {
				selected.Set(notification{})
			}
		})
		if n.toast.BatchReport && n.batch != nil {
			BatchReportModal(palette, n.batch, open, act.SelectRepo)
		} else {
			var onAction func(app.GitErrorActionKind)
			if act.RunToastAction != nil {
				toastID := n.toast.ID
				onAction = func(kind app.GitErrorActionKind) { act.RunToastAction(toastID, kind) }
			}
			errorDetailModal(palette, n.toast, open, onAction)
		}
	})
}

// ToastOverlay renders compact notices and persistent, actionable reports.
func ToastOverlay(p theme.Palette, toast *ToastMessage, onDismiss, onOpen func()) {
	toastOverlay(p, toast, nil, onDismiss, onOpen, nil)
}

func toastOverlay(p theme.Palette, toast *ToastMessage, hasBanner func() bool, onDismiss, onOpen func(), onAction func(app.GitErrorActionKind)) {
	dotColor := p.Accent
	switch toast.Kind {
	case ToastSuccess:
		dotColor = p.HealthOK
	case ToastWarn:
		dotColor = p.HealthWarn
	case ToastError:
		dotColor = p.Danger
	}
	card := toast.Kind == ToastError || toast.Hint != "" || toast.Detail != "" || len(toast.Actions) > 0 || toast.BatchReport
	background, foreground, border := p.ToastBg, p.ToastText, p.BorderStrong
	if card {
		background, foreground = p.BgElevated, p.TextPrimary
		if toast.Kind == ToastError {
			border = p.Danger.Alpha(0.35)
		}
	} else if !p.Dark {
		border = s.RGBA(255, 255, 255, 0.14)
	}
	ctx := ui.Current()
	titleBar := ctx.TitleBar()
	topOffset := func() s.Length {
		top := max(p.ToolbarHeight, titleBar.Get().Height)
		if hasBanner != nil && hasBanner() {
			top += conflictBannerHeight(p)
		}
		return s.Px(top + 12)
	}
	ui.Overlay(func() {
		ui.Column().Style(s.Position(s.Absolute), s.Top(topOffset), s.Right(16), s.MaxWidth(480),
			s.Padding(8, 12), s.Gap(6), s.Radius(theme.RadiusLg), s.Background(background),
			s.BorderWidth(1), s.BorderColor(border), s.Shadow(cardShadowFor(p)), toastTransition()).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.Background(dotColor), s.NoShrink(true))
				ui.Text(toast.Text).Tooltip(toast.Text).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FontBodySm),
					s.FontWeight(s.Medium), s.TextColor(foreground), s.SingleLine(true), s.Ellipsis("…"))
				dismiss := toolbarButton(p, "", vecClose, foreground, false, onDismiss).
					Style(s.Width(22), s.Height(22), s.Padding(0), s.Radius(theme.RadiusSm)).
					Label("Dismiss").Tooltip("Dismiss notification")
				if !card && !p.Dark {
					dismiss.Style(s.Hover(s.Background(s.RGBA(255, 255, 255, 0.14))), s.Pressed(s.Background(s.RGBA(255, 255, 255, 0.22))))
				}
			})
			if hint := strings.TrimSpace(toast.Hint); hint != "" {
				ui.Text(hint).Style(s.Margin(0, 0, 0, 15), s.FontSize(p.FontCaption),
					s.TextColor(p.TextSecondary), s.MaxLines(2), s.Ellipsis("…"))
			} else if preview := strings.SplitN(strings.TrimSpace(toast.Detail), "\n", 2)[0]; preview != "" {
				ui.Text(preview).Style(s.Margin(0, 0, 0, 15), s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta),
					s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
			}
			if card {
				ui.Row().Style(s.Align(s.Center), s.Justify(s.End), s.Gap(6), s.Wrap(true)).Children(func() {
					if toast.BatchReport {
						ActionButton(p, "View Report", BtnSecondary, false, onOpen)
					} else {
						for i, action := range toast.Actions {
							a := action
							variant := BtnSecondary
							if i == 0 {
								variant = BtnPrimary
							}
							ActionButton(p, a.Label, variant, onAction == nil, func() {
								if onAction != nil {
									onAction(a.Kind)
								}
							})
						}
						if len(toast.Actions) > 0 {
							ui.Spacer()
						}
						ActionButton(p, "Details", BtnSecondary, false, onOpen)
						ActionButton(p, "Copy", BtnSecondary, false, func() { ctx.WriteClipboard(toastCopyText(toast)) })
					}
				})
			}
		})
	})
}

func toastCopyText(toast *ToastMessage) string {
	var parts []string
	if toast.Text != "" {
		parts = append(parts, toast.Text)
	}
	if toast.Hint != "" {
		parts = append(parts, toast.Hint)
	}
	if toast.Detail != "" {
		parts = append(parts, toast.Detail)
	}
	return strings.Join(parts, "\n\n")
}
