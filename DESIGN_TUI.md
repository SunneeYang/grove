# Grove TUI — Complete UE/UX & Visual Redesign Blueprint (`cmd/grove`)

> **Single Source of Truth for `cmd/grove` (Bubble Tea v1.3.11 + Lipgloss v1.1.1)**
> Sections 1–7 capture the foundational V10 3-column keyboard cockpit; **Section 8 is the authoritative current spec for Grove TUI (Shipped)**, aligning `cmd/grove` 1:1 with the GUI *"Quiet Precision"* + Uplink Blue visual system, 6-tab Settings IA, scrollable Host Switcher Picker (`@`), pure-Go rich/semantic/table/image diff engine, cross-repo/worktree/branch Command Palette, collapsible branch folders, in-diff search & hunk discard, full mouse + minimap drag support, First-Launch Onboarding, dynamic `Open In`, Fork-style `Local Changes`, optional matching remote branch deletion, macOS `kqueue` live refresh, and parallel repo/diff/thumbnail caching.
> **Zero Core Rewrites**: Every workflow wires directly onto existing pure-Go services in `internal/core/{workspace,worktree,branch,diff,history,stash,gitflow,lfs,health,highlight}`.

---

## 1. Diagnosis & Terminal UX Philosophy

### 1.1 Why V1 `cmd/grove` Feels Dated & Disconnected from V9 GUI

| V1 Limitation (`cmd/grove/*.go`) | User-Facing Impact | V10 Redesign Fix |
| :--- | :--- | :--- |
| **Unframed horizontal rules (`─`) & raw vertical bar (`│`)** | Flat terminal script aesthetic; weak spatial separation and subtle focus state (`▸` text only). | **Lipgloss Rounded-Border Framed Panes (`╭─ [N] Title ─╮`)** with unmistakable Pine-Teal active focus rings and muted inactive borders. |
| **2-Pane Split (`Repos \| Diff`) with `Enter` launching `lazygit`** | Forces users out of Grove for everyday commits, branches, history, stashes, and merges. | **3-Column Keyboard Cockpit**: `Workspaces` + `Repo Refs` + `Main Stage` (`All Commits`, `Local Changes`, `Compare`, `Stash Preview`). `lazygit` remains 1 keypress away on `E`. |
| **Zero Commit Graph, Branches, Tags, Stashes, Pull/Push, Flow, or LFS** | 8 of 10 `internal/core` services are completely unused in `cmd/grove`. | Wire every existing `internal/core/*` service directly into keyboard-first panes and compact rounded dialogs. |
| **`0–9` Group Keys collide with `1/2/3` Pane Jumps** | Users cannot jump directly between panes; switching groups eats the prime number row. | Reserve **`1` / `2` / `3`** for instant pane focus; move group filter cycling to **`g`** (`0` resets to `All`). |
| **`r` rescans all repos; `R` refreshes one repo** | Inverted from muscle memory — refreshing one repo takes Shift, while accidentally hitting `r` triggers a full 24-repo scan. | **`r`** refreshes active repo (`<50ms`); **`R`** rescans entire workspace. |
| **Single-mode diff, no hunk staging, no Amend, no Compare, no Conflict UI** | Reviewing AI-agent patches or resolving merge/rebase stops feels crippled compared to GUI and `lazygit`. | Add **Unified / Side-by-Side (`V`)**, **Hunk Stage/Unstage (`Space` in Diff)**, **Commit Amend (`Tab`)**, **`v` Visual Compare `A ↔ B`**, **LFS Pointer Card**, and **Conflict Banner**. |

### 1.2 Core Mental Model: "Two-Level Keyboard Cockpit"

Grove TUI bridges **Multi-Repo Fleet Triage** (20+ repos, concurrent Orca worktrees, health warnings, batch fetch/pull) and **Single-Repo Deep Work** (Fork/Lazygit-caliber commit graph, branch/tag/stash ops, diff review, hunk staging, Git Flow, Git LFS) without ever touching the mouse:

1. **Level 1 — Fleet Scope (Pane 1 · Workspaces)**: Triage across groups, repos, and linked worktrees (`d` dirty, `W` multi-WT, `g` group, `/` search, `B` batch fetch/pull, `w` worktrees). Press `Enter` on any repo or worktree to lock it as the active target and jump straight into Pane 3.
2. **Level 2 — Repository Scope (Pane 2 · Repo Refs + Pane 3 · Main Stage)**:
   - Opening a repo defaults Pane 3 to **`All Commits`** (scoped to `--branches --remotes --tags HEAD` with `--decorate-refs` filtering hidden agent refs like `refs/orca/*`, showing the 8-color Unicode commit graph + bottom commit inspector), matching GUI V13–V23.
   - Switching to **`Local Changes`** or a **`Stash`** in Pane 2 flips Pane 3 to a dedicated full-height canvas (`Local Changes` or `Stash Preview`) — zero redundant top mode tabs.
   - Pressing **`v`** on any two commits or refs activates **Compare Mode (`A ↔ B`)** right inside the bottom inspector.

### 1.3 Responsive 3-Tier Terminal Breakpoints

Grove adapts cleanly at every terminal size from **`80×24`** SSH/tmux panes to **`160×48`** ultrawide Ghostty windows. Total vertical chrome is strictly **2 rows** (`1` Top Status Strip + `1` Bottom Action Bar), giving **`height - 2`** rows to the framed panes.

| Breakpoint | Layout Mode | Geometry & Pane Visibility | Sub-Pane Behavior in Pane 3 |
| :--- | :--- | :--- | :--- |
| **Wide** (`width >= 132 cols`, e.g. `140×38`, `160×48`) | **3-Column Framed Cockpit** | • **Pane 1 (Workspaces)**: `clamp(width*22/100, 28, 34)` cols (toggle `[`)<br>• **Pane 2 (Repo Refs)**: `clamp(width*18/100, 24, 28)` cols (toggle `]`)<br>• **Pane 3 (Main Stage)**: fluid remainder (`>= 74` cols)<br>• Zero gaps or `1-col` join (`lipgloss.JoinHorizontal`), each pane owns its own rounded border. | • `All Commits`: Top Graph (`52%` inner height) + Bottom Inspector (`48%`: `[Files 34% \| Diff 66%]` when `stageInnerW >= 78`, else stacked).<br>• `Local Changes` / `Stash`: `[Files 34% \| Diff 66%]` side-by-side (`Files` clamped `24..38` cols). |
| **Medium** (`96 <= width <= 131 cols`, e.g. `120×36`) | **2-Column Adaptive Split** | • **Left Rail (`clamp(width*27/100, 26, 32)` cols)**: displays **whichever of Pane 1 or Pane 2 was last active**; border title shows compact tab cue `╭─ [1] Repos │ [2] Refs ─╮` (active tab highlighted). Toggle rail via `[` / `]`.<br>• **Pane 3 (Main Stage)**: fluid remainder (`>= 64` cols). | • `All Commits`: Top Graph (`54%`) + Bottom Inspector (`46%`, stacked `Files (4–6 rows)` above `Diff` when `stageInnerW < 78`, else split).<br>• `Local Changes` / `Stash`: Split when `stageInnerW >= 78`, stacked when `< 78`. |
| **Narrow** (`width < 96 cols`, incl. `80×24`) | **Single-Focus Full-Width Stack** | • Renders **one full-width framed pane** (`width` cols × `height - 2` rows).<br>• Top pane border embeds interactive breadcrumb: `╭─ [1] Repos › [2] Refs › ★[3] Stage ──╮`.<br>• `1`/`2`/`3`, `h`/`l`, `Tab`/`Shift+Tab` swap active pane instantaneously with zero clipped borders. | • `All Commits`: Top Graph (`max(6, innerH*58/100)` rows) + compact Bottom Inspector (`Files` or `Diff` switched via `Tab`; `z` zooms any sub-pane full-height).<br>• `Local Changes`: Stacked `Files (4–5 rows)` above `Diff` (`z` zooms Diff full-height). |

> **Full-Screen Zoom (`z`)**: Works at all 3 breakpoints. Pressing `z` while focused on Pane 1, Pane 2, or any sub-pane inside Pane 3 (Graph, Files, or Diff) expands that exact pane/sub-pane to `100%` width × `(height - 2)` height and stamps a **`[ZOOM]`** badge in its top-right border. Pressing `z` again (or `Esc`) restores the layout.

---

## 2. Visual Design System (Lipgloss Craft & TrueColor Palette)

### 2.1 Harmonized Adaptive Palette (`cmd/grove/styles.go`)

Every color uses `lipgloss.AdaptiveColor{Light, Dark}` matching `DESIGN_VISUAL.md` §3, §6.1, §8.2, and §10.4. Lipgloss automatically degrades TrueColor to ANSI-256/ANSI-16 and honors `NO_COLOR`.

#### Core Chrome, Focus & Semantic Tokens

