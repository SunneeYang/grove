<p align="center"><img src="assets/icon/Grove.svg" width="96" alt="Grove icon" /></p>
<h1 align="center">Grove</h1>
<p align="center">Pure-Go, zero-WebView, zero-cgo multi-repo Git &amp; worktree control plane for macOS GUI, TUI, and CLI.</p>

- **Native Mac app** rendered with MyGo and Metal.
- **Three-column terminal cockpit** and a scriptable CLI in one binary.
- **Event-driven refresh** via macOS `kqueue` on Git metadata, with zero idle polling.
- **Shared Go core** in `internal/core`, independent of either UI.

## Quick start

Use macOS with Go 1.27.4 or newer and Git. Install `git-lfs` for LFS operations and `lazygit` for the terminal handoff.

```sh
make build             # bin/grove and bin/grove-gui
make app               # dist/Grove.app, ad-hoc signed
open dist/Grove.app    # macOS GUI
bin/grove              # terminal cockpit
```

To install the app, move `dist/Grove.app` to `/Applications/Grove.app` in Finder. The CLI and TUI run from `bin/grove`.

## macOS GUI

### Workspace Rail × Fork Canvas

| Column | What you can do |
| --- | --- |
| Workspace tree | Browse grouped repositories and linked worktrees, and drag group headers to reorder them. The new order is saved automatically. |
| Repo Navigator | Open Local Changes or All Commits, browse Branches with upstream counts (`↑N` and `↓N`), and inspect Remotes, Tags, and Stashes. |
| Main Stage | Follow the eight-color commit graph, review syntax-highlighted side-by-side or unified diffs, compare `A ↔ B`, and inspect Stash Preview. |

Double-click branches or commits to check them out. Branch switches can offer **Stash & Switch** for local changes or **Jump to Worktree** when the branch is already checked out elsewhere. Drag a branch onto another for merge, rebase, or fast-forward where applicable. Use Shift- or Command-click to select two commits or two refs for comparison.

- **Changes and history.** Stage files or hunks, commit or amend, and search commits by message or SHA prefix.
- **Git Flow and LFS.** Configure Git Flow and start or finish branches through the Go core using system Git. Inspect LFS status and pointer cards, track or untrack patterns, pull or prune objects, and manage locks with `git-lfs`.
- **Workspace tools.** Inspect repository health, preview and run maintenance, and create, switch to, or remove linked worktrees. External Git metadata changes refresh affected repositories in the background. Window focus also syncs silently.
- **Settings.** Switch between System, Light, and Dark, scale UI and code fonts live, and persist preferences and layout in the two-pane Settings sheet.

### GUI shortcuts

| Shortcut | Action |
| --- | --- |
| `⌘1` / `⌘2` | Toggle Workspace Tree / Repo Navigator |
| `⇧⌘L` / `⇧⌘H` | Local Changes / All Commits |
| `⌘K` / `⌘B` / `⌘F` | Search repositories / filter branches and tags / search commit messages or SHA |
| `⌘D` / `Esc` | Toggle side-by-side diff / close a sheet or Compare |
| `⇧⌘F` / `⇧⌘P` / `⌘P` | Fetch / pull with the configured mode (default Rebase) / push |
| `⌥⇧⌘F` / `⌥⇧⌘P` | Fetch all repositories / fast-forward-only pull across all repositories |
| `⇧⌘S` / `⌘↩` | Stash changes / commit or amend from Local Changes |
| `⇧⌘A` / `⇧⌘U` | Stage all / unstage all in Local Changes |
| `⌘R` / `⇧⌘R` | Refresh all / refresh selected repository |
| `⌘N` / `⌘T` | New branch / new tag |
| `⇧⌘E` / `⇧⌘O` / `⇧⌘M` | Health Inspection / open editor / create MR or PR |
| `⌘=` or `⇧⌘=` / `⌘-` / `⌘0` | Increase / decrease / reset font sizes |
| `⌘,` / `⌘/` | Settings / Keyboard Shortcuts |
| `⇧⌘G` | Show or hide Grove globally |

Change the single-repository pull mode under **Settings → Appearance → Default Pull Mode**. Batch pull stays fast-forward only so background repositories are never left mid-rebase.

## Terminal cockpit and CLI

| Terminal width | Layout |
| --- | --- |
| Wide, ≥132 columns | Workspaces, Repo Refs, and Main Stage |
| Medium, 96–131 columns | One navigation rail plus Main Stage |
| Narrow, <96 columns | One focused pane |

Main Stage contains the commit graph, file list, and diff. Local Changes and Stash Preview use the same file inspector.

### CLI commands

| Command | Action |
| --- | --- |
| `bin/grove [group]` | Open the cockpit, optionally scoped to a group |
| `bin/grove status [group]` | Show repository status, upstream counts, and worktrees |
| `bin/grove dirty [group]` | Show repositories with changes or upstream divergence |
| `bin/grove fetch [group]` | Fetch and prune stale remote-tracking refs |
| `bin/grove health [group]` | Inspect storage, worktrees, refs, and Git configuration |
| `bin/grove clean [options] [group]` | Run maintenance. Add `--dry-run` to preview it |
| `bin/grove --help` or `bin/grove -h` | Show usage and options |

Use `--config <path>` to load a different configuration. By default, `clean` prunes stale worktree registrations and local LFS objects, packs refs, writes the commit graph, enables Git performance settings, and runs automatic GC. Supply `--prune-lfs`, `--prune-worktrees`, or `--perf-config` to select only those steps. Add `--clean-agent-refs` for allowlisted ref cleanup or `--full-gc` for GC with immediate pruning.

