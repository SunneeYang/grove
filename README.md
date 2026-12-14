<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img src="assets/icon/Grove.svg" width="64" height="64" alt="Grove" />
</p>

<h1 align="center">Grove</h1>

<p align="center">
  Manage Git repos and worktrees across machines from one workspace.
</p>

<p align="center">
  <a href="https://github.com/SunneeYang/grove/releases/latest"><img src="https://img.shields.io/github/v/release/SunneeYang/grove?style=flat-square&amp;color=14B8A6&amp;labelColor=181A1F" alt="Latest Release" /></a>
  <a href="https://github.com/SunneeYang/grove/actions/workflows/ci.yml"><img src="https://github.com/SunneeYang/grove/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-0D9488?style=flat-square&amp;labelColor=181A1F" alt="MIT License" /></a>
</p>

<p align="center">
  <a href="https://github.com/SunneeYang/grove/raw/refs/heads/main/docs/media/grove-canopy.mp4" title="Full demo with sound (MP4)">▶ 20s demo</a> ·
  <a href="https://github.com/SunneeYang/grove/releases/latest">Download</a> ·
  <a href="https://marketplace.visualstudio.com/items?itemName=sunneeyang.grove-git" title="VS Code Marketplace">VS Code</a> ·
  <a href="#quick-start">Quick&nbsp;Start</a>
</p>

<p align="center">
  <a href="docs/media/grove-canopy.mp4?raw=true">
    <picture>
      <source media="(prefers-reduced-motion: no-preference)" srcset="docs/images/grove-canopy.webp" />
      <source media="(prefers-color-scheme: dark)" srcset="docs/images/workspace-dark.png" />
      <img src="docs/images/workspace-light.png" alt="Watch the 20-second demo with sound. Create a worktree from your phone while keeping your desktop changes intact." />
    </picture>
  </a><br />
  <sub>Desktop screenshots · <a href="docs/images/workspace-dark.png">History (dark)</a> · <a href="docs/images/workspace-light.png">Staging (light)</a></sub>
</p>

## Quick Start

