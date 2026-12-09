<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img src="assets/icon/Grove.svg" width="96" height="96" alt="Grove Icon" />
</p>

<h1 align="center">Grove</h1>

<p align="center">
  <strong>Calm, high-density multi-repo Git &amp; worktree control plane for macOS.</strong><br />
  Pure Go · Zero WebView · Zero cgo · Native Metal GUI, Bubble Tea TUI &amp; Scriptable CLI.
</p>

<p align="center">
  <a href="https://github.com/SunneeYang/grove/releases/latest"><img src="https://img.shields.io/github/v/release/SunneeYang/grove?style=flat-square&amp;color=14B8A6" alt="Latest Release" /></a>
  <img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?style=flat-square&amp;logo=go&amp;logoColor=white" alt="Go 1.27+" />
  <img src="https://img.shields.io/badge/macOS-Metal%20Native-14B8A6?style=flat-square&amp;logo=apple&amp;logoColor=white" alt="macOS Metal Native" />
  <img src="https://img.shields.io/badge/CGO__ENABLED-0-0D9488?style=flat-square" alt="Zero cgo" />
  <img src="https://img.shields.io/badge/Tree--sitter-18%20MIT%20Grammars-0F766E?style=flat-square" alt="18 MIT Tree-sitter Grammars" />
  <img src="https://img.shields.io/badge/UI-GUI%20%2B%20TUI%20%2B%20CLI-334155?style=flat-square" alt="GUI + TUI + CLI" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-0D9488?style=flat-square" alt="MIT License" /></a>
</p>

<p align="center">
  <a href="#why-grove">Why Grove?</a> ·
  <a href="#visual-tour">Visual Tour</a> ·
  <a href="#highlights">Highlights</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#architecture--performance">Architecture</a> ·
  <a href="#reference">Reference</a>
</p>

<br />

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/workspace-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="docs/images/workspace-light.png" />
  <img src="docs/images/workspace-dark.png" alt="Grove three-column macOS workspace in Dark and Light mode" width="1440" />
</picture>

<p align="center">
  <em>Three-column Workspace Tree × Repo Explorer × Main Stage · Collapsible branch folders · Fork-style 7-icon diff toolbar · 8-color commit graph</em><br />
  <a href="docs/images/workspace-dark.png">Dark — All Commits &amp; Split Diff</a> · <a href="docs/images/workspace-light.png">Light — Local Changes &amp; Composer</a>
</p>

---

## Why Grove?

AI-assisted engineering has reshaped local Git workspaces into **20+ active repositories**, **multi-GB asset/config repos**, and **concurrent agent worktrees** spun up across feature branches. Traditional single-repo GUIs rely on manual tab-switching, constant background polling, and plain-text-only diffs.

Grove is engineered from first principles as a **Quiet Precision multi-repo instrument**:

| Principle | How Grove Delivers It |
| :--- | :--- |
| **Native Metal, Zero Bloat** | Pure-Go [MyGo](https://github.com/egoist/mygo) Metal GUI + Bubble Tea TUI + scriptable CLI sharing one `CGO_ENABLED=0` core (`internal/core`), with macOS sidebar vibrancy and restrained GPU motion. |
| **Event-Driven, Zero Idle Polling** | Batched macOS `kqueue` `.git` watchers filter noisy agent checkpoint refs (`refs/orca/*`), refresh only touched repos, and schedule interactive Git ops ahead of background scans. |
| **All-In-One Rich & Semantic Diff** | Zero external tools to install: **18 MIT Tree-sitter grammars**, async AST structural & moved-block diff, JSON/YAML/TOML key-path diff, native Metal image diff, and pure-Go XLSX/CSV/Mova table diff. |

---

## Visual Tour

<table>
  <tr>
    <td width="50%">
      <a href="docs/images/palette-dark.png">
        <img src="docs/images/palette-dark.png" alt="Global Cmd+K Command Palette over Dark Workspace" />
      </a>
      <p align="center"><strong>Global Command Palette (<code>⌘K</code>)</strong><br />Fuzzy-jump across repos, linked worktrees, branches (jump &amp; checkout), workspace commands, and themes.</p>
    </td>
    <td width="50%">
      <a href="docs/images/workspace-light.png">
        <img src="docs/images/workspace-light.png" alt="Light mode Local Changes with Fork-style 7-icon diff toolbar" />
      </a>
      <p align="center"><strong>Local Changes &amp; Diff Workbench</strong><br />Full-height Unstaged/Staged split, Fork-style 7-icon diff bar, clickable gap expanders, and Commit split action.</p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/settings-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/settings-light.png" />
        <img src="docs/images/settings-dark.png" alt="Redesigned Settings Appearance in Dark and Light mode" />
      </picture>
      <p align="center"><strong>Redesigned Settings &amp; Surface Craft</strong><br />Visual theme cards, live typography &amp; diff preview, gradient borders, and refined confirmation modals (<a href="docs/images/settings-dark.png">Dark</a> · <a href="docs/images/settings-light.png">Light</a>).</p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/tui-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/tui-light.png" />
        <img src="docs/images/tui-dark.png" alt="Grove 2.0 TUI 3-column cockpit in Dark and Light mode" />
      </picture>
      <p align="center"><strong>Grove 2.0 TUI Cockpit</strong><br />1:1 Quiet Precision terminal UX with branch folders, <code>Ctrl+K</code> palette, in-diff <code>/</code> search, mouse drag minimap, and rich diffs (<a href="docs/images/tui-dark.png">Dark</a> · <a href="docs/images/tui-light.png">Light</a>).</p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <a href="docs/images/tools-dark.png">
        <img src="docs/images/tools-dark.png" alt="Auto-detected macOS apps and diff preferences" />
      </a>
      <p align="center"><strong>Configurable Open In &amp; Diff Controls</strong><br />Auto-detected macOS editors, terminals, and Git GUIs with live-synced multi-editor menus.</p>
    </td>
    <td width="50%">
      <a href="docs/images/onboarding-dark.png">
        <img src="docs/images/onboarding-dark.png" alt="First-launch Choose Workspace onboarding modal" />
      </a>
      <p align="center"><strong>First-Launch Onboarding</strong><br />Native macOS <code>NSOpenPanel</code> folder picker when no workspace roots are configured yet.</p>
    </td>
  </tr>
</table>

---

## Highlights

### 1. Multi-Repo Fleet & First-Class Worktrees
- **Grouped Workspace Tree** — Discovers repositories recursively, groups by top-level folder, supports drag-to-reorder groups, and filters by `All`, `Dirty`, `WT`, or `Health`.
- **Worktree Lifecycle** — Expands linked worktrees directly under each repo with `merged` / `prunable` badges, right-click context menu (including Copy Path & Remove for prunable rows), a 16-slot warm switch cache, custom path templates, and safe removal that blocks dirty worktrees unless explicitly forced.
- **Cancellable Fleet Sync** — Workspace-wide `Fetch All` (`⌥⇧⌘F`) and `Pull All FF` (`⌥⇧⌘L`) with live titlebar progress, one-click `Stop`, and a `BatchReportModal` to jump straight to failed or skipped repos.

### 2. Pure-Go Rich & Semantic Diff Engine (Zero External Dependencies)
Every diff runs asynchronously off the UI thread with `ctx` cancellation, backed by a **persistent `git cat-file --batch` pool**, priority-scheduled Git execution, single-parse Tree-sitter pooling, streaming oversized/XLSX parsers, and bounded LRU caches. Large files, images, and spreadsheets use a **two-phase progressive pipeline** so raw text or early previews open instantly without shifting scroll position.

| Diff Capability | What's Built In |
| :--- | :--- |
| **Tree-sitter Highlighting & Word Diff** | 18 MIT-licensed `gotreesitter` grammars (`go`, `ts`, `tsx`, `js`, `c_sharp`, `lua`, `python`, `rust`, `c`, `cpp`, `json`, `yaml`, `toml`, `html`, `css`, `proto`, `sql`, `bash`) with automatic streaming Chroma fallback and intra-line word diff (`AddedWordBg` / `RemovedWordBg`). |
| **AST Structural & Moved-Block Diff** | Detects `Formatting only` and `Comments only` changes (`Fmt` / `Cmt` filters), enriches hunk scope headers, and detects moved top-level functions/classes (pure move or modified during move) with inline **Compare with original** previews. |
| **JSON / YAML / TOML Semantic Diff** | Toggle `Text \| Semantic` to ignore key order and formatting noise and inspect canonical key-path deltas (`ui.font_size: 12 → 15`). |
| **Native Metal Image Diff** | Off-thread parallel decoding for `.png`, `.jpg`, `.webp`, `.gif`, `.bmp`, `.svg` with checkerboard alpha backdrop, per-side captions, **Fit / 100%** zoom, **Side-by-Side**, **Onion Skin** opacity slider, and lazy pure-Go **Pixel Diff** heatmap. |
| **Pure-Go XLSX / CSV / Mova Table Diff** | Zero-dependency streaming `.xlsx` / `.csv` / `.tsv` engine with zip-bomb caps, automatic **Standard / Mova 4-row** (scope-first field-name promotion) **/ Vertical / Headerless** detection, auto & composite primary keys, moved-row tracking, sheet switcher, adaptive column widths with stacked overflow cells, `Changed Only` rows/columns, `Table \| Raw Text`, cell inspector (`Esc`/`⌘C` in GUI; `y`/`Y` copy new/old in TUI), and interactive `Format` / `Key` pickers. |
| **Reading Ergonomics** | Fork-style 7-icon diff toolbar (**Ignore Whitespace**, **Show Invisibles**, **Word Wrap**, **Fewer / More Context**, **Show Entire File**, **Side-by-Side** `⌘D`), in-diff `FindBar` (`⌥⌘F`), selectable/copyable code (`⌘C`, restoring raw tabs/spaces even when invisibles are shown), `↑/↓` hunk navigation, clickable unchanged-line gap expanders, unified headers across Table/LFS/Image/Semantic views, and a `10px` right-edge overview minimap with live viewport thumb & pointer drag scrubbing. |

### 3. Fork-Style Git Workflow, Surface Craft & Safety Guardrails
- **Global Command Palette (`⌘K`) & Native macOS Chrome** — Fuzzy search across repos, linked worktrees, branches (jump + checkout), workspace commands, and themes; calibrated macOS sidebar vibrancy pass-through, restrained GPU transitions, active-pane focus hierarchy, unified Pull/Commit split buttons, and an interactive center Status Capsule.
- **All Commits, Branch Folders & Branch Operations** — Scoped to `--branches --remotes --tags HEAD` (hiding internal agent refs), collapsible slash-delimited branch tree folders, 8-color commit graph, SHA/message search (`⌘F`), double-click checkout (`Stash & Switch` / `Jump to Worktree`), drag-to-branch anchored **Merge / Rebase** popover, optional matching remote branch deletion when deleting local branches, and `⇧` / `⌘`-click range comparison.
- **Local Changes & Redesigned Confirmation Modals** — Full-height `Unstaged` / `Staged` vertical split with batch changes bar, folder-level `Stage` / `Unstage` / confirmed `Discard` (with safe `os.Root` empty-directory pruning), per-hunk `Stage Hunk` & confirmed `Discard Hunk`, amend message auto-fill (`>72`-char warning), list multi-select (`⌘A`/`⌘C`), contextual `⌫ / Del` confirmed deletion, and structured target context cards with gradient borders & elevated destructive CTAs.
- **Git Flow, Git LFS & Health Maintenance** — Pure-Go Git Flow (`Feature` / `Release` / `Hotfix`), LFS status/pointer cards/locks, and repo health maintenance with hardcoded protection for `refs/heads/*`, `refs/remotes/*`, `refs/tags/*`, `refs/stash`, `refs/orca/*`, and `refs/archive/*`.
- **Fork 2.72-Aligned & Live-Customizable Shortcuts** — Familiar Fork defaults (`⌘1`/`⌘2`, `⌘0`, `⌘S`, `⇧⌘L`/`⇧⌘P`/`⇧⌘H`, `⌘↩`/`⇧⌘↩`), click-to-record rebinding and unbinding in **Settings → Keyboard Shortcuts** (`⌘/`), conflict refusal, live sync across menus/tray/tooltips/global hotkey, and diff-only `[shortcuts]` overrides in `config.toml`.

### 4. Grove 2.0 TUI & Scriptable CLI
Run `bin/grove` for a **Quiet Precision** 3-tier responsive Bubble Tea cockpit (`Wide ≥132`, `Medium 96–131`, `Narrow <96`) with 1:1 GUI feature parity — **Command Palette** (`Ctrl+K` / `:`) with fuzzy jumps across repos, worktrees, and branches, **collapsible slash-delimited branch folders**, **workspace group folding**, **`\` stage toggle**, **full mouse support** (including minimap drag scrubbing and clickable top/inline bars), **in-TUI Settings** (`,`) & **Onboarding**, **dimmed-backdrop modals**, **dynamic `Open In`** (`o`), **Fork-style `Unstaged → Staged`** folder & hunk discard operations, optional matching remote branch deletion, **macOS `kqueue` live refresh**, parallel `repoCache`/`diffCache`/cached ANSI image thumbnails, and the complete pure-Go **word / AST / JSON-YAML-TOML / XLSX-Mova table / half-block image diff** engine + in-diff `/` search + 1-col overview minimap — or call `status`, `dirty`, `fetch`, `health`, and `clean` directly from scripts.

---

## Quick Start

**Requirements:** macOS 13+ (Apple Silicon `arm64` or Intel `amd64`), system `git` (optional: `git-lfs` for LFS repos, `lazygit` for terminal handoff).

### Option 1: Download Prebuilt Release

Download the latest macOS artifacts from [GitHub Releases](https://github.com/SunneeYang/grove/releases/latest):

- **macOS GUI (`Grove.app`)**: Download `Grove-v*-darwin-arm64.zip` (Apple Silicon) or `Grove-v*-darwin-amd64.zip` (Intel), unzip, and drag `Grove.app` into `/Applications`.
  > Prebuilt `.app` bundles are ad-hoc signed (not Apple-notarized). If macOS Gatekeeper blocks first launch, run:
  > ```sh
  > xattr -dr com.apple.quarantine /Applications/Grove.app
  > ```
- **Terminal TUI / CLI (`grove`)**: Download `grove-cli-v*-darwin-arm64.tar.gz` or `grove-cli-v*-darwin-amd64.tar.gz`, extract, and place `grove` in your `$PATH` (e.g. `/usr/local/bin/grove`).

### Option 2: Build from Source

Requires Go `1.27.4+`.

```sh
git clone https://github.com/SunneeYang/grove.git
cd grove
make build             # Build bin/grove (TUI/CLI) and production bin/grove-gui (18 MIT grammars)
make app               # Package and ad-hoc sign dist/Grove.app
open dist/Grove.app    # Launch macOS GUI (prompts to choose workspace folders on first run)
bin/grove              # Launch terminal cockpit
```

To install permanently, drag `dist/Grove.app` into `/Applications`.

---

## Architecture & Performance

```mermaid
flowchart LR
    GUI["cmd/grove-gui\nMyGo Native Metal UI\nDynamicOn · SVG · Menu Bar · Tray"]
    TUI["cmd/grove\nBubble Tea TUI + CLI\nPalette · Mouse · repoCache · kqueue"]

    subgraph CORE["internal/core (100% UI-Independent Pure Go · CGO_ENABLED=0)"]
        WS["workspace\nStreaming Scan · Batch · kqueue · Apps"]
        WT["worktree & branch\nWorktrees · Refs · Zero-Subproc OpState"]
        DIFF["diff & highlight\nSingle-Parse 18 MIT TS · LRU · Streaming XLSX"]
        HIST["history · stash · gitflow · lfs · health"]
        EXEC["gitexec & eventbus\n2-Priority Scheduler · Persistent cat-file Pool"]
    end

    GUI --> CORE
    TUI --> CORE
    WS --> EXEC
    WT --> EXEC
    DIFF --> EXEC
    HIST --> EXEC
```

| Layer | Performance & Engineering Safeguards |
| :--- | :--- |
| **Core & Git I/O** | 2-priority semaphore (foreground headroom + `WithBackground`), 4-repo persistent `git cat-file --batch` worker pool, streaming multi-root discovery, zero-subprocess `InProgressOperation`, and path-cached batched `kqueue` watchers. |
| **Diff & Highlight** | Pooled single-parse `gotreesitter` analysis, streaming oversized diffs (`0` temp files) & streaming XLSX token reader, parallel image/table/patch pipelines, and byte-budgeted LRU caches (`32 MiB` tables / `16 MiB` blobs). |
| **macOS GUI** | Domain revisions (`Sidebar`/`Refs`/`Changes`/`Shortcuts`) + `ui.DynamicOn` / `ui.NewSelector`, pre-parsed `*ui.SVG` `copyMoved` scroll fast-path, structural-sharing `RenderSnapshot()`, decoupled `ListTags`, 16-entry diff LRU + 100ms idle prefetch, and `-trimpath` / `mygo_noinspector` production builds. |
| **Terminal TUI** | 6-way parallel `loadRepo`, coalescing async `RepoWatcher.SetRepos` (450ms post-write echo suppression), 16-slot `repoCache`, 16-entry `tuiDiffCache`, and 6-slot cached ANSI half-block image thumbnails. |

- **Strict layer isolation (`internal/arch_test.go`)**: `internal/core/*` never imports UI frameworks; `cmd/*` never executes `git` or `git-lfs` directly; `libgit2` is intentionally excluded in favor of bounded system Git execution.
- **Clean licensing**: `Makefile` builds with explicit per-language MIT `gotreesitter` tags (`gotreesitter_no_copyleft`), excluding all upstream copyleft grammars.

---

## Reference

<details>
<summary><strong>GUI Keyboard Shortcuts (Fork 2.72 Defaults · Customizable)</strong></summary>

All in-app commands and the global hotkey can be rebound or cleared to unbound in **Settings → Keyboard Shortcuts** (`⌘/`), with instant sync across the window, menu bar, tray menu, and tooltips. Changes persist as diff-only overrides under `[shortcuts]` in `config.toml`.

| Default Shortcut | Action |
| :--- | :--- |
| `⌘K` | Global Command Palette (repos, worktrees, branches, commands, themes) |
| `⌘1` / `⌘2` | Local Changes *(2nd press focuses commit subject)* / All Commits *(2nd press jumps to HEAD)* |
| `⌘0` | Show HEAD |
| `⌘P` / `⌘B` / `⌘F` / `⌥⌘F` | Search repositories / filter branches & tags / search commits or SHA / find in diff (`FindBar`) |
| `⌘D` / `⌘A` / `⌘C` / `Esc` | Toggle Side-by-Side diff / Select all in list / Copy code or selection / close modal, popover, or Compare |
| `⌘R` / `⇧⌘R` | Refresh active repository / Refresh all repositories |
| `⇧⌘F` / `⇧⌘L` / `⇧⌘P` | Fetch / Pull *(default Rebase)* / Push |
| `⌥⇧⌘F` / `⌥⇧⌘L` | Fetch All / Pull All *(Fast-Forward Only)* |
| `⇧⌘H` | Stash changes |
| `⌘S` / `⌥⇧⌘S` / `⇧⌘U` | Stage or unstage selected file / Stage All / Unstage All |
| `⇧⌘D` / `⌫ / Del` | Confirmed discard selected file *(`⌫ / Del` also deletes selected branch / tag / stash / worktree)* |
| `⇧⌘C` / `⌘↩` / `⇧⌘↩` | Focus commit message / Commit or Amend / Commit & Push |
| `⇧⌘B` / `⇧⌘G` | New branch / Create tag |
| `⇧⌘O` / `⌃⌘T` / `⌃⌘O` | Open in default editor / Open in Terminal / Reveal in Finder |
| `⇧⌘M` / `⇧⌘E` | Create MR or PR / Health Inspection |
| `⌘=` / `⌘-` / `⌥⌘0` | Increase / decrease / reset UI & code font sizes |
| `⌘,` / `⌘/` / `⌥⌘G` | Settings / Keyboard Shortcuts / Global show or hide Grove |

*Unbound by default (assignable in Settings): `Toggle Workspace Tree`, `Toggle Repo Navigator`, `Toggle File Tree / Flat`, `New Worktree…`, `Git LFS…`, `Push All Tags`, and `Open in External Git GUI`.*

</details>

<details>
<summary><strong>CLI Commands &amp; TUI Keymap</strong></summary>

#### CLI Subcommands
| Command | Action |
| :--- | :--- |
| `bin/grove [group]` | Open the Bubble Tea terminal cockpit |
| `bin/grove status [group]` | Show repository status, upstream counts, and worktrees |
| `bin/grove dirty [group]` | Show repositories with local changes or upstream divergence |
| `bin/grove fetch [group]` | Fetch and prune stale remote-tracking refs |
| `bin/grove health [group]` | Inspect `.git`/LFS storage, worktrees, refs, and Git perf config |
| `bin/grove clean [options] [group]` | Run maintenance (`--dry-run`, `--prune-lfs`, `--prune-worktrees`, `--perf-config`, `--clean-agent-refs`, `--full-gc`) |

#### TUI Keymap (Lazygit-Aligned Defaults)
| Keys | Scope | Action |
| :--- | :--- | :--- |
| `Ctrl+K` / `:` / `,` / `!` | Global | Command Palette (repos, worktrees, branches, actions; `Ctrl+N/P/J/K`) / Settings sheet / Error Details or Batch Report |
| `1` / `2` / `3` / `Tab` / `\` | Cockpit | Focus Workspaces / Repo Refs / Main Stage / cycle subpanes / toggle Local Changes ↔ All Commits (plus full mouse click, drag & wheel) |
| `[` / `]` / `z` / `/` / `y` / `Esc` | Cockpit | Toggle rails / zoom focused pane / contextual or in-diff search (`n`/`N`) / unified copy across panes / dismiss |
| `j` / `k` / `Space` / `Enter` | Lists | Move / Checkout, Apply, or stage file·folder / Fold group·folder, Open, Jump to ref, or focus commit files |
| `g` / `0` / `d` / `W` / `w` / `B` | Workspaces | Cycle groups / show all / dirty-only / multi-WT filter / Worktree manager / Batch sync |
| `M` / `r` / `f` / `R` / `d` / `T` | Refs | Merge / Rebase / Fast-forward / Rename branch / Delete branch *(optional remote delete)*·tag or Drop stash / Tag (`g` pop stash, `P`/`U` push tags) |
| `v` / `X` / `g` / `C` / `t` / `T` | Commits | Compare `A ↔ B` / swap compare / Reset / Cherry-pick / Revert / Create tag (`Space` checkout, `Enter` files) |
| `a` / `c` / `A` / `d` / `D` / `s` / `` ` `` | Changes | Toggle stage all (`u` unstage all) / Commit *(`Ctrl+P` Commit & Push, `Ctrl+W` word erase)* / Amend / Discard file·folder / Discard all / Stash (`S` file) / Tree·flat |
| `/` / `n` / `N` / `d` / `w` / `f` / `I` / `m` / `t` / `V` | Diff | In-diff search & next/prev match / Discard unstaged hunk / Ignore Whitespace / Hide Formatting (`Fmt`) / Ignore Comments (`Cmt`) / Moved Blocks / Semantic or Raw / Split Diff |
| `e` / `+` / `-` / `←` / `→` | Diff & Table | Expand gap `+20` / expand all / collapse gaps / horizontal pan (`^` reset; table `d`/`D` changed rows·cols, `m` multi-row headers, `f`/`K` format·key, `y`/`Y` copy new·old; `v` image heatmap) |
| `f` / `p` / `P` / `R` / `Ctrl+R` | Repo | Fetch (`F` global) / Pull strategy picker / Push / Refresh repo / Rescan workspaces |
| `o` / `E` / `G` / `L` / `H` | Tools | Dynamic `Open In` picker / `lazygit` / Git Flow / Git LFS / Health (`C`/`A` conflict continue/abort) |

</details>

<details>
<summary><strong>Configuration (<code>~/.config/grove/config.toml</code>)</strong></summary>

```toml
roots = ["~/Documents/work"]
max_scan_depth = 4
skip_dirs = ["node_modules", "Library", "Temp", "Build", "Builds", "vendor", "dist", "target", ".scratch"]
scan_concurrency = 12
fetch_concurrency = 8
worktree_template = "{repo}-{branch}"

[ui]
font_size = 12                  # 10–18
mono_font_size = 12             # 10–20
appearance = "system"           # system, light, dark
history_sort = "date"           # date, topo
diff_mode = "side_by_side"      # side_by_side, unified
ignore_whitespace = false
ignore_comments = false
hide_formatting = false
show_invisibles = false
word_wrap = false
pull_strategy = "rebase"        # rebase, ff_only, merge
file_tree_mode = true
show_workspace_tree = true
show_repo_nav = true
workspace_width = 300
repo_nav_width = 245
changes_width = 260
changes_unstaged_pct = 52       # 20–80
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
editor = "Antigravity IDE"
extra_editors = ["Visual Studio Code"]
git_gui = "Fork"
terminal = "Ghostty"

[groups]
order = ["projects", "tools", "other"]
hidden_repos = []

# Optional diff-only GUI shortcut overrides (portable CmdOrCtrl syntax; "" = explicit unbind)
# [shortcuts]
# toggle_workspace_tree = "Alt+CmdOrCtrl+1"
# global_toggle_window = ""
```

</details>

<details>
<summary><strong>Development, Testing &amp; Documentation</strong></summary>

```sh
CGO_ENABLED=0 go vet ./...
make test                                        # Full -race suite with 18 MIT Tree-sitter grammars + arch_test
CGO_ENABLED=0 go test -race ./...                # Full -race suite with Chroma fallback
make bench                                       # Synthetic & real-workspace scan benchmarks (GROVE_BENCH_ROOT=...)
make build && make app
codesign --verify --deep --strict dist/Grove.app
```

- [Architecture & PRD (`DESIGN.md`)](DESIGN.md)
- [macOS GUI Visual Spec (`DESIGN_VISUAL.md`)](DESIGN_VISUAL.md)
- [Terminal TUI Spec (`DESIGN_TUI.md`)](DESIGN_TUI.md)
- [Domain Glossary (`GLOSSARY.md`)](GLOSSARY.md)
- [ADR 0001: Fork-Aligned Customizable GUI Shortcuts](docs/adr/0001-fork-aligned-customizable-gui-shortcuts.md)

</details>

---

## License

Released under the [MIT License](LICENSE).