### TUI keymap

| Keys | Where | Action |
| --- | --- | --- |
| `1` / `2` / `3` | Cockpit | Focus Workspaces / Repo Refs / Main Stage |
| `Tab` / `Shift+Tab` | Cockpit | Cycle panes or, within Main Stage, cycle its subpanes |
| `[` / `]` / `z` | Cockpit | Toggle the respective rail when wide, switch or hide it when medium, or focus it when narrow. `z` zooms the focused pane |
| `g` / `0` | Cockpit | Cycle workspace groups / show all groups |
| `j` / `k`, `↑` / `↓` | Lists and diff | Move or scroll |
| `/` / `Esc` | Cockpit | Search in context / dismiss a dialog or clear the active mode or search |
| `Space` / `Enter` | Workspaces and Repo Refs | Expand groups, repositories, or ref sections / open the selected repository, worktree, view, or ref |
| `d` / `W` / `w` | Workspaces | Toggle dirty-only / multiple-worktree filter / open worktree manager |
| `v` / `X` | Repo Refs or commit graph | Mark revision A or B with `v`. In the graph, `X` swaps an active comparison or opens Reset |
| `V` | File list or diff | Toggle side-by-side and unified diff. In the commit graph, `V` opens Revert |
| `Space` / `a` / `u` / `c` | Local Changes | Stage or unstage the focused file or hunk / stage all / unstage all from the file list / open Commit or Amend |
| `s` / `S` | Contextual | `s` stashes the selected changed file or toggles date/topology sort in the graph. `S` opens the stash dialog for all changes |
| `u` / `U` | Repo Refs | Push the selected tag / push all tags from a tag or the Tags section |
| `Enter` / `w` | Diff | Load a collapsed text diff or pull the displayed LFS file / toggle raw LFS pointer |
| `F` / `P` / `p` | Active repository | Fetch / open pull strategies / push. In Stash Preview, `p` pops the stash |
| `f` / `o` / `E` | Active repository | Open configured Git GUI / editor / lazygit |
| `G` / `L` / `H` | Active repository | Git Flow / Git LFS / Health & Maintenance |
| `r` / `R` | Cockpit | Refresh selected repository / rescan the workspace |
| `?` / `q` | Cockpit | Help / quit |

## Configuration

Edit `~/.config/grove/config.toml` to set your roots and preferences. Repositories are grouped by the first directory below a root. Repositories directly under a root go in `other`. The example includes every supported key.

```toml
roots = ["~/Documents/work"]
max_scan_depth = 4
skip_dirs = ["node_modules", "Library", "Temp", "Build", "Builds", "vendor", "dist", "target", ".scratch"]
scan_concurrency = 12
fetch_concurrency = 8
worktree_template = "{repo}-{branch}" # Relative to the repository's parent directory

[ui]
font_size = 12                  # 10–18
mono_font_size = 12             # 10–20
appearance = "system"           # system, light, dark
history_sort = "date"           # date, topo
diff_mode = "side_by_side"       # side_by_side, unified
pull_strategy = "rebase"         # rebase, ff_only, merge
file_tree_mode = true
show_workspace_tree = true
show_repo_nav = true
workspace_width = 300
repo_nav_width = 245
changes_width = 260
commit_files_width = 260
history_top_pct = 52

[diff]
max_file_bytes = 524288
max_file_lines = 5000

[health]
warn_git_mb = 2048
warn_lfs_mb = 1024
fsmonitor_min_files = 10000
cleanable_ref_prefixes = ["refs/t3/", "refs/jj/", "refs/codex/", "refs/codex-backup/"]
protected_ref_prefixes = ["refs/heads/", "refs/remotes/", "refs/tags/", "refs/stash", "refs/orca/", "refs/archive/"]

[external]
editor = "Cursor"
git_gui = "Fork"
terminal = "Terminal"

[groups]
order = ["projects", "tools", "other"]
hidden_repos = []
```

## Architecture and safety

- **Shared core.** `cmd/grove-gui` and `cmd/grove` use the services in `internal/core`. The pure-Go `gitexec` runner invokes system Git and Git LFS with bounded concurrency. [Architecture tests](internal/arch_test.go) guard the UI boundary and direct Git invocations.
- **Event-driven refresh.** The macOS GUI watches Git metadata through `kqueue` and debounces changes per repository. Writes confined to `refs/orca/*` and its reflogs do not trigger refresh. Edits that only affect working files are picked up on window focus or manual refresh.
- **Scoped history.** All Commits starts at `--branches --remotes --tags HEAD`. Hidden agent and tool refs are excluded as traversal roots and decorations, and explicit SHA lookup remains available.
- **Protected refs.** Agent-ref cleanup requires explicit selection and a configured allowlist. Grove always protects `refs/heads/*`, `refs/remotes/*`, `refs/tags/*`, `refs/stash`, `refs/orca/*`, and `refs/archive/*`. Configuration can add protected prefixes.
- **Explicit maintenance.** Run `bin/grove clean --dry-run --clean-agent-refs` to preview maintenance and list eligible refs. Grove refuses main worktree removal and requires explicit force to remove a dirty linked worktree.

## Development and testing

```sh
go vet ./...
make test              # go test -race ./...
make bench             # synthetic and real-workspace scan benchmarks
make build && make app
codesign --verify --deep --strict dist/Grove.app
```

Set `GROVE_BENCH_ROOT` to benchmark scans against a specific workspace. See the [architecture](DESIGN.md), [GUI design](DESIGN_VISUAL.md), and [TUI design](DESIGN_TUI.md).
