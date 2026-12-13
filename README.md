<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

<br />

<p align="center">
  <img src="assets/icon/Grove.svg" width="92" height="92" alt="Grove Icon" />
</p>

<h1 align="center">Grove</h1>

<p align="center">
  <strong>One headless Go Git engine. Five precision surfaces. Local &amp; Remote.</strong><br />
  Multi-host, multi-repo &amp; worktree control plane with built-in spreadsheet, image, and semantic AST diffs —<br />
  delivered as a native Desktop GUI, Native Mobile app (Android &amp; iOS), VS Code family extension, Terminal TUI, and scriptable CLI.
</p>

<p align="center">
  <a href="https://github.com/SunneeYang/grove/releases/latest"><img src="https://img.shields.io/github/v/release/SunneeYang/grove?style=flat-square&amp;color=14B8A6&amp;labelColor=181A1F" alt="Latest Release" /></a>
  <img src="https://img.shields.io/badge/Platforms-macOS%20%C2%B7%20Windows%20%C2%B7%20Linux%20%C2%B7%20Android%20%C2%B7%20iOS-0D9488?style=flat-square&amp;labelColor=181A1F" alt="macOS, Windows, Linux, Android, and iOS" />
  <img src="https://img.shields.io/badge/Surfaces-GUI%20%C2%B7%20Mobile%20%C2%B7%20VS%20Code%20%C2%B7%20TUI%20%C2%B7%20CLI-0F766E?style=flat-square&amp;labelColor=181A1F" alt="Five Surfaces" />
  <img src="https://img.shields.io/badge/Pure%20Go-CGO__ENABLED%3D0-334155?style=flat-square&amp;labelColor=181A1F" alt="Pure Go Zero cgo" />
  <img src="https://img.shields.io/badge/Tree--sitter-18%20MIT%20Grammars-334155?style=flat-square&amp;labelColor=181A1F" alt="18 MIT Tree-sitter Grammars" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-0D9488?style=flat-square&amp;labelColor=181A1F" alt="MIT License" /></a>
</p>

<p align="center">
  <a href="#five-surfaces-one-core">Surfaces</a> ·
  <a href="#visual-tour">Tour</a> ·
  <a href="#core-capabilities">Capabilities</a> ·
  <a href="#vs-code-family-extension">VS Code</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#architecture--performance">Architecture</a> ·
  <a href="#reference">Reference</a>
</p>

<br />

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/workspace-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="docs/images/workspace-light.png" />
  <img src="docs/images/workspace-dark.png" alt="Grove multi-host three-column workspace in Dark and Light mode" width="1440" />
</picture>

<p align="center">
  <sub>Three-column Quiet Precision workspace (Multi-Host Fleet × Repo Navigator × Main Stage) · Uplink Blue remote context guardrails · Compressed <code>All Hosts ▾</code> switcher · 8-color commit graph<br />
  <a href="docs/images/workspace-dark.png">Dark — Multi-Host Workspace, Commit Graph &amp; Split Diff</a> · <a href="docs/images/workspace-light.png">Light — Local Changes, Commit Composer &amp; 7-Icon Diff Toolbar</a></sub>
</p>

<br />

---

## Why Grove?

AI-assisted engineering turns a single checkout into **20+ active repositories**, **multi-GB asset and spreadsheet repos**, **concurrent agent worktrees**, and **repositories spread across macOS, Windows, and Linux machines**. Traditional single-repo GUIs poll continuously, drown in agent checkpoint refs, and stop at `Binary files differ`.

Grove is built from first principles around **Quiet Precision**: zero idle polling, zero `cgo`, zero `libgit2`, one headless Go application core (`internal/app` + `internal/core` + `internal/remote`), and an out-of-the-box bundled Git toolchain (`Git 2.56.1` · `Git LFS 3.8.1` · `GCM 2.9.1`).

---

## Five Surfaces, One Core

