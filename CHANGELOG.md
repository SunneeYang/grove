# Changelog

## 0.8.6

- Add a unified Fork-style Push confirmation dialog across Desktop GUI, TUI, VS Code, and Mobile featuring a recessed `Branch → To` route card, destination ref selector, persisted `Push all tags` (`ui.push_all_tags`), and `--force-with-lease` Force push danger styling while keeping `Commit & Push` and error-recovery pushes direct.
- Add dry-run preflight conflict preview (`git merge-tree --write-tree` with a throwaway `GIT_OBJECT_DIRECTORY` that never mutates the working tree, index, or `.git/objects`) to Merge, Rebase, Cherry-Pick, Revert, and Git Flow Finish dialogs across Desktop GUI, TUI, VS Code, and Mobile, with quiet degradation on older Git and remote peers.
- Offer branch checkout confirmation (retaining Detached HEAD as an option) when double-clicking or invoking commit checkout on branch-tip commits across Desktop GUI, TUI, VS Code, and Mobile, reusing each client's linked-worktree jump and Stash & Reapply guards.
- Kill entire Unix process groups (`Setpgid: true` + `SIGKILL -pid`) when cancelling `CommandContext` Git operations so `git-lfs` grandchildren cannot receive premature EOF and commit truncated objects into `.git/lfs/objects/`.
- Bound slow status index healing to at most one optional-lock summary `status` per resolved `gitdir` per process after a slow (>500ms) read-only scan, allowing post-reboot `core.fsmonitor=true` tokens and stat-dirty/racy LFS index entries to recover without causing kqueue watcher echo loops or `index.lock` failures.
- Carry explicit background scan intent (`*bool background`) across remote Peer/SSH RPCs, GUI focus scans (`scanOnFocusLocked` + same-focus reuse), and Mobile background review refreshes, add narrow 1s completed-result reuse and bounded legacy `TopicWatcher` inference, and fix an advisory lock leak on cancelled scan-cache lock waits.
- Keep all Grove surfaces (`Desktop GUI`, `Mobile`, `CLI/TUI`, `Linux Remote Agent`, and `VS Code`) synchronized on `v0.8.6` (build `15`) so SSH agent auto-bootstrap, remote version checks, and workspace RPC intent stay aligned.

## 0.8.5

- Add tiered Git error diagnosis and recovery flows across Desktop GUI, TUI, VS Code, and Mobile backed by a shared 18-kind classifier and bounded 4 KiB `Stdout` capture on `GitError`/`WireGitError`, with actionable recovery dialogs/sheets/QuickPick, inline hook and protected-branch diagnostics that preserve commit drafts, safe two-step pull-then-push recovery, and upstream-scoped `pull_diverged` classification.
- Add stash-and-reapply checkout (`ui.stash_switch_reapply`, enabled by default and compatible with existing remote hosts) plus `Apply & Delete` (`stash.pop`) stash actions across Desktop GUI, TUI, VS Code, and Mobile, and preserve tracked staged index entries across `pull --rebase --autostash` and rebase continue/skip/abort.
- Deduplicate multi-window `grove serve` Git status scans via advisory-locked atomic scan-cache snapshots (`.git` metadata stamp + 5s TTL, bypassed by explicit foreground refreshes), add per-repo refresh coalescing/cooldown, cap background `ScanAll` workers at `min(4, ScanConcurrency)`, and skip dirty scans on `locked initializing` worktrees.
- Scope write and push busy state per repository `(hostID, repoPath)` in Desktop GUI and TUI so staging and edits in other repositories stay unblocked while a push or write is in flight, while linked worktrees remain serialized and background pushes still guard auto-update restarts.
- Hide continuous `@@ ... @@` hunk dividers in full-file diff views across Desktop GUI, TUI, VS Code, and Mobile; keep Desktop GUI `ConflictBanner` `Abort` clickable beneath macOS inset title-bar toasts and background reloads; and preserve `ui.create_tag_push` and other non-VS-Code `config.toml` fields across `grove serve` saves and TUI tag creation.
- Keep all Grove surfaces (`Desktop GUI`, `Mobile`, `CLI/TUI`, `Linux Remote Agent`, and `VS Code`) synchronized on `v0.8.5` (build `14`) so SSH agent auto-bootstrap, remote version checks, and structured `WireGitError` diagnostics stay aligned; fix Windows `core.autocrlf` checkout and `net.Pipe` `countingConn` test races.

## 0.8.4

