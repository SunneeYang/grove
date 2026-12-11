<p align="center">
  <img src="media/grove-icon.png" width="84" height="84" alt="Grove Icon" />
</p>

<h1 align="center">Grove for VS Code</h1>

<p align="center">
  <strong>Calm, high-density multi-host &amp; multi-repo Git control plane, rich spreadsheet/image/AST diffs, 8-color Commit Graph, and Git Flow — powered by Grove's pure-Go sidecar.</strong><br />
  Works seamlessly in VS Code, Cursor, Windsurf, and Antigravity.
</p>

<p align="center">
  <img src="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-dark.png" alt="Grove for VS Code — Commit Graph and Semantic AST Diff" width="100%" />
</p>

<p align="center">
  <sub>Seamless three-column workbench · <a href="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-dark.png">Dark (Commit Graph &amp; Semantic AST)</a> · <a href="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-light.png">Light (Local Changes &amp; Mova Table Diff)</a></sub>
</p>

---

## Seamless Three-Column Workbench

Grove coexists peacefully with VS Code's built-in Source Control — zero duplicate sidebars, zero teleporting trees:

- **Native Primary Sidebar (`Workspaces & Worktrees`)**: Scans 20+ local and remote repositories grouped by host and folder with `All / Dirty / WT / Health` filtering, **Host Scope** switching, **Group / Activity** sorting, **Pinned** repos, **Hide Repo / Dir** with a collapsible **Hidden** drawer, **Follow Active Editor** auto-sync, scoped `Fetch All` / `Pull All FF`, host actions (`Refresh`, `Fetch All on Host`, `Reconnect / Disconnect`, `Upgrade Remote Grove`, `Copy Remote Path`), and one-click **Open Worktree in New Window** or safe removal.
- **Singleton `Grove Workbench` Tab (`⌥⇧G` / `Alt+Shift+G`)**:
  - **Repo Navigator**: `[repo] [LFS] [Flow ▾]` sub-header, collapsible slash-delimited branch folders, drag-to-branch Merge/Rebase, Remotes, Tags, and Stashes.
  - **Main Stage**: `Local Changes` (Unstaged/Staged split + `50/72` Commit Composer), virtualized **8-color Commit Graph**, `A ↔ B` range compare, and a non-blocking Conflict Banner that opens VS Code's native Merge Editor.

## Multi-Host Remote Computers

Manage repositories across your local machine, **LAN Peer computers** (macOS / Windows via mTLS pairing with a 6-digit invite and multi-directory root subset scoping), and **Linux SSH servers** (auto-bootstrapped or reused `grove` agent with `inotify` watching and multi-directory remote roots) directly from the sidebar and **Grove: Remote Computers & Access**.

## Rich & Semantic Diff Lenses

| Medium | What Opens | Highlights |
| :--- | :--- | :--- |
| **Spreadsheets** (`.xlsx`, `.csv`, `.tsv`) | Grove Table Lens | Streaming pure-Go parser, Standard / **Mova 4-row** / Vertical detection, auto & composite primary keys, moved-row markers (`↕`), `Changed Only`, `Table \| Raw`, and Cell Inspector. |
| **Images** (`.png`, `.jpg`, `.webp`, `.gif`, `.bmp`, `.svg`) | Grove Image Lens | Checkerboard alpha backdrop, **Fit / 100% / 200%**, **Side-by-Side**, live **Onion Skin** slider, and lazy pure-Go **Pixel Diff** heatmap streamed via local Webview URIs. |
| **Code & Config** | Native `vscode.diff` ↔ **1-Click Semantic Lens** | Keeps full LSP, breakpoints, and inline editing by default; click **Grove Semantic Diff** in the title bar for 18 MIT Tree-sitter grammars, `Hide Fmt` / `Hide Cmt`, Moved-Block **Compare with original**, JSON/YAML/TOML key-path diff, and a `10px` overview minimap. |
| **Git LFS Pointers** | LFS Pointer Card | Displays OID, object size, lock owner, and one-click **Pull Object** / **Lock** / **Unlock**. |

## Git Flow, Git Toolchain & Auth

- **Git Flow (`Flow ▾` & QuickPick)**: Initialize/Configure `.git/config` prefixes, `Start Feature / Release / Hotfix` (with dirty-tree auto-stash prompt), and `Finish` with merge summary, branch cleanup, and tag options.
- **Zero-Setup Auth (`Grove: Git & Auth Settings`)**: Switch between `auto / bundled / system / custom` Git, manage global identity, store HTTPS credentials directly in your OS keychain, generate/test `ed25519` SSH keys, and answer interactive remote prompts via native VS Code password inputs (`AskPass` IPC — zero plaintext secrets on disk).

## Shortcuts & Settings

| Shortcut | Command |
| :--- | :--- |
| `⌥⇧G` (`Alt+Shift+G`) | Open / focus **Grove Workbench** |
| `⌘K G` (`Ctrl+K G`) | QuickPick: switch repo, branch, linked worktree, Git Flow, or command |

| Setting | Default | Description |
| :--- | :--- | :--- |
| `grove.followActiveEditor` | `true` | Automatically follow the repository owning the active editor tab |
| `grove.binaryPath` | `""` | Optional explicit path to `grove` binary (defaults to bundled platform sidecar) |

## License

MIT — [github.com/SunneeYang/grove](https://github.com/SunneeYang/grove)
