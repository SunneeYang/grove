package views

import (
	"strings"

	"grove/cmd/grove-gui/theme"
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
		detail      string
		batchReport bool
		hasBatch    bool
	}
	selected := ui.NewSignal(notification{})
	ui.DynamicOn(func() toastKey {
		vm := read()
		if vm.Toast == nil {
			return toastKey{}
		}
		return toastKey{
			palette:     palette(),
			hasToast:    true,
			id:          vm.Toast.ID,
			kind:        vm.Toast.Kind,
			text:        vm.Toast.Text,
			detail:      vm.Toast.Detail,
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
			return cur != nil && (cur.OperationState.InProgress || cur.OperationState.HasConflicts)
		}
		toastOverlay(key.palette, toast, hasBanner, act.DismissToast, func() { selected.Set(notification{toast, batch}) })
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
			ErrorDetailModal(palette, n.toast, open)
		}
	})
}

// ToastOverlay renders compact notices and persistent, actionable reports.
func ToastOverlay(p theme.Palette, toast *ToastMessage, onDismiss, onOpen func()) {
	toastOverlay(p, toast, nil, onDismiss, onOpen)
}

func toastOverlay(p theme.Palette, toast *ToastMessage, hasBanner func() bool, onDismiss, onOpen func()) {
	dotColor := p.Accent
	switch toast.Kind {
	case ToastSuccess:
		dotColor = p.HealthOK
	case ToastWarn:
		dotColor = p.HealthWarn
	case ToastError:
		dotColor = p.Danger
	}
	card := toast.Kind == ToastError || toast.Detail != "" || toast.BatchReport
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
			if preview := strings.SplitN(strings.TrimSpace(toast.Detail), "\n", 2)[0]; preview != "" {
				ui.Text(preview).Style(s.Margin(0, 0, 0, 15), s.Font(theme.FontMono), s.FontSize(p.FontMonoMeta),
					s.TextColor(p.TextSecondary), s.SingleLine(true), s.Ellipsis("…"))
			}
			if card {
				ui.Row().Style(s.Justify(s.End), s.Gap(6)).Children(func() {
					if toast.BatchReport {
						ActionButton(p, "View Report", BtnSecondary, false, onOpen)
					} else {
						ActionButton(p, "Details", BtnSecondary, false, onOpen)
						ActionButton(p, "Copy", BtnSecondary, false, func() { ctx.WriteClipboard(toastCopyText(toast)) })
					}
				})
			}
		})
	})
}

func toastCopyText(toast *ToastMessage) string {
	if toast.Detail == "" {
		return toast.Text
	}
	return toast.Text + "\n\n" + toast.Detail
}