| Surface | Platforms &amp; Status | First Step After Install |
| :--- | :--- | :--- |
| **Desktop GUI** | macOS (`arm64` / `amd64` `.dmg`) · Windows Preview (`amd64` / `arm64` `.zip`) · bundles Git, LFS &amp; GCM | Open `Grove.app` (or `grove-gui.exe`) and pick your workspace root folders |
| **VS Code Extension** | VS Code · Cursor · Windsurf · Antigravity ([Marketplace](https://marketplace.visualstudio.com/items?itemName=sunneeyang.grove-git) · [Open VSX](https://open-vsx.org/extension/sunneeyang/grove-git) · macOS/Windows `.vsix`) | Press `⌥⇧G` (`Alt+Shift+G`) to open Grove Workbench |
| **Mobile App** | Android ARM64 Preview (debug-signed `.apk` on [Releases](https://github.com/SunneeYang/grove/releases/latest)) · iOS [simulator source build](#reference) only | Scan the desktop QR code in **Settings → Remote** over LAN or Tailscale |
| **Terminal TUI** | macOS · Windows (`grove-cli` archive on [Releases](https://github.com/SunneeYang/grove/releases/latest)) | Extract `grove` onto your `PATH` and run `grove` |
| **CLI &amp; Remote Agent** | macOS · Windows · Linux (`amd64` / `arm64`, CLI/Agent only — no Linux desktop GUI) | Run `grove status` locally or let SSH bootstrap `grove remote-serve` on Linux |

Install the VS Code extension from a terminal:

```sh
code --install-extension sunneeyang.grove-git
```

> All prebuilt packages and `SHA256SUMS.txt` live on [GitHub Releases](https://github.com/SunneeYang/grove/releases/latest). macOS `.app` bundles are ad-hoc signed; if Gatekeeper blocks first launch, run `xattr -dr com.apple.quarantine /Applications/Grove.app`.

## Find work across machines

- **One tree for every checkout**: group local repos alongside macOS/Windows peers (mTLS pairing with 6-digit invite or QR and root-subset scoping) and Linux SSH hosts (`~/.ssh/config`, `ProxyJump`, auto-bootstrapped `inotify` agent).
- **Stay focused on active work**: filter by host scope, pin daily repos, hide low-priority directories, and keep linked worktrees nested under their parent repo with `merged` / `prunable` cues.
- **Sync or script without waiting**: run cancellable `Fetch All` / `Pull All FF` on the selected scope, or inspect remote repos directly from the CLI:

```sh
grove dirty
grove --host linux-build status
```

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/tui-dark.png" />
  <img src="docs/images/tui-light.png" alt="Grove terminal TUI showing multi-host repositories, commit history, and side-by-side diff" />
</picture>

<sub>Terminal Cockpit TUI with host scope badge and Linux Build remote cues — <a href="docs/images/tui-dark.png">Dark</a> · <a href="docs/images/tui-light.png">Light</a></sub>

## Review more than code

<img src="docs/images/vscode-light.png" alt="VS Code Workbench showing remote peer guardrail and hero_stats.xlsx spreadsheet diff aligned by hero_id" />

<sub>VS Code Workbench — remote peer guardrail with <code>hero_stats.xlsx</code> aligned by <code>hero_id</code>, moved rows, and cell value deltas (<a href="docs/images/vscode-light.png">full size</a>)</sub>

- **AST &amp; moved-block code diffs**: 18 MIT Tree-sitter grammars with intra-line word highlights, `Fmt` / `Cmt` noise filters, and moved-function detection with inline *Compare with original* ([screenshot](docs/images/vscode-dark.png)).
- **Structured configs &amp; spreadsheets**: switch JSON/YAML/TOML between text and semantic key-path diffs (`ui.font_size: 12 → 15`), and inspect `.xlsx` / `.csv` / Mova tables with primary-key matching, `Changed Only`, and moved-row tracking.
- **Images &amp; Git LFS**: compare `.png`, `.jpg`, `.webp`, `.gif`, `.bmp`, and `.svg` with Side-by-Side, Onion Skin opacity slider, and lazy Pixel Diff heatmap, plus LFS pointer cards and single-file pull.

## Review from your phone

Grove Mobile is a pure-remote companion (no local Git execution) that pairs with desktop peers over mTLS (no direct SSH; writes execute on the remote worktree). Pick any host, repo, or worktree from the Workspace Drawer to open a desktop-aligned 3-tab workbench (**History** · **Changes** · **Refs**) for hunk-level staging/discard, commit/amend/push, branch/worktree/stash actions, and interactive AskPass. Connections negotiate frame-level deflate compression and slim-wire hydration for weak networks, while keeping settings in app-private storage (separate from desktop `config.toml`) and private keys in OS Keychain / Android Keystore.

<img src="docs/images/mobile-phone.png" alt="Grove Mobile phone screens showing Workspace Drawer, History 3-tab workbench, and hunk-level code diff" />

<sub>Phone workflow: Workspace Drawer → History → Hunk Code Diff (captured in Chinese UI; <a href="docs/images/mobile-phone.png">full size</a>). Adaptive foldable split views: <a href="docs/images/mobile-fold-dark.png">Dark (945×838)</a> · <a href="docs/images/mobile-fold-light.png">Light (838×945)</a></sub>

## How it works

One headless pure-Go core (`internal/core`, `internal/app`, `internal/remote`) drives every surface: Desktop GUI and Mobile render natively via MyGo, the VS Code extension pairs a React 19 Webview with `grove serve --stdio`, and TUI/CLI run directly in your terminal. OS-native `.git` watchers (`kqueue`, `ReadDirectoryChangesW`, `inotify`) refresh only touched repos with zero idle polling, and progressive diff previews render immediately without blocking scroll.

Architecture and surface specs: [DESIGN.md](DESIGN.md) · [DESIGN_VSCODE.md](DESIGN_VSCODE.md) · [docs/DESIGN_MOBILE.md](docs/DESIGN_MOBILE.md)

## Reference

<details>
<summary><strong>CLI Subcommands &amp; TUI Keymap</strong></summary>

#### CLI Subcommands

| Command | Action |
| :--- | :--- |
| `grove [group]` | Open the Bubble Tea terminal cockpit |
| `grove [--host <id>] status [group]` | Show repo status, upstream counts, and worktrees |
| `grove [--host <id>] dirty [group]` | Show repos with local changes or upstream divergence |
| `grove [--host <id>] fetch [group]` | Fetch and prune stale remote-tracking refs |
| `grove [--host <id>] health [group]` | Inspect `.git`/LFS size, worktrees, refs, and Git perf config |
| `grove [--host <id>] clean [options] [group]` | Run maintenance (`--dry-run`, `--prune-lfs`, `--prune-worktrees`, `--perf-config`, `--clean-agent-refs`, `--full-gc`) |
| `grove serve [--config <path>] --stdio` | Start the JSON-RPC 2.0 sidecar for the VS Code extension |
| `grove remote-serve (--stdio \| --daemon \| --listen <addr> \| --protocol-info)` | Run the remote agent or Peer server |

#### TUI Keymap (Lazygit-Aligned)

| Keys | Scope | Action |
| :--- | :--- | :--- |
| `Ctrl+K` / `:` / `,` / `!` | Global | Command Palette / Settings / Error or Batch Report |
| `1` / `2` / `3` / `Tab` / `\` | Layout | Focus Workspaces / Refs / Main Stage / cycle subpanes / Changes ↔ Commits |
| `[` / `]` / `z` / `/` / `y` / `Esc` | Layout | Toggle rails / zoom pane / search (`n`/`N`) / copy / dismiss |
| `j` / `k` / `Space` / `Enter` | Lists | Move / Checkout·Apply·Stage / Fold·Open·Jump |
| `@` / `*` / `s` / `x` / `-` / `+` | Workspaces | Host Switcher / Pin / Group·Activity sort / Hide / Collapse·Expand all |
| `g` / `0` / `d` / `W` / `w` / `B` | Workspaces | Cycle groups / all / dirty / multi-WT / Worktree manager / Batch sync |
| `M` / `r` / `f` / `R` / `d` / `T` | Refs | Merge / Rebase / Fast-forward / Rename / Delete / Tag |
| `v` / `X` / `g` / `C` / `t` / `T` | Commits | Compare `A ↔ B` / swap / Reset / Cherry-pick / Revert / Tag |
| `a` / `c` / `A` / `d` / `D` / `s` / `` ` `` | Changes | Stage all (`u` unstage) / Commit (`Ctrl+P` push) / Amend / Discard / Stash / Tree·flat |
| `/` / `w` / `f` / `I` / `m` / `t` / `V` | Diff | Find / Ignore WS / Hide `Fmt` / Hide `Cmt` / Moved / Semantic·Raw / Split |
| `o` / `E` / `G` / `L` / `H` | Tools | Open In / `lazygit` / Git Flow / Git LFS / Health (`C`/`A` conflict) |

</details>

<details>
<summary><strong>GUI Keyboard Shortcuts (Customizable in Settings → Shortcuts)</strong></summary>

| Default Shortcut | Action |
| :--- | :--- |
| `⌘K` | Global Command Palette (repos, worktrees, branches, commands, themes) |
| `⌘1` / `⌘2` / `⌘0` | Local Changes / All Commits / Show HEAD |
| `⌘P` / `⌘B` / `⌘F` / `⌥⌘F` | Search repos / filter refs / search commits or SHA / in-diff Find |
| `⌘D` / `⌘A` / `⌘C` / `Esc` | Side-by-Side diff / Select all / Copy / dismiss |
| `⌘R` / `⇧⌘R` | Refresh active repo / Refresh all repos |
| `⇧⌘F` / `⇧⌘L` / `⇧⌘P` / `⇧⌘H` | Fetch / Pull / Push / Stash |
| `⌥⇧⌘F` / `⌥⇧⌘L` | Fetch All / Pull All (Fast-Forward Only) |
| `⌘S` / `⌥⇧⌘S` / `⇧⌘U` / `⇧⌘D` | Stage·Unstage file / Stage All / Unstage All / Confirmed Discard |
| `⇧⌘C` / `⌘↩` / `⇧⌘↩` | Focus commit message / Commit or Amend / Commit &amp; Push |
| `⇧⌘B` / `⇧⌘G` / `⌫ / Del` | New branch / Create tag / Confirmed delete branch·tag·stash·worktree |
| `⇧⌘O` / `⌃⌘T` / `⌃⌘O` / `⇧⌘M` / `⇧⌘E` | Open in editor / Terminal / File Manager / Create MR·PR / Health |
| `⌘=` / `⌘-` / `⌥⌘0` / `⌘,` / `⌘/` / `⌥⌘G` | Zoom fonts / Settings / Shortcuts / Global show·hide |

</details>

<details>
<summary><strong>VS Code Extension Shortcuts &amp; Docs</strong></summary>

| Entry | Action |
| :--- | :--- |
| `⌥⇧G` (`Alt+Shift+G`) | Open or focus singleton **Grove Workbench** |
| `⌘K G` (`Ctrl+K G`) | QuickPick across repos, branches, worktrees, Git Flow, and commands |
| Title Bar `Grove Semantic Diff` | Switch `vscode.diff` into Grove's AST / Moved-Block / Minimap lens |

Settings: `grove.binaryPath` · `grove.followActiveEditor`. Full extension guide: [extensions/vscode/README.md](extensions/vscode/README.md).

</details>

<details>
<summary><strong>Shared Desktop / TUI / CLI Configuration (<code>~/.config/grove/config.toml</code>)</strong></summary>

Shared by Desktop GUI, TUI, CLI, and VS Code sidecar (Grove Mobile keeps its own app-private sandbox config):

```toml
roots = ["~/Documents/work"]
max_scan_depth = 4
worktree_template = "{repo}-{branch}"

[git]
source = "auto"                 # auto, bundled, system, custom
git_path = ""
ssh_key_path = ""

[ui]
appearance = "system"           # system, light, dark
diff_mode = "side_by_side"      # side_by_side, unified
pull_strategy = "rebase"        # rebase, ff_only, merge

[remote_server]
enabled = false
port = 29418
listen_addrs = []

# [[hosts]]
# id = "linux-dev"
# name = "Linux Build Box"
# kind = "ssh"                  # peer, ssh
# enabled = true
# ssh_target = "dev@build-box"
# roots = ["~/work"]
```

</details>

<details>
<summary><strong>Build from Source, Tests &amp; Design Docs</strong></summary>

Requires Go `1.27.4+` (plus Node.js `20+` for VS Code extension; Android SDK/NDK or Xcode for mobile builds).

```sh
# Desktop GUI + TUI/CLI
make build
make app
GIT_EDITOR=true make test

# VS Code Extension (.vsix)
make vscode-test
make vscode-vsix

# Mobile App (Android ARM64 APK / iOS Simulator via locked MyGo CLI)
make bin/mygo
./bin/mygo build -platform android/arm64 -o "$PWD/dist/mobile" ./cmd/grove-mobile
./bin/mygo build -platform ios/simulator -o "$PWD/dist/mobile" ./cmd/grove-mobile
```

- [Core Architecture &amp; PRD (`DESIGN.md`)](DESIGN.md)
- [Grove Mobile Spec (`docs/DESIGN_MOBILE.md`)](docs/DESIGN_MOBILE.md)
- [Multi-Host Remote Architecture (`docs/DESIGN_REMOTE_HOSTS.md`)](docs/DESIGN_REMOTE_HOSTS.md)
- [Multi-Host Remote UI/UX (`docs/DESIGN_REMOTE_UI.md`)](docs/DESIGN_REMOTE_UI.md)
- [VS Code Extension Spec (`DESIGN_VSCODE.md`)](DESIGN_VSCODE.md)
- [Desktop GUI Visual Spec (`DESIGN_VISUAL.md`)](DESIGN_VISUAL.md)
- [Terminal TUI Spec (`DESIGN_TUI.md`)](DESIGN_TUI.md)
- [Domain Glossary (`GLOSSARY.md`)](GLOSSARY.md)

</details>

## License

Released under the [MIT License](LICENSE).
