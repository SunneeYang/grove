<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img src="assets/icon/Grove.svg" width="96" height="96" alt="Grove Icon" />
</p>

<h1 align="center">Grove</h1>

<p align="center">
  <strong>Pure-Go, zero-WebView, zero-cgo multi-repo Git &amp; worktree control plane for macOS GUI, TUI, and CLI.</strong>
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
  <a href="#architecture">Architecture</a> ·
  <a href="#reference">Reference</a>
</p>

---

## Why Grove?

Modern AI-assisted development changes how local Git workspaces look: **20+ active repositories**, **multi-GB asset and config repos**, and **concurrent agent worktrees** spun up across feature branches.

Traditional single-repo Git GUIs were built around manual tab-switching, constant background polling, and plain-text-only diffs. Grove is built from the ground up as a **calm, high-density multi-repo instrument**:

- **Zero WebView, zero cgo, zero idle polling** — Native macOS Metal GUI ([MyGo](https://github.com/egoist/mygo)) plus a Bubble Tea TUI and scriptable CLI sharing one pure-Go core (`internal/core`).
- **Event-driven macOS `kqueue` sync** — Watches `.git` metadata directly, filters noisy agent checkpoint refs (`refs/orca/*`), and refreshes only touched repos.
- **Built-in rich & semantic diff engine** — No external tools to install. Ships with **18 MIT Tree-sitter grammars**, async AST structural diff (formatting noise, comments, moved blocks), JSON/YAML/TOML key-path diff, native Metal image diff, and pure-Go XLSX/CSV/Mova table diff.

---

## Visual Tour

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/workspace-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="docs/images/workspace-light.png" />
  <img src="docs/images/workspace-dark.png" alt="Grove 2.0 three-column macOS workspace in Dark and Light mode" width="1440" />
</picture>

<p align="center">
  <em>Three-column Workspace Tree × Repo Navigator × Main Stage · Fork-style responsive unified top bar · 8-color commit graph · Quiet Precision palette</em><br />
  <a href="docs/images/workspace-dark.png">Dark mode</a> · <a href="docs/images/workspace-light.png">Light mode</a>
</p>

<table>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/settings-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/settings-light.png" />
        <img src="docs/images/settings-dark.png" alt="Grove 2.0 Settings Appearance" />
      </picture>
      <p align="center"><strong>Redesigned Settings</strong> — Visual theme cards, live typography scale, and instant diff preview.</p>
    </td>
    <td width="50%">
      <img src="docs/images/tools-dark.png" alt="Installed macOS apps and diff controls" />
      <p align="center"><strong>Configurable Open In</strong> — Auto-detected macOS IDEs, terminals, and Git GUIs with multi-editor menus.</p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/tui-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/tui-light.png" />
        <img src="docs/images/tui-dark.png" alt="Grove 2.0 TUI 3-column cockpit in Dark and Light mode" />
      </picture>
      <p align="center"><strong>Grove 2.0 TUI</strong> — Quiet Precision Bubble Tea cockpit with Command Palette, mouse support, AST/word diff, table/image diff, and 1-col minimap (<a href="docs/images/tui-dark.png">Dark</a> · <a href="docs/images/tui-light.png">Light</a>).</p>
    </td>
    <td width="50%">
      <img src="docs/images/onboarding-dark.png" alt="First-launch Choose Workspace onboarding" />
      <p align="center"><strong>First-Launch Onboarding</strong> — Native macOS <code>NSOpenPanel</code> folder picker when no workspace roots are configured yet.</p>
    </td>
  </tr>
</table>

---

## Highlights

### 1. Multi-Repo Fleet & First-Class Worktrees
- **Grouped Workspace Tree** — Discovers repositories recursively, groups by top-level folder, supports drag-to-reorder groups, and filters by `All`, `Dirty`, `WT`, or `Health`.
- **Worktree Lifecycle** — Expands linked worktrees directly under each repo with merged/prunable badges, a right-click context menu (including Copy Path & Remove for prunable entries), a 16-slot warm switch cache, custom path templates, and safe removal that blocks dirty worktrees unless explicitly forced.
- **Cancellable Fleet Sync** — Workspace-wide `Fetch All` (`⌥⇧⌘F`) and `Pull All FF` (`⌥⇧⌘L`) with live titlebar progress, one-click `Stop`, and a `BatchReportModal` to jump straight to failed or skipped repos.

### 2. Pure-Go Rich & Semantic Diff Engine (Zero External Dependencies)
Every diff runs asynchronously off the UI thread with `ctx` cancellation; large files use a **two-phase progressive pipeline** so raw text opens instantly while AST highlighting and structural analysis stream in without shifting scroll position.

| Diff Capability | What's Built In |
| :--- | :--- |
| **Full-Document Tree-sitter Highlighting** | 18 MIT-licensed `gotreesitter` grammars (`go`, `ts`, `tsx`, `js`, `c_sharp`, `lua`, `python`, `rust`, `c`, `cpp`, `json`, `yaml`, `toml`, `html`, `css`, `proto`, `sql`, `bash`) with automatic Chroma fallback and intra-line word diff (`AddedWordBg` / `RemovedWordBg`). |
| **AST Structural & Moved-Block Diff** | Detects `Formatting only` and `Comments only` changes (`Fmt` / `Cmt` filters), enriches hunk scope headers, and detects moved top-level functions/classes (pure move or modified during move) with inline **Compare with original** previews. |
| **JSON / YAML / TOML Semantic Diff** | Toggle `Text \| Semantic` to ignore key order and formatting noise and inspect canonical key-path deltas (`ui.font_size: 12 → 15`). |
| **Native Metal Image Diff** | Off-thread decoding for `.png`, `.jpg`, `.webp`, `.gif`, `.bmp`, `.svg` with checkerboard alpha backdrop, per-side captions, **Fit / 100%** zoom, **Side-by-Side**, **Onion Skin** opacity slider, and pure-Go **Pixel Diff** heatmap. |
| **Pure-Go XLSX / CSV / Mova Table Diff** | Zero-dependency `.xlsx` / `.csv` / `.tsv` engine with zip-bomb caps, automatic **Standard / Mova 4-row** (scope-first field-name promotion) **/ Vertical / Headerless** detection, auto & composite primary keys, moved-row tracking, sheet switcher, adaptive column widths with stacked overflow cells, `Changed Only` rows/columns, `Table \| Raw Text`, cell inspector (`Esc`/`⌘C` in GUI; `y`/`Y` copy new/old in TUI), and interactive `Format` / `Key` pickers. |
| **Reading Ergonomics** | `Unified \| Side-by-Side` (`⌘D`), in-diff `FindBar` (`⌥⌘F`), selectable/copyable code (`⌘C`), `Ignore Whitespace` (`-w`), `↑/↓` hunk navigation, `+20` / `Expand all` unchanged-region expanders, unified headers across Table/LFS/Image/Semantic views, and a `10px` right-edge overview minimap with live viewport thumb & pointer drag scrubbing. |

### 3. Fork-Style Git Workflow & Safety Guardrails
- **Global Command Palette (`⌘K`) & Native macOS Chrome** — Fuzzy search across repos, linked worktrees, branches (jump + checkout), workspace commands, and themes; calibrated macOS sidebar vibrancy pass-through, restrained GPU hover/modal/toast transitions, active-pane focus hierarchy, unified Pull/Commit split buttons, and an interactive center Status Capsule.
- **All Commits, Branch Folders & Compare `A ↔ B`** — Scoped to `--branches --remotes --tags HEAD` (hiding internal agent refs), collapsible slash-delimited branch tree folders, 8-color commit graph, SHA/message search (`⌘F`), double-click checkout (`Stash & Switch` / `Jump to Worktree`), drag-to-merge/rebase, and `⇧` / `⌘`-click range comparison.
- **Local Changes** — Full-height `Unstaged` / `Staged` vertical split with batch changes bar, folder-level `Stage` / `Unstage` / confirmed `Discard` (with safe `os.Root` empty-directory pruning), per-hunk `Stage Hunk` & confirmed `Discard Hunk`, amend message auto-fill (`>72`-char warning), list multi-select (`⌘A`/`⌘C`), and contextual `⌫ / Del` confirmed deletion across files, branches, tags, stashes, and linked worktrees.
- **Git Flow, Git LFS & Health Maintenance** — Pure-Go Git Flow (`Feature` / `Release` / `Hotfix`), LFS status, pointer cards, locks, and repo health maintenance (`.git`/LFS size, prunable worktrees, allowlisted agent-ref cleanup with hardcoded protection for `refs/heads/*`, `refs/remotes/*`, `refs/tags/*`, `refs/stash`, `refs/orca/*`, and `refs/archive/*`).
- **Fork 2.72-Aligned & Live-Customizable Shortcuts** — Familiar Fork defaults (`⌘1`/`⌘2` with second-press focus/HEAD jump, `⌘0`, `⌘S`, `⇧⌘L`/`⇧⌘P`/`⇧⌘H`, `⌘↩`/`⇧⌘↩`), click-to-record rebinding and unbinding in **Settings → Keyboard Shortcuts** (`⌘/`), conflict refusal, live sync across menus/tray/tooltips/global hotkey, and diff-only `[shortcuts]` overrides in `config.toml`.

### 4. Grove 2.0 TUI & Scriptable CLI
Run `bin/grove` for a **Quiet Precision** 3-tier responsive Bubble Tea cockpit (`Wide ≥132`, `Medium 96–131`, `Narrow <96`) with 1:1 GUI feature parity — **Command Palette** (`Ctrl+K` / `:`), **full mouse support**, **in-TUI Settings** (`,`) & **Onboarding**, **dimmed-backdrop modals**, **dynamic `Open In`** (`o`), **Fork-style `Unstaged → Staged`** folder operations, **macOS `kqueue` live refresh**, and the complete pure-Go **word / AST / JSON-YAML-TOML / XLSX-Mova table / half-block image diff** engine + 1-col overview minimap — or call `status`, `dirty`, `fetch`, `health`, and `clean` directly from scripts.

---

## Quick Start

**Requirements:** macOS 13+ (Apple Silicon `arm64` or Intel `amd64`), system `git` (optional: `git-lfs` for LFS repos, `lazygit` for terminal handoff).

### Option 1: Download Prebuilt Release

Download the latest macOS artifacts from [GitHub Releases](https://github.com/SunneeYang/grove/releases/latest):

- **macOS GUI (`Grove.app`)**: Download `Grove-v*-darwin-arm64.zip` (Apple Silicon) or `Grove-v*-darwin-amd64.zip` (Intel), unzip, and drag `Grove.app` into `/Applications`.
  - Release builds are ad-hoc signed (not Apple-notarized). If macOS Gatekeeper blocks first launch, run:
    ```sh
    xattr -dr com.apple.quarantine /Applications/Grove.app
    ```
- **Terminal TUI / CLI (`grove`)**: Download `grove-cli-v*-darwin-arm64.tar.gz` or `grove-cli-v*-darwin-amd64.tar.gz`, extract, and place `grove` in your `$PATH` (e.g. `/usr/local/bin/grove`).

### Option 2: Build from Source

Requires Go `1.27.4+`.

```sh
git clone https://github.com/SunneeYang/grove.git
cd grove
make build             # Build bin/grove (TUI/CLI) and bin/grove-gui (MIT Tree-sitter subset)
make app               # Package and ad-hoc sign dist/Grove.app
open dist/Grove.app    # Launch macOS GUI (prompts to choose workspace folders on first run)
bin/grove              # Launch terminal cockpit
```

To install permanently, drag `dist/Grove.app` into `/Applications`.

---

## Architecture

```mermaid
flowchart LR
    GUI["cmd/grove-gui\nMyGo Native Metal UI\nMenu Bar · Tray · NSOpenPanel"]
    TUI["cmd/grove\nBubble Tea TUI + CLI\nPalette · Mouse · Rich Diff · kqueue"]

    subgraph CORE["internal/core (100% UI-Independent Pure Go · CGO_ENABLED=0)"]
        WS["workspace\nScan · Batch · kqueue · Apps"]
        WT["worktree & branch\nWorktrees · Refs · Merge/Rebase"]
        DIFF["diff & highlight\n18 MIT gotreesitter · AST · Image · XLSX"]
        HIST["history · stash · gitflow · lfs · health"]
        EXEC["gitexec & eventbus\nBounded System git / git-lfs Runner"]
    end

    GUI --> CORE
    TUI --> CORE
    WS --> EXEC
    WT --> EXEC
    DIFF --> EXEC
    HIST --> EXEC
```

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
| `Ctrl+K` / `:` / `,` / `!` | Global | Command Palette / Settings sheet / Error Details or Batch Report |
| `1` / `2` / `3` / `Tab` | Cockpit | Focus Workspaces / Repo Refs / Main Stage / cycle subpanes (plus full mouse click & wheel) |
| `[` / `]` / `z` / `/` / `Esc` | Cockpit | Toggle rails / zoom focused pane / contextual search / dismiss |
| `j` / `k` / `Space` / `Enter` | Lists | Move / Checkout, Apply, or stage file·folder / Open, Jump to ref, or focus commit files |
| `g` / `0` / `d` / `W` / `w` / `B` | Workspaces | Cycle groups / show all / dirty-only / multi-WT filter / Worktree manager / Batch sync |
| `M` / `r` / `f` / `R` / `d` / `T` | Refs | Merge / Rebase / Fast-forward / Rename branch / Delete or Drop stash / Tag (`g` pop stash, `P`/`U` push tags) |
| `v` / `X` / `g` / `C` / `t` / `T` | Commits | Compare `A ↔ B` / swap compare / Reset / Cherry-pick / Revert / Create tag (`Space` checkout, `Enter` files) |
| `a` / `c` / `A` / `d` / `D` / `s` / `` ` `` | Changes | Toggle stage all (`u` unstage all) / Commit / Amend / Discard file·folder / Discard all / Stash (`S` file) / Tree·flat |
| `w` / `f` / `I` / `m` / `t` / `V` | Diff | Ignore Whitespace / Hide Formatting (`Fmt`) / Ignore Comments (`Cmt`) / Moved Blocks / Semantic or Raw / Split Diff |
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