Every surface shares the same `internal/app` workflows, `internal/remote/runtime` multi-host engine, bounded caches, `~/.config/grove/config.toml`, OS-keychain credentials, and interactive zero-extra-binary AskPass IPC.

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>Native Desktop GUI</strong> <sub>macOS Metal · Windows Preview</sub><br />
      <p>Pure-Go <a href="https://github.com/egoist/mygo">MyGo</a> native GPU interface with zero WebView, macOS sidebar vibrancy, single-line searchable <code>All Hosts ▾</code> scope switcher, Uplink Blue remote guardrails, QR pairing invitations for mobile, 3-group 6-tab Settings with in-pane host detail, <code>⌘K</code> palette, drag-to-branch Merge/Rebase, and bundled Git/LFS/GCM.</p>
    </td>
    <td width="50%" valign="top">
      <strong>VS Code Family Extension</strong> <sub>VS Code · Cursor · Windsurf · Antigravity</sub><br />
      <p>Seamless three-column workbench: a native Primary Sidebar (<code>Workspaces &amp; Worktrees</code> across local and remote hosts with host scope, pinning, activity sort &amp; hidden drawer) paired with a React 19 Workbench tab featuring Uplink Blue remote guardrails, unified 2-tab Control Settings (<code>Hosts &amp; Sharing</code> | <code>Git &amp; Auth</code>), <code>Repo Navigator + Flow ▾</code>, and <code>Main Stage</code>, powered by <code>grove serve --stdio</code>.</p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <strong>Terminal Cockpit TUI</strong> <sub>Bubble Tea · Full Mouse</sub><br />
      <p>3-tier responsive cockpit (<code>Wide ≥132</code> / <code>Medium 96–131</code> / <code>Narrow &lt;96</code>) with multi-host support, scrollable <code>@</code> Host Switcher Picker &amp; <code>[@All · Nh]</code> scope badge, Uplink Blue remote cues, 6-tab Settings aligned with GUI, <code>Ctrl+K</code> palette, slash branch folders, AskPass, minimap drag scrubbing, and half-block image &amp; table diffs.</p>
    </td>
    <td width="50%" valign="top">
      <strong>Scriptable CLI &amp; Remote Agent</strong> <sub>Automation · Linux SSH</sub><br />
      <p>Run <code>grove [--host &lt;id&gt;] status / dirty / fetch / health / clean</code> in shell pipelines, serve VS Code via <code>grove serve --stdio</code>, or host remote sessions via <code>grove remote-serve</code>.</p>
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <strong>Native Mobile App</strong> <sub>Android &amp; iOS · Phones &amp; Foldables · Pure Remote</sub><br />
      <p>Pure-Go <a href="https://github.com/egoist/mygo">MyGo</a> native Metal / OpenGL ES client with zero local Git execution. Adapts seamlessly between phones (<code>&lt;600dp</code>) and unfolded foldables (<code>≥600dp</code> draggable split + focus Diff) using a desktop-aligned <strong>Workspace Drawer + History-first 3-tab workbench</strong> (<code>History</code> · <code>Changes</code> · <code>Refs</code>). Supports QR mTLS pairing with OS keystore private keys, weak-network frame deflate &amp; slim-wire hydration, hunk-level staging/discard, Commit/Amend/Push, Branch/Worktree/Stash ops, Code/AST, Table &amp; Image lenses, and interactive AskPass.</p>
    </td>
  </tr>
</table>

---

## Visual Tour

