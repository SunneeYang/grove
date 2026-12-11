<p align="center">
  <img src="media/grove-icon.png" width="84" height="84" alt="Grove Icon" />
</p>

<h1 align="center">Grove for VS Code</h1>

<p align="center">
  <strong>Calm, high-density multi-repo &amp; worktree control plane, rich spreadsheet/image/AST diffs, 8-color Commit Graph, and Git Flow — powered by Grove's pure-Go sidecar.</strong><br />
  Works seamlessly in VS Code, Cursor, Windsurf, and Antigravity.
</p>

<p align="center">
  <img src="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-dark.png" alt="Grove for VS Code — Plan C 1+2 Commit Graph and Semantic AST Diff" width="100%" />
</p>

<p align="center">
  <sub>Plan C (1 + 2) seamless three-column workbench · <a href="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-dark.png">Dark (Commit Graph &amp; Semantic AST)</a> · <a href="https://raw.githubusercontent.com/SunneeYang/grove/main/docs/images/vscode-light.png">Light (Local Changes &amp; Mova Table Diff)</a></sub>
</p>

---

## Plan C (1 + 2) Seamless Three-Column Layout

Grove coexists peacefully with VS Code's built-in Source Control — zero duplicate sidebars, zero teleporting trees:

- **Col 1 · Native Primary Sidebar (`Workspaces & Worktrees`)**: Scans 20+ repositories grouped by folder with `All / Dirty / WT / Health` filtering, **Follow Active Editor** auto-sync, cancellable `Fetch All` / `Pull All FF`, and one-click **Open Worktree in New Window** or safe removal.
- **Col 2 + Col 3 · Singleton `Grove Workbench` Tab (`⌥⇧G` / `Alt+Shift+G`)**:
  - **Col 2 (`Repo Navigator`)**: `[repo] [LFS] [Flow ▾]` sub-header, collapsible slash-delimited branch folders, drag-to-branch Merge/Rebase, Remotes, Tags, and Stashes.
  - **Col 3 (`Main Stage`)**: `Local Changes` (Unstaged/Staged split + `50/72` Commit Composer), virtualized **8-color Commit Graph**, `A ↔ B` range compare, and a non-blocking Conflict Banner that opens VS Code's native Merge Editor.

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