| Token | Light Hex | Dark Hex | ANSI-256 (L/D) | Role |
| :--- | :--- | :--- | :---: | :--- |
| `tuiAccent` | `#0F766E` | `#2EC4B6` | `30 / 43` | **Active pane rounded border**, active `[N]` badge, `▌` selection bar, active tab, brand `◆`, Compare `[A]` |
| `tuiBorderSubtle` | `#D4D4D8` | `#32353C` | `252 / 237` | **Inactive pane rounded border**, internal dividers, footer separators |
| `tuiTextPrimary` | `#18191B` | `#ECEEF2` | `234 / 255` | Repo names, filenames, commit subjects, active titles, keycaps |
| `tuiTextSecondary` | `#4E525A` | `#A6ACB8` | `240 / 248` | Branch names, authors, section headers, inactive titles |
| `tuiTextMuted` | `#7A808A` | `#6E7480` | `244 / 242` | Line numbers, dates, graft rails, dim selection bar, footer descriptions |
| `tuiSelectedBg` | `#E6F4F2` | `#1E2E2E` | `194 / 23` | Active pane selected row full-width wash |
| `tuiSelectedBgDim` | `#F1F1EE` | `#22252A` | `255 / 235` | Inactive pane selected row subtle wash (keeps context visible without competing for focus) |
| `tuiSurfaceBar` | `#F3F5F7` | `#1C2026` | `254 / 234` | Top status strip wash (optional subtle), diff hunk header `@@`, active file strip |
| `tuiAdded` / `tuiAddedBg` | `#1A7F37` / `#EAF7EE` | `#3FB950` / `#17291E` | `28 / 77` | `+` diff lines, `A` status, `S` staged count, LFS downloaded `●` |
| `tuiRemoved` / `tuiRemovedBg` | `#CF222E` / `#FDEEEF` | `#F85149` / `#2D181B` | `160 / 203` | `-` diff lines, `D` status, destructive dialog borders & warnings |
| `tuiModified` | `#B45309` | `#E3A02B` | `136 / 178` | `M` status, `U` unstaged count, dirty dot, detached `@sha` |
| `tuiUntracked` | `#6B7280` | `#8B949E` | `242 / 245` | `?` untracked status & counter |
| `tuiRenamed` / `tuiWorktree` | `#6D28D9` | `#C4B5FD` | `92 / 183` | `R` renamed status, `2wt` badge, Compare `[B]` accent |
| `tuiAhead` / `tuiBehind` | `#0F766E` / `#C2410C` | `#38BDF8` / `#FB923C` | `39 / 208` | `↑N` ahead / `↓M` behind upstream counters |
| `tuiHealthOK` / `Warn` / `Err` | `#16A34A` / `#D97706` / `#DC2626` | `#34D399` / `#FBBF24` / `#F87171` | `42 / 214 / 203` | Health dots `●` / `▲` / `✕`, Conflict banner (`Warn` fg on `#FFFBEB` / `#33240D` bg) |
| `tuiTagFg` / `tuiTagBg` | `#4338CA` / `#E0E7FF` | `#A5B4FC` / `#252746` | `62 / 147` | Dedicated Cool Slate/Indigo tag badges (decoupled from commit lanes) |
| `tuiCompareBg` | `#E6F4F2` | `#1B2D30` | `194 / 23` | Dual-selection row tint for both `[A]` and `[B]` in Compare Mode |
| `tuiCompareBFg` / `Bg` | `#6D28D9` / `#EDE9FE` | `#C4B5FD` / `#2B2142` | `92 / 183` | Compare target `[B]` badge & left marker |
| `tuiConflictFg` / `Bg` | `#92400E` / `#FEF3C7` | `#FCD34D` / `#38260E` | `130 / 221` | High-visibility inline Merge/Rebase/Cherry-Pick/Revert conflict banner |

*(Chroma syntax token colors remain identical to `cmd/grove/styles.go:38-47` / `DESIGN_VISUAL.md` §3.3.)*

#### 8-Color Unicode Commit Graph Lane Palette (Exact Match to `DESIGN_VISUAL.md` §8.2)

Each lane index `c = color % 8` maps to a `LaneStyle` struct `{Rail, PillFg, PillBg, ActiveFg, ActiveBg}`:

| Idx | Hue / Role | Rail & Node (Light / Dark) | Pill Text (L / D) | Pill Bg (L / D) | Current Branch `✓` Text / Bg (Dark) | Current Branch `✓` Text / Bg (Light) | ANSI-256 |
| :-: | :--- | :--- | :--- | :--- | :--- | :--- | :-: |
| `0` | **Amber / Gold** | `#C27803` / `#E5A033` | `#8A4F00` / `#F6C667` | `#FEF3C7` / `#332612` | `#FFF3D6` / `#4D3510` | `#5C3400` / `#FDE68A` | `179` |
| `1` | **Warm Sand** | `#C25E00` / `#D88A4B` | `#9A4300` / `#F0B27A` | `#FFEDD5` / `#2F2116` | `#FFEAD6` / `#472D16` | `#662B00` / `#FED7AA` | `173` |
| `2` | **Crimson Red** | `#DC2626` / `#E5534B` | `#B91C1C` / `#FF8A82` | `#FEE2E2` / `#331818` | `#FFE4E2` / `#4D1D1B` | `#7F1D1D` / `#FECACA` | `167` |
| `3` | **Emerald Green** | `#15803D` / `#3FB950` | `#166534` / `#74E082` | `#DCFCE7` / `#162C1B` | `#DCFCE7` / `#1C3D23` | `#14532D` / `#BBF7D0` | `77` |
| `4` | **Sky Blue** | `#0284C7` / `#3B9EFF` | `#0369A1` / `#7CC4FF` | `#E0F2FE` / `#152638` | `#E0F2FE` / `#1B3857` | `#0C4A6E` / `#BAE6FD` | `75` |
| `5` | **Rose / Magenta** | `#DB2777` / `#E05D97` | `#9D174D` / `#F792BE` | `#FCE7F3` / `#321926` | `#FCE7F3` / `#4A1F36` | `#701A43` / `#FBCFE8` | `175` |
| `6` | **Violet Purple** | `#7C3AED` / `#A371F7` | `#6D28D9` / `#C7A6FF` | `#F3E8FF` / `#261C38` | `#F3E8FF` / `#382657` | `#4C1D95` / `#DDD6FE` | `141` |
| `7` | **Cyan / Teal** | `#0F766E` / `#2EC4B6` | `#115E59` / `#6DE3D7` | `#CCFBF1` / `#132B29` | `#CCFBF1` / `#183F3C` | `#134E4A` / `#99F6E4` | `43` |

### 2.2 Pure-Unicode Glyph System (Zero Nerd Font, Strict 1-Cell Width)

Every glyph is chosen from standard BMP blocks with unambiguous **1-column display width** across Terminal.app, iTerm2, Ghostty, WezTerm, Alacritty, and tmux (no emoji tofu, no ambiguous-width icons):

| Purpose | Glyph(s) | Notes |
| :--- | :--- | :--- |
| **Brand & Modes** | `◆` Grove · `★` Active Breadcrumb · `◈` Notice / Binary / LFS | Clean geometric anchors |
| **Pane Borders** | `╭` `╮` `╰` `╯` `─` `│` `├` `┤` `┬` `┴` | `lipgloss.RoundedBorder()` with embedded top titles |
| **Commit Graph** | `●` Commit · `○` Merge · `◎` HEAD · `│` `─` `╭` `╮` `╰` `╯` `├` `┤` `┼` | Pure box-drawing + geometric circles |
| **Ref Badges** | `✓` Current branch · `◇` Tag · `≡` Local Changes · `▫` Stash | Symbolic `*/HEAD` stripped before render |
| **Tree & Rails** | `▾` Open · `▸` Closed · `├─` Branch · `└─` Last · `▌` Select bar | Exact parity with Grove GUI Graft Rail |
| **Telemetry** | `●` OK / Downloaded · `○` LFS Pointer · `▲` Warn · `✕` Error · `↑` `↓` · `↔` Compare | Tabular right-aligned |

### 2.3 Embedded Border-Top Panel Titles & Focus Hierarchy

Each pane renders via a single shared frame primitive `renderPaneFrame(titleLeft, titleRight string, lines []string, w, h int, focused bool) string`:

- **Border Color**: `tuiAccent` when `focused == true`, else `tuiBorderSubtle`.
- **Top Border Construction** (`w >= 6`):
  - `╭─` + `titleLeft` + `─…─` (filled with `─` in border color) + optional `titleRight` + `─╮`.
  - Example (focused): `╭─ [3] All Commits · 200+ ─────────────────────────── [By Date] Topo ─╮`
  - Example (unfocused): `╭─ [1] Workspaces (25 · 3 dirty) ───────╮`
  - Example (Pane 2 with repo capabilities): `╭─ [2] Refs ─── Flow · LFS ○3 ─╮`
  - If `titleLeft` + `titleRight` exceed `w - 5`, drop `titleRight` first, then ANSI-truncate `titleLeft` with `…`.
- **Body Rows (`h - 2` lines)**: Each line is padded/truncated via `fitStyled(..., w-2, ...)` and wrapped with left/right `│` in the pane's border color.
- **Bottom Border**: `╰` + `strings.Repeat("─", w-2)` + `╯` (optional subtle scroll counter right-aligned, e.g. `╰──────────────── 12/200 ─╯` in `TextMuted`).
- **Focus Hierarchy Summary**:
  1. **Active Pane**: Pine-Teal rounded border + bold Pine-Teal `[N]` + bold `TextPrimary` title + bright Pine-Teal `▌` + `tuiSelectedBg` full-row wash.
  2. **Inactive Pane**: Muted border + muted `[N]` + `TextSecondary` title + dim `TextMuted` `▌` + `tuiSelectedBgDim` subtle wash.
  3. **Active Sub-Pane inside Pane 3**: Internal separator (`─` or `│`) turns Pine-Teal where it borders the active sub-pane, and the sub-pane header receives `▸` in `tuiAccent`.

### 2.4 8-Color Unicode Commit Graph Rendering Spec

Consumes `model.CommitGraphRow` directly from `history.BuildGraph(commits, headSHA)` — zero extra Git commands:

- **Cell Width**: `2` terminal columns per lane (`col = lane * 2`):
  - Even cell `2*l`: vertical rail (`│`) or commit node (`●` / `○` / `◎`) or corner (`╭`/`╰`/`╮`/`╯`/`├`/`┤`).
  - Odd cell `2*l + 1`: horizontal bridge (`─`) when an edge crosses between lanes, else space `" "`.