<table>
  <tr>
    <td width="50%">
      <a href="docs/images/vscode-dark.png">
        <img src="docs/images/vscode-dark.png" alt="VS Code Workbench Dark — Commit Graph and Semantic AST Diff" />
      </a>
      <p align="center"><strong>VS Code Workbench — Commit Graph &amp; Semantic AST</strong><br /><sub>Native fleet sidebar, Git Flow, 8-lane SVG graph, moved-block card &amp; minimap.</sub></p>
    </td>
    <td width="50%">
      <a href="docs/images/vscode-light.png">
        <img src="docs/images/vscode-light.png" alt="VS Code Workbench Light — Remote Peer with Uplink Blue guardrail and Mova 4-row Table Diff" />
      </a>
      <p align="center"><strong>VS Code Workbench — Remote Peer &amp; Mova Table Diff</strong><br /><sub>Remote Peer with Uplink Blue guardrail, 100% VS Code Light+ token bridge &amp; Mova 4-row <code>.xlsx</code> lens.</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <a href="docs/images/palette-dark.png">
        <img src="docs/images/palette-dark.png" alt="Global Cmd+K Command Palette over Dark Workspace" />
      </a>
      <p align="center"><strong>Global Command Palette (<code>⌘K</code>)</strong><br /><sub>Fuzzy-jump across repos, linked worktrees, branches, commands, and themes.</sub></p>
    </td>
    <td width="50%">
      <a href="docs/images/workspace-light.png">
        <img src="docs/images/workspace-light.png" alt="Light — Local Changes, Commit Composer and 7-icon Diff Toolbar" />
      </a>
      <p align="center"><strong>Local Changes, Composer &amp; 7-Icon Diff Toolbar</strong><br /><sub>Full-height Unstaged/Staged split, Commit Composer, gap expanders &amp; 7-icon diff bar.</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/settings-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/settings-light.png" />
        <img src="docs/images/settings-dark.png" alt="3-group 6-tab Settings — Hosts and Roots (Dark) and Appearance (Light)" />
      </picture>
      <p align="center"><strong>3-Group 6-Tab Settings &amp; In-Pane Host Detail</strong><br /><sub><code>Hosts &amp; Roots</code> (<a href="docs/images/settings-dark.png">Dark</a>) &amp; <code>Appearance</code> (<a href="docs/images/settings-light.png">Light</a>) with progressive disclosure, flush rows &amp; live diff preview.</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/tui-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/tui-light.png" />
        <img src="docs/images/tui-dark.png" alt="Terminal Cockpit TUI with Host Switcher Picker scope badge [@All · 3h] and Uplink Blue remote cues" />
      </picture>
      <p align="center"><strong>Terminal Cockpit TUI — Multi-Host &amp; Rich Diffs</strong><br /><sub>Host Switcher Picker scope badge (<code>[@All · 3h]</code>), Uplink Blue remote cues &amp; mouse minimap (<a href="docs/images/tui-dark.png">Dark</a> · <a href="docs/images/tui-light.png">Light</a>).</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <a href="docs/images/mobile-phone.png">
        <img src="docs/images/mobile-phone.png" alt="Grove Mobile Phone — Workspace Drawer, History-first 3-tab workbench, and Hunk Code Diff" />
      </a>
      <p align="center"><strong>Grove Mobile — Phone Drawer, History &amp; Code Diff</strong><br /><sub>Desktop-aligned Workspace Drawer, 3-tab workbench (History · Changes · Refs) &amp; hunk-level AST/Code diff.</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/mobile-fold-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/mobile-fold-light.png" />
        <img src="docs/images/mobile-fold-dark.png" alt="Grove Mobile Foldable — Adaptive Split Workbench with Side-by-Side Diff and Inline Commit Composer" />
      </picture>
      <p align="center"><strong>Grove Mobile — Foldable Adaptive Split Workbench</strong><br /><sub>52dp navigation rail, draggable master-detail split, Side-by-Side diff &amp; inline commit composer (<a href="docs/images/mobile-fold-dark.png">Dark</a> · <a href="docs/images/mobile-fold-light.png">Light</a>).</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <a href="docs/images/tools-dark.png">
        <img src="docs/images/tools-dark.png" alt="Workflow and Diff Settings tab — Sync defaults, Diff display and auto-detected Open In apps" />
      </a>
      <p align="center"><strong><code>Workflow &amp; Diff</code> — Sync, Diff &amp; Open In Apps</strong><br /><sub>Pull &amp; history defaults, unified Diff display controls &amp; auto-detected macOS/Windows apps.</sub></p>
    </td>
    <td width="50%">
      <a href="docs/images/onboarding-dark.png">
        <img src="docs/images/onboarding-dark.png" alt="First-launch Choose Workspace onboarding modal" />
      </a>
      <p align="center"><strong>First-Launch Onboarding</strong><br /><sub>Native folder picker when no workspace roots are configured yet.</sub></p>
    </td>
  </tr>
</table>

---

## Core Capabilities

