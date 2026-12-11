# Grove for VS Code

Calm, high-density **multi-repo & Worktree control plane**, **rich Table/Image/Semantic AST diff engine**, **8-color Commit Graph**, and **Git Flow** workflow for VS Code, Cursor, Windsurf, and Antigravity — powered by Grove's zero-cgo pure-Go sidecar (`grove serve --stdio`).

## Highlights
- **Plan C (1 + 2 Seamless Three-Column Layout)**: Col 1 (`Workspaces & Worktrees`) lives natively in VS Code's Primary Sidebar with **Follow Active Editor**; the `Grove Workbench` tab owns Col 2 (`Repo Navigator` + `Flow ▾`) and Col 3 (`Main Stage`), eliminating double sidebars and navigation teleporting.
- **Rich & Semantic Diff Lenses**: Pure-Go XLSX/CSV/Mova 4-row table diff with Cell Inspector, Image diff (Side-by-Side / Onion-Skin / lazy Pixel Heatmap), native-first code diff with 1-click AST Moved-Block / `Fmt` / `Cmt` / JSON-YAML-TOML semantic lens, and LFS pointer cards.
- **Full Git Flow & Auth Integration**: `Flow ▾` menu & QuickPick commands (`Initialize / Start / Finish` Feature, Release, Hotfix), configurable Bundled/System/Custom Git toolchain, OS-keychain HTTPS credentials, SSH key management, and interactive native AskPass prompts.