- Add a read-only 2-Way (`Ours | Theirs`) + `Summary` conflict viewer and end-to-end conflict resolution across Desktop GUI, VS Code, TUI, and Mobile for pull, rebase, merge, cherry-pick, revert, and autostash/stash conflicts, backed by Git index `:2:`/`:3:` alignment, full 7-code unmerged status (`UU`/`AA`/`DU`/`UD`/`DD`/`AU`/`UA`), live marker-checked `Mark Resolved`, RPC payload capping, and operation-less conflict banners/badges.
- Add unified dual-path first-launch onboarding across Desktop GUI, TUI, and VS Code for local workspace folders, remote Peer/SSH hosts, or both (with atomic `workspace.setRoots` add/remove deltas and remote-only setups), and consolidate VS Code Settings into a single 4-tab editor panel.
- Add a Desktop GUI Merge modal (`Default`, `No Fast-Forward`, `Fast-Forward Only`) synced two-way with `Settings → Workflow & Diff → Default Merge Mode`, pass `--no-overwrite-ignore` on fast-forward/merge, and persist last-used choices for safe action dialogs in `config.toml`.
- Default VS Code `Local Changes` to file tree mode and persist tree/flat mode via shared `config.toml` (`ui.file_tree_mode`) across WebviewPanel lifecycles.
- Keep all Grove surfaces (`Desktop GUI`, `Mobile`, `CLI/TUI`, `Linux Remote Agent`, and `VS Code`) synchronized on `v0.8.4` (build `13`) so SSH agent auto-bootstrap, remote version checks, and 2-Way conflict metadata stay aligned.

## 0.8.3

- Enable synchronized horizontal scrolling in Desktop GUI Side-by-Side diffs (pinned 50/50 split divider, gutters, hunk headers, and bottom native scrollbar with 1:1 wheel speed), remove the Unified `RowWidth > 480` cutoff, and add reactive measured-width tracking with memoized split layout, keyboard `Tab`/`←`/`→` scrolling, vertical-dominant jitter filtering, `100%` image diff two-axis scrolling (keeping small images centered), synced/persisted table `Raw Text` state, and horizontally scrollable selectable moved-block comparisons.
- Fix Mobile split diff horizontal scrolling with per-pane `ScrollState` synchronization across hunk blocks, shared measured single-side width (removing asymmetric snap-back and spurious wide-canvas scroll), `TabSize(4)`, whitespace-only zero-width handling, and vertical-dominant trackpad routing (including same-frame mixes of precise pure-vertical and diagonal scroll events).
- Add right-bound horizontal clamping in TUI diff views using exact per-line prefix widths (including 5+ digit line numbers, split parity, filters, resize/zoom, and preview-to-final patch upgrades), true 4-column grapheme-cluster tab expansion, per-invalid-byte `U+FFFD` sanitization, word-diff grapheme coalescing (ZWJ emoji and flags), straddling wide-character left-cut padding, and diff-pane-scoped horizontal mouse/`Shift`+wheel scrolling.
- Improve VS Code webview `SemanticAstLens` horizontal scrolling with grapheme-cluster width estimation reconciled against inline `Range.getBoundingClientRect()`, row-dependent shrink/clamp on filter changes (such as hiding comments or formatting), preserved `scrollLeft` across same-file refreshes, and horizontal scrolling for semantic mode values.
- Keep all Grove surfaces (`Desktop GUI`, `Mobile`, `CLI/TUI`, `Linux Remote Agent`, and `VS Code`) synchronized on `v0.8.3` (structured semantic data rows in Desktop, Mobile, and TUI remain summary-only with tooltips, `Text` toggle, or `Enter` to text diff).

## 0.8.2

- Fix VS Code extension blank Settings panel by unwrapping nested `auth.credentialsList` helper payloads, normalizing `RemoteSettingsView` arrays/hosts, and adding recoverable root and modal `ErrorBoundary` wrappers.
- Add persisted pointer-capture and keyboard `SplitResizer` dividers across all six VS Code workbench panes, with aligned narrow-viewport bounds and wrapping headers.
- Align VS Code `Local Changes` with Desktop's layout: move Commit Dock beneath the right diff pane (kept mounted on clean working trees so `Amend` still works), add a file filter bar, and render a deduplicated inline `Conflicts` group excluded from bulk stage/discard.
- Fix VS Code cross-host/context safety and workflow bugs: checkout `needs_stash` / `held_by_worktree` handling, conflict-response detection, `gitOnly` `config.save` & `Git.GitPath` wiring, per-item `hostId` on All Hosts batch results, SSH terminal quoting, native diff `EMPTY`/rename URIs, sidecar framing/restart coalescing, and table/image/semantic diff lens rendering.
- Keep all Grove surfaces (`Desktop GUI`, `Mobile`, `CLI/TUI`, `Linux Remote Agent`, and `VS Code`) synchronized on `v0.8.2` so SSH agent auto-bootstrap and remote version checks stay aligned; fix intermittent `ErrConnClosed` race in `internal/remote/runtime` sync-close relay tests.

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
