# Changelog

## 0.8.1

- Fix wrapped table diff cells with long unbroken values (e.g. `~`-delimited config arrays) clipping vertically in Desktop GUI.
- Add quiet GitHub Star & Marketplace rate links across Desktop GUI (Settings footer & Help menu), Mobile (Settings), and VS Code (Control Settings footer & Command Palette).
- Optimize VS Code Marketplace manifest metadata (categories, 22 keywords, dark gallery banner) and streamline the extension README.
- Refresh all README showcase screenshots to v0.8.0 English UI and remove unreferenced legacy images.
- Fix intermittent `net.Pipe` spy and relay slot teardown test races in `internal/remote/server`.

## 0.8.0

- Add signed multi-surface auto-update across desktop GUI (delta updates with automatic rollback), Android in-app APK updater, and TUI notifications.
- Add single-hop SSH host relay via paired LAN peer and unify disabled host semantics.
- Switch Grove Mobile UI to English and upgrade desktop dropdown triggers to native system menus.
- Autostash dirty working trees on `pull --rebase` and verify SSH downloads via SHA-256.
- Improve Windows worktree path handling, CI coverage, and Android release packaging.

## 0.7.0

- Add Grove Mobile for remote Git review on Android phones and foldables.
- Align mobile UX with the desktop history-first drawer workbench and commit graph rails.
- Add deflate-compressed slim RPC wire framing and weak-network heartbeat resilience.
- Optimize remote diff payloads for text, table, and image previews.
- Fix v0.6.1 engineering review findings across TUI, VS Code, remote SSH sessions, and LFS handling.

## 0.6.1

- Redesign desktop Settings into a 3-group, 6-tab layout with in-pane remote host details.
- Add compact host scope popover switcher and refined remote host semantic badges.
- Refresh bilingual documentation and Retina screenshots for the multi-host workbench.

## 0.6.0

- Add multi-host remote control plane over SSH (Linux agent bootstrapper) and mTLS LAN Peer pairing.
- Add sidebar declutter with host scope, pinning, activity sorting, hidden drawer, and multi-root remote editing across GUI, TUI, and VS Code.
- Package macOS desktop releases as ULFO `.dmg` disk images and publish VS Code extension under `sunneeyang.grove-git`.

## 0.5.0

- Add VS Code family extension with sub-millisecond Go sidecar, commit graph sync, and two-phase diffs.
- Streamline diff caches, preview streaming, and VSIX multi-platform release packaging.

## 0.4.0

- Improve multi-repo workspace management, diff performance, and cross-platform packaging.

## 0.3.0

- Upgrade TUI command palette, branch trees, and diff workbench.
- Refine desktop GUI layout, syntax highlighting, and keyboard navigation.

## 0.2.0

- Group slash-delimited branches into collapsible tree folders in GUI.
- Align TUI and GUI table diffs with multi-row headers, adaptive widths, and stacked cells.
- Align default TUI keybindings with lazygit and improve GUI keyboard multi-select.

## 0.1.0

- Initial release of Grove desktop GUI and terminal TUI Git control plane.
