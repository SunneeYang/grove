<p align="center">
  <img src="https://raw.githubusercontent.com/SunneeYang/grove/main/extensions/vscode/media/grove-icon.png" width="84" height="84" alt="Grove Icon" />
</p>

<h1 align="center">Grove for VS Code</h1>

<p align="center">
  <strong>Manage Git repositories and worktrees across machines from one workbench — with Commit Graph, Excel/CSV &amp; image diffs, Tree-sitter AST diffs, and Git Flow.</strong><br />
  Works in VS Code, Cursor, Windsurf, and Antigravity. Powered by a bundled pure-Go sidecar (no external runtime required).
</p>

<p align="center">
  <img src="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-dark.png" alt="Grove for VS Code — Commit Graph and Semantic AST Diff" width="100%" />
</p>

<p align="center">
  <sub>Commit Graph, worktree tree, and Tree-sitter moved-block AST diff (<a href="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-dark.png">Dark</a> · <a href="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-light.png">Light</a>)</sub>
</p>

---

## Quick Start

1. Click the **Grove** icon in the Activity Bar or press **`⌥⇧G`** (**`Alt+Shift+G`**) to open **Grove Workbench**.
2. Click **Add Current Workspace Folder** (or configure workspace roots in `~/.config/grove/config.toml`, shared with Grove Desktop &amp; CLI).
3. Press **`⌘K G`** (**`Ctrl+K G`**) anytime to jump between repositories, branches, worktrees, Git Flow actions, and commands.

## Multi-Repo &amp; Multi-Host Workbench

Grove works alongside VS Code's built-in Source Control without replacing it:

- **Workspaces &amp; Worktrees Sidebar**: Manage local checkouts, linked worktrees (`merged` / `prunable` indicators, one-click **Open Worktree in New Window**), **LAN Peer** macOS/Windows computers (mTLS pairing with 6-digit invite &amp; root-subset scoping), and **Linux SSH** hosts (auto-bootstrapped `inotify` agent).
- **Focus &amp; Batch Sync**: Switch host scope (`All Hosts` or one machine), filter by `All / Dirty / WT / Health`, pin daily repos, hide low-priority folders, follow the active editor automatically, and run scoped `Fetch All` / `Pull All FF`.
- **Safe Remote Guardrails**: Whenever a remote repository is active, Grove highlights the workbench with Uplink Blue top bars and host pills so remote commits or pushes are never confused with local work.
- **Full Git Workbench**: Collapsible branch folders, drag-to-branch Merge/Rebase, `Local Changes` with staged/unstaged split and `50/72` Commit Composer, virtualized **8-color Commit Graph**, `A ↔ B` range compare, Conflict Banner → native Merge Editor, and **Git Flow** (`Start Feature / Release / Hotfix` &amp; `Finish`).

## Review More Than Code

<p align="center">
  <img src="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-light.png" alt="Grove for VS Code — Remote Peer Guardrail and Excel/CSV Table Diff" width="100%" />
</p>

<p align="center">
  <sub>Remote Peer Uplink Blue guardrail with <code>hero_stats.xlsx</code> Mova 4-row table diff aligned by <code>hero_id</code></sub>
</p>

| File Type | Lens | Highlights |
| :--- | :--- | :--- |
| **Spreadsheets** (`.xlsx`, `.csv`, `.tsv`) | **Table Diff Lens** | Streaming parser with Standard, **Mova 4-row**, and Vertical header detection; primary-key row alignment, moved-row badges (`↕`), `Changed Only`, `Table \| Raw`, and Cell Inspector. |
| **Images** (`.png`, `.jpg`, `.webp`, `.gif`, `.bmp`, `.svg`) | **Image Diff Lens** | Alpha checkerboard backdrop, **Fit / 100% / 200%**, **Side-by-Side**, live **Onion Skin** slider, and on-demand **Pixel Diff** heatmap. |
| **Code &amp; Config** | **Native Diff ↔ Semantic AST Lens** | Keeps full LSP, breakpoints, and editing in `vscode.diff`; click **Grove Semantic Diff** in the title bar for 18 Tree-sitter grammars, `Hide Fmt` / `Hide Cmt` noise filters, moved-block **Compare with original**, JSON/YAML/TOML key-path diffs, and an overview minimap. |
| **Git LFS** | **LFS Pointer Card** | Inspect OID, object size, and lock owner, with one-click **Pull Object**, **Lock**, and **Unlock**. |

## Zero-Setup Git &amp; Remote Auth

Open **Grove: Git &amp; Auth Settings** or **Grove: Remote Computers &amp; Access** from the Command Palette to manage:

- **Git Toolchain &amp; Credentials**: Auto-detected, bundled, system, or custom Git; global identity; OS keychain HTTPS credentials; and `ed25519` SSH key generation/testing.
- **Interactive AskPass**: Remote SSH passphrases and HTTPS prompts route through native VS Code password inputs — no plaintext secrets written to disk.
- **Part of the Grove Suite**: Shares `~/.config/grove/config.toml` and remote hosts with the [Grove Desktop App, Terminal TUI, CLI, and Mobile companion](https://github.com/SunneeYang/grove).

## Shortcuts &amp; Settings

| Shortcut / Entry | Action |
| :--- | :--- |
| `⌥⇧G` (`Alt+Shift+G`) | Open or focus **Grove Workbench** |
| `⌘K G` (`Ctrl+K G`) | QuickPick across repos, branches, worktrees, Git Flow, and commands |
| Title Bar → `Grove Semantic Diff` | Toggle AST / Moved-Block / Minimap lens on the active diff |
| `Grove: Remote Computers & Access` | Manage LAN Peer hosts, SSH servers, and local Peer sharing |
| `Grove: Git & Auth Settings` | Configure Git binary, identity, HTTPS keychain, and SSH keys |

| Setting | Default | Description |
| :--- | :--- | :--- |
| `grove.followActiveEditor` | `true` | Automatically follow the repository owning the active editor tab |
| `grove.binaryPath` | `""` | Optional custom path to the `grove` binary (defaults to bundled sidecar) |

## License

MIT — [github.com/SunneeYang/grove](https://github.com/SunneeYang/grove)
