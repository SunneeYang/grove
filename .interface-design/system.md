# Grove Mobile — Interface Design System

- **Authoritative spec**: `docs/DESIGN_MOBILE.md` (inherits Grove *Quiet Precision* from `DESIGN_VISUAL.md` and `cmd/grove-gui/theme/theme.go`)
- **Mode**: Operate (developer remote Git & Worktree control plane)
- **Feel**: Precision handheld engineering instrument — calm, scan-dense, zero visual clutter, zero decorative motion.

## Depth, Spacing & Typography
- **Depth strategy**: Borders-only structural depth (`1px` low-alpha `BorderHairline`), zero nested cards; soft layered elevation reserved exclusively for bottom `Sheet`, dialogs, and AskPass overlays (`BgElevated`).
- **Spacing grid**: `4dp` base unit; minimum touch target `44×44dp` including worktree rows.
- **Type scale**: Ratio `1.2` (`17sp/600` nav title, `14sp/500` row label, `12.5sp` monospace diff with `20dp` line height, `11sp` monospace `tnum` telemetry).
- **Motion**: `0ms` for high-frequency repo/file/tab switches; `140–220ms` `cubic-bezier(0.23, 1, 0.32, 1)` GPU-only transitions (`transform`, `opacity`) for sheets, press feedback (`scale(0.97)`), and splitter snap.

## Palette Tokens (Aligned to `cmd/grove-gui/theme/theme.go`)
- **Dark surfaces**: `BgInput #0D0E11` → `BgCanvas #111215` → `BgPane #15171B` → `BgSidebar/Rail #181A1F` → `BgElevated #1D1F25`; `BorderHairline rgba(255,255,255,0.065)`.
- **Light surfaces**: `BgInput #EEEFF2` → `BgCanvas #FFFFFF` → `BgPane #F8F9FA` → `BgSidebar/Rail #F2F3F5` → `BgElevated #FFFFFF`; `BorderHairline rgba(15,23,42,0.075)`.
- **Dual semantic anchors**: Pine Teal (`#14B8A6` dark / `#0D9488` light) for selection & primary action; Uplink Blue (`#60A5FA` dark / `#1D4ED8` light) for remote host guardrail (`2px` top rail + host capsule).
- **Git semantic**: Added `#34D399`/`#1A7F37`, Removed `#F87171`/`#CF222E`, Modified `#E5A93B`/`#B45309`.

## Adaptive Breakpoints (No Device Hardcoding)
- **Compact (`width < 600dp`)** — covers standard phones & vivo X Fold3 Pro cover screen (`2748×1172`, `21:9`, `~390×916dp`): `56dp` bottom 4-tab bar + `ui.Router{SystemStack: true}` + `HideTabsWhenPushed` on Diff.
- **Unfolded (`width ≥ 600dp`)** — covers vivo X Fold3 Pro inner screen (`2480×2200`, `~838×945dp` / `733×827dp`) & tablets: a full-height `52dp` rail, a `260dp` default master and a `1dp` divider. Keep the master between `210dp` and `min(360, width − 473)dp` at ≥683dp. Use `210dp` at 600–682dp. Restore the preferred width after resize. No fixed hinge alignment or tabletop mode.
- **Unfolded Focus Diff**: dragging divider `< 160dp` (with haptic tick) or tapping `Expand` collapses Master Pane and moves the host selector to the file header. Enable synchronized, horizontally scrollable code columns at ≥560dp of actual canvas width.

## Reusable Component Measurements
- **Uplink Host Guardrail**: `2px` full-width top bar (`HostRemote`) + top-bar host capsule (`3px 8px` pad, `6dp` radius, `HostRemoteSubtle` fill).
- **Flush List Row**: `48–52dp` unfolded, `58–62dp` compact, `≥ 44dp` for worktrees · `12px` horizontal inset · `1px` bottom `BorderHairline` · `2px` left `Accent` selection bar · right-aligned `tnum` telemetry strip.
- **Touch Splitter**: `1px` visible hairline + centered `3×32dp` pill grabber + `20–24dp` invisible hit strip with `DragAxis(style.Horizontal)` · double-tap resets to `260dp`.
- **Inline Hunk Strip**: `44dp` h · `BgHunk` fill · `11sp` mono header + right-aligned `Stage Hunk` pill (`4px 8px` pad, `6dp` radius).
- **Sticky Commit Dock**: one line with staged count and draft access. One bottom sheet owns the draft. Commit to the selected host by default. Pushing requires opt-in and shows the upstream and total commits.
- **Workspace review** retains the tree when switching repositories on the inner screen. Open a file to enter the changes list with Diff. Keep file totals on the path row. Reserve the file navigation dock for compact and focused workspace views.
- **History review** shows a read-only badge, short SHA and return to commit. Omit all write actions. Discard belongs in workspace file actions only, with a second confirmation limited to unstaged content.