- **Width Cap**: `graphCols = min(max(4, maxLanes*2), max(8, stageInnerW*28/100))`. If a commit's lane exceeds `graphCols/2`, render a subtle `…` indicator in the last cell so subjects and badges never collapse.
- **Row Composition** (single line per commit, `O(visibleRows)`):
  1. **Select / Compare Marker (`2 cols`)**: `▌ ` (`tuiAccent` if selected / `[A]`, `tuiCompareBFg` if `[B]`, dim if unfocused).
  2. **Compare Tag (only while Compare Mode active, `3 cols`)**: `[A]` (`tuiAccent` on `tuiSelectedBg`) or `[B]` (`tuiCompareBFg` on `tuiCompareBBg`) or `"   "`.
  3. **Graph Cells (`graphCols`)**: painted cell-by-cell using `LaneStyle[edge.Color % 8].Rail` (with `rowBg` applied to every cell so selection highlight is seamless across the graph!).
  4. **Per-Lane Ref Badges** (filter out symbolic `*/HEAD` first; cap at `3` inline badges + `+N` muted counter):
     - `HEAD -> <name>` → `✓ <name>` in `Lane[c].ActiveFg` / `ActiveBg` (Bold).
     - Detached `HEAD` → `◎ HEAD` in `Lane[c].ActiveFg` / `ActiveBg` (Bold).
     - Local branch → `<name>` in `Lane[c].PillFg` / `PillBg`.
     - Remote branch → `<remote>/<name>` in `Lane[c].PillFg` / `PillBg` (adopts commit's lane hue, matching Fork).
     - Tag (`tag: v1.2`) → `◇ v1.2` in `tuiTagFg` / `tuiTagBg`.
  5. **Subject** (`TextPrimary`, fluid fill, ellipsized cleanly).
  6. **Right-Aligned Tabular Columns** (progressively collapsed by `stageInnerW`):
     - `stageInnerW >= 96`: `Author (12 cols)` + `ShortSHA (7 cols)` + `RelTime (7 cols)` (`2h ago`, `Dec 7`).
     - `72 <= stageInnerW < 96`: `ShortSHA (7 cols)` + `RelTime (7 cols)` (hide `Author`).
     - `stageInnerW < 72`: `ShortSHA (7 cols)` only (hide `Author` and `RelTime`).

### 2.5 Top Status Strip & Bottom Contextual Action Bar

#### Top Status Strip (Strictly 1 Line, Never Wraps)
```text
 ◆ grove  pineapple / client › dev [wt]  ↑2 ↓1  Flow  LFS ○3  ▲ Warn        [All Commits]
```
- **Left**: `◆ grove` (Bold `tuiAccent`) + active target breadcrumb `group / repo › branch` (appends `[wt]` in `tuiWorktree` when inspecting a linked worktree, or `@a1b2c3d` in `tuiModified` when detached). On `< 96 cols`, drops `group /` to keep `repo › branch` legible.
- **Middle-Left Status Pills** (rendered **only** when active/non-zero — zero idle clutter):
  - `↑N ↓M` (`tuiAhead` / `tuiBehind`)
  - `Flow` (`tuiAccent` muted pill, only when `GitFlow.Initialized`)
  - `LFS ○N` (`tuiHealthWarn` when `PointerCount > 0`, or muted `LFS` when enabled & `0` pointers; omitted when `!LFSStatus.Enabled`)
  - `▲ Warn` / `✕ Err` (alert-only; omitted when `HealthOK` / `HealthUnknown`)
  - **Conflict Override**: When `OperationState.InProgress`, replaces status pills with bold amber pill **`▲ CONFLICT: MERGE (3)`** (or `REBASE 2/5` / `CHERRY-PICK` / `REVERT`).
- **Right**: Transient busy/notice status (`⠋ Fetching 3/8…` or toast notice `"Committed a1b2c3d"`) OR current Main Stage pill (`All Commits` / `Local Changes` / `Compare A↔B` / `Stash`).

#### Bottom Contextual Action Bar (Strictly 1 Line, `fitHints` Priority)
Uses existing whole-hint `fitHints` (never splits a hint mid-word) and right-anchors `? help · q quit`. Changes dynamically by focused pane/sub-mode:

| Active Focus / State | Primary Left Hints (Priority Order) | Right Anchor |
| :--- | :--- | :--- |
| **Pane 1 · Workspaces** | `j/k move · Enter open · Space expand · w worktrees · d dirty · g group · B batch · / search` | `? help · q quit` |
| **Pane 2 · Repo Refs** | `j/k move · Enter checkout · J jump · m merge · b rebase · n branch · t tag · v compare · D del` | `? help · q quit` |
| **Pane 3 · Commit Graph** | `j/k move · Tab files · Enter checkout · v compare · s sort · C pick · V revert · X reset · z zoom` | `? help · q quit` |
| **Pane 3 · Compare Active** | `j/k move · Tab files · X swap A↔B · Esc clear compare · z zoom` | `? help · q quit` |
| **Pane 3 · Local Changes (Files)** | `j/k move · Space stage · a all · u unstage · c commit · x discard · s stash · h hist · Tab diff` | `? help · q quit` |
| **Pane 3 · Local Changes (Diff)** | `j/k scroll · {/} hunk · Space stage hunk · V split · c commit · z zoom · Tab files` | `? help · q quit` |
| **Pane 3 · Stash Preview** | `j/k move · Tab diff · a apply · p pop · x drop · V split · Esc back` | `? help · q quit` |
| **Conflict Active (any pane)** | `C continue · A abort · E lazygit · f Fork · Tab inspect` | `? help · q quit` |
| **Inline Search Active (`/`)** | `/[scope] <query>█` (left) | `Enter apply · Esc clear` |

---

## 3. Complete Keyboard-First UE/UX & Action Map

> **Conflict-Free Invariants**:
> 1. `1`/`2`/`3` always jump directly to Panes 1/2/3; `g` cycles Repo Group (`0` resets to `All`), so `g` never waits for a `gg` chord (use `<` / `>` or `Home` / `End` for top/bottom).
> 2. `L` is **always** Git LFS Manager (forcing a collapsed large diff uses `Enter` on the collapsed diff card, resolving the V1 `L` collision).
> 3. `H` is **always** Repository Health & Maintenance (horizontal diff scroll uses `,`/`.` or `←`/`→`).
> 4. When a modal or `/` search input is open, all typing keys go exclusively to the input; `Esc` closes/cancels; `Ctrl+C` always quits.

### 3.1 Global Keys (Available Everywhere Outside Text Inputs / Modals)

| Key | Action | Core Service Call / Effect |
| :--- | :--- | :--- |
| `1` / `2` / `3` | Jump focus directly to **Pane 1 (Workspaces)** / **Pane 2 (Repo Refs)** / **Pane 3 (Main Stage)** | Auto-reveals target pane on Medium/Narrow layouts |
| `h` / `l` (`←` / `→`) | Move focus left / right across panes (`1 ↔ 2 ↔ 3`; inside Pane 3 side-by-side split, steps `Files ↔ Diff` before leaving Pane 3) | Zero-latency focus ring shift |
| `Tab` / `Shift+Tab` | Cycle focus ring forward / backward (`Pane 1 → Pane 2 → Pane 3 Primary → Pane 3 Inspector/Diff`) | Skips collapsed panes |
| `[` / `]` | Collapse / expand **Pane 1 (Workspaces)** / **Pane 2 (Repo Refs)** | Mirrors GUI `⌘1` / `⌘2` |
| `z` | Zoom / unzoom active pane (or active sub-pane inside Pane 3) full-screen | Toggles `[ZOOM]` badge |
| `g` / `0` | Cycle active Repo Group filter (`All → group1 → …`) / Reset group filter to `All` | Preserves `grove [group]` CLI initial group |
| `/` | Open contextual search bar (Repos in Pane 1, Refs in Pane 2, Commits in All Commits, Files in Local Changes) | `Esc` clears query & closes bar |
| `r` | Refresh active repository (status, worktrees, branches, tags, stashes, commits, LFS status, Git Flow config, operation state) | `workspace.RefreshRepo` + active repo reload |
| `R` | Rescan all repositories across workspace roots | `workspace.ScanAll` |
| `F` | Fetch active repository (`--prune`) | `workspace.BatchFetch([]string{repoPath})` |
| `P` | Open **Pull Strategy Picker** (`FF-Only` / `Rebase` / `Merge` / `Fast-Forward`) | `branch.Pull` / `branch.FastForward` |
| `p` | Push active branch (auto `-u origin <branch>` if no upstream). *(In Stash Preview, `p` is Pop Stash.)* | `diff.Push` |
| `S` | Open **Save Stash** dialog (whole working tree, message + `-u` untracked toggle) | `stash.Save` |
| `H` | Open **Repository Health & Maintenance** sheet | `health.CheckRepo` / `health.RunMaintenance` |
| `L` | Open **Git LFS Manager** sheet | `lfs.*` |
| `G` | Open **Git Flow** menu / sheet (`Init` / `Start` / `Finish`) | `gitflow.*` |
| `E` | Launch `lazygit` in active repo/worktree via `tea.ExecProcess` (auto-refreshes repo on return) | Preserves V1 handoff workflow |
| `o` / `f` / `O` | Open active repo/worktree in configured **Editor** / **Git GUI** / **Open MR/PR in Browser** | `workspace.OpenExternal` / `diff.BuildMRURL` |
| `?` | Open grouped **Keyboard Shortcuts** overlay | Dismiss with `?` or `Esc` |
| `q` / `Ctrl+C` | Quit Grove TUI cleanly | Cancels background contexts |

### 3.2 Pane 1 — Workspace & Worktree Tree

| Key | Action | Behavior & Notes |
| :--- | :--- | :--- |
| `j` / `k` (`↑` / `↓`), `<` / `>` | Move selection down / up / top / bottom | Moves across group headers, repos, and expanded worktrees |
| `Space` | Expand / collapse Group header OR Repo's Worktree Graft Rail (`├─` / `└─`) | Shows `main`, `● dirty`, `merged`, `prunable`, `locked` badges |
| `Enter` | Activate selected Repo or linked Worktree & focus **Pane 3 (`All Commits`)** | Cancels prior repo loads; switches context in `<50ms` cached |
| `w` | Open **Worktree Manager** modal (List, Create, Jump, Safe Remove) | `worktree.List` / `Create` / `SafeRemove` |
| `d` | Toggle **Dirty-Only** filter (`staged + unstaged + untracked + ahead + behind > 0`) | Shows `[Dirty]` pill in Pane 1 title |
| `W` | Toggle **Multi-Worktree** filter (`WorktreeCount > 1`) | Shows `[WT]` pill in Pane 1 title |
| `B` | Open **Batch Action Picker** for active group/visible repos: `Fetch All (--prune)` or `Pull All (--ff-only)` | `workspace.BatchFetch` / `workspace.BatchPullFF` with live progress in Top Strip |

### 3.3 Pane 2 — Active Repo Inspector Rail (Fork Navigator)

Stacked single-list layout (no separate sub-tabs to hunt):
- Top 2 mode rows: **`≡ Local Changes (N)`** and **`● All Commits`**
- Collapsible sections (with tabular counts): **`Branches`**, **`Remotes`** *(symbolic `*/HEAD` filtered out)*, **`Tags`** *(initially 50 with `Show all N tags…` row)*, **`Stashes`**

| Key | Context | Action |
| :--- | :--- | :--- |
| `j` / `k`, `Space` | Any row | Move cursor; `Space` toggles section collapse (`Branches`/`Remotes`/`Tags`/`Stashes`/`origin`) |
| `Enter` | `Local Changes` / `All Commits` | Switch Pane 3 to that canvas & focus Pane 3 |
| `Enter` | Local or Remote **Branch** | **Checkout**: clean → `branch.Switch` (tracks remote automatically); held by another worktree → **`Jump to Worktree`** dialog; dirty tree → **`Stash & Switch`** dialog (`branch.StashAndSwitch`) |
| `J` | Branch / Remote / Tag | **Jump to Ref in Commit Graph** without checking out: resolves tip SHA (`branch.ResolveRefSHA` if needed), switches Pane 3 to `All Commits`, centers & highlights that commit |
| `Enter` | **Tag** | Open **`Checkout Tag (Detached HEAD)`** confirm dialog (`Enter` checkout / `n` New Branch Here) |
| `Enter` | **Stash** | Open dedicated **`Stash Preview`** canvas in Pane 3 & focus Pane 3 |
| `m` | Branch / Remote | **Merge** selected branch into current branch (confirm with `[ ] --no-ff` toggle → `branch.Merge`) |
| `b` | Branch / Remote | **Rebase** current branch onto selected branch (confirm → `branch.Rebase`) |
| `M` | Branch / Remote | **Fast-Forward** current branch to selected branch (`branch.FastForward`) |
| `n` | Branch / Tag / Section | **New Branch** from selected ref (or `HEAD`) → `Quick Input` modal (`branch.CreateBranch`) |
| `t` | Branch / Tag / Section | **Create Tag** on selected ref (or `HEAD`) → `Create Tag` modal (`branch.CreateTag`) |
| `e` | Local Branch | **Rename** local branch (`branch.RenameBranch`) |
| `D` | Local Branch / Tag / Stash | **Delete Branch** (`-d`, escalating to `-D` confirm if `ErrBranchNotMerged`) / **Delete Tag** (local + optional remote) / **Drop Stash** (confirm) |
| `u` / `U` | Tag / Tags section | **Push selected Tag** (`branch.PushTag`) / **Push All Tags** (`branch.PushAllTags`) |
| `v` | Branch / Remote / Tag | Mark ref as Compare Anchor **`[A]`**; press `v` on a second ref (or commit in Pane 3) to compare **`A ↔ B`** |

### 3.4 Pane 3 — Main Stage

#### Mode A: `All Commits` (Default on Repo Open)
Layout: Top = **8-Color Commit Graph** (`--branches --remotes --tags HEAD`, filtering hidden agent refs), Bottom = **Commit Inspector** (`Changes` [default: Files + Diff] | `Commit` full metadata) OR **Compare Inspector** (while Compare Mode is active). Note: when built via `make build` / `make test`, TUI inherits the shared `internal/core/highlight` 18-language MIT `gotreesitter` full-document highlighter (with automatic Chroma fallback) and dynamic `[external]` launcher config from V22–V23.

| Sub-Pane | Key | Action |
| :--- | :--- | :--- |
| **Any (All Commits)** | `Tab` / `Shift+Tab` | Cycle sub-focus: `Graph → Files → Diff` (and back to Pane 1/2 via `1`/`2` or `h`) |
| **Any (All Commits)** | `i` | Toggle Bottom Inspector tab between **`Changes`** (Files + Diff) and **`Commit`** (full SHA, parents, refs, full body) |
| **Commit Graph** | `j` / `k`, `PgUp` / `PgDn` | Move commit cursor (auto-loads bottom inspector; triggers `ListCommits(skip+200)` near end) |
| **Commit Graph** | `Enter` | If Compare Anchor `[A]` is armed and cursor != `A`: lock `[B]` & open Compare. Otherwise open **`Checkout Commit`** confirm modal (`branch.CheckoutCommit` or `New Branch Here`) |
| **Commit Graph** | `v` | **Mark / Compare `A ↔ B`**: 1st press marks `[A]`; 2nd press on different commit locks `[B]` (`diff.GetRangeDiff` / `diff.GetRangeFileDiff`); pressing `v` on `A` or `B` clears Compare |
| **Commit Graph** | `X` | If **Compare Mode active**: **Swap `A ↔ B`**. Otherwise: open **Reset Branch** modal (`Soft` / `Mixed` / `Hard` → `branch.Reset`) |
| **Commit Graph** | `Esc` | Clears Compare Mode (if active) → else clears active Commit Search / `File:` filter |
| **Commit Graph** | `s` | Toggle sort order: **`By Date`** (`model.SortByDate`) ↔ **`Topo`** (`model.SortByTopology`) |
| **Commit Graph** | `C` / `V` | **Cherry-Pick** (`branch.CherryPick`) / **Revert** (`branch.Revert`, confirm) |
| **Commit Graph** | `n` / `t` / `y` | **New Branch Here** / **Create Tag Here** / **Copy Commit SHA** (OSC 52 + notice) |
| **Commit / Compare Files** | `j` / `k`, `T`, `h`, `Enter` | Move file cursor (auto-loads diff); `T` toggle Tree/Flat; `h` **File History** (filters Graph by file + shows `File: <base> ✕` chip); `Enter` focus Diff |
| **Diff Sub-Pane** | `j`/`k`, `PgUp`/`PgDn`, `,`/`.`, `V`, `Enter` | Vertical scroll; `,`/`.` horizontal scroll; `V` toggle **Unified / Side-by-Side**; `Enter` on collapsed Large Diff card forces load (`Force: true`), or on **LFS Pointer Card** runs `lfs.Pull` (`w` toggles raw pointer diff) |

#### Mode B: `Local Changes`
Layout: Split `[Staged/Unstaged File Tree | Syntax-Highlighted Diff]` (stacked on `< 78` inner cols).

| Sub-Pane | Key | Action |
| :--- | :--- | :--- |
| **File Tree** | `j` / `k`, `Space` | Move across `STAGED (N)` and `UNSTAGED (M)`; `Space` stages/unstages file (or toggles folder fold) |
| **File Tree** | `a` / `u` | **Stage All** unstaged+untracked files / **Unstage All** staged files |
| **File Tree** | `x` | **Discard** unstaged file changes (destructive confirm → `diff.DiscardFiles`) |
| **File Tree** | `s` | **Partial Stash** selected file (`stash.Save{Paths: []string{file.Path}}`) |
| **File Tree** | `c` | Open **Commit Dialog** (message + `Tab` Amend toggle → `diff.Commit`) |
| **File Tree** | `h` / `T` | **File History** (jumps to `All Commits` filtered by file) / Toggle Tree vs Flat |
| **Diff Sub-Pane** | `{` / `}` | Jump to previous / next Hunk (`@@ ... @@`), highlighting active hunk header in `tuiAccent` |
| **Diff Sub-Pane** | `Space` | **Stage / Unstage active Hunk** (`diff.StageHunk(ctx, target, file, hunk, file.Staged)`) |
| **Diff Sub-Pane** | `V` / `c` | Toggle **Unified / Side-by-Side** diff / Open **Commit Dialog** |
| **Diff (LFS Pointer Card)** | `Enter` / `w` | `Enter`: **Pull LFS File** (`lfs.Pull(ctx, target, file.Path)`); `w`: toggle Raw Pointer text |

#### Mode C: `Stash Preview`
Layout: Compact 1-line Stash Action Strip (`stash@{0} · On dev · WIP parser  [a] Apply [p] Pop [x] Drop [Esc] Back`) + `[Stash File Tree | Diff]`.
- Keys: `j/k` move/scroll, `Tab` toggle Files ↔ Diff, `a` Apply (`stash.Apply`), `p` Pop (`stash.Pop`), `x` Drop (confirm → `stash.Drop`), `V` Unified/Split diff, `Esc` return to previous stage.

#### Inline Conflict Banner (Automatic Whenever `OperationState.InProgress`)
Mounted as a 1-line amber banner directly inside the top of Pane 3 (above Graph/Changes):
```text
 ▲ MERGE CONFLICT (3 files) · [C] Continue · [A] Abort · [E] lazygit · [f] Fork
```
- While active: `C` runs `branch.ContinueOperation`, `A` confirms & runs `branch.AbortOperation`, `E` opens `lazygit`, `f` opens `Fork`. Conflicting files appear with red `U` status badges in `Local Changes`; mutating branch ops show a calm guard notice until resolved.

---

## 4. Styled Overlays & Modals (Consistent Rounded Lipgloss Dialogs)

All modals share one centered Lipgloss frame (`lipgloss.Place` over dimmed/cleared body):
- **Width**: `min(preferredW, termW - 4)` (clamped cleanly to `<= 76` on `80×24`).
- **Height**: `min(contentH + 4, termH - 2)`; body auto-scrolls with `j/k` if `termH == 24`.
- **Border**: `lipgloss.RoundedBorder()`, `tuiAccent` for standard dialogs, `tuiHealthWarn` for conflict/dirty guards, `tuiRemoved` for destructive confirmations.
- **Structure**: Embedded border-top title (`╭─ Title ──── [context] ─╮`), padded content (`Padding(0, 2)`), muted `─` rule, and 1-line `renderModalHint` footer.

### 4.1 Modal Blueprints

#### 1. Commit Dialog (`c`, preferred width `60`)
```text
╭─ Commit Changes ──────────────────── dev · 3 staged (+42 −8) ─╮
│ Target   pineapple / client (dev)                             │
│ Message                                                       │
│ ┌──────────────────────────────────────────────────────────┐  │
│ │ feat(tui): add 8-color commit graph renderer█            │  │
│ └──────────────────────────────────────────────────────────┘  │
│ [ ] Amend previous commit (Tab)                               │
│ ────────────────────────────────────────────────────────────  │
│ Enter commit · Tab amend · Esc cancel                         │
╰───────────────────────────────────────────────────────────────╯
```
- Toggling `Amend` (`Tab`) when input is empty prefills the HEAD commit subject automatically. Disables submit with inline error if `staged == 0 && !amend` or message is empty.

#### 2. Pull Strategy Picker (`P`, preferred width `54`)
```text
╭─ Pull Strategy ──────────────────────── dev · ↓2 behind ─╮
│ ▌ Pull (Fast-Forward Only)    Safe default (--ff-only)   │
│   Pull (Rebase)               Replay local commits       │
│   Pull (Merge)                Standard merge pull        │
│   Fast-Forward to Upstream    Local FF without fetch     │
│ ──────────────────────────────────────────────────────── │
│ j/k select · Enter pull · Esc close                      │
╰──────────────────────────────────────────────────────────╯
```

#### 3. Reusable Quick Input & Action Confirm Modals (preferred width `56`)
One shared dialog engine handles all 7 workflows with zero duplicate chrome:
- **New Branch (`n`)**: context pill `from a1b2c3d` · `Branch` input · `[✓] Checkout new branch (Tab)`.
- **Create Tag (`t`)**: context pill `at a1b2c3d` · `Tag` input · `Message (optional)` input (live pill `Lightweight` vs `Annotated (-a)`) · `[ ] Push tag to origin` (`Tab` cycles fields/checkbox).
- **Rename Branch (`e`)**: `Old: feat/old` → `New` input.
- **Save Stash (`S` / `s`)**: scope pill (`All local changes` or `File: parser.go`) · `Message (optional)` input · `[ ] Include untracked (-u) (Tab)`.
- **Reset Branch (`X`)**: target commit card (`a1b2c3d · subject · author`) + 3 radio rows (`( ) Soft`, `(●) Mixed`, `( ) Hard`); selecting `Hard` switches border to `tuiRemoved` and shows `▲ Permanently discards all uncommitted changes!`.
- **Checkout Guards**:
  - *Stash & Switch* (dirty tree): amber border + `"N uncommitted changes on 'dev'. Stash & switch to 'feat/ui'?"` + `[✓] Include untracked (-u) (u)` + `Enter` Stash & Switch.
  - *Jump to Worktree* (branch open elsewhere): `"Branch 'feat/ui' is open in worktree ../client-wt/feat-ui"` + `Enter` Jump to Worktree.
  - *Checkout Commit / Tag*: commit card + `"Checks out detached HEAD."` + `Enter` Checkout Detached / `n` New Branch Here.
- **Destructive Confirm (`D`, `x`, `A`)**: red border (`tuiRemoved`); for unmerged branches adds `[ ] Force delete unmerged branch (-D) (F)`; for tags adds `[ ] Also delete tag from origin (r)`.

#### 4. Git Flow Sheet (`G`, preferred width `60`)
- **If `!GitFlow.Initialized`**: Compact form (`Production: main`, `Develop: develop`, `Feature: feature/`, `Release: release/`, `Hotfix: hotfix/`, `Tag prefix: ""`) → `Enter` calls `gitflow.Init`.
- **If `GitFlow.Initialized`**:
  - Top strip: `Prod: main · Dev: develop · Active: feature/login` (if matched via `gitflow.MatchBranch`).
  - Selectable list:
    1. *(Shown first when on a flow branch)* **`Finish feature 'login'…`** → opens Finish sub-step (`[✓] Delete branch (d)`, plus `[ ] Skip tag (t)` & `Tag message` for release/hotfix → `gitflow.Finish`).
    2. **`Start Feature…`** (`feature/<name>` → `gitflow.Start`)
    3. **`Start Release…`** (`release/<name>`)
    4. **`Start Hotfix…`** (`hotfix/<name>`)
    5. **`Reconfigure Git Flow…`**

#### 5. Git LFS Manager Sheet (`L`, preferred width `72`)
```text
╭─ Git LFS · miwu / assets ─────────────── 42 files · 3 pointers ─╮
│ [Tracked & Files]  Locks                                        │
│ Patterns: *.png  *.prefab  *.fbx            [t] Track  [u] Untrk│
│ ─────────────────────────────────────────────────────────────── │
│ ▌ ○ assets/prefabs/arena_main.prefab          3.8 MB   [Enter]  │
│   ○ assets/textures/boss_albedo.png          12.4 MB   [Enter]  │
│   ● assets/audio/bgm_intro.wav                6.1 MB            │
│ ─────────────────────────────────────────────────────────────── │
│ Enter pull file · p pull all · f fetch · x prune · Tab locks    │
╰─────────────────────────────────────────────────────────────────╯
```
- **Guard**: If `!LFSStatus.Installed`, shows amber callout `"git-lfs not found on PATH (brew install git-lfs)"`. If `!LFSStatus.Enabled`, offers `[i] Initialize Git LFS locally`.
- **Lazy Locks Performance Guard**: `lfs.ListLocks` is invoked **only** when the user switches to the `Locks` tab (`Tab`) or presses `r` inside `Locks` — never on repo scan or repo switch. Locks tab shows `path · owner · #id` with `u` Unlock (`lfs.Unlock`).
- **LFS Pointer Card (Inline in Diff Sub-Pane)**: When `lfs.ParseDiffPointers(diff)` returns `ok == true`, renders a rounded card inside the Diff viewport showing: `Git LFS Pointer [LFS]`, size delta (`1.4 MB → 1.8 MB (+412 KB)`), short OID (`sha256:9f86d081884c… → sha256:4b227777d4dd…`), local status (`○ Pointer only` vs `● Downloaded`), and `[Enter] Pull LFS File · [L] Manage LFS · [w] Show Raw Pointer`.

#### 6. Worktree Manager (`w`), Health Maintenance (`H`), and Help Overlay (`?`)
- **Worktree Manager (`w`, width `72`)**: Tabular list (Branch, Badges `main`/`dirty`/`merged`/`prunable`/`locked`, Path). Keys: `Enter` jump to worktree in TUI, `c` create worktree (with live target path preview & `Tab` new/existing branch mode), `D` safe remove (confirm + `F` force dirty + `b` delete merged branch).
- **Health & Maintenance (`H`, width `72`)**: 4-metric compact strip (`.git/objects`, `.git/lfs`, `Prunable WT`, `Cleanable Refs`), Missing Perf Config badges, hardcoded Protected Refs notice (`refs/heads/*, refs/remotes/*, refs/tags/*, refs/stash, refs/orca/*, refs/archive/*`), toggleable checklist (`Space` toggle, `Enter` run).
- **Help Overlay (`?`, width `74`)**: 2-column grouped reference when `contentW >= 64` (1-column below), covering `Navigation & Panes`, `Workspaces`, `Branches/Tags/Flow`, `Commits & Compare`, `Local Changes & Diff`, and `LFS & Tools`. Scrollable via `j/k`.

---

## 5. CLI Subcommands Visual Upgrade (`grove status / dirty / fetch / health / clean`)

All existing CLI invocations, flags, arguments, exit codes, and `stdout`/`stderr` error contracts in `cmd/grove/cli.go` remain **100% backwards-compatible**:
- `grove [--config <path>] [group]`
- `grove status [group]` / `grove dirty [group]`
- `grove fetch [group]`
- `grove health [group]`
- `grove clean [--dry-run] [--full-gc] [--clean-agent-refs] [--prune-lfs] [--prune-worktrees] [--perf-config] [group]`

### Visual Polish (Harmonized with V10 TUI Palette, `NO_COLOR`-Safe)
1. **`status` & `dirty`**:
   - Add a crisp 1-line summary header above the table: `◆ grove status  25 repos · 3 dirty · 6 wt` (omitted if 0 matching rows, showing calm `No matching repositories.`).
   - Upgrade column header styling to bold `tuiAccent` uppercase/title labels over a full-width `tuiBorderSubtle` `─` divider, right-aligned tabular `WT` and `↑/↓`, and tinted inline status counts (`S2 U1 ?1`, `2wt`, `●`/`▲`/`✕`).
2. **`fetch`**:
   - Upgrade progress lines to icon-prefixed aligned telemetry: `[3/25] ✓ pineapple/client  fetched`, `[4/25] ○ common/docs  skipped`, `[5/25] ✕ miwu/assets  failed: …`, ending with a subtle `─` rule + styled summary line.
3. **`health`**:
   - Keep exact column order (`Repo`, `.git/objects`, `.git/lfs`, `Prunable WT`, `Cleanable refs`, `Missing perf config`, `Status`) so existing CLI tests remain green; upgrade header rule and severity pills (`● ok`, `▲ warn`, `✕ error`).
4. **`clean`**:
   - Group each repo under a crisp header (`◆ <repo>` + dim path), using `✓` (`tuiHealthOK`) for completed steps, `•` (`tuiAccent`) for dry-run planned actions, and `✕` (`tuiHealthErr`) for failed steps.

---

## 6. Exact Concrete ASCII Mockups

### 6.1 Wide Terminal (`140×38`) — 3-Column Framed Cockpit (`All Commits` Active)

*(Pane 1 = 30 cols, Pane 2 = 31 cols, Pane 3 = 79 cols; Total = 140 cols × 38 rows. Pane 3 is focused with Pine-Teal rounded border; Graph sub-pane is active.)*

```text
 ◆ grove  pineapple / client › dev  ↑2 ↓1  Flow  LFS ○3  ▲ Warn                                                            [All Commits]    
╭─ [1] Workspaces (25 · 3) ──╮╭─ [2] Refs ─── Flow · LFS ○3 ╮╭─ [3] All Commits · 200+ ─────────────────────────── [By Date] Topo · / ─────╮
│ ▾ pineapple (8)            ││   ≡ Local Changes        4  ││ ▌ ◎ │  [✓ dev] [origin/dev] feat(tui): framed 3-col   Alex   d1f5db4 12m ago│
│ ▾ ● client  dev  S2U1 ↑2 3w││ ▌ ● All Commits             ││   │ │  [origin/feat/ui] fix: handle narrow 80x24      Sam    89a21cc  1h ago│
│   ├─ dev      main ● dirty ││ ─────────────────────────── ││   ●─┤  merge feat/lfs-card into dev                   Alex   4e01b92  2h ago│
│   ├─ feat/ui  ● dirty      ││ ▾ Branches              (5) ││   │ ●  [feat/lfs-card] feat: LFS pointer diff card    Lin    c73a104  3h ago│
│   └─ fix/lfs  merged       ││   ✓ dev               ↑2 ↓1 ││   │ │  feat(lfs): parse sha256 oid & size delta       Lin    a91f44e  4h ago│
│   ● server  main      ↑1   ││     main                    ││   ○─╯  [◇ v2.4.0] release: v2.4.0 desktop + core      Alex   2b88e10  1d ago│
│   ● tools   dev            ││     feat/ui                 ││   │ ╭  [origin/ios] fix: retina scale on metal view   Chen   91c0d42  1d ago│
│ ▾ miwu (6)                 ││     feat/lfs-card           ││   ● │  refactor(branch): unify pull strategies        Sam    6f42aa1  2d ago│
│   ▲ assets  dev  U3        ││     fix/lfs                 ││   │ ●  chore(ios): bump build manifest                Chen   10de982  2d ago│
│   ● vast    dev       2wt  ││ ▾ Remotes              (12) ││   ├─╯  merge origin/ios hotfix into dev               Alex   7a3c019  3d ago│
│   ● config  main           ││   ▾ origin                  ││   ●    perf(diff): stream patches >500KB lazily       Lin    33b91ef  4d ago│
│ ▾ common (5)               ││     origin/dev              ││   ●    [main] [origin/main] init v2.3 baseline        Alex   09f4c21  5d ago│
│   ● proto   main           ││     origin/main             ││   │    chore: add config.toml health thresholds       Sam    81e220b  6d ago│
│   ● sdk     dev            ││     origin/feat/ui          ││   ●    feat(worktree): safe remove dirty guard        Lin    55d0a11  7d ago│
│ ▾ other (6)                ││     origin/ios              ││   ●    feat(health): protect refs/orca/* whitelist    Alex   22c87f0  8d ago│
│   ● grove   main  U2       ││ ▾ Tags                 (18) ││   ●    initial commit                                 Alex   1a00b3c 14d ago│
│   ● docs    main           ││   ◇ v2.4.0                  │├─────────────────────────────────────────────────────────────────────────────┤
│                            ││   ◇ v2.3.2                  ││ [Changes] Commit │ Alex · d1f5db4 · 12m ago · feat(tui): framed 3-col +42−8 │
│                            ││   ◇ v2.3.1                  │├───────────────────────────┬─────────────────────────────────────────────────┤
│                            ││ ▾ Stashes               (2) ││ ▾ cmd/grove               │ cmd/grove/views.go        M +34 −6   [Unified]  │
│                            ││   ▫ stash@{0} wip parser    ││ ▌ M views.go       +34 −6 │ @@ -62,8 +62,14 @@ func (m *app) View() string {│
│                            ││   ▫ stash@{1} lfs draft     ││   M styles.go       +8 −2 │   62   62 │   height := m.bodyHeight()          │
│                            ││                             ││                           │   63      │ - rule := s.HeaderRule.Render(...)  │
│                            ││                             ││                           │        63 │ + body := m.renderCockpit(w, h)     │
│                            ││                             ││                           │        64 │ + return topBar + "\n" + body       │
│                            ││                             ││                           │   64   65 │ }                                   │
│                            ││                             ││                           │ @@ -118,5 +124,9 @@ func renderPaneFrame(...)   │
│                            ││                             ││                           │  118  124 │   border := s.BorderSubtle          │
│                            ││                             ││                           │       125 │ + if focused {                      │
│                            ││                             ││                           │       126 │ +     border = s.BorderActive       │
│                            ││                             ││                           │       127 │ + }                                 │
│                            ││                             ││                           │  119  128 │   return top + body + bottom        │
│                            ││                             ││                           │                                                 │
│                            ││                             ││                           │                                                 │
╰─────────────────── 2/25 ───╯╰──────────────────── 2/24 ───╯╰────────────────────────────────────────────────────────────────── 1/200 ────╯
 j/k move · Tab files · Enter checkout · v compare · s sort · C pick · V revert · X reset · z zoom                          ? help · q quit 
```

### 6.2 Compare Mode Inspector Variant (Pane 3 Bottom Sub-Pane when `v` Marks `[A]` & `[B]`)

```text
╭─ [3] All Commits · Compare dev ↔ feat/ui ─────────────────────────────────────────────────────────────────── [By Date] Topo · Esc clr ─╮
│ ▌ [A] ◎ │  [✓ dev] [origin/dev] feat(tui): framed 3-col                                                    Alex    d1f5db4    12m ago  │
│   [B] │ ●  [feat/ui] fix: handle narrow 80x24 borders                                                      Sam     89a21cc     1h ago  │
├────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────┤
│ Comparing [A dev] ↔ [B feat/ui] · 5 files · +118 −24                                                          [X] Swap ↔ · [Esc] Clear │
├─────────────────────────────────┬──────────────────────────────────────────────────────────────────────────────────────────────────────┤
│ ▾ cmd/grove                     │ cmd/grove/views.go                                                              M +64 −12  [Unified] │
│ ▌ M views.go            +64 −12 │ @@ -14,6 +14,12 @@ const (                                                                           │
│   M styles.go           +38 −8  │   14   14 │   narrowWidth = 96                                                                       │
│   M graph.go            +16 −4  │        15 │ + wideWidth   = 132                                                                      │
╰─────────────────────────────────┴──────────────────────────────────────────────────────────────────────────────────────────────────────╯
```

### 6.3 Narrow Terminal (`80×24`) — Single-Focus Full-Width Stack (`Pane 3` Active)

*(Exact `80` columns × `24` rows. Zero clipped borders, zero wrapped lines, instant pane switching via `1`/`2`/`3` or `h`/`l`.)*

```text
 ◆ grove  client › dev  ↑2 ↓1  LFS ○3                             [All Commits] 
╭─ [1] Repos › [2] Refs › ★[3] All Commits ─────────────────── [By Date] Topo ─╮
│ ▌ ◎ │ [✓ dev] feat(tui): framed 3-col cockpit                        d1f5db4 │
│   │ │ [origin/feat/ui] fix: narrow 80x24 borders                     89a21cc │
│   ●─┤ merge feat/lfs-card into dev                                   4e01b92 │
│   │ ● [feat/lfs-card] feat: LFS pointer diff card                    c73a104 │
│   ○─╯ [◇ v2.4.0] release: v2.4.0 desktop + core                      2b88e10 │
│   │ ╭ [origin/ios] fix: retina scale on metal view                   91c0d42 │
│   ● │ refactor(branch): unify pull strategies                        6f42aa1 │
│   ├─╯ merge origin/ios hotfix into dev                               7a3c019 │
├──────────────────────────────────────────────────────────────────────────────┤
│ [Changes] Commit │ Alex · d1f5db4 · 12m ago · 2 files +42 −8                 │
│ ▌ M cmd/grove/views.go                                               +34 −6  │
│   M cmd/grove/styles.go                                               +8 −2  │
├──────────────────────────────────────────────────────────────────────────────┤
│ @@ -62,8 +62,14 @@ func (m *app) View() string {                             │
│   62   62 │   height := m.bodyHeight()                                       │
│   63      │ - rule := s.HeaderRule.Render(strings.Repeat("─", m.width))      │
│        63 │ + body := m.renderCockpit(m.width, height)                       │
│        64 │ + return topBar + "\n" + body + "\n" + footer                    │
│   64   65 │ }                                                                │
│   65   66 │                                                                  │
╰────────────────────────────────────────────────────────────────── 1/200 ─────╯
 j/k move · Tab files · Enter checkout · v compare · z zoom             ? help  
```

---

## 7. Implementation & Core Service Wiring Guide (For Sol)

### 7.1 Zero-Core-Rewrite Service Wiring Matrix

Add `branch`, `history`, `stash`, `gitflow`, and `lfs` to `type services struct` in `cmd/grove/main.go` (reusing the exact same `runner`, `cfg`, `bus`, and `hl` already instantiated in `newServices`):

| TUI Feature | Existing `internal/core/*` Call(s) |
| :--- | :--- |
| **Pane 1 Fleet Scan / Refresh / Batch** | `workspace.ScanAll`, `workspace.RefreshRepo`, `workspace.BatchFetch`, `workspace.BatchPullFF`, `workspace.OpenExternal` |
| **Pane 1 Worktree Modal** | `worktree.List`, `worktree.Create`, `worktree.SafeRemove` (`worktree.ErrWorktreeDirty`) |
| **Pane 2 Refs & Branch Ops** | `branch.ListBranches`, `branch.ListTags`, `branch.Switch`, `branch.StashAndSwitch`, `branch.CheckoutCommit`, `branch.CreateBranch`, `branch.RenameBranch`, `branch.DeleteBranch` (`branch.ErrBranchNotMerged`), `branch.Merge`, `branch.Rebase`, `branch.FastForward`, `branch.Pull`, `branch.ResolveRefSHA` |
| **Pane 2 Tag Ops** | `branch.CreateTag`, `branch.DeleteTag`, `branch.PushTag`, `branch.PushAllTags` |
| **Pane 3 All Commits & Graph** | `history.ListCommits(ctx, path, history.CommitQuery{AllBranches: true, Limit: 200, ...})`, `history.BuildGraph(commits, headSHA)`, `history.GetCommitDetail`, `history.GetCommitFiles`, `history.GetCommitFileDiff`, `branch.CherryPick`, `branch.Revert`, `branch.Reset` |
| **Pane 3 Compare Mode (`A ↔ B`)** | `diff.GetRangeDiff(ctx, path, revA, revB)`, `diff.GetRangeFileDiff(ctx, path, revA, revB, filePath, opts)` |
| **Pane 3 Local Changes & Diff** | `diff.ListChanges`, `diff.GetFileDiff`, `diff.StageFiles`, `diff.UnstageFiles`, `diff.StageHunk`, `diff.DiscardFiles`, `diff.Commit` (`CommitOptions{Message, Amend}`), `diff.Push`, `diff.BuildMRURL` |
| **Pane 3 Conflict Banner** | `branch.OperationStateWithProgress`, `branch.ContinueOperation`, `branch.AbortOperation` |
| **Pane 2/3 Stashes** | `stash.List`, `stash.Save` (`SaveOptions{Message, IncludeUntracked, Paths}`), `stash.GetFiles`, `stash.GetFileDiff`, `stash.Apply`, `stash.Pop`, `stash.Drop` |
| **Git Flow Modal (`G`)** | `gitflow.Detect`, `gitflow.MatchBranch`, `gitflow.Init`, `gitflow.Start`, `gitflow.Finish` |
| **Git LFS Modal (`L`) & Card** | `lfs.Status`, `lfs.Install`, `lfs.ListTrackedFiles`, `lfs.Pull`, `lfs.Fetch`, `lfs.Prune`, `lfs.Track`, `lfs.Untrack`, `lfs.ListLocks` *(lazy!)*, `lfs.Lock`, `lfs.Unlock`, `lfs.ParseDiffPointers` |
| **Health Modal (`H`) & CLI** | `health.CheckAll`, `health.CheckRepo`, `health.RunMaintenance` |

### 7.2 Recommended `cmd/grove/` File Layout (Minimal & Modular)

Keep `package main` flat inside `cmd/grove/` with clean domain boundaries:
- `main.go` — wire all 10 `internal/core/*` services into `services`.
- `styles.go` — add V10 tokens (8-color `LaneStyle`, Tag, Compare, Conflict, `renderPaneFrame`, Side-by-Side diff renderer, LFS pointer card renderer).
- `app.go` — root Bubble Tea model, focus state (`PaneWorkspaces`, `PaneRefs`, `PaneStage` + `StageSubFocus`), cancellable async loaders, key dispatch.
- `views.go` — responsive cockpit shell (`Wide`/`Medium`/`Narrow`), Top Status Strip, Bottom Action Bar, Pane 1 (Workspaces), Pane 2 (Refs).
- `stage.go` — Pane 3 Main Stage (`All Commits` + Unicode Graph renderer, `Local Changes` + File Tree + Diff Unified/Split, `Compare Inspector`, `Stash Preview`, `Conflict Banner`).
- `dialogs.go` — unified rounded dialog framework + Commit, Pull Picker, Quick Input/Confirm, Reset, Git Flow, Git LFS, Worktree, Health, and Grouped Help modals.
- `cli.go` — preserve 100% of existing subcommands/flags with refreshed tabular & badge styling.

### 7.3 Performance, Safety & Verification Checklist

- **Performance Red Lines (`DESIGN.md` §3)**:
  - Cold start `< 100ms`, idle CPU `0%` (zero timers/tickers when idle), memory `< 30MB`.
  - Cancel stale in-flight repo/commit/diff `context.Context` on every cursor move (`previewID` generation guard pattern already in `app.go`).
  - Paginate `ListCommits` in chunks of `200`; fetch `lfs.ListLocks` strictly on-demand inside the `Locks` tab; keep `> 500KB` / `> 5,000` line diffs collapsed until `Enter`.
- **Terminal Safety**:
  - Sanitize every Git-derived string (repo/branch/tag/stash/commit/path/error) through `terminalText()` to prevent ANSI/escape injection.
  - Ensure every `View()` output has **exact width `<= m.width`** and **exact height `<= m.height`** (no terminal line-wrapping or vertical scroll glitch).
- **Required Verification Matrix**:
  1. `go test ./cmd/grove/...` (all existing CLI + style + app tests updated & green, plus snapshot/width assertions at `80×24`, `104×30`, `120×36`, `140×38`, `160×48`).
  2. Visual verification of Light & Dark `AdaptiveColor` + `NO_COLOR=1`.
  3. End-to-end keybinding check: zero collisions across `1/2/3`, `h/j/k/l`, `Tab`, `[`/`]`, `g`/`0`, `z`, `/`, `r`/`R`, `F`/`P`/`p`/`S`/`H`/`L`/`G`/`E`/`o`/`f`/`?`/`q`, `v`/`X`/`C`/`V`/`Space`/`a`/`u`/`x`/`c`.

---

## 8. "Quiet Precision" TUI, 6-Tab Settings & Multi-Host Cockpit (Shipped Authoritative Spec)

Section 8 supersedes conflicting earlier V10 visual tokens, modal blanking, hardcoded external app labels, and keybindings and matches the shipped `cmd/grove/` codebase 1:1.

### 8.1 Quiet Precision Palette, Uplink Blue Remote Tokens, Live Appearance & Surface Chrome (`styles.go`, `views.go`, `main.go`)
- **GUI Parity Palette + Uplink Blue Remote Tokens**: Pre-composited neutral obsidian-graphite Dark (`#111215`, `#15171B`, `#181A1F`, `#1D1F25`, `#20232A`, `#0D0E11`) and porcelain Light (`#FFFFFF`, `#F8F9FA`, `#F2F3F5`, `#E9EBEE`, `#EEEFF2`) surfaces with a single **Jade-Teal** accent (`#14B8A6` Dark / `#0D9488` Light), **Uplink Blue** remote context tokens (`tuiHostRemote` `#1D4ED8` Light / `#60A5FA` Dark, `tuiHostRemoteBg` `#EFF6FF` Light / `#162033` Dark → `Styles.HostRemoteBadge` & `Styles.HostRemoteAccent`), desaturated 8-color commit graph lanes, and calibrated intra-line word-diff tints (`tuiAddedWordBg` `#1B4C3F`/`#C7E6D1`, `tuiRemovedWordBg` `#562E32`/`#F5C9CE`).
- **Live `ui.appearance` Switching & `NO_COLOR` Fidelity**: Captures `systemDark := lipgloss.HasDarkBackground()` once at startup and applies `cfg.UI.Appearance` (`"system"` / `"light"` / `"dark"`) via `lipgloss.DefaultRenderer().SetHasDarkBackground(...)`, rebuilding `m.styles = NewStyles()` live without restarting. Under `NO_COLOR=1` (`termenv.Ascii`), emits zero color SGR sequences while preserving borders, focus markers, bracketed remote host badges (`[Host]` / `[@All · Nh]`), and `.Underline(true)` on changed intra-line tokens.
- **"Healthy = Silence"**: Pane 1 (`Workspaces`) renders no green `●` dots on clean repositories — health glyphs appear only for `▲` (`HealthWarn`) and `✕` (`HealthError`). CLI `grove status` renders `HealthOK` as subtle monochrome `●` (`s.Muted`) to remain quiet while keeping CLI tests intact.
- **Full-Width Surface Bars**: Both Top Status Strip and Bottom Contextual Action Bar paint full-width `tuiBgPane` washes. The Top Strip right slot strictly prioritizes: `Busy progress` > `Persistent Error (✕ … · [!] Details)` > `3.5s auto-dismiss Toast` > `Stage Mode pill`.
- **Safe Dimmed-Backdrop Modal Compositing (`compositeModal`)**: Strips ANSI from the underlying cockpit snapshot, slices left/right by display width (CJK double-width boundary safe), paints a dimmed backdrop (`tuiBackdropFg` on `tuiBackdropBg`), and centers each `tuiBgElevated` modal with a single clean bottom hint line (never blanking the cockpit to black).

### 8.2 Pure-Go Rich & Semantic Diff Canvas (`diff_view.go`, `diff_semantic.go`, `diff_table.go`, `diff_image.go`)
- **Two-Phase Async Diff (`DiffOptions.PublishPreview`)**: Large text diffs publish a Phase 1 raw preview immediately (`⋯` cue in header) and stream in Phase 2 full-document Tree-sitter highlighting, word diff, and AST structural analysis without resetting `s.offset`, `s.horizontal`, `s.hunk`, or expanded context gaps.
- **Adaptive 1-or-2-Row Diff Header**: Row 1 displays focus cue, status, `dir/basename`, `+N −M`, and primary mode toggle (`Unified | Split`, `Text | Semantic · N`, `Table | Raw`, or `Side-by-Side | Pixel Diff`). Row 2 renders only when inspection controls exist (`f Fmt`, `I Cmt`, `w Ws`, `m ↕ N moved`, `Formatting only` / `Comments only`, and `hunk K/N`), gracefully clipping whole chips right-to-left.
- **Intra-Line Word Diff & AST Structural Controls**:
  - `HighlightToken.Changed` paints `tuiAddedWordBg` / `tuiRemovedWordBg` in both Unified and Side-by-Side views while preserving syntax foregrounds.
  - `Fmt` (`f`) and `Cmt` (`I`/`#`) filter formatting/comment-only hunks, reconcile active `s.hunk` against visible hunks, persist to `config.toml`, and preserve exact original `patch.Hunks[origIdx]` indexing for `Space` hunk staging.
  - `DiffHunk.Scope` enriches `@@` hunk headers; `m` toggles the **Moved Blocks Drawer** with `Pure move` / `Modified` badges and `Enter` inline compare from `MovedBlock.HunkLines`.
- **JSON / YAML / TOML Semantic View (`t`)**: Tabular `+` / `-` / `~` key-path deltas independent of key order, with `/` search, `y` copy path, and `Enter` / double-click jump to line in Text view (backed by a stable scroll viewport).
- **In-Diff Search, Hunk Discard, Gap Expansion & Scrubbing 1-Col Minimap**: Text Diff adds `/` in-diff search (`n`/`N` match jumping, gutter match highlights, header match chip), `d` active unstaged hunk discard via `diff.Service.DiscardHunk`, horizontal pan indicator, and unified `y` copy across Diff, Files, Refs, Metadata, and Worktree Manager. Virtual `⋯ +N hidden lines` gap rows expand `+20` (`e` / click), all (`+`), or collapse (`-`) using `OldLines`/`NewLines`/`OldTokens`/`NewTokens`. When `diffInnerW >= 48`, a `1-col` right-edge overview minimap renders add/del/mod/hunk density + viewport thumb with click-to-jump and pointer drag scrubbing.
- **Pure-Go Spreadsheet / Table Diff (`.xlsx` / `.csv` / `.tsv`)**: Sheet selector tabs (`{`/`}`), `d` Changed Only rows, `D` Changed Only columns, `m` Mova multi-row header metadata (`H1..H4`, skipping promoted `HeaderNameRow`, rendered only when vertical budget keeps ≥1 data row and the 2-line strip), `f` Format picker (`auto`/`standard`/`mova`/`vertical`/`headerless`), `K` Key Column picker (incl. `Row #`), `t` Table/Raw, pinned Key column with content-aware per-column widths and `←`/`→` panning (`^` reset), `old → new` cell tinting that auto-stacks to two lines (`- old` / `+ new`) on column overflow, and a 2-line bottom full-cell detail strip / inspector dialog with full header metadata and `y`/`Y` copy new/old (`Enter`/`y` access; deleted rows copy `Old` when `New` is empty).
- **Pure-Go Image Diff Card (`.png` / `.jpg` / `.webp` / `.gif` / `.bmp` / `.svg`)**: Decodes off the UI loop inside `loadPatch`, shows format/dimensions/byte delta/changed pixels `%` bar, renders TrueColor Unicode half-block (`▀`) side-by-side Old/New and Pixel Diff Heatmap (`v`) thumbnails over a checkerboard when `TrueColor && NO_COLOR==""`, and falls back cleanly to a structured metadata card on ANSI-256 / `NO_COLOR=1` / SVG / narrow viewports.

### 8.3 Commercial TUI UE/UX Elevations (`palette.go`, `settings.go`, `mouse.go`, `feedback.go`)
- **Command Palette (`Ctrl+K` / `:`)**: Fuzzy-searchable launcher across repos, linked worktrees, branches (jump + checkout, omitting `"checkout"` from jump keywords so `"checkout <name>"` ranks Checkout first), and all Grove actions (`Repo`, `Branch`, `Diff`, `View`, `Tools`, `App`) with `Ctrl+N/P/J/K` navigation, right-aligned shortcut badges, and context-aware promotion (e.g. `Continue`/`Abort` during conflicts).
- **Collapsible Branch Folders & Workspace Group Folding (`views.go`, `stage.go`)**: Pane 2 groups slash-delimited local/remote branches into collapsible folders (expanded by default; leaf rows retain the full branch name in `refRow.name` and `/` search flattens matches); Pane 1 supports `Enter` workspace group folding with folded dirty counts and active target highlighting.
- **Full Mouse Support (`tea.WithMouseCellMotion()`)**: Pure `layoutRects()` / `stageRects()` geometry shared by `View()` and `handleMouse()` — click to focus/select, double-click (`< 350ms`) to open/checkout/jump, click Top Bar / inline action strips / Diff chips / Table tabs / Context gaps / Moved block headers / Top Error badge / Modal backdrop-outside, pointer drag scrubbing on the 1-col Minimap, and `3`-line scroll wheel under pointer without stealing focus. *(Table diff stacked-row click hit-testing is intentionally omitted to avoid duplicating multi-line row wrapping; sheet tabs and wheel scroll remain active.)*
- **Dynamic `Open In` Picker (`o`)**: Zero hardcoded `"Fork"` or `"Cursor"` UI labels anywhere in `cmd/grove/`. Dynamically lists default editor, `ExtraEditors`, `lazygit`, configured Git GUI, configured Terminal, Finder, Copy Path, Open MR/PR, and `Configure Apps…` (`1`–`9` instant launch).
- **In-TUI 6-Tab Settings Sheet (`,`) & First-Launch Onboarding**: Aligned 1:1 with Desktop GUI's 3-group 6-tab IA (`Workspace`: `Hosts & Roots`, `Git & Auth`; `Workflow`: `Workflow & Diff`, `Health & Scan`; `App`: `Appearance`, `Shortcuts`) with progressive disclosure (`Custom git path` hidden unless `source == "custom"`; `Share this computer (Peer mTLS)` collapsed to a single toggle when Off, with `Remote computers` prioritized above Peer sharing), adapting to a compact top tab bar (`Hosts | Git | Flow | Health | Appear | Keys`) at `80×24`, saving atomically via `config.Save` and rebuilding services while reusing `highlight` and `eventbus`. When `config.toml` is missing or `roots` is empty in interactive mode, First-Launch Onboarding defers `ScanAll` until at least one root is added (CLI subcommands remain unaffected).
- **Fork-Style `Local Changes`, Commit Composer & Safe Branch Delete**: `\` toggles `Local Changes ↔ All Commits`; `UNSTAGED (M)` renders above `STAGED (N)` with folder-level `Space` (stage/unstage folder), `Enter` (fold/unfold), `d` (discard folder), and `D` (Discard All Unstaged). Commit Dialog (`c` / `A` for prefilled Amend) adds live `>50` amber / `>72` danger subject counters, `Ctrl+W` word erase, optional multi-line `Description` (`Ctrl+S`/`Ctrl+D` submit), and `Ctrl+P` Commit & Push. Deleting a local branch with a matching same-named remote branch (`MatchingRemoteBranch`) offers an opt-in remote deletion toggle; modals include footer dividers/hints and `Enter`-to-dismiss results.
- **Feedback & Live `kqueue` Watcher**: `3.5s` one-shot `tea.Tick` toasts (`0%` idle CPU), persistent `!` Error Details Modal (scrollable sanitized stderr + `y` copy + `d` dismiss), Batch Sync Report Modal (`Enter` jumps straight to failed/skipped repo), and `workspace.NewRepoWatcher` (macOS `kqueue`, `300ms` debounce) for zero-polling external `.git` change refresh.

### 8.4 V24 Module Layout & Lazygit-Aligned Keymap Deltas
- New modules under `cmd/grove/`: `diff_view.go`, `diff_semantic.go`, `diff_table.go`, `diff_image.go`, `palette.go`, `settings.go`, `mouse.go`, `feedback.go`, `v24a_test.go`, `v24b_test.go`.
- **Conflict-Free Keymap Deltas (Lazygit-Aligned Defaults)**:
  - `,` → **Settings Sheet** everywhere (horizontal diff/table panning moved to `←`/`→` with `^` reset).
  - `Ctrl+K` / `:` → **Command Palette** (`Ctrl+N/P/J/K` nav); `!` → **Error Details / Batch Report**; `\` → **Toggle Local Changes ↔ All Commits**; `y` → **Unified Copy** across Diff, Files, Refs, Metadata, and Worktree Manager.
  - `o` → **Dynamic `Open In` Picker** (replaces hardcoded `f` Fork; frees `f` for Fetch, Refs Fast-forward, Diff `Fmt`, and Table `Format`).
  - Remote & Refresh: `p` Pull strategy picker, `P` Push branch (or selected tag in Refs), `f` Fetch (Workspaces / Graph / Files; `F` global), `R` Refresh repo (shadowed by Rename local branch in Refs), `Ctrl+R` Rescan workspaces.
  - Workspaces-scoped filters: `@` Open scrollable Host Switcher Picker (`Host Scope`), `g` Cycle group, `0` All groups, and `Enter` Fold group live in `paneWorkspaces`, freeing `g` for Commit Reset and Stash Pop.
  - Refs / Commits / Stash: `Space` Checkout branch·tag·commit or Apply stash, `Enter` Fold branch folder / Jump to ref / Focus commit files, `M` Merge, `r` Rebase, `f` Fast-forward, `R` Rename branch, `d` Delete/Drop (optional matching remote branch delete), `g` Reset/Pop, `t` Revert, `T` Create tag.
  - Local Changes: `a` Toggle stage/unstage all (`u` unstage all), `c` Commit (`Ctrl+P` Commit & Push, `Ctrl+W` word erase), `A` Amend last commit, `d`/`D` Discard selected/all, `s`/`S` Stash all/selected file, `` ` `` Tree/flat (`T` alias).
  - Diff controls: `/` In-diff search (`n`/`N` next/prev match), `d` Discard active unstaged hunk, `w` Ignore Whitespace (raw pointer on LFS card), `f` Hide Formatting (`Fmt`), `I`/`#` Ignore Comments (`Cmt`), `m` Moved Blocks Drawer (or Mova multi-row headers in Table Diff), `t` Text/Semantic or Table/Raw, `e`/`+`/`-` Context Gaps, `d`/`D`/`f`/`K`/`y`/`Y` Table Changed rows·cols / Format / Key / Copy new·old, `v` Image Side-by-Side/Pixel Diff.

### 8.5 TUI Performance & Caching Architecture (`app.go`, `stage.go`, `diff_view.go`, `diff_image.go`)
- **Parallel `loadRepo` & Background Priority**: Runs six core repo reads concurrently, marking background work (`gitflow.Detect`, `lfs.Status`, `health.CheckRepo`, LFS modal loads, amend HEAD detail, watcher refreshes) with `gitexec.WithBackground`, and decouples `ListTags` into an independent `tagsMsg` (`tagsLoadedID` + `syncRefIndex` keep Refs cursor anchored).
- **Async Coalescing Watcher & Runner Lifecycle**: Offloads `RepoWatcher.SetRepos` into a coalescing `tea.Cmd` loop so `Update()` never blocks on `kqueue`/`WalkDir`, suppresses `kqueue` echoes for `450ms` after TUI writes/batch syncs, and cleanly closes `gitexec.Runner` (idle `cat-file` workers) on CLI/TUI exit and Settings reload.
- **Target `repoCache`, `tuiDiffCache` & Thumbnail Cache**:
  - 16-entry target-keyed LRU `repoCache` (tracking `repoPath` so writes/watcher updates invalidate linked worktrees too) hydrates `m.data` immediately on repo switch while refreshing in the background.
  - 16-entry / 16 MiB byte-budgeted LRU `tuiDiffCache` on `stageState` (excluding mutable LFS pointer diffs, cleared on repo switch or `cfg.Diff` limit changes), paired with `DiffOptions.KnownStatus`/`KnownOldPath` fast paths (intentionally omitted for `stageStash` where tracked and untracked parents mix).
  - Two-phase previews preserve decoded Phase-1 image pointers and unchanged `*model.TableDiff` pointers so the 6-entry ANSI half-block thumbnail cache stays warm and table cursor/toggles never flash or reset; per-frame `lipgloss.Style` hoisting preserves live theme switching.

### 8.6 Multi-Host Remote Control Plane, Host Switcher Picker & CLI Integration (`remote_tui.go`, `views.go`, `styles.go`, `remote_serve.go`, `cli.go`)
- **Shared Runtime Delegation**: Delegates all Peer (mTLS) and Linux SSH connections to `internal/remote/runtime` (enforced by `TestFrontendsUseRemoteRuntime` in `internal/arch_test.go`).
- **Compact `Repos` Header, Truncation-Safe Scope Badge & Scrollable Host Switcher Picker (`@`)**:
  - When remote hosts are configured, Pane 1 shortens its title to **`[1] Repos`** (appending separated `total ●dirty` counts whenever `>= 11` cells remain for the right scope badge) and renders a truncation-safe scope badge: `[@All · Nh]` → `[@Nh]` → `[@All]` in All-Hosts mode, or `[@Host…]` when scoped to a single host (styled with Uplink Blue `HostRemoteBadge` for remote hosts).
  - Pressing **`@`** opens the centered scrollable **`Host Scope`** picker modal (`openHostScopePicker` / `hostScopeContent`) listing `◆ All Hosts (N hosts)` and every configured host with `✓` active marker, live status dot (`●`/`◌`/`×`/`○`), host kind tag (`local`/`peer`/`ssh`), and separated `total·dirty` counts (`j/k` move, `Enter`/`Space` select, `0` reset to All Hosts, `Esc`/`q` close).
- **Uplink Blue Remote Context Cues & 4-Level Tree**: Remote host rows (`renderHostRow`) tint host names in `HostRemoteAccent` with separated `total ●dirty` counts (`Enter`/`Space` fold, `r` refresh host, `R` reconnect host); selecting a remote repository renders `[Host]` (`HostRemoteBadge`) in the Top Status Strip and Pane 2 (`Refs`) border header across Dark, Light, and `NO_COLOR`. Combines with **Pinned Repos** (`*`), **Group / Activity** sort (`s` via `BuildRepoGroupsWithSort`), **Hide Repo / Group** (`x`) with collapsible `Hidden (N)` drawer, **Collapse / Expand All** (`-`/`+`), converged worktree rows, `[host]` suffixes in `Ctrl+K` Command Palette, and **Settings → `Hosts & Roots`** (local roots + `Hidden repos/dirs` + `Remote computers` multi-directory Peer/SSH editing + collapsed-when-Off `Share this computer` Peer mTLS + explicit interactive SSH upload/start consent modals).
- **CLI Remote Execution & Agent Server**: Adds `--host <id>` to `grove status / dirty / fetch / health / clean` (failing closed when interactive SSH consent is required) and `grove remote-serve (--stdio | --daemon | --listen <addr>... | --protocol-info)` to serve both Peer and Linux SSH remote sessions.