### 1. Multi-Host Fleet, Sidebar Declutter & First-Class Worktrees
- **Multi-Host Remote Control Plane &amp; Weak-Network Wire** — Manage local checkouts alongside **macOS / Windows LAN Peers** (mTLS pairing via 6-digit invite code or QR scan with validated multi-directory root subset scoping) and **Linux SSH servers** (pure-Go probe, Ed25519-verified agent bootstrap/reuse, `inotify` watching, Unix daemon reuse, and `~/.ssh/config` / `ProxyJump` / JumpServer support) from one unified `Host → Group → Repo → Worktree` tree across GUI, Mobile, VS Code, TUI, and CLI (`--host`). Negotiates frame-level **deflate compression**, **slim-wire stripping** with local graph/token hydration, compact table/image previews, chunk-aware write timers, and weak-network heartbeat grace.
- **High-Signal Sidebar Organization** — Switch **Host Scope** (`All Hosts` or a single machine), **pin** frequent repos per host, toggle **Group vs. Activity** sorting, collapse/expand all groups, hide low-priority repos or entire directories (`hidden_repos` / `hidden_dirs`) with a collapsible recovery drawer, and edit multiple remote scan directories directly (preserving POSIX, `~/`, and Windows paths verbatim).
- **Zero-Polling Event Watchers** — Native macOS `kqueue`, Windows `ReadDirectoryChangesW`, and Linux `inotify` `.git` watchers filter noisy agent checkpoint refs (`refs/orca/*`), refresh only touched repos, and prioritize interactive Git ops ahead of background scans.
- **Worktree Lifecycle & Cancellable Fleet Sync** — Converged linked-worktree rows with `merged` / `prunable` badges, 16-slot warm switch cache, custom path templates, safe removal that guards dirty worktrees, plus scoped `Fetch All` / `Pull All FF` with live progress, one-click `Stop`, and clickable failure reports.

### 2. Rich & Semantic Diff Engine
Every diff runs asynchronously off the UI thread with cancellation, backed by a **persistent `git cat-file --batch` pool**, single-parse Tree-sitter pooling, bounded LRU caches, and a **progressive rendering pipeline** that shows raw previews immediately without shifting scroll position.

| Diff Lens | Zero-Dependency Built-In Engine |
| :--- | :--- |
| **Tree-sitter & Word Diff** | 18 MIT-licensed `gotreesitter` grammars (`go`, `ts`, `tsx`, `js`, `c_sharp`, `lua`, `python`, `rust`, `c`, `cpp`, `json`, `yaml`, `toml`, `html`, `css`, `proto`, `sql`, `bash`) + streaming Chroma fallback and intra-line word highlights. |
| **AST Structural & Moved Blocks** | Flags `Formatting only` and `Comments only` changes (`Fmt` / `Cmt` filters), enriches hunk scope headers, and detects moved top-level functions/classes with inline **Compare with original** previews. |
| **JSON / YAML / TOML Semantic** | Toggle `Text \| Semantic` to ignore key order and indentation noise and inspect canonical key-path deltas (`ui.font_size: 12 → 15`). |
| **Image Diff** | `.png`, `.jpg`, `.webp`, `.gif`, `.bmp`, `.svg` on checkerboard alpha with **Fit / 100% / 200%** zoom, **Side-by-Side**, **Onion Skin** opacity slider, and lazy pure-Go **Pixel Diff** heatmap (`91.7 ms` at 2K). |
| **XLSX / CSV / Mova Table Diff** | Pure-Go streaming parser with zip-bomb caps, automatic **Standard / Mova 4-row / Vertical / Headerless** detection, auto & composite primary keys, moved-row tracking (`↕`), `Changed Only` filter, `Table \| Raw`, and Cell Inspector. |

### 3. Out-of-the-Box Git Toolchain, Auth & Workflows
- **Bundled Git Runtime (`auto | bundled | system | custom`)** — Desktop releases bundle SHA-256 verified `dugite-native` (`Git 2.56.1`, `Git LFS 3.8.1`, `Git Credential Manager 2.9.1`) so fresh macOS and Windows machines work immediately without Xcode CLT or Git for Windows.
- **Credentials & Zero-Binary AskPass** — Manage global Git identity, OS-keychain HTTPS credentials (via stdin, never written to `config.toml` or logs), and `ed25519` SSH key generation/testing; foreground remotes prompt interactively through a self-hosted AskPass IPC helper.
- **Complete Git Workflow** — 8-color commit graph, `A ↔ B` range compare, collapsible slash-delimited branch folders, drag-to-branch Merge/Rebase, optional matching remote branch deletion, pure-Go **Git Flow** (`Feature` / `Release` / `Hotfix`), **Git LFS** pointer cards & locks, and **Health Maintenance** with hardcoded ref protection.

---

## VS Code Family Extension

Built for **VS Code, Cursor, Windsurf, and Antigravity** (`sunneeyang.grove-git` on [VS Code Marketplace](https://marketplace.visualstudio.com/items?itemName=sunneeyang.grove-git) and [Open VSX](https://open-vsx.org/extension/sunneeyang/grove-git)) with a clean three-column layout and zero sidebar duplication:

```text
┌──────────┬────────────────────────────────────────────────────────────────┐
│ Native   │ Main Editor Area · Grove Workbench (React 19 + Virtualized)    │
│ Sidebar  ├─────────────────────┬──────────────────────────────────────────┤
│          │ Repo Navigator      │ Main Stage                               │
│ Local &  │ [repo] [LFS] [Flow▾]│ • Local Changes + 50/72 Composer + Lens  │
│ Remote   │ • Local Changes (N) │ • All Commits (8-lane SVG Graph)         │
│ Fleet &  │ • All Commits       │ • Compare A ↔ B                          │
│ Worktree │ • Branches / Tags / │ • Non-blocking Conflict Banner           │
│ (Follow) │   Stashes / LFS     │   (→ Native VS Code Merge Editor)        │
└──────────┴─────────────────────┴──────────────────────────────────────────┘
```

- **Native-First Code Diff + 1-Click Semantic Lens** — Ordinary code opens in editable `vscode.diff` (preserving LSP, breakpoints, and inline AI chat) with a titlebar switch to Grove's AST/Moved-Block/Minimap lens; `.xlsx`/`.csv`/`.png`/`.svg` open straight into Grove's Table & Image lenses.
- **Multi-Host Remote Control Inside Your Editor** — Browse and operate repositories across local, LAN Peer, and Linux SSH hosts from the native sidebar, Uplink Blue remote context guardrails in the Workbench, and the unified 2-tab Control Settings panel (**`Hosts & Sharing`** | **`Git & Auth`**).
- **100% Host Theme Bridge & Sub-Millisecond Hot Path** — All surfaces, borders, scrollbars, and typography bind to `--vscode-*` CSS tokens, backed by compact `104 KB` highlighted diff framing, zero-base64 `asWebviewUri` image streaming, 16-slot sidecar caches, and `0.5 ms` streaming fleet first-paint.

---

## Quick Start

### Install & Prebuilt Downloads ([GitHub Releases](https://github.com/SunneeYang/grove/releases/latest))

| Target | Artifact / Package | Install / Launch |
| :--- | :--- | :--- |
| **macOS Desktop GUI** | `Grove-v*-darwin-{arm64,amd64}.dmg` | Open `.dmg` and drag `Grove.app` to `Applications` *(bundles Git + LFS + GCM)* |
| **Windows Desktop GUI** *(Preview)* | `Grove-v*-windows-{amd64,arm64}.zip` | Unzip and run `grove-gui.exe` *(bundles Git + LFS + GCM)* |
| **Terminal TUI / CLI** | `grove-cli-v*-{darwin,windows}-{arch}.{tar.gz,zip}` | Extract `grove` / `grove.exe` onto your `PATH` |
| **Linux CLI / Remote Agent** | `grove-cli-v*-linux-{amd64,arm64}.tar.gz` | Extract `grove` onto your `PATH` (or let Grove SSH bootstrap it automatically) |
| **VS Code Family Extension** | `sunneeyang.grove-git` *(Marketplace · Open VSX · `.vsix`)* | Search **`Grove`** (`sunneeyang.grove-git`) in Extensions, or run `code --install-extension sunneeyang.grove-git` *(also works with `cursor` / `windsurf` / `antigravity-ide`)* |
| **Android Mobile App** *(Preview)* | `grove-mobile-v*-android-arm64.apk` | Sideload ARM64 preview APK *(debug-signed)* and scan your desktop Grove QR pairing code over LAN or Tailscale |

> **macOS Gatekeeper note**: Prebuilt `.app` bundles are ad-hoc signed. If blocked on first launch, run `xattr -dr com.apple.quarantine /Applications/Grove.app`.

### Build from Source

Requires Go `1.27.4+` (plus Node.js `20+` for the VS Code extension).

```sh
git clone https://github.com/SunneeYang/grove.git
cd grove

# Desktop GUI + TUI/CLI
make build                  # Build bin/grove and production bin/grove-gui (18 MIT grammars)
make app                    # Package & ad-hoc sign dist/Grove.app
bin/grove                   # Launch terminal cockpit

# VS Code Family Extension (.vsix)
make vscode-test            # Build sidecar + Host + React 19 Webview and run unit + live E2E suites
make vscode-vsix            # Package dist/grove-vscode-v*-<platform>.vsix

# Mobile App (Android / iOS Simulator via locked MyGo CLI)
make bin/mygo
./bin/mygo build -platform android/arm64 -o "$PWD/dist/mobile" ./cmd/grove-mobile
./bin/mygo build -platform ios/simulator -o "$PWD/dist/mobile" ./cmd/grove-mobile
```

---

## Architecture & Performance

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/architecture-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/images/architecture-light.svg" />
  <img src="docs/images/architecture-dark.svg" alt="Grove Architecture — Four Surfaces over Headless App, Multi-Host Remote Control Plane, and Pure Go Core" width="1040" />
</picture>

| Measured Path | Benchmark | How It's Achieved |
| :--- | :--- | :--- |
| **VS Code Fleet First Paint (26 repos)** | **`0.5 ms`** | Instant `workspace.discovered` streaming + incremental `workspace.repoUpdated` |
| **VS Code Warm Repo / File Switch** | **`0.6 ms`** | Sidecar 16-slot `WorktreeCache` & `DiffCache` + 3-file background prefetch |
| **VS Code Highlighted Diff Payload** | **`104 KB`** | Compact diff framing + O(1) chunked JSON-RPC framer + zero-base64 `asWebviewUri` images |
| **Core 2K Image Pixel Diff** | **`91.7 ms`** | In-place RGBA/NRGBA canvas reuse, unchanged-row fast paths & pooled PNG encoder |
| **Core Diff Find / Flatten (`internal/app`)** | **`13.3 ns`** | O(1) `BuildDiffLowerCache`, zero-alloc ASCII fold & pre-sized row flattening |
| **GUI Table Layout / TUI Ref Rows** | **`18.2 ns`** / **`19.3 ns`** (`0 allocs`) | 8-slot mutex ring cache in GUI + validated `refRowsCache` in TUI |

Architecture boundaries are continuously enforced by [`internal/arch_test.go`](internal/arch_test.go): `internal/core/*`, `internal/app/*`, and `internal/remote/*` never import UI packages; `internal/core/*` never imports `internal/remote/*`; all frontends delegate remote transport to `internal/remote/runtime`; `cmd/*` and `internal/app/*` never spawn `git`/`git-lfs` directly; `libgit2` is banned; all 18 bundled `gotreesitter` grammars are strictly MIT (`gotreesitter_no_copyleft`).

---

## Reference

<details>
<summary><strong>VS Code Extension Commands, Shortcuts &amp; Settings</strong></summary>

| Shortcut / Entry | Action |
| :--- | :--- |
| `⌥⇧G` (`Alt+Shift+G`) | Open / focus singleton **Grove Workbench** |
| `⌘K G` (`Ctrl+K G`) | QuickPick across repos, branches, linked worktrees, Git Flow, and commands |
| Editor Title Bar `Grove Semantic Diff` | Switch current `vscode.diff` into Grove's AST / Moved-Block / Minimap lens |
| Fleet Sidebar (`grove.fleet`) | Filter (`All / Dirty / WT / Health`), `Host Scope` switcher, `Group / Activity` sort, `Pinned` section, `Hide Repo / Dir` + collapsible `Hidden` drawer, `Follow Active Editor`, `Fetch All`, `Pull All FF`, host actions (`Refresh / Fetch / Reconnect / Upgrade / Copy Remote Path`), Worktree `Open in New Window` / `Safe Remove` |
| Repo Navigator `Flow ▾` / QuickPick | `Initialize / Configure Git Flow`, `Start Feature / Release / Hotfix`, `Finish Current Branch` |
| Command Palette `Grove: Remote Computers & Access` / `Git & Auth Settings` | Open unified 2-tab Control Settings (`Hosts & Sharing` \| `Git & Auth`) to pair LAN Peers, configure Linux SSH hosts, switch `auto / bundled / system / custom` Git, manage identity, OS keychain HTTPS credentials, and SSH keys |

Settings: `grove.binaryPath` (explicit sidecar path override) · `grove.followActiveEditor` (default `true`).

</details>

<details>
<summary><strong>GUI Keyboard Shortcuts (Fork-Aligned Defaults · Customizable)</strong></summary>

All in-app commands and the global hotkey can be rebound or unbound in **Settings → Shortcuts** (`⌘/`), syncing live across menus, tray, and tooltips as diff-only `[shortcuts]` overrides in `config.toml`.

| Default Shortcut | Action |
| :--- | :--- |
| `⌘K` | Global Command Palette (repos, worktrees, branches, commands, themes) |
| `⌘1` / `⌘2` / `⌘0` | Local Changes / All Commits / Show HEAD |
| `⌘P` / `⌘B` / `⌘F` / `⌥⌘F` | Search repos / filter refs / search commits or SHA / in-diff `FindBar` |
| `⌘D` / `⌘A` / `⌘C` / `Esc` | Side-by-Side diff / Select all / Copy code or selection / dismiss |
| `⌘R` / `⇧⌘R` | Refresh active repo / Refresh all repos |
| `⇧⌘F` / `⇧⌘L` / `⇧⌘P` / `⇧⌘H` | Fetch / Pull *(default Rebase)* / Push / Stash |
| `⌥⇧⌘F` / `⌥⇧⌘L` | Fetch All / Pull All *(Fast-Forward Only)* |
| `⌘S` / `⌥⇧⌘S` / `⇧⌘U` / `⇧⌘D` | Stage·Unstage file / Stage All / Unstage All / Confirmed Discard |
| `⇧⌘C` / `⌘↩` / `⇧⌘↩` | Focus commit message / Commit or Amend / Commit & Push |
| `⇧⌘B` / `⇧⌘G` / `⌫ / Del` | New branch / Create tag / Confirmed delete selected branch·tag·stash·worktree |
| `⇧⌘O` / `⌃⌘T` / `⌃⌘O` / `⇧⌘M` / `⇧⌘E` | Open in editor / Terminal / File Manager / Create MR·PR / Health |
| `⌘=` / `⌘-` / `⌥⌘0` / `⌘,` / `⌘/` / `⌥⌘G` | Zoom fonts / Settings / Shortcuts / Global show·hide |

</details>

<details>
<summary><strong>CLI Subcommands &amp; TUI Keymap</strong></summary>

#### CLI Subcommands
| Command | Action |
| :--- | :--- |
| `grove [group]` | Open the Bubble Tea terminal cockpit |
| `grove [--host <id>] status [group]` | Show repository status, upstream counts, and worktrees (local or remote host) |
| `grove [--host <id>] dirty [group]` | Show repositories with local changes or upstream divergence |
| `grove [--host <id>] fetch [group]` | Fetch and prune stale remote-tracking refs |
| `grove [--host <id>] health [group]` | Inspect `.git`/LFS storage, worktrees, refs, and Git perf config |
| `grove [--host <id>] clean [options] [group]` | Run maintenance (`--dry-run`, `--prune-lfs`, `--prune-worktrees`, `--perf-config`, `--clean-agent-refs`, `--full-gc`) |
| `grove serve [--config <path>] --stdio` | Start the Content-Length JSON-RPC 2.0 sidecar (used by the VS Code extension) |
| `grove remote-serve (--stdio \| --daemon \| --listen <addr>... \| --protocol-info)` | Run the multi-host remote agent / Peer server |

#### TUI Keymap (Lazygit-Aligned Defaults)
| Keys | Scope | Action |
| :--- | :--- | :--- |
| `Ctrl+K` / `:` / `,` / `!` | Global | Command Palette / Settings (incl. Git & Auth) / Error Details or Batch Report |
| `1` / `2` / `3` / `Tab` / `\` | Cockpit | Focus Workspaces / Refs / Main Stage / cycle subpanes / Changes ↔ Commits |
| `[` / `]` / `z` / `/` / `y` / `Esc` | Cockpit | Toggle rails / zoom pane / search (`n`/`N`) / unified copy / dismiss |
| `j` / `k` / `Space` / `Enter` | Lists | Move / Checkout·Apply·Stage / Fold·Open·Jump |
| `g` / `0` / `d` / `W` / `w` / `B` | Workspaces | Cycle groups / all / dirty / multi-WT / Worktree manager / Batch sync |
| `@` / `*` / `s` / `x` / `-` / `+` | Workspaces | Open Host Switcher Picker / Pin repo / Group·Activity sort / Hide repo·group / Collapse·Expand all |
| `M` / `r` / `f` / `R` / `d` / `T` | Refs | Merge / Rebase / Fast-forward / Rename / Delete *(optional remote)* / Tag |
| `v` / `X` / `g` / `C` / `t` / `T` | Commits | Compare `A ↔ B` / swap / Reset / Cherry-pick / Revert / Tag |
| `a` / `c` / `A` / `d` / `D` / `s` / `` ` `` | Changes | Stage all (`u` unstage) / Commit (`Ctrl+P` push) / Amend / Discard / Stash / Tree·flat |
| `/` / `w` / `f` / `I` / `m` / `t` / `V` | Diff | Find / Ignore WS / Hide `Fmt` / Hide `Cmt` / Moved / Semantic·Raw / Split |
| `o` / `E` / `G` / `L` / `H` | Tools | Dynamic `Open In` / `lazygit` / Git Flow / Git LFS / Health (`C`/`A` conflict) |

</details>

<details>
<summary><strong>Shared Configuration (<code>~/.config/grove/config.toml</code>)</strong></summary>

```toml
roots = ["~/Documents/work"]
max_scan_depth = 4
skip_dirs = ["node_modules", "Library", "Temp", "Build", "Builds", "vendor", "dist", "target", ".scratch"]
scan_concurrency = 12
fetch_concurrency = 8
worktree_template = "{repo}-{branch}"

[git]
source = "auto"                 # auto, bundled, system, custom
git_path = ""
ssh_key_path = ""

[ui]
font_size = 12                  # 10–18
mono_font_size = 12             # 10–20
appearance = "system"           # system, light, dark
history_sort = "date"           # date, topo
repo_sort = "group"             # group, active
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
hidden_dirs = []
pinned_repos = []
collapsed_groups = []
collapsed_hosts = []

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
# allow_auto_start = false
```

</details>

<details>
<summary><strong>Development, Testing &amp; Design Docs</strong></summary>

```sh
GIT_EDITOR=true make test             # Full Go -race suite (18 MIT grammars + arch_test)
make vscode-test                      # Extension Host + live Sidecar E2E + React 19 Webview tests
make release                          # Multi-platform macOS, Windows, and Linux CLI/Agent archives + VSIXs
make vscode-vsix                      # Package platform VSIX (VSCODE_TARGET=darwin-arm64|darwin-x64|win32-x64|win32-arm64)
```

- [Core Architecture & PRD (`DESIGN.md`)](DESIGN.md)
- [Grove Mobile Spec (`docs/DESIGN_MOBILE.md`)](docs/DESIGN_MOBILE.md)
- [Multi-Host Remote Architecture (`docs/DESIGN_REMOTE_HOSTS.md`)](docs/DESIGN_REMOTE_HOSTS.md)
- [Multi-Host Remote UI/UX (`docs/DESIGN_REMOTE_UI.md`)](docs/DESIGN_REMOTE_UI.md)
- [VS Code Family Extension Spec (`DESIGN_VSCODE.md`)](DESIGN_VSCODE.md)
- [Desktop GUI Visual Spec (`DESIGN_VISUAL.md`)](DESIGN_VISUAL.md)
- [Terminal TUI Spec (`DESIGN_TUI.md`)](DESIGN_TUI.md)
- [Domain Glossary (`GLOSSARY.md`)](GLOSSARY.md)
- [ADR 0001: Fork-Aligned Customizable GUI Shortcuts](docs/adr/0001-fork-aligned-customizable-gui-shortcuts.md)

</details>

---

## License

Released under the [MIT License](LICENSE).
