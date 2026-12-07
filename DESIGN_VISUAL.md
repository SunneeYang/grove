# Grove — Visual Design System & UI/UX Architecture

> **Single Source of Truth for Visual Craft (`cmd/grove-gui` + `cmd/grove`)**
> Grounded in `DESIGN.md`. Color tokens, typography, and layout specs below apply verbatim; note the **`mygo v1.0.0-beta.4` API delta** in Section 2.0 (the `go.mod`-pinned release switched `mygo/ui` from immediate-mode `c *ui.Context` to reactive builders + `github.com/egoist/mygo/style`).

---

## 1. Aesthetic Direction & Visual Philosophy

### 1.1 Instrument Identity: Calm, High-Density macOS Engineering Control Plane
Grove is built for engineers managing **20+ local repositories**, **multi-GB asset repos**, and **concurrent AI-agent worktrees**. It is neither a consumer SaaS dashboard nor a loud neon hacker theme. Its design language is a **precision drafting instrument** in the lineage of **Linear, Ghostty, Nova, and Xcode Instruments**:

- **The Code Diff is the Undisputed Hero.** The right-hand diff canvas gets the highest luminance contrast and cleanest background (`BgCanvas`). Navigation (`BgSidebar`) and change lists (`BgPane`) step quietly back by 2–4% tonal value so the eye lands immediately on changed code.
- **Borders-Only Structural Depth (Zero Card Soup).** Main panes sit edge-to-edge separated by crisp `1px` low-alpha hairlines (`BorderHairline`), never nested rounded cards or decorative drop shadows. Soft layered shadows are reserved strictly for **floating surfaces** (modals, popovers, menus, toasts).
- **Color Communicates; Neutral Builds Structure (60/30/10).** ~90% of the viewport is neutral warm-stone (Light) or neutral obsidian-graphite (Dark). Color appears only for: (a) active selection / primary action (`Accent`), (b) Git state (`Added`/`Removed`/`Modified`/`Untracked`/`Renamed`), (c) health severity (`HealthOK`/`Warn`/`Err`), and (d) `chroma` syntax tokens.
- **Zero Visual Latency.** High-frequency actions (switching repos, stepping files, toggling Unified/Split, opening search) run with **0ms animation**. Only occasional overlays (modals, toasts, collapsible chevrons) use brief GPU-composited transitions (`<= 180ms`), automatically disabled when `c.Preferences().ReduceMotion` is true.

### 1.2 Domain Signatures (What Makes Grove Unmistakably Grove)
1. **The Worktree Graft Rail**: A `1px` vertical stem + horizontal branch tick (`Painter.Line` in GUI; `├─`/`└─` in TUI) connecting each repository trunk directly to its active Agent worktrees, turning flat worktree sprawl into an immediately scannable tree.
2. **Right-Aligned Tabular Telemetry Strip**: Every single-line `28px` repository row ends with a fixed-rhythm, tabular-numeral (`FontFeatures("tnum")`) strip: `S2 U4 ?1` · `↑3 ↓1` · `2wt` · `6px` health dot. Columns align vertically across 25+ rows without horizontal jitter.
3. **Inline Hunk Control Strip**: Each diff hunk header (`@@ -a,b +c,d @@`) carries quiet right-aligned pill actions (`Stage Hunk` / `Unstage` / `Discard`) so reviewing AI-generated patches requires zero menu hunting.

### 1.3 Explicit Anti-Patterns (Rejected Defaults)
| Rejected Default | Grove Standard |
| :--- | :--- |
| Boxed repo cards with `16px` padding & shadows | Edge-to-edge `28px` single-line rows separated by quiet space and `1px` pane hairlines |
| Multi-line repo list items with full paths & commit messages | Single-line density (`28px` repo, `24px` worktree) fitting 25+ repos on a 14" MacBook screen |
| Saturated rainbow pills on every row | Monochrome structure; muted tinted pills only for dirty counts, worktree badges, and warnings |
| Custom-rolled buttons/modals breaking focus | Native `mygo/ui` primitives (`Modal`, `AlertDialog`, `SearchField`, `Segmented`, `List`) with full keyboard & AX support |

### 1.4 Surface Elevation Hierarchy (5 Layers)
1. **Layer 0 — Window Chrome & Sidebar (`BgSidebar` / `mygo.VibrancySidebar`)**: Top `36px` integrated titlebar/toolbar + left workspace tree. On macOS, uses native `VibrancySidebar` (`c.Root().Background(ui.Transparent)` when `c.Vibrancy()` is true) with opaque fallback `BgSidebar` when vibrancy is unavailable or window is inactive.
2. **Layer 1 — Middle Inspector Pane (`BgPane`)**: Opaque subtle tonal step from `BgCanvas` holding Changes / Branch Review / History and the sticky Commit bar.
3. **Layer 2 — Primary Diff Canvas (`BgCanvas`)**: Purest contrast surface dedicated to diff lines, sticky file header, and hunk strips.
4. **Layer 3 — Recessed Controls (`BgInput`)**: Search field, commit textarea, and segmented track sit slightly darker/recessed relative to their container with a `1px` `BorderHairline` edge.
5. **Layer 4 — Floating Overlays (`BgElevated`)**: Modals (`ui.Modal`/`ui.DialogBase`), confirmation alerts (`ui.AlertDialog`), context menus, popovers, and toasts. Separated by a `1px` border + soft elevation shadow.

---

## 2. MyGo Native UI Capability Mapping

### 2.0 Verified `github.com/egoist/mygo@v1.0.0-beta.4` API Delta (Pinned in `go.mod`)
The module pinned in `go.mod` uses MyGo's reactive v1 API (replacing `v0.10.x` immediate-mode `c *ui.Context` signatures):
- **Styling & Colors**: Import `s "github.com/egoist/mygo/style"`. Colors use `s.Color` (`s.Hex`, `s.RGB`, `s.RGBA`, `s.Transparent`, `c.Alpha(...)`, `c.Over(...)`), and all layout/visual styles are passed via `.Style(s.Width(...), s.Background(...), s.Hover(...), s.Pressed(...))`.
- **Reactive Tree Builders**: Constructors take no `*ui.Context` — e.g. `ui.Row()`, `ui.Column()`, `ui.Box()`, `ui.Spacer()`, `ui.Text(v)`, `ui.Button(label)`, `ui.PrimaryButton(label)`, `ui.ButtonBase()`, `ui.Spans(spans)`, `ui.RichText(func())`, `ui.Themed(t)`. Nested children mount inside `.Children(func() { ... })`.
- **Reactive State & Testing**: Reactive state uses `ui.NewSignal(v)` / `ui.For(...)` / `ui.Show(...)`; headless unit tests run via `ui.NewTester(viewFn, w, h)` and `ui.Render(viewFn, w, h, scale)`.
- **Theme Package Location**: Grove's GUI tokens live in `cmd/grove-gui/theme` (`package theme`) with `Palette.UITheme() *ui.Theme`, imported by both `cmd/grove-gui` and `cmd/grove-gui/views`.

Every symbol below was originally mapped against `v0.10.x` and maps conceptually to the reactive equivalents above:

### 2.1 Window, macOS Chrome, Threading & Desktop Integration
| Grove Requirement | Verified MyGo API (`mygo`, `mygo/ui`) | Implementation Notes |
| :--- | :--- | :--- |
| Main native window (zero WebView) | `mygo.NewWindow(mygo.WindowOptions{Title, Width, Height, MinWidth, MinHeight, StateKey, TitleBarStyle: mygo.TitleBarHidden, Vibrancy: mygo.VibrancySidebar, Content: ui.View(app.view)})` | `TitleBarHidden` integrates our `36px` toolbar under macOS traffic lights (`TrafficLightPosition` optional). `StateKey: "grove-main"` persists window geometry. |
| Traffic-light clearance & window drag | `c.TitleBar()` (`bar.Left`, `bar.Right`, `bar.Height`, `bar.Bottom`), `Element.DragWindow()` | Left-pad toolbar by `bar.Left + 12`; empty toolbar/header space calls `.DragWindow()`. |
| macOS Sidebar Vibrancy | `c.Vibrancy()`, `c.Root().Background(ui.Transparent)` | Only left sidebar leaves background transparent over `VibrancySidebar`; middle pane (`BgPane`) and diff canvas (`BgCanvas`) paint opaque fills for crisp subpixel text. |
| Active/Inactive & Focus Refresh | `c.WindowActive()`, `c.WindowHidden()`, `win.OnFocus(fn)` | `win.OnFocus` triggers on-demand refresh of the currently selected repo only (`DESIGN.md` §2.1). Inactive windows fade selection accent via `Theme.InactiveAccent`. |
| Background Goroutine -> UI Redraw | `win.Update(func())`, `win.Invalidate()`, `mygo.RunOnMain(func())`, `c.Invalidate()`, `c.After(d)` | Zero blocking I/O inside `view(c *ui.Context)`. `EventBus` subscribers push state updates via `win.Update(...)`. |
| Menu Bar Tray & Global Hotkey (P2) | `mygo.NewTray(mygo.TrayOptions{...})` (`SetTitle`, `SetIcon`, `SetMenu`, `OnClick`), `mygo.GlobalShortcut.Register("CmdOrCtrl+Shift+G", fn)` | Tray title displays dirty repo count (e.g. `"3"`) with template icon; global shortcut calls `win.Show(); win.Focus()`. |

### 2.2 Layout, Split Panes & Styling Primitives
| Grove Requirement | Verified MyGo API (`mygo/ui`) | Implementation Notes |
| :--- | :--- | :--- |
| Resizable 3-Pane Split | Nested `ui.Split(c, &state.LeftW, leftFn, rightTwoFn).SplitReset(280).Fill()` + inner `ui.Split(c, &state.MidW, midFn, diffFn).SplitReset(260).Fill()` | Drag dividers natively show resize cursor, support keyboard arrows, and double-click resets to `280` / `260` DIPs. |
| Flex & Grid Containers | `ui.Row(c)`, `ui.Column(c)`, `ui.Box(c)`, `ui.Grid(c)`, `ui.Spacer(c)`, `ui.Divider(c)` | Chain `.Fill()`, `.FillWidth()`, `.FillHeight()`, `.Grow(1)`, `.Shrink(0)`, `.Padding(...)`, `.PaddingX(...)`, `.PaddingY(...)`, `.Gap(...)`, `.Justify(ui.SpaceBetween)`, `.AlignItems(ui.Center)`, `.AlignItems(ui.Stretch)`, `.Clip()`. |
| Hairline Borders & Shadows | `.Background(col)`, `.Border(1, col)`, `.BorderWidth(top, right, bottom, left)`, `.BorderColor(col)`, `.Radius(r)`, `.Shadow(x, y, blur, spread, col)`, `.InsetShadow(...)`, `.Dividers(1, col)` | Use `.BorderWidth(0, 0, 1, 0).BorderColor(t.BorderHairline)` for crisp single-edge pane/toolbar hairlines. |
| Sticky Headers & Scrollbars | `.Sticky().Top(0)`, `ui.Scroll(c)`, `ui.ScrollHorizontal(c)`, `ui.ScrollBoth(c)`, `ui.ScrollState`, `.TrackScroll(&s)`, `.KeepScrollbars(true)`, `.ScrollbarStyle(ui.ScrollbarStyle{...})` | Use `ScrollbarStyle{TrackWidth: 10, ThumbWidth: 6, MinLength: 28}` globally on `Theme.ScrollbarStyle`. |

### 2.3 Typography, Icons & Interactive Controls
| Grove Requirement | Verified MyGo API (`mygo/ui`, `mygo/plugins/sfsymbols`) | Implementation Notes |
| :--- | :--- | :--- |
| Text & Tabular Telemetry | `ui.Text(c, s)`, `ui.Textf(c, fmt, ...)`, `.Font("monospace")`, `.FontSize(px)`, `.FontWeight(w)`, `.Bold()`, `.FixedLineHeight(px)`, `.FontFeatures("tnum")`, `.SingleLine()`, `.NoWrap()`, `.TabSize(4)`, `.Selectable()` | Apply `.FontFeatures("tnum")` on every numeric badge, line number, ahead/behind counter, and health metric. |
| Syntax-Highlighted Diff Spans | `ui.RichText(c, spans...)` with `ui.Span{Text, Color, Weight, Italic, Background, Radius, PaddingX, PaddingY}` | Maps `internal/core/highlight` `chroma` tokens directly to `[]ui.Span` for each visible diff row. |
| Icons (macOS SF Symbols + SVG) | `sfsymbols.Symbol(c, name).Size(13).Color(col).Weight(sfsymbols.Medium).Fallback(svg)` and `ui.Icon(c, ui.MustParseSVG(bytes))` | Zero bundled Apple art; SF Symbols rasterize natively via AppKit on macOS with clean embedded SVG fallbacks for non-macOS builds. |
| Toolbar & Actions | `ui.Toolbar(c, fn)`, `ui.Button(c, label)`, `ui.PrimaryButton(c, label)`, `ui.ButtonBase(c)`, `ui.SplitButton(c, label)`, `ui.MenuButton(c, label, build)`, `ui.PopoverMenuButton(...)` | Inside `ui.Toolbar`, buttons render chromeless until hovered; use `ButtonBase` for compact `20px`–`22px` inline row/hunk pills. |
| Filters, Tabs & Collapsibles | `ui.SearchField(c, &query)`, `ui.Segmented(c, &idx, labels...).FillEqually()`, `ui.SegmentedBase(c, &idx, n)`, `ui.TabsBase(...)`, `ui.CollapsibleBase(c, &open)` | `SearchField` provides native magnifying glass, clear button, and Escape-to-clear. `CollapsibleBase` gives custom `24px` group headers with right-side Fetch buttons. |
| Commit Input & Maintenance Form | `ui.TextArea(c, &msg).Lines(2, 5)`, `ui.TextInput(c, &branch).AutoFocus()`, `ui.Checkbox(c, &v, label)`, `ui.CheckboxGroup(...)`, `ui.Badge(c, text)`, `ui.Spinner(c)`, `ui.Progress(c, pct)`, `ui.Meter(c, val, lo, hi, &ui.MeterLevels{...})` | `TextArea.Lines(2, 5)` auto-grows cleanly in the bottom commit dock; `TextArea.OnTextKey` wires `Cmd+Enter` to Commit. |

### 2.4 Virtualized Lists, Diff Rendering & Overlays
| Grove Requirement | Verified MyGo API (`mygo/ui`, `mygo/ui/editor`) | Implementation Notes |
| :--- | :--- | :--- |
| Virtualized Repo/History/Diff Lists | `ui.List(c, &listState, n, rowFn)` or `.Rows(func(row ui.ListRow) { ... })` with `ui.ListState{Key, Selected, Header, NearEnd, EndReached, Label}` + `.RowWidth(w)` | Builds **only visible rows + small overscan (~60–100 rows)**. `EndReached` + `NearEnd: 25` powers `200`-commit lazy pagination in History. `Header` pins section headers. |
| Custom Vector Accents (Graft Rail, Diff Bar) | `Element.Draw(func(p *ui.Painter, r ui.Rect) { ... })` with `p.Fill`, `p.Line`, `p.Stroke`, `p.Clip`, `p.RichText` | Draws crisp `1px` worktree graft rails, `2px` diff gutter accent bars, and proportional `+N/-M` mini bars at Retina resolution with zero DOM/widget overhead. |
| **Diff Viewer Architecture Choice** | **Primary (M3)**: Virtualized `ui.List` + `ui.RichText(spans...)` / `ui.Painter` consuming `alecthomas/chroma` tokens from `internal/core/highlight`.<br>**Reference Native Alternative**: `github.com/egoist/mygo/ui/editor` (`editor.DiffView`, `editor.DiffState`, `editor.DiffUnified`, `editor.DiffSplit`, `editor.ParsePatch`, `SetPatch`, `RenderSeparator`, `RenderHunkActions`). | **Why `ui.List` + `chroma` is Primary for M3**: Guarantees 100% alignment with `DESIGN.md` §2.3/§4.2 (shared pure-Go `chroma` pipeline across GUI & TUI), direct Git hunk `Stage`/`Unstage`/`Discard` actions in hunk headers, and strict `>500KB`/`>5000 lines` pre-truncation before UI handoff. `ui/editor.DiffView` remains available if editable inline diffs or built-in find-in-diff are added in P2. |
| Modals, Confirmations, Menus & Toasts | `ui.Modal(c, &open, fn)`, `ui.DialogBase(c, &open, func(backdrop, panel ui.Element))`, `ui.AlertDialog(c, &open, title, msg, btns...)`, `ui.Popover(c, anchor, &open, fn)`, `Element.ContextMenu(func(m *ui.Menu))`, `Element.Tooltip(s)`, `c.Toast(msg)`, `c.ToastAction(...)`, `c.AddToast(ui.Toast{...})`, `ui.ToastViewportBase(...)` | `DialogBase` styles the Health Maintenance & Worktree Create modals with exact `BgElevated` + border + shadow; `AlertDialog` handles Discard & Dirty Worktree Force-Remove confirmations with Escape/focus trap; `ToastViewportBase` anchors crisp bottom-right toasts. |
| System Theme & Shortcuts | `c.Theme()`, `c.SetTheme(&t)`, `ui.LightTheme()`, `ui.DarkTheme()`, `t.WithPreferences(c.Preferences())`, `c.Shortcut(ui.Cmd, ui.KeyR)`, `c.OnWindowShortcut(...)` | Detect dark mode via `c.Theme().Dark` (before overriding) and build Grove's `Theme` + extended `Palette` struct in `cmd/grove-gui/theme.go`. |

---

## 3. Color System (Light & Dark Mode Tokens)

All surfaces share **one neutral hue family** (subtle warm stone in Light; cool obsidian-graphite in Dark) shifting only in lightness. Semantic colors are calibrated for WCAG AA readability and desaturated slightly in Dark mode to prevent halation on Retina displays.

### 3.1 Surfaces, Borders & Text (`cmd/grove-gui/theme.go`)

| Token | Role | Light Mode (Hex / RGBA) | Dark Mode (Hex / RGBA) | Maps to `ui.Theme` |
| :--- | :--- | :--- | :--- | :--- |
| `BgCanvas` | Right diff canvas, primary reading surface | `#FFFFFF` | `#141517` | `Theme.Background` |
| `BgPane` | Middle pane (Changes / Branch / History), sticky headers | `#F7F7F5` | `#1A1B1E` | — |
| `BgSidebar` | Left pane fallback (when `!c.Vibrancy()`) & toolbar base | `#F2F2EF` | `#17181B` | — |
| `BgElevated` | Modals, popovers, dropdown menus, collapsed large-file card | `#FFFFFF` | `#222428` | `Theme.Surface` (elevated) |
| `BgControl` | Default button / chip / segmented pill face | `#ECECE8` | `#26282D` | `Theme.Surface` |
| `BgHover` | Row hover & chromeless toolbar button hover | `rgba(24, 24, 27, 0.05)` (`#EFEFED`) | `rgba(255, 255, 255, 0.06)` (`#24262B`) | `Theme.SurfaceHover` |
| `BgPressed` | Active pointer press on rows/buttons | `rgba(24, 24, 27, 0.09)` (`#E5E5E1`) | `rgba(255, 255, 255, 0.10)` (`#2C2E34`) | `Theme.SurfacePressed` |
| `BgSelected` | Selected repo / worktree / file row (active window) | `rgba(15, 118, 110, 0.11)` | `rgba(46, 196, 182, 0.16)` | Custom row fill |
| `BgSelectedInactive` | Selected row when `!c.WindowActive()` | `rgba(24, 24, 27, 0.07)` | `rgba(255, 255, 255, 0.08)` | `Theme.InactiveAccent` |
| `BgInput` | Recessed search field, commit textarea, segmented track | `#EDEDEA` | `#101113` | Custom input fill |
| `BorderHairline` | `1px` pane dividers, toolbar rule, row separators | `rgba(24, 24, 27, 0.09)` | `rgba(255, 255, 255, 0.08)` | `Theme.Border` |
| `BorderStrong` | Input outlines, button borders, modal outer ring | `rgba(24, 24, 27, 0.16)` | `rgba(255, 255, 255, 0.15)` | — |
| `BorderFocus` | Keyboard focus ring (`FocusRingWidth: 2`, `Offset: 1`) | `rgba(15, 118, 110, 0.55)` | `rgba(46, 196, 182, 0.60)` | `Theme.Focus` |
| `TextPrimary` | Repo names, filenames, diff code, primary labels | `#18191B` | `#ECEEF2` | `Theme.Text` |
| `TextSecondary` | Branch names, hunk function context, commit authors | `#4E525A` | `#A6ACB8` | — |
| `TextMuted` | Line numbers, timestamps, empty hints, dir prefixes | `#7A808A` | `#6E7480` | `Theme.TextMuted` |
| `TextInverse` | Text on primary accent buttons & inverse tooltips | `#FFFFFF` | `#FFFFFF` | `Theme.AccentText` |
| `ToastBg` / `ToastText` | Inverse floating toast / tooltip surface | `#1C1E22` / `#F4F5F7` | `#282B31` / `#F2F4F8` | `Theme.Inverse` / `InverseText` |
| `Backdrop` | Modal dimming veil (`DialogBase`) | `rgba(15, 17, 21, 0.28)` | `rgba(0, 0, 0, 0.56)` | — |

### 3.2 Semantic, Brand & Git Status Tokens

Brand accent is **Grove Pine-Teal** — distinctive, calm, high-contrast, and cleanly separated from Diff Green (`Added`) and Diff Crimson (`Removed`).

| Token | Role | Light Mode (Hex / RGBA) | Dark Mode (Hex / RGBA) |
| :--- | :--- | :--- | :--- |
| `Accent` | Active icons, links, active tab/border, focus cues | `#0F766E` | `#2EC4B6` |
| `AccentFill` | Primary button fill (`Commit`, `Run Maintenance`) | `#0F766E` | `#168074` |
| `AccentHover` | Primary button hover | `#0D645D` | `#1C9688` |
| `AccentPressed` | Primary button pressed | `#0A524C` | `#116A60` |
| `Selection` | Text selection highlight (`Theme.Selection`) | `rgba(15, 118, 110, 0.22)` | `rgba(46, 196, 182, 0.30)` |
| `Added` | `+` sign, `A` status badge, `+N` counter, gutter bar | `#1A7F37` | `#3FB950` |
| `AddedBg` | Added diff line full-row tint | `rgba(26, 127, 55, 0.10)` (`#EAF7EE`) | `rgba(63, 185, 80, 0.13)` (`#17291E`) |
| `AddedWordBg` | Intra-line added word highlight | `rgba(26, 127, 55, 0.24)` (`#C3E9CE`) | `rgba(63, 185, 80, 0.30)` (`#234B2D`) |
| `Removed` | `-` sign, `D` status badge, `-M` counter, Discard danger | `#CF222E` | `#F85149` |
| `RemovedBg` | Removed diff line full-row tint | `rgba(207, 34, 46, 0.09)` (`#FDEEEF`) | `rgba(248, 81, 73, 0.13)` (`#2D181B`) |
| `RemovedWordBg` | Intra-line removed word highlight | `rgba(207, 34, 46, 0.22)` (`#FAC8CC`) | `rgba(248, 81, 73, 0.30)` (`#562428`) |
| `Modified` | `M` status badge, dirty indicator dot | `#B45309` | `#E3A02B` |
| `Untracked` | `?` status badge & untracked counter | `#6B7280` | `#8B949E` |
| `Renamed` | `R` status badge, moved-file indicator | `#6D28D9` | `#A78BFA` |
| `Ahead` | `↑N` commits ahead of upstream | `#0F766E` | `#38BDF8` |
| `Behind` | `↓M` commits behind upstream | `#C2410C` | `#FB923C` |
| `HealthOK` | Healthy repo dot (`6px`) & OK pill | `#16A34A` | `#34D399` |
| `HealthWarn` | Repo warning (large `.git`/LFS, missing config, prunable wt) | `#D97706` | `#FBBF24` |
| `HealthErr` | Repo error (corrupt/unreadable/severe bloat) | `#DC2626` | `#F87171` |
| `WorktreeBadge` | Worktree count pill (`2wt`) & grafted branch text / bg | Text `#6D28D9` / Bg `rgba(109, 40, 217, 0.10)` | Text `#C4B5FD` / Bg `rgba(167, 139, 250, 0.14)` |
| `StagedBadge` | Staged counter (`S2`) & staged header pill text / bg | Text `#1A7F37` / Bg `rgba(26, 127, 55, 0.11)` | Text `#4ADE80` / Bg `rgba(74, 222, 128, 0.14)` |
| `HunkHeaderBg` | Diff `@@ ... @@` strip background | `#F3F5F7` | `#1C2026` |
| `HunkHeaderText` | Diff `@@ ... @@` range & function signature | `#57606A` | `#8B949E` |

### 3.3 Chroma Syntax Highlighting Token Palette (Shared GUI & TUI)
Designed to remain crisp **on top of `AddedBg` and `RemovedBg`** without clashing with green/red line washes (`internal/core/highlight/chroma.go` emits normalized semantic categories consumed by both `cmd/grove-gui/theme.go` and `cmd/grove/styles.go`):

| Syntax Category | Chroma TokenTypes | Light Hex | Dark Hex | Style |
| :--- | :--- | :--- | :--- | :--- |
| `SynKeyword` | `Keyword`, `KeywordDeclaration`, `KeywordNamespace`, `KeywordType` | `#9F1D5C` | `#F472B6` | Regular (500 optional) |
| `SynString` | `LiteralString`, `LiteralStringChar`, `LiteralStringInterpol` | `#0A5C36` | `#86EFAC` | Regular |
| `SynComment` | `Comment`, `CommentSingle`, `CommentMultiline`, `CommentPreproc` | `#6E7781` | `#6B7280` | Italic |
| `SynType` | `NameClass`, `NameNamespace`, `NameBuiltin`, `KeywordPseudo` | `#0550AE` | `#7DD3FC` | Regular |
| `SynFunction` | `NameFunction`, `NameFunctionMagic`, `NameDecorator` | `#6639BA` | `#C4B5FD` | Regular |
| `SynNumber` | `LiteralNumber`, `LiteralNumberFloat`, `LiteralNumberHex`, `KeywordConstant` | `#9A3412` | `#FDBA74` | Regular |
| `SynOperator` | `Operator`, `OperatorWord` | `#24292F` | `#CBD5E1` | Regular |
| `SynPunctuation` | `Punctuation` | `#57606A` | `#8B949E` | Regular |
| `SynAttribute` | `NameAttribute`, `NameTag`, `NameProperty` | `#0E7490` | `#5EEAD4` | Regular |
| `SynPlain` | `Text`, `Name`, `NameVariable`, fallback | `#18191B` | `#E6EDF3` | Regular |

---

## 4. Typography, Spacing & Geometry Scale

### 4.1 Typefaces
- **UI Sans**: System native SF Pro on macOS (`Theme.Font = ""`, automatic Core Text rendering with native CJK fallback).
- **Code / Monospace**: `"SF Mono, JetBrains Mono, Menlo, monospace"` (via `.Font("SF Mono, JetBrains Mono, Menlo, monospace")` or fallback `.Font("monospace")`). Always set `.TabSize(4)` on diff code lines.
- **Tabular Numerals**: Mandatory `.FontFeatures("tnum")` on all counters (`S2 U4 ?1`, `↑3 ↓1`, `+42 -8`), gutter line numbers, short commit hashes, and health MB/GB metrics.

### 4.2 Type Scale (Dense Workbench Ratio ~1.15–1.2, Hierarchy via Weight + Color)
| Role | Font | Size (DIP) | Weight | Line Height | Color Tier | Usage |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `ModalTitle` | Sans | `15px` | `600` | `20px` | `TextPrimary` | Health modal, Worktree Create/Remove titles |
| `SectionHeader` | Sans | `11px` | `600` | `16px` | `TextMuted` | Group headers (`PINEAPPLE`), `STAGED (3)`, uppercase `LetterSpacing(0.6)` |
| `BodyPrimary` | Sans | `13px` | `500` | `18px` | `TextPrimary` | Repo name, filename basename, commit subject, primary labels |
| `BodyRegular` | Sans | `12.5px` | `400` | `18px` | `TextSecondary` | Form labels, modal descriptions, directory subpaths |
| `Caption` | Sans | `11px` | `500` | `14px` | `TextMuted` | Relative time, author, filter counts, tooltips |
| `CodeDiff` | Mono | `12px` | `400` | `20px` (`FixedLineHeight(20)`) | Syntax / `TextPrimary` | Diff code lines, hunk headers (`11.5px`) |
| `CodeMeta` | Mono | `11px` | `500` | `14px` | Semantic / `TextMuted` | Branch pills, short SHA (`a1b2c3d`), `+N -M`, `↑↓`, gutter line numbers |

### 4.3 Spacing, Row Heights, Radii & Pane Geometry
- **Base Unit**: `4px` grid (`Theme.Spacing = 3` for compact built-in MyGo controls; explicit layout gaps strictly from `{2, 4, 6, 8, 12, 16, 20}`).
- **Row & Bar Heights (Fixed for O(1) Virtualization & Visual Rhythm)**:
  - Top titlebar / compact toolbar: **`36px`** (`max(c.TitleBar().Height, 36)`)
  - Pane sub-header / sticky diff file header: **`32px`**
  - Left-pane group header: **`24px`** (plus `8px` top margin between groups)
  - Left-pane repo row: **`28px`** (`Padding(0, 8)`, `Radius(6)`)
  - Left-pane indented worktree row: **`24px`** (`Padding(0, 8, 0, 22)`, `Radius(5)`)
  - Middle-pane changed file row: **`24px`** (`Padding(0, 8)`, `Radius(5)`)
  - Middle-pane history commit row: **`44px`** (2-line: hash+subject / author+time)
  - Right-pane hunk header row: **`28px`**
  - Right-pane diff code line: **`20px`** (`FixedLineHeight(20)`)
- **Corner Radius Scale (Concentric Rule: `outer = inner + pad`)**:
  - Status badges / branch pills / hunk buttons: **`4px`**
  - List rows / inputs / standard buttons / segmented items: **`6px`** (segmented outer track: `8px` with `2px` padding -> concentric `6px` inner pill)
  - Floating cards / toasts / popovers / large-file card: **`10px`**
  - Modals (`Health`, `Worktree Create`): **`12px`**
- **Window & Split-Pane Widths**:
  - Default Window: **`1360 × 860`** (Minimum: **`980 × 620`**)
  - Left Pane (`&state.LeftW`): Default **`280px`** · Min `220px` · Max `420px` · Double-click divider resets to `280px` (`.SplitReset(280)`)
  - Middle Pane (`&state.MidW`): Default **`260px`** · Min `210px` · Max `400px` · Double-click divider resets to `260px` (`.SplitReset(260)`)
  - Right Diff Canvas: **Fluid (`Grow(1)`)** · Min `480px`

---

## 5. View-by-View Layout & Component Blueprints (`cmd/grove-gui`)

### 5.1 Application Shell Wireframe
```text
┌───────────────────────────────────────────────────────────────────────────────────────────────┐
│ ● ● ● │  pineapple / client  ›  feat/wt-cache [wt]   │ [Cursor][lazygit][Fork][Term][Finder] [● OK] [↻] │ 36px Toolbar
├───────────────────────┬──────────────────────────┬────────────────────────────────────────────┤
│ [🔍 Search repos... ⌘K]│ [Changes | Branch | Hist]│ internal/core/diff/parser.go  M +42 -8 │[Uni|Spl][↗] │ 32px Sticky
│ [All][Dirty][WT][Hlth]├──────────────────────────┼────────────────────────────────────────────┤
│                       │ ▾ STAGED (2)    [Unstage]│ @@ -104,6 +104,14 @@ func ParseDiff() [Stage][Discard]│ 28px Hunk
│ ▾ PINEAPPLE (8)   [↓] │   A  diff/parser.go +42  │  104  104   func ParseDiff(r io.Reader) {  │ 20px Diff
│ ▾ ● client  main S2U1 │   M  diff/types.go  +6-2 │  105      -   return parseLegacy(r)        │
│   ├─ feat/wt  ● Mgd ✕ │ ▾ UNSTAGED (3)   [Stage] │       105 +   return parseStreaming(r)     │
│   └─ fix/lfs    Prn ✕ │   M  ui/sidebar.go +18-4 │       106 +     // guard >500KB files      │
│   ● server  dev  ↑2   │   ?  cmd/main.go    +94  │  106  107   }                              │
│                       ├──────────────────────────┤                                            │
│ ▾ MIWU (6)        [↓] │ [Commit message...     ] │  ... (virtualized ~60–100 visible rows) ...│
│   ▲ assets  dev  17GB │ [ ] Amend   [Commit]     │                                            │
│                       │ [Push ↑2]   [Open MR ↗]  │                                            │
└───────────────────────┴──────────────────────────┴────────────────────────────────────────────┘
       280px (Split)             260px (Split)                     Fluid (Grow 1)
```

### 5.2 Top Titlebar & Compact Toolbar (`36px`)
- **Structure**: `ui.Row(c).Height(max(bar.Height, 36)).Padding(0, bar.Right+10, 0, bar.Left+12).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderHairline).DragWindow()`.
- **Left Zone (Active Context Breadcrumb)**:
  - Compact workspace summary pill when no repo selected (`24 repos · 5 dirty · 7 wt`), OR active breadcrumb: `group` (`TextMuted`) `/` `repo` (`TextPrimary`, 600) `›` `branch` (mono `11px` pill in `BgControl`; appends `WorktreeBadge` `wt` tag when inspecting a linked worktree, or amber `HEAD@a1b2c3` when detached).
- **Spacer**: `ui.Spacer(c)` (draggable window region).
- **Right Zone (Quiet Action Strip, `Gap(4)`)**:
  - **External Openers** (chromeless `24px` icon+tooltip buttons inside `ui.Toolbar`, using SF Symbols with SVG fallbacks):
    - `Cursor` (`chevron.left.forwardslash.chevron.right`), `lazygit` (`terminal`), `Fork` (`arrow.triangle.branch`), `Terminal` (`apple.terminal`), `Finder` (`folder`). All operate on the **currently selected repo or worktree directory**.
  - `1px × 14px` vertical hairline separator (`BorderHairline`).
  - **Health Pill Button**: Compact `24px` pill showing a `6px` dot (`HealthOK`/`Warn`/`Err`) + count when warnings > 0 (e.g. `2 warnings` in amber text on translucent amber bg) or `Healthy` in `TextMuted`. Click opens Health Modal (`Cmd+H`).
  - **Manual Refresh Button (`Cmd+R`)**: `24px` icon button (`arrow.clockwise`). Swaps to `12px` `ui.Spinner(c)` while `state.Scanning` is true.

### 5.3 Left Pane — Workspace & Worktree Tree (`280px`)
- **Background**: Transparent when `c.Vibrancy()` (revealing native macOS `VibrancySidebar`), otherwise `BgSidebar`. Right border `1px` `BorderHairline`.
- **Top Control Stack (`Padding(8, 8, 6, 8)`, `Gap(6)`)**:
  1. `ui.SearchField(c, &state.Query).Placeholder("Filter repos, branches… (⌘K)")` (`Height(26)`, recessed `BgInput`, `Radius(6)`).
  2. **Segmented Filter Bar**: `ui.SegmentedBase(c, &state.FilterTab, 4)` (`FillEqually`, `Height(24)`, `BgInput` track with `Radius(8)` & `Padding(2)`): `All` · `Dirty` · `WT` · `Health`. Active segment lifts to `BgElevated` (`Radius(6)`, `TextPrimary`, 600).
- **Virtualized Tree (`ui.List` over flattened visible nodes: GroupHeader | RepoRow | WorktreeRow)**:
  - **Group Header (`24px`, `Margin(8, 0, 2, 0)`, `Padding(0, 8)`)**:
    - Disclosure chevron (`10px`, rotates `90°` when expanded) + Group Name uppercase (`11px`, 600, `TextMuted`, `LetterSpacing(0.6)`) + count (`(8)` in `TextMuted`).
    - Right edge: compact `Fetch` icon button (`arrow.down.circle`, `20×20px`, shown on hover or while batch-fetching; turns into `ui.Spinner(c)` + `3/8` tabular counter while `BatchFetch` runs) + right-click context menu (`Fetch Group`, `Pull --ff-only Group`, `Check Health`).
  - **Repository Row (`28px`, `Padding(0, 8)`, `Margin(0, 4)`, `Radius(6)`)**:
    - Left cluster: `14px` disclosure chevron (only visible/clickable if `WorktreeCount > 1`, otherwise `14px` spacer so names align strictly vertically!) + `6px` circular health/dirty dot + Repo Name (`13px`, 500, `TextPrimary`, `.SingleLine()`).
    - Mid-right: Compact branch tag (`11px` mono, `TextSecondary`, `.SingleLine()`, `MaxWidth(84)`) — shows subtle `⌘` or `@sha` in `Modified` color if detached HEAD.
    - Right-aligned **Tabular Telemetry Strip** (`Gap(4)`, `FontFeatures("tnum")`, `11px` mono):
      - Dirty counters rendered only when non-zero: `S2` (`StagedBadge`), `U4` (`Modified`), `?1` (`Untracked`).
      - Ahead/Behind rendered only when non-zero: `↑3` (`Ahead`), `↓1` (`Behind`).
      - Worktree badge pill rendered only when `WorktreeCount > 1`: `2wt` (`WorktreeBadge`, `Padding(1, 5)`, `Radius(4)`).
    - States: Default transparent · Hover `BgHover` · Selected `BgSelected` (with `2px` left `Accent` indicator pill inside row; drops to `BgSelectedInactive` when `!c.WindowActive()`).
    - Context Menu (`.ContextMenu`): `Refresh Repo`, `Fetch`, `New Worktree…`, `Inspect Health…`, divider, `Open in Cursor`, `Open in lazygit`, `Open in Fork`, `Open in Terminal`, `Reveal in Finder`.
  - **Indented Worktree Row (`24px`, `Padding(0, 8, 0, 24)`, `Margin(0, 4)`, `Radius(5)`)**:
    - **Graft Rail** drawn in `Draw(p, r)`: `1px` vertical line (`BorderStrong`) at `x = 15px` from top to bottom (half-height on last child) + `6px` horizontal branch tick to `x = 21px`.
    - Content: Branch name (`11.5px` mono, `TextSecondary`, `TextPrimary` when selected, `.SingleLine().Grow(1)`) + `5px` `Modified` dirty dot (if dirty) + compact pill (`Merged` in `HealthOK` subtle tint, or `Prunable` in `HealthWarn` subtle tint) + hover-revealed `18×18px` quick-clean trash button (`trash`, `Tooltip("Safe Remove Worktree")`).

### 5.4 Middle Pane — Changes / Branch Review / History (`260px`)
- **Background**: Opaque `BgPane`. Right border `1px` `BorderHairline`.
- **Top Mode Switcher (`32px`, `Padding(4, 8)`, bottom `1px` `BorderHairline`)**:
  - `ui.Segmented(c, &state.MiddleTab, "Changes", "Branch", "History").FillEqually()` (custom styled `24px` height, `12px` font).
- **Mode A — `Changes` Tab**:
  - Sub-toolbar (`24px`, `Padding(0, 8)`): total stats (`5 files · +142 -28` tabular mono) + right-aligned `Flat / Tree` view toggle icon button.
  - Scrollable/Virtualized Change Sections (`Grow(1)`):
    - **Collapsible Section Header (`24px`, `BgPane`, `Sticky().Top(0)`)**: Chevron + `STAGED (N)` (`StagedBadge` tint) or `UNSTAGED (M)` (`TextMuted`) + right-side hover/persistent `Unstage All` / `Stage All` text-pill button (`11px`).
    - **Changed File Row (`24px`, `Padding(0, 8)`, `Radius(5)`)**:
      - `16px` monospace status letter (`M` `Modified`, `A` `Added`, `D` `Removed`, `R` `Renamed`, `?` `Untracked`, bold `11px`).
      - Filename basename (`12.5px`, `TextPrimary`, `.SingleLine()`) + muted parent dir (`11px`, `TextMuted`, `.SingleLine()`, hidden when narrow).
      - Right edge: tabular `+N -M` (`11px` mono) + `24×3px` mini proportional green/red bar drawn via `Painter.Fill`. On row hover, reveals compact `18px` `+` (Stage) / `-` (Unstage) and `↩` (Discard, opens `AlertDialog`) action pills.
  - **Bottom Sticky Commit Dock (`Padding(8)`, top `1px` `BorderHairline`, `BgPane`)**:
    - `ui.TextArea(c, &state.CommitMsg).Lines(2, 5).Placeholder("Commit message… (⌘⏎)")` (`BgInput`, `Border(1, BorderStrong)`, `Radius(6)`, `12.5px`).
    - Row 1 (`Gap(8)`): `ui.Checkbox(c, &state.Amend, "Amend")` (`11.5px`) + `ui.Spacer(c)` + `ui.PrimaryButton(c, "Commit")` (disabled when staged == 0 && !amend, or msg empty).
    - Row 2 (`Gap(6)`): `ui.Button(c, "Push ↑2").Grow(1)` (shows ahead count, auto `-u origin <branch>` if no upstream) + `ui.Button(c, "Open MR ↗")` (opens parsed GitLab/GitHub compare URL in browser).
- **Mode B — `Branch` Tab (Branch Review: `<base>...HEAD`)**:
  - Top context banner (`Padding(8)`, `BgSelected` subtle tint, bottom `1px` `BorderHairline`): mono pill `develop...HEAD` + summary `14 files · +418 -96` + subtle label `Agent Branch Review (read-only)`.
  - Virtualized list of all files changed across the branch vs base (same `24px` file row without stage/discard controls). Clicking any file loads `GetBranchDiff` into the right pane.
- **Mode C — `History` Tab (Paginated Commit Log)**:
  - Compact filter bar (`Padding(6, 8)`): `ui.SearchField(c, &state.LogQuery).Placeholder("Filter commits, author, path…")`.
  - Virtualized `ui.List` (`NearEnd: 25`, `EndReached` loads next `200` commits via `HistoryService.ListCommits`).
  - **Commit Row (`44px`, `Padding(6, 8)`, bottom `1px` subtle divider)**:
    - Line 1: `7-char` short SHA (`11px` mono, `Accent`, `tnum`) + subject (`12.5px`, 500, `TextPrimary`, `.SingleLine()`).
    - Line 2: Author (`11px`, `TextSecondary`) + `Spacer` + relative time (`2h ago`, `11px`, `TextMuted`, `tnum`).
  - When a commit is selected, a resizable bottom sub-split (`ui.SplitVertical`, default `180px`) lists the commit's changed files (`GetCommitFiles`); clicking a file renders `GetCommitFileDiff` in the right pane.

### 5.5 Right Pane — Virtualized Diff Viewer (`Fluid`)
- **Background**: Pure `BgCanvas`.
- **Sticky File Header Bar (`32px`, `BgPane`, bottom `1px` `BorderHairline`, `Padding(0, 12)`)**:
  - Left: Status badge (`M`/`A`/`D`/`R`/`?`) + relative path (`dir/` in `TextMuted` + `filename.go` in `TextPrimary` 600, mono `12px`, `.SingleLine()`) + tabular `+42 -8` (`Added` / `Removed`).
  - Right (`Gap(6)`): `ui.Segmented(c, &state.DiffMode, "Unified", "Split")` (`Height(22)`, `11.5px`) + `Open in Cursor` compact icon button + `Copy Path` button.
- **Virtualized Diff Viewport (`ui.List` + horizontal scroll via `.RowWidth(maxLinePx)` + `.KeepScrollbars(true)`)**:
  - **Hunk Header Row (`28px`, `Bg: HunkHeaderBg`, top & bottom `1px` `BorderHairline`, `Padding(0, 12)`)**:
    - Left: `@@ -104,6 +104,14 @@` (`11.5px` mono, `Accent` muted) + enclosing symbol context (`func ParseDiff()`, `HunkHeaderText`).
    - Right (in `Changes` mode only, `Gap(4)`): compact `20px`-high pill buttons (`ButtonBase`, `Radius(4)`, `11px`):
      - Unstaged file: `Stage Hunk` (`BgControl` hover `AccentSubtle`) + `Discard` (hover `RemovedBg` + `Removed` text; triggers `AlertDialog`).
      - Staged file: `Unstage Hunk`.
  - **Diff Code Row — Unified Mode (`20px` fixed height)**:
    - Old Line # (`44px` right-aligned mono `11px` `TextMuted`, `tnum`) + New Line # (`44px` right-aligned mono `11px` `TextMuted`, `tnum`) + `1px` gutter hairline.
    - `2px` left status bar (`Added` / `Removed` / transparent) + `16px` centered sign (`+` / `-` / ` `) + code content rendered with `ui.RichText(c, chromaSpans...).Font("SF Mono, JetBrains Mono, Menlo, monospace").FontSize(12).FixedLineHeight(20).NoWrap().TabSize(4)`.
    - Row background: `AddedBg` for additions, `RemovedBg` for deletions, `BgCanvas` for context. Intra-line changed tokens wrap with `ui.Span{Background: AddedWordBg / RemovedWordBg, Radius: 2}`.
  - **Diff Code Row — Side-by-Side Mode (`20px` fixed height)**:
    - Two equal `50%` columns (`Grow(1)`) separated by `1px` `BorderHairline`.
    - Left column: Old Line # (`42px`) + sign (`-`) + old tokens (`RemovedBg`, or subtle `Stripes` / `BgPane` filler for pure-insertion empty slots).
    - Right column: New Line # (`42px`) + sign (`+`) + new tokens (`AddedBg`, or subtle filler for pure-deletion empty slots).
- **Large-File & Binary Protection Card (`>500 KB` or `>5,000 lines` or binary)**:
  - Centered inside `BgCanvas` (`MaxWidth(420)`, `Padding(20)`, `Radius(10)`, `BgElevated`, `Border(1, BorderStrong)`):
    - Icon (`doc.text.magnifyingglass` or `cube`) + Title (`Large diff collapsed — 1.4 MB (12,840 lines)` or `Binary file changed — 4.2 MB`).
    - Calm explanation (`Collapsed to keep Metal frame latency under 16ms.`).
    - Actions: `ui.PrimaryButton(c, "Force Load Diff")` (for text files) + `ui.Button(c, "Open in Cursor")` / `Open in Fork`.
- **Crisp Empty States**:
  - *No repo selected*: Centered Grove mark + `Select a repository or press ⌘K to jump` + keybinding hint row.
  - *Clean working tree*: Centered `HealthOK` check icon + `Working tree clean on <branch>` + quick buttons `[Review Branch vs develop]` and `[View Commit History]`.
  - *No search matches*: `No repositories match "<query>"` + `[Clear Filter]` button.

### 5.6 Modals & Feedback Systems
1. **Health Inspection & One-Click Maintenance Modal (`ui.DialogBase`, `Width(640)`, `Radius(12)`, `BgElevated`, `Shadow(0, 18, 48, 0, rgba(0,0,0,0.28))`)**:
   - **Header**: Title `Repository Health — <repo>` + overall severity badge + close `×` button.
   - **4-Cell Metrics Strip** (`ui.Grid`, 4 equal columns, `Gap(8)`):
     - `.git/objects` (`8.2 GB`, `ui.Meter` colored by `warn_git_mb`), `.git/lfs` (`4.6 GB`), `Prunable Worktrees` (`3`), `Hidden Agent Refs` (`142`).
   - **Big-Repo Optimization Pills**: Compact inline checklist showing current status (`✓` green / `○` muted) of `core.untrackedCache`, `core.commitGraph`, `feature.manyFiles`, and (when files `>= 10,000`) `core.fsmonitor`.
   - **Protected Refs Safety Banner** (`Padding(8, 10)`, `Radius(6)`, `BgPane`, `Border(1, BorderHairline)`): Lock icon + explicit copy: `Hardcoded safe list — never touched: refs/heads/*, refs/remotes/*, refs/tags/*, refs/stash, refs/orca/*, refs/archive/*`.
   - **Maintenance Checklist (`ui.Checkbox` items, selectable individually or via "Select Recommended")**:
     - `Prune stale LFS cache (git lfs prune)`
     - `Prune zombie worktrees (git worktree prune)`
     - `Clean legacy hidden refs (refs/t3/*, refs/jj/*, refs/codex/*, refs/codex-backup/*)`
     - `Repack refs & write commit-graph`
     - `Enable big-repo speed config`
     - `Run git gc --auto` (plus secondary unchecked option `Full GC (--prune=now)` with caution caption)
   - **Footer**: Live `ui.Progress(c, pct)` + reclaimed space summary (`Reclaimed 1.84 GB in 4.2s`) on left; `Cancel` + `ui.PrimaryButton(c, "Run Maintenance")` on right.
2. **Worktree Create Modal (`ui.Modal`, `Width(440)`)**:
   - `Branch name` (`ui.TextInput` with `.AutoFocus()`), `Base ref` (`develop` / `main` default), live read-only **Target Path Preview** in recessed mono box (`../grove-wt/feat-xyz`), and `Cancel` / `Create Worktree`.
3. **Worktree Safe-Remove & Discard Confirmations (`ui.AlertDialog` / `ui.DialogBase`)**:
   - *Clean Worktree*: Shows path, branch, merged status, checkbox `Also delete merged local branch <branch>`, and `Remove Worktree`.
   - *Dirty Worktree (`ErrWorktreeDirty`)*: Prominent `HealthWarn`/`Removed` banner listing dirty file count; blocks removal unless user explicitly ticks `Force remove dirty worktree (uncommitted changes will be lost)` and clicks destructive red `Force Remove`.
   - *Discard File/Hunk*: `ui.AlertDialog` (`"Discard changes in <file>?"`, `"Unstaged changes will be permanently lost."`, `"Cancel"`, `"Discard"`).
4. **Toasts (`ui.ToastViewportBase`)**:
   - Bottom-right stack (`Padding(16)`, `Gap(8)`, max 3 visible, `Radius(10)`, `ToastBg` / `ToastText`, `Border(1, BorderStrong)`, `Shadow(0, 8, 24, 0, rgba(0,0,0,0.22))`).
   - Left `14px` status icon (`Info` Accent / `Success` HealthOK / `Warning` HealthWarn / `Error` Removed) + `Title` (12.5px 500) + optional `Description` (11.5px muted) + optional action button (`c.ToastAction`, e.g. `Open MR`, `Retry`) + `×` close button. Default `4s` timeout; errors with action use `8s`; pauses while hovered.

---

## 6. TUI Visual System (`cmd/grove` Bubble Tea + Lipgloss)

The terminal TUI is the **keyboard-native twin** of `grove-gui`, sharing the exact same color semantics, tabular telemetry, worktree graft rail, and `alecthomas/chroma` token palette.

### 6.1 Harmonized Lipgloss Palette (`cmd/grove/styles.go`)
Uses `lipgloss.AdaptiveColor{Light, Dark}` (TrueColor hex matching Section 3; Lipgloss automatically degrades to ANSI-256/ANSI-16 on constrained terminals and strips ANSI when `NO_COLOR` is set):

| Style Token | Light Hex | Dark Hex | ANSI-256 Fallback | Usage |
| :--- | :--- | :--- | :--- | :--- |
| `Accent` | `#0F766E` | `#2EC4B6` | `30` / `43` | Active group tab, selected row marker `▌`, focused pane border |
| `TextPrimary` | `#18191B` | `#ECEEF2` | `234` / `255` | Repo name, filename, active tab label |
| `TextSecondary` | `#4E525A` | `#A6ACB8` | `240` / `248` | Branch name, author, inactive tab |
| `TextMuted` | `#7A808A` | `#6E7480` | `244` / `242` | Borders, graft rails, line numbers, footer key descriptions |
| `SelectedBg` | `#E6F4F2` | `#1E2E2E` | `194` / `23` | Highlighted repo/worktree/file row |
| `BorderSubtle` | `#D4D4D8` | `#32353C` | `252` / `237` | Unfocused pane borders & horizontal rules |
| `Added` / `AddedBg` | `#1A7F37` / `#EAF7EE` | `#3FB950` / `#17291E` | `28` / `77` | `+` diff lines, `S` staged count, `A` files |
| `Removed` / `RemovedBg` | `#CF222E` / `#FDEEEF` | `#F85149` / `#2D181B` | `160` / `203` | `-` diff lines, `D` files, destructive prompts |
| `Modified` | `#B45309` | `#E3A02B` | `136` / `178` | `U` unstaged count, `M` files, dirty dot |
| `Worktree` | `#6D28D9` | `#C4B5FD` | `92` / `183` | `2wt` pill, grafted worktree branch indicator |
| `Ahead` / `Behind` | `#0F766E` / `#C2410C` | `#38BDF8` / `#FB923C` | `39` / `208` | `↑N` / `↓M` upstream telemetry |
| `HealthOK`/`Warn`/`Err` | `#16A34A`/`#D97706`/`#DC2626` | `#34D399`/`#FBBF24`/`#F87171` | `42`/`214`/`203` | Health glyphs `●` / `▲` / `✕` |

### 6.2 Terminal Layout Skeleton (Responsive Width Breakpoints)
- **`width >= 110 cols` (Split Instrument Mode)**: Left Workspace/Worktree pane (`52%`, min `54 cols`) + `1-col` vertical rule (`│`) + Right Diff/Detail Preview pane (`48%`).
- **`width < 110 cols` (Focused List Mode)**: Full-width Workspace/Worktree list; pressing `Tab` or `p` toggles full-screen Diff Preview.

```text
 GROVE  [1 pineapple]  2 miwu  3 common  0 all                 24 repos · 5 dirty · 7 wt · [Dirty Only]
──────────────────────────────────────────────────────────────────────────────────────────────────────────
 ▌▾ ● client           main          S2 U1 ?1   ↑2     2wt │ internal/core/diff/parser.go        +42 -8
    ├─ feat/wt-cache   ● merged                            │ @@ -104,6 +104,14 @@ func ParseDiff()
    └─ fix/lfs-gc        prunable                          │ 104 104   func ParseDiff(r io.Reader) {
    ● server           develop                  ↑1         │ 105     -   return parseLegacy(r)
    ▲ assets           develop       U4         ↓3         │     105 +   return parseStreaming(r)
    ● shared-proto     main                                │     106 +     // guard >500KB files
                                                           │ 106 107   }
──────────────────────────────────────────────────────────────────────────────────────────────────────────
 j/k move · Space wt · Enter lazygit · w clean · f fork · o cursor · d dirty · / search · F fetch · H health · q quit
```

### 6.3 TUI Component Specifications
1. **Top Header Bar (`1 line`)**:
   - Left: Bold `GROVE` brand badge (`Accent`) + numbered group tabs (`1 pineapple`, `2 miwu`, `3 common`, `0 all` — active tab bold with `Accent` underline or pill; matches `1/2/3/0` hotkeys from `DESIGN.md` §7.2).
   - Right: Compact totals (`24 repos · 5 dirty · 7 wt`) + active filter badge (`[Dirty]` / `[/query]`) + scanning spinner (`⠋ fetching 3/8`).
2. **Aligned Single-Line Repo Rows & Indented Worktree Tree**:
   - **Unicode-safe glyphs** (no Nerd Font required): Health `●` (OK) / `▲` (Warn) / `✕` (Err); Fold `▸` / `▾`; Selection bar `▌`; Graft rail `├─` / `└─`; Upstream `↑`/`↓`.
   - Fixed column widths dynamically calculated from pane width so `Repo Name`, `Branch`, `S/U/?`, `↑↓`, and `Nwt` align vertically like a ledger table.
   - Indented worktree rows appear directly under expanded repos (`Space`), showing branch, `●` dirty dot, `merged` (`HealthOK`) / `prunable` (`HealthWarn`) tags. Pressing `w` opens the Worktree Clean modal.
3. **Diff Preview Pane**:
   - Header line: relative file path + `+N -M` (`Added`/`Removed`) + `[u] unified / [s] split` indicator.
   - Body: Renders the exact same `chroma` tokens with Lipgloss foreground colors over `AddedBg` / `RemovedBg` line fills, plus right-aligned 4-digit line numbers (`TextMuted`).
   - Large/binary files render a bordered inline notice: `[Collapsed: 1.4 MB / 12,840 lines — press L to force load]`.
4. **Overlays (`lipgloss.Place` Centered, `lipgloss.RoundedBorder()` `╭─╮`, `Accent` Border)**:
   - **Health Modal (`H`)**: Key-value metrics table (`.git/objects`, `.git/lfs`, `prunable wt`, `hidden refs`), explicit protected-refs footer line, checkbox list (`Space` toggle, `Enter` run maintenance, `Esc` close).
   - **Worktree Clean Modal (`w`)**: Displays target path, branch, dirty check result (`ErrWorktreeDirty` blocks unless user presses `Shift+F` to confirm force remove), and optional `[x] delete merged branch`.
   - **Search Prompt (`/`)**: Replaces the bottom footer line in-place with `/ filter: <input>█` for zero layout jump.
5. **Bottom Keybinding Footer (`1 line`)**:
   - Keycap in `TextPrimary` bold + action label in `TextMuted`, separated by ` · `, truncating gracefully from lowest priority on narrow terminals. Always mirrors `DESIGN.md` §7.2 (`j/k`, `Enter` lazygit, `Space` wt, `w` clean, `f` Fork, `o` Cursor, `d` dirty, `/` search, `F` fetch, `r` refresh, `H` health, `1/2/3/0` group, `q` quit).
6. **Non-Interactive CLI Subcommands (`grove status|dirty|fetch|health|clean`)**:
   - Share the exact same `lipgloss` color tokens and tabular column alignment; automatically fall back to plain aligned TSV/columns when stdout is not a TTY or `NO_COLOR=1`.

---

## 7. V2 Fork-Style Workbench Upgrades (`cmd/grove-gui`)

> **Target**: Close the 3 daily-driver gaps vs **Fork** — (1) resizable split panes, (2) full-width visual commit graph with rails/curves/ref pills, and (3) complete Git sync & branch operations with calm conflict handling — while keeping Grove's calm, high-density borders-only instrument aesthetic and `0%` background polling.
> Every MyGo API cited below is verified against `github.com/egoist/mygo@v1.0.0-beta.4`.

### 7.1 Resizable Split Architecture (`mygo/ui.Split`)

#### Verified `mygo@v1.0.0-beta.4` Split API Contract
- **Constructors**:
  - `ui.Split(size *ui.Signal[float32], first, second func()) *ui.SplitElement` — horizontal, `size` in DIPs.
  - `ui.SplitVertical(size *ui.Signal[float32], first, second func()) *ui.SplitElement` — vertical, `size` in DIPs.
  - `ui.SplitPercent(size *ui.Signal[float32], first, second func()) *ui.SplitElement` — horizontal, `size` in `0..100`%.
  - `ui.SplitVerticalPercent(size *ui.Signal[float32], first, second func()) *ui.SplitElement` — vertical, `size` in `0..100`%.
- **Chained Methods on `*ui.SplitElement`**:
  - `.Limits(ui.SplitLimits{FirstMin, FirstMax, SecondMin, SecondMax})` — bounds are **always in DIPs**, even on `SplitPercent` / `SplitVerticalPercent` (minimums below MyGo's `40` DIP floor are clamped to `40`).
  - `.Reset(v float32)` — double-clicking the divider resets `size` to `v` (DIPs for `Split`/`SplitVertical`, percentage `0..100` for `*Percent`).
  - `.Second()` — optional; binds `size` to the second pane instead of the first.
  - `.Gap(v float32)` — optional; omits the idle `1px` line. **Do not call `.Gap(...)`** on Grove's pane splits.
- **Divider Styling & Hitbox Note (`split.go`)**:
  - `mygo@v1.0.0-beta.4` has **no `.Divider(...)` method** on `*ui.SplitElement`. Leaving `.Gap` unset gives Grove the exact native behavior for free:
    - **Idle**: `1px` divider painted in `style.Palette.Border` (`Theme.Border` = `p.BorderHairline`).
    - **Hover / Drag**: switches to `style.Palette.Accent` (`Theme.Accent` = `p.AccentFill`) with zero layout shift.
    - **Grab Hitbox & A11y**: built-in `6px` (`splitGrip = 6`) invisible absolute-positioned pointer handle centered over the `1px` rule (`CursorResizeEW` / `CursorResizeNS`), `RoleSplitter`, focusable keyboard arrows (`10` DIP step), and double-click `.Reset(...)`.
  - **Child Pane Rules**:
    - **Remove manual `HairlineV(p)` / `HairlineH(p)`** between panes separated by `ui.Split` / `ui.SplitVerticalPercent` to prevent double `2px` seams.
    - Replace fixed `s.Width(theme.SidebarWidth)` / `s.Width(theme.MiddlePaneWidth)` on child pane root containers (`Sidebar`, `ChangesPane`) with `s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)` so each pane tracks its split slot cleanly.
    - Every `*ui.SplitElement` gets `.Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0))`.

#### Persistent Signal Lifecycle (Must Live Outside `ui.Dynamic`)
Define a `views.SplitState` struct created **once** in `cmd/grove-gui/main.go` before mounting `ui.View(...)`, and pass `*views.SplitState` into `views.Root(vm, act, splits)` (with a nil-safe default fallback for unit tests in `views_test.go`):

```go
type SplitState struct {
    SidebarW      *ui.Signal[float32] // default 280 (DIPs)
    ChangesW      *ui.Signal[float32] // default 280 (DIPs)
    HistoryTopPct *ui.Signal[float32] // default 52 (percent, ~360px at 840px window)
    HistoryFilesW *ui.Signal[float32] // default 300 (DIPs)
}
```

- **Never allocate `ui.NewSignal` for split sizes inside `views.Root` or any `ui.Dynamic` closure**, or every `snapshot.Set(...)` redraw will snap panes back to defaults.
- **Drag-stability rule**: In `main.go`, prefer mounting the outer `ui.Split(splits.SidebarW, ...)` (and keeping `ui.Dynamic` inside the pane bodies / mode switcher slot rather than tearing down the outer `ui.Split` on every `snapshot.Set(...)`), so background scans or fetch completions never cancel an active divider drag (`splitState.dragging`).

#### Pane Hierarchy, Mode Switcher Placement & Split Limits
To prevent **History** from being trapped inside a narrow `260px` middle column, lift the `[Changes | Branch | History]` segmented control out of `ChangesPane` into a **`32px` Main Workspace Mode Bar** spanning the full width of the right-hand Main Workspace (directly below any active Conflict Banner):

```text
Mode A / B (Changes & Branch Review):
┌──────────────────────────────────────────────────────────────────────────────────────────┐
│ ● ● ● │ group / repo › main [wt]  │ [Fetch][Pull ↓2 ▾][Branches] │ [Cursor]..[Health][↻] │ 36px Toolbar
├──────────────────┬───────────────────────────────────────────────────────────────────────┤
│ Sidebar          │ [▲ Merge in progress · 2 conflicts    [Continue][Abort]|[Fork][Cursor]]│ 36px (only if active)
│ (280px default)  ├───────────────────────────────────────────────────────────────────────┤
│ 210..440px       │ [Changes 5 | Branch | History]                  5 files  [Tree/Flat]  │ 32px Mode Bar
│                  ├──────────────────────────┬────────────────────────────────────────────┤
│                  │ Changes / Branch Files   │ Diff Viewer (Hero Canvas)                  │
│                  │ (280px default)          │ (Fluid, min 360px)                         │
│                  │ 200..480px               │                                            │
│                  │ ── Sticky Commit Dock ── │                                            │
└──────────────────┴──────────────────────────┴────────────────────────────────────────────┘

Mode C (History — Fork-Style Vertical + Horizontal Split):
┌──────────────────┬───────────────────────────────────────────────────────────────────────┤
│ Sidebar          │ [Changes | Branch | History]  [Current|All] [Branch ▾] [🔍 Search...] │ 32px Mode Bar
│ (280px default)  ├───────────────────────────────────────────────────────────────────────┤
│ 210..440px       │ GRAPH │ COMMIT (Ref Pills + Subject)        │ AUTHOR    │ DATE  │ SHA │ 24px Header
│                  │ ●─┐   │ [HEAD→main][origin/main] Fix split  │ Sol       │ 12m   │a1b2c│ 26px Rows
│                  │ │ ●   │ [feat/graph] Add bezier lanes       │ Neon      │ 1h    │9f8e7│ (52% default,
│                  │ ├─┘   │ Merge branch 'feat/graph'           │ Sol       │ 3h    │4d3c2│  min 180px)
│                  ├──────────────────────────┬────────────────────────────────────────────┤
│                  │ Commit Detail Header     │ Commit File Diff Viewer                    │ (48% default,
│                  │ Subject / Msg / Parents  │ (Fluid, min 340px)                         │  min 180px)
│                  │ ── CHANGED FILES (4) ─── │                                            │
│                  │ (300px default, 200..520)│                                            │
└──────────────────┴──────────────────────────┴────────────────────────────────────────────┘
```

| Split | Constructor | Signal | Default / `.Reset` | `FirstMin` | `FirstMax` | `SecondMin` | `SecondMax` |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Outer Shell (`Sidebar \| Main`) | `ui.Split` | `SidebarW` | `280` DIPs | `210` | `440` | `560` | `0` (fluid) |
| Changes / Branch (`Files \| Diff`) | `ui.Split` | `ChangesW` | `280` DIPs | `200` | `480` | `360` | `0` (fluid) |
| History Vertical (`Graph / Detail`) | `ui.SplitVerticalPercent` | `HistoryTopPct` | `52` % (~`360px`) | `180` | `0` | `180` | `0` |
| History Bottom (`CommitFiles \| Diff`) | `ui.Split` | `HistoryFilesW` | `300` DIPs | `200` | `520` | `340` | `0` (fluid) |

---

### 7.2 Fork-Style Visual Commit Graph

#### Table Header, Virtualization & Row Anatomy (`26px`)
- **History Mode Bar (Right Zone of `32px` Mode Bar)**:
  - **Scope Segmented Toggle**: `Current` / `All` (`SegmentedControl`, compact `~128px`, switches between current HEAD log and `git log --all` so side branches and merges appear like Fork's *All Commits*).
  - **Branch Filter Pill**: compact `22px` pill (`Branch: All` or `Branch: <name> ×` when filtered to a single branch; clicking opens branch selector or clears).
  - **Search Input**: `ui.SearchField` (`Width(220)`, `Height(24)`, `BgInput`, `Radius(6)`, placeholder `"Filter commits, author:, path:…"`).
- **Sticky Table Column Header (`24px`, `BgPane`, bottom `1px` `BorderHairline`, `Padding(0, 10, 0, 6)`, `Gap(8)`)**:
  - Uppercase `11px` Semibold `TextMuted`, `LetterSpacing(0.5)`: `GRAPH` (matches computed graph column width) · `COMMIT` (`Grow(1)`) · `AUTHOR` (`110px`) · `DATE` (`76px`, right-aligned) · `HASH` (`64px`, right-aligned).
- **Virtualized Commit Table (`ui.List`)**:
  - `ui.List(rows, keyFn, rowFn).RowHeight(26).Overscan(14).NearEnd(25).EndReached(...)` over `BgCanvas`.
  - **Row States (`26px` fixed height, `Padding(0, 10, 0, 6)`, `Gap(8)`, `Align(Center)`)**:
    - Default: `BgCanvas` (clean, zero zebra noise behind vector rails).
    - Hover: `BgHover`.
    - Selected: `BgSelected` + `2px` left `p.Accent` vertical indicator bar.
  - **Footer**: When `vm.HasMoreCommits` is true, render a compact `28px` footer strip below the list (`BgPane`, top `1px` `BorderHairline`, centered `"Showing N commits · Load More"` `BtnSecondary`) in addition to automatic `EndReached` pagination.

| Column | Width | Alignment | Typography & Styling |
| :--- | :--- | :--- | :--- |
| **Graph** | Dynamic: `clamp(maxLanes*14 + 16, 44, 180)` | Left | `ui.Box().Draw(func(p *ui.Painter, r ui.Rect) { ... })`, `Height(26)`, `NoShrink(true)` |
| **Refs + Subject** | `Grow(1)`, `MinWidth(160)` | Left | Colored ref pills (max 3 + `+N` muted pill) + `12.5px` Sans (`500` regular / `600` `HEAD`), `TextPrimary`, `SingleLine`, `Ellipsis("…")` |
| **Author** | `110px` (`NoShrink(true)`) | Left | `11.5px` Sans, `TextSecondary`, `SingleLine`, `Ellipsis("…")` |
| **Date** | `76px` (`NoShrink(true)`) | Right (`s.End`) | `11px` Mono, `FontFeatures("tnum")`, `TextMuted`, relative (`now`, `12m`, `3h`, `5d`, `Nov 28`), full timestamp in tooltip |
| **Short Hash** | `64px` (`NoShrink(true)`) | Right (`s.End`) | `11px` Mono, `FontFeatures("tnum")`, `TextMuted` (`p.Accent` when selected), 7-char SHA |

#### Graph Canvas Geometry & Verified `mygo@v1.0.0-beta.4` Drawing Primitives
- **Lane Coordinates**:
  - `lanePitch = 14px`, `leftPad = 10px`, row center `cy = r.Y + r.H/2` (`+13px`).
  - Lane `k` center: `x(k) = r.X + 10 + float32(k)*14`.
  - Wrap all graph drawing in `p.Clip(r, 0, func() { ... })` so deep lane counts beyond `180px` clip cleanly without bleeding into ref pills.
- **Paint Order (Back-to-Front for Crisp Overlaps)**:
  1. **Pass-through & Straight Vertical Rails** (`fromLane == toLane`):
     - Use **`p.Line(x, r.Y, x, r.Y+r.H, 1.75, col)`** (verified in `paint.go:1206` — direct GPU quad, zero mask atlas pressure; extend `0.5px` beyond `r.Y` / `r.Y+r.H` inside the clip or align to full row span so adjacent `26px` rows join seamlessly at `2x` Retina with zero hairline gaps).
     - Half-rails connecting to the row's commit node draw `r.Y -> cy` (incoming from newer child) or `cy -> r.Y+r.H` (outgoing to older parent).
  2. **Branch-Out & Merge-In Curves** (`fromLane != toLane`):
     - Build a `ui.Path` (`path.Reset()`, `path.Cap(ui.RoundCap)`):
       - **Full-row lane shift** (`y0 = r.Y`, `y1 = r.Y+r.H`, `midY = cy`): `path.MoveTo(x0, y0).CubeTo(x0, midY, x1, midY, x1, y1)`.
       - **Half-row merge-in / branch-out to commit node** (`(xNode, cy)` <-> `(xLane, yEdge)` where `yEdge` is `r.Y` or `r.Y+r.H`): `path.MoveTo(xNode, cy).CubeTo(xNode, (cy+yEdge)/2, xLane, (cy+yEdge)/2, xLane, yEdge)` (or `.QuadTo(xLane, cy, xLane, yEdge)` for tighter Fork-like elbows).
     - Stroke with **`p.StrokePath(&path, 1.75, edgeColor)`** (verified in `path.go:1064` — GPU-cached anti-aliased coverage mask). Batch same-color curves in a row into one `ui.Path` when possible.
  3. **Commit Node Halo + Dot** (drawn last so nodes sit crisply above rails):
     - **Halo**: `p.Fill(ui.Rect{X: cx - 5, Y: cy - 5, W: 10, H: 10}, rowBg, 5)` (`rowBg` = `BgCanvas`, `BgHover`, or `BgSelected` blended over `BgCanvas`) to carve a clean `1.5px` breathing ring around the dot where rails meet.
     - **Regular Commit**: filled circle, radius `3.5px` — **`p.Fill(ui.Rect{X: cx - 3.5, Y: cy - 3.5, W: 7, H: 7}, laneCol, 3.5)`** (GPU rounded-rect shader, zero atlas slots!).
     - **Merge Commit (`len(Parents) > 1`)**: hollow ringed node, radius `4.0px` — `p.Fill(ui.Rect{X: cx - 4, Y: cy - 4, W: 8, H: 8}, rowBg, 4)` + **`p.Border(ui.Rect{X: cx - 4, Y: cy - 4, W: 8, H: 8}, laneCol, 1.75, 4)`** (verified in `paint.go:1130`).
     - **`HEAD` Commit**: double-ring anchor — outer `5.5px` ring (`p.Border(ui.Rect{X: cx - 5.5, Y: cy - 5.5, W: 11, H: 11}, laneCol, 1.5, 5.5)`) + inner solid `2.75px` core (`p.Fill(ui.Rect{X: cx - 2.75, Y: cy - 2.75, W: 5.5, H: 5.5}, laneCol, 2.75)`).
     - *(Alternative vector circle API if needed: `path.Circle(cx, cy, r)` + `p.FillPath` / `p.StrokePath`, verified in `path.go:286, 1051`.)*

#### 8-Color Harmonious Lane Palette (`theme.Palette.GraphLanes [8]style.Color`)
Indexed by `laneColorIdx % 8`. Calibrated for WCAG clarity over both `BgCanvas` and `BgSelected` without clashing with Grove's neutral surfaces:

| Index | Role / Hue | Light Mode Hex | Dark Mode Hex |
| :--- | :--- | :--- | :--- |
| `0` | Primary / Main (Pine-Teal) | `#0F766E` | `#2EC4B6` |
| `1` | Cobalt Blue | `#2563EB` | `#60A5FA` |
| `2` | Royal Violet | `#7C3AED` | `#A78BFA` |
| `3` | Warm Amber | `#D97706` | `#FBBF24` |
| `4` | Rose Crimson | `#E11D48` | `#FB7185` |
| `5` | Emerald Green | `#16A34A` | `#4ADE80` |
| `6` | Cyan Sky | `#0891B2` | `#38BDF8` |
| `7` | Burnt Coral | `#EA580C` | `#FB923C` |

#### Commit Ref Pills (`Height(18)`, `Padding(0, 5)`, `Radius(4)`, `11px` Mono, `MaxWidth(130)` + `Ellipsis`)
| Ref Type | Example | Light Mode (Fg / Bg / Border) | Dark Mode (Fg / Bg / Border) |
| :--- | :--- | :--- | :--- |
| **`HEAD` / Current Branch** | `HEAD → main` or `● main` | `#FFFFFF` / `AccentFill` (`#0F766E`) / none | `#FFFFFF` / `AccentFill` (`#168074`) / none |
| **Local Branch** | `feat/split` | `laneCol` / `laneCol.Alpha(0.12)` / `laneCol.Alpha(0.32)` | `laneCol` / `laneCol.Alpha(0.16)` / `laneCol.Alpha(0.35)` |
| **Remote Branch** | `origin/main` | `TextSecondary` / `BgControl` / `BorderStrong` | `TextSecondary` / `BgControl` / `BorderStrong` |
| **Tag** | `v1.2.0` | `#B45309` / `rgba(217,119,6,0.12)` / `rgba(217,119,6,0.30)` | `#FBBF24` / `rgba(251,191,36,0.14)` / `rgba(251,191,36,0.30)` |

#### Bottom-Left Commit Detail Header & Changed Files Panel (`300px` default)
1. **Commit Detail Header** (`BgPane`, `Padding(10, 12)`, `Gap(5)`, bottom `1px` `BorderHairline`, `NoShrink(true)`):
   - **Subject**: `13px` Semibold `TextPrimary` (wraps up to 2 lines).
   - **Full Body Preview**: shown only when non-empty; scrollable `MaxHeight(72)`, `12px` `TextSecondary`, `BgInput` subtle inset (`Padding(6, 8)`, `Radius(5)`).
   - **Author & Date Line**: `Author` (`11.5px` Medium `TextPrimary`) + `·` + `2026-12-07 14:22 (2h ago)` (`11px` `TextMuted`, `FontFeatures("tnum")`).
   - **Hash & Parents Strip** (`Gap(5)`, `Wrap(true)`, `Align(Center)`):
     - Commit SHA pill (`a1b2c3d`, `p.Accent` on `p.AccentSubtle`, tooltip `"Click to copy full SHA"`).
     - `Parents:` muted label + clickable mono pills for each parent SHA (`f9e8d7c`, `1234abc`, `p.TextSecondary` on `p.BgControl`; clicking selects that parent commit in the graph).
2. **Changed Files List (`Grow(1)`, `MinHeight(0)`)**:
   - `24px` sub-header: `CHANGED FILES (N)` + tabular `+A -D` totals.
   - Scrollable/virtualized `24px` file rows (reusing `GitStatusBadge` + basename + muted dir + `+N -M`); clicking loads `GetCommitFileDiff` into the bottom-right Diff Viewer.

---

### 7.3 Fork-Style Sync & Branch Operations UI

#### 1. Toolbar Sync & Branch Strip (Restrained, Zero Clutter)
Inserted in the `36px` Top Toolbar between the Active Context Breadcrumb / Busy Pill and External Launchers, separated by `toolbarDivider(p)`:
- **`Fetch`** (`24px`, `BtnSecondary`, tooltip `"Fetch remotes (--prune)"`): runs single-repo `git fetch --prune`.
- **`Pull ▾` Context-Aware Split/Menu Control**:
  - Uses verified **`ui.SplitButton(pullLabel)`** (or styled `24px` button + **`Element.PopoverMenuButton(buildMenu, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4}, Panel: ..., Item: ...})`**):
    - Primary button click runs **`Pull (Fast-Forward Only)`** (`git pull --ff-only`).
    - When `repo.Behind > 0`, label becomes **`Pull ↓N`** with subtle `Behind` highlight (`p.Behind` text, `p.Behind.Alpha(0.12)` bg, `p.Behind.Alpha(0.30)` border, `FontFeatures("tnum")`). When `Behind == 0`, neutral `Pull`.
    - Trailing `▾` arrow opens a crisp in-window `ui.Menu` (`BgElevated`, `BorderStrong`, `Radius(8)`, `cardShadow`):
      1. `Fast-Forward Only` (`.Subtitle("git pull --ff-only · safe default")`)
      2. `Pull with Rebase` (`.Subtitle("git pull --rebase · replay local commits")`)
      3. `Pull with Merge` (`.Subtitle("git pull --no-rebase · preserve merge commit")`)
      4. `m.Separator()`
      5. `Fetch Remotes (--prune)`
      6. `Push` / `Push ↑N` (shown enabled when ahead or no upstream)
- **`Branches`** (`24px`, `BtnSecondary`, tooltip `"Switch, Fast-Forward, Merge, or Rebase branches (⌘B)"`): opens the **Branch Operations Modal**.

#### 2. Branch Operations Modal (`ui.DialogBase`, `Width(540)`, `MaxHeight(640)`)
Reuses the exact `HealthModal` `ui.DialogBase` overlay chrome (`BgElevated`, `Radius(12)`, `BorderStrong`, `modalShadow`, Escape/backdrop close):
- **Header (`Padding(14, 16)`)**: `Branch Operations — <repo>` (`15px` Semibold) + current branch badge (`Accent` on `AccentSubtle`) + close `×`.
- **Filter Strip (`Padding(10, 16)`, `Gap(8)`, bottom `1px` `BorderHairline`)**:
  - `ui.SearchField` (`Grow(1)`, `Height(26)`, `BgInput`, `"Filter local & remote branches…"`).
  - Compact scope `SegmentedControl`: `[All | Local | Remote]`.
- **Branch List (`Grow(1)`, `MinHeight(200)`, `Padding(6, 8)`)**:
  - Collapsible sections (`SectionHeader`): `LOCAL BRANCHES (N)` and `REMOTE BRANCHES (M)`.
  - **Branch Row (`30px`, `Padding(0, 10)`, `Radius(6)`, `Gap(6)`)**:
    - `6px` `p.Accent` dot on the current branch (blank `6px` spacer on others) + `Current` badge (`AccentSubtle`).
    - Branch name (`12.5px` Mono, `Semibold` if current, `TextPrimary` for local, `TextSecondary` for `origin/*`, `SingleLine`, `Ellipsis`).
    - Right-aligned telemetry (`Gap(5)`, `FontFeatures("tnum")`): `↑N` (`p.Ahead`), `↓M` (`p.Behind`), and `wt` badge (`WorktreeBadge`) if checked out in another linked worktree (hover tooltip explains which worktree holds it).
    - Clicking a row selects it as `targetBranch` (`BgSelected` + `2px` left `p.Accent` bar).
- **Sticky Action Footer (`BgPane`, top `1px` `BorderHairline`, `Padding(12, 16)`, `Gap(8)`)**:
  - Target summary line (`11.5px` `TextSecondary`): `Selected: <targetBranch>` (plus a calm `HealthWarn` notice if working tree has uncommitted changes).
  - Action buttons (`Gap(6)`, `Align(Center)`):
    - **`Switch`** (`BtnPrimary`; disabled if target == current or checked out in another worktree; creates tracking branch when targeting `origin/*`).
    - **`Fast-Forward`** (`BtnSecondary`; runs `git merge --ff-only <target>`, enabled when target != current).
    - **`Merge into <current>`** (`BtnSecondary`; runs `git merge <target>`).
    - **`Rebase onto <target>`** (`BtnSecondary`; runs `git rebase <target>`).

#### 3. Conflict / In-Progress Operation Banner (No Built-in 3-Way Editor per `DESIGN.md` §1.3)
Mounted full-width at the top of the **Main Workspace** (above the `32px` Mode Bar) whenever the selected repo/worktree has `MERGE_HEAD`, `REBASE_HEAD` (`rebase-merge` / `rebase-apply`), or `CHERRY_PICK_HEAD`:
- **Visual Spec (`MinHeight(36)`, `Padding(6, 12)`, `Gap(8)`, `Align(Center)`, bottom `1px` warning hairline)**:
  - **Light**: Bg `#FEF3C7` (`rgba(217, 119, 6, 0.12)` over `BgCanvas`), Border `rgba(217, 119, 6, 0.30)`, Accent `#B45309`, Body `#78350F`.
  - **Dark**: Bg `#262015` (`rgba(251, 191, 36, 0.12)` over `BgCanvas`), Border `rgba(251, 191, 36, 0.30)`, Accent `#FBBF24`, Body `#FDE68A`.
- **Content**:
  - Left (`Grow(1)`, `Gap(8)`, `Align(Center)`): `▲` warning glyph + title (`Merge in progress` / `Rebase in progress (2/4)` / `Cherry-pick in progress`) + status pill:
    - Unresolved conflicts > 0: `N conflicts` (`Removed` text on `RemovedBg`).
    - Unresolved conflicts == 0: `Ready to continue` (`HealthOK` text on `HealthOK.Alpha(0.14)`).
  - Right (`Gap(6)`, `NoShrink(true)`):
    - **`Continue`** (`BtnPrimary`, disabled while unresolved conflicts > 0, tooltip `"Resolve conflicts in Fork or Cursor first"`).
    - **`Abort`** (`BtnDanger`, cancels merge/rebase cleanly).
    - `toolbarDivider(p)`
    - **`Open in Fork`** (`BtnSecondary`) + **`Cursor`** (`BtnSecondary`).
- **Changes Pane Integration**: Unmerged files (`UU`/`AA`/`DD`/`U`) group into a top `CONFLICTS (N)` section above `STAGED` / `UNSTAGED` with a bold `U` badge in `p.Removed` on `p.RemovedBg`.

#### 4. Sidebar Quick Context (`↓N` Behind & Quick Sync Affordance)
- Preserves strict `28px` single-line repo rows (zero multi-line expansion):
  - When `repo.Behind > 0`, render **`↓N`** as a clickable tinted pill (`p.Behind` text, `p.Behind.Alpha(0.12)` bg, `Padding(0, 4)`, `Radius(4)`, `11px` Mono `tnum`, `CursorPointer`, tooltip `"N commits behind — click to Pull --ff-only"`) so users can pull behind repos in a single click directly from the sidebar.
  - When a repo has an in-progress merge/rebase, show a compact `merge` / `rebase` micro-badge (`HealthWarn` tint) in the telemetry strip.
  - Attach `Element.ContextMenu(func(m *ui.Menu) { ... })` to every repo row with: `Fetch (--prune)`, `Pull (Fast-Forward)`, `Pull (Rebase)`, `Branch Operations…`, `m.Separator()`, `New Worktree…`, `Inspect Health…`, `m.Separator()`, `Open in Fork`, `Open in Cursor`.

### 7.4 V2 Theme Token & Constant Additions (`cmd/grove-gui/theme/theme.go`)

| Category | Symbol | Value (Light / Dark or DIPs) |
| :--- | :--- | :--- |
| **Split Bounds** | `SidebarMinWidth` / `SidebarMaxWidth` / `SidebarWidth` | `210` / `440` / `280` |
| **Split Bounds** | `ChangesDefaultWidth` / `ChangesMinWidth` / `ChangesMaxWidth` / `DiffMinWidth` | `280` / `200` / `480` / `360` |
| **Split Bounds** | `HistoryTopDefaultPct` / `HistoryMinHeight` / `HistoryFilesDefaultWidth` / `HistoryFilesMinWidth` / `HistoryFilesMaxWidth` / `HistoryDiffMinWidth` | `52` / `180` / `300` / `200` / `520` / `340` |
| **Graph Geometry** | `CommitGraphRowHeight` / `CommitGraphLanePitch` / `CommitGraphMinWidth` / `CommitGraphMaxWidth` / `ConflictBannerHeight` | `26` / `14` / `44` / `180` / `36` |
| **Palette Colors** | `GraphLanes [8]style.Color` | See §7.2 8-color table above |
| **Palette Colors** | `TagBadge` / `TagBadgeBg` / `TagBadgeBorder` | Light `#B45309` / `rgba(217,119,6,0.12)` / `rgba(217,119,6,0.30)` · Dark `#FBBF24` / `rgba(251,191,36,0.14)` / `rgba(251,191,36,0.30)` |
| **Palette Colors** | `BannerWarnBg` / `BannerWarnBorder` / `BannerWarnText` | Light `#FEF3C7` / `rgba(217,119,6,0.30)` / `#78350F` · Dark `#262015` / `rgba(251,191,36,0.30)` / `#FDE68A` |
| **Palette Colors** | `BehindBg` | Light `rgba(194,65,12,0.12)` · Dark `rgba(251,146,60,0.14)` |

---

## 8. V3 Fork-Aligned Layout, Multi-Color Graph & Collapsible File Tree (`cmd/grove-gui`)

> **Target**: Align Grove's daily-driver reading ergonomics with **Fork** (as captured in the user's reference screenshot) — (1) dual-zone sidebar combining Grove's multi-repo workspace list with Fork's active-repo explorer (`Local Changes`, `All Commits`, `Branch Review`, `Branches`, `Remotes`, `Tags`), (2) `--date-order` default commit history table in Fork's exact column order (`Graph + Per-Lane Colored Pills + Subject` | `Author` | `Short Hash` | `Date`) paired with Fork's tabbed bottom inspector (`Commit` | `Changes` default + 1-line commit summary strip), (3) vivid 8-color Fork-signature branch rails & per-lane colored local/remote ref pills, and (4) true collapsible directory file tree with folder chevrons, subtle folder icons, and full-row accent selection.
> Supersedes the corresponding layout/palette/table details in §7.1–§7.2 where explicitly refined below; all `mygo@v1.0.0-beta.4` split and drawing contracts from §7 remain in force.

### 8.1 Fork-Aligned Layout Architecture

```text
┌──────────────────────────────────────────────────────────────────────────────────────────────────────┐
│ ● ● ● │ group / repo › dev [wt]        │ [Fetch][Pull ↓2 ▾][Branches] │ [Fork][Cursor][Health][↻]   │ 36px Toolbar
├───────────────────────┬──────────────────────────────────────────────────────────────────────────────┤
│ [🔍 Filter repos…   ] │ [Local Changes 5 | Branch | All Commits]  [All|Current] [By Date|Topo] [🔍] │ 32px Mode Bar
│ [All][Dirty][WT][Hlth]├──────────────────────────────────────────────────────────────────────────────┤
│ [Fetch All] [Pull FF] │ GRAPH + REFS + SUBJECT                     │ AUTHOR      │ HASH    │ DATE    │ 24px Header
│ ▾ work (6)            │ ● [✓ dev] 魔王塔优化                        │ 刘宇轩       │ d1f5db4 │ Today   │ 24px Rows
│   ● diablo-demo  dev  │ │● [☁ origin/develop] 开启二期魔核孔位       │ hanxu       │ b2bc4cb │ at 17:09│ (54% default,
│   ● grove       main  │ ││● [☁ origin/feature/v2.0.0-ios] Merge…   │ liuhui      │ 9785687 │ at 11:40│  min 180px)
│ ───────────────────── │ │││● [☁ origin/feature/v2.0.0-huawei] …    │ liuhui      │ 2720d6d │ at 11:39│
│ diablo-demo-client    │ ││││● [⑂ master][🏷 v16.1.1] Merge 'dev' ↩ │ liuhui      │ b02b198 │ at 11:22│
│   Local Changes   [5] ├──────────────────────────────────────────────────────────────────────────────┤
│ ▌ All Commits         │ [ Commit ]  [ Changes ]                                      [Copy SHA][↗]   │ 28px Tab Bar
│   Branch Review       ├──────────────────────────────────────────────────────────────────────────────┤
│ [🔍 Filter refs…    ] │ 刘宇轩  d1f5db4be  Dec 7, 2026 at 17:15  魔王塔优化                  +42 −18  │ 28px Summary
│ ▾ Branches            ├──────────────────────────────┬───────────────────────────────────────────────┤
│     master            │ [🔍 Filter files…] [Tree] 14 │ project/assets/…/firebull/fire_bull.prefab.me │ 26px Subbars
│   ✓ dev               ├──────────────────────────────┼───────────────────────────────────────────────┤
│ ▾ Remotes             │ ▾ 📁 project                 │ @@ -12,6 +12,9 @@                             │ Diff Viewer
│   ▸ ☁ origin          │   ▾ 📁 assets                │   m_Name: fire_bull                           │ (Fluid,
│ ▾ Tags                │     ▾ 📁 bundle-fight-share  │ + m_Scale: 1.25                               │  min 340px)
│   🏷 v16.1.1          │       ▾ 📁 firebull          │                                               │
│   🏷 v16.1.0          │         [R] fire_bull.prefab │                                               │
│                       │         [R] fire_bull.prefab.│ (Full-row blue/accent highlight pill)         │
└───────────────────────┴──────────────────────────────┴───────────────────────────────────────────────┘
 Sidebar (280px default)    File Tree (300px default)                    Diff Viewer
 Top: Repos (44%)           200..520px                                   min 340px
 Bottom: Explorer (56%)
```

#### 1. Left Sidebar: Multi-Repo Control Plane + Fork Active Repo Explorer
Split the `Sidebar` column vertically using **`ui.SplitVerticalPercent(splits.SidebarReposPct, reposPane, repoExplorerPane)`** (`Default / .Reset(44)`, `FirstMin: 140`, `SecondMin: 180`; omit `.Gap(...)` so the native `1px` `BorderHairline` divider handles hover/drag cleanly):

- **Top Pane — Multi-Repo & Worktree Workspace (`44%` default)**:
  - Retains Grove's existing search (`Filter repos, branches…`), compact filter chips (`All`, `Dirty`, `WT`, `Health`), batch buttons (`Fetch All`, `Pull FF`), collapsible group headers, `28px` repo rows with tabular telemetry (`S/U/?/↑/↓`), and worktree graft rails.
- **Bottom Pane — Active Repo Explorer (`56%` default, Fork-inspired)**:
  - **Empty State**: When `vm.SelectedRepo == nil`, show muted `Select a repository to browse refs`.
  - **Repo Header (`26px`, `Padding(0, 10)`, `Align(Center)`)**: Selected repo name (`12.5px` Semibold `TextPrimary`, `SingleLine`, `Ellipsis`) + subtle current branch or worktree pill (`TextMuted`).
  - **Quick View Switcher Rows (`24px` height, `Margin(0, 4)`, `Padding(0, 8)`, `Radius(5)`, `Gap(6)`)**:
    1. **`Local Changes`** — subtle document/diff micro-glyph + right-aligned dirty count pill (`len(vm.Changes)` when `> 0`, `Modified` tint). Activates `TabChanges`.
    2. **`All Commits`** — subtle commit-graph micro-glyph. Activates `TabHistory` (and sets `HistoryAllBranches = true`, clears single-branch filter).
    3. **`Branch Review`** — subtle compare micro-glyph + base branch hint (`vs main` in `TextMuted` when space permits). Activates `TabBranch`.
    - Active row uses `BgSelected` + `2px` left `p.Accent` vertical bar + `TextPrimary` Semibold; synced two-way with the main workspace mode bar (`vm.MiddleTab`).
  - **Ref Filter Input (`Padding(6, 8, 4, 8)`)**: Compact `ui.SearchField` (`Height(24)`, `BgInput`, `Radius(6)`, placeholder `"Filter branches, tags…"`). Filters `Branches`, `Remotes`, and `Tags` client-side in real time.
  - **Scrollable Ref Tree (`ui.ScrollView` or virtualized `ui.List`, `Grow(1)`, `MinHeight(0)`)**:
    - **`Branches`** (collapsible section, default expanded):
      - `22px` rows (`Padding(0, 8, 0, 18)`, `Margin(0, 4)`, `Radius(5)`, `Gap(5)`).
      - **Current branch**: `✓` glyph in `p.Accent` (or lane 0 color) + Semibold `TextPrimary` + subtle `BgSelected` pill fill (matching Fork's highlighted `✓ dev` row).
      - **Other local branches**: subtle branch glyph (`TextMuted`) + `12px` Regular `TextPrimary`.
      - **Interactions**: Single-click switches `HistoryBranchRef` (in `All Commits`) or selects the branch; double-click or right-click `ContextMenu` offers `Switch to <branch>`, `Filter Graph to Branch`, `Fast-Forward`, `Merge into <current>`, `Rebase onto <branch>`, `Branch Operations…`.
    - **`Remotes`** (collapsible section, default expanded; sub-grouped by remote name e.g. `▸ origin`, collapsed by default when `> 8` remote branches so tags stay reachable):
      - Remote group row (`22px`): chevron + remote micro-glyph + remote name (`origin`) + muted count.
      - Remote branch rows (`22px`, indented `+12px`): branch name stripped of `<remote>/` prefix (full `origin/<name>` in tooltip). Click filters graph to that ref; context menu offers `Checkout Tracking Branch`, `Merge`, `Rebase`.
    - **`Tags`** (collapsible section, default expanded; caps initial visible items to `50` with a compact `"Show all N tags"` row when unfiltered so repos with hundreds of release tags stay snappy):
      - `22px` rows: cool slate/indigo tag micro-glyph + `11.5px` Mono tag name (`v16.1.1`). Click jumps to/filters that tag commit in the Commit Graph.

#### 2. Right Main Workspace — History Mode Bar & Commit Graph Table
- **History Filter Strip (Right Zone of the `32px` Main Mode Bar, `Gap(6)`, `Align(Center)`)**:
  1. **Scope Toggle (`SegmentedControl`)**: **`All Branches`** (default `true` — matches Fork's *All Commits*) | **`Current`**.
  2. **Commit Sort Order Toggle (`SegmentedControl`)**: **`By Date`** (default — runs `git log --date-order`) | **`Topo`** (runs `git log --topo-order`).
     - Tooltip: `"By Date (--date-order): chronological across branches"` / `"Topo (--topo-order): group branch lineages together"`.
  3. **Branch Filter Pill**: `Branch: All ▾` (`PopoverMenuButton`) or active `<branch> ×` clear pill.
  4. **Search Field**: `ui.SearchField` (`Width(200)`, `MinWidth(110)`, `Height(24)`, `BgInput`, `Radius(6)`, placeholder `"Filter commits, author:, path:…"`).

- **Top Pane — Commit Graph Table (`HistoryTopPct`, default `54%`, `FirstMin: 180`, `SecondMin: 180`)**:
  - **Row Height**: **`24px`** (`theme.CommitGraphRowHeight = 24`; `24px–26px` range), zero zebra striping over `BgCanvas`.
  - **Exact Fork Column Order** (`Padding(0, 10, 0, 6)`, `Gap(8)` between columns; Graph + Pills + Subject sit continuously in the left flex zone with only `6px` gap between the graph canvas and first pill):

| Order | Column | Width | Alignment | Typography & Styling |
| :--- | :--- | :--- | :--- | :--- |
| `1` | **Graph Rails + Nodes** | Dynamic: `clamp(maxLanes*13 + 16, 40, 196)` | Left | `ui.Box().Draw(...)`, `Height(24)`, `NoShrink(true)` |
| `2` | **Per-Lane Ref Pills + Subject** | `Grow(1)`, `MinWidth(160)` | Left | Colored ref pills (§8.2, max 4 + `+N`) + `12px` Sans (`500` regular, `600` `HEAD`, `400` & `TextSecondary` for merge commits starting with `Merge `) + subtle muted **`↩`** (`11px`, `TextMuted`, `4px` left gap) when `strings.TrimSpace(c.Body) != ""` |
| `3` | **Author** | **`115px`** (`NoShrink(true)`) | Left | `11.5px` Sans, `TextSecondary`, `SingleLine`, `Ellipsis("…")` |
| `4` | **Short Hash** | **`66px`** (`NoShrink(true)`) | Left / Tabular | `11px` Mono, `FontFeatures("tnum")`, `TextMuted` (`p.TextPrimary` or `p.Accent` on selected row), 7-char SHA |
| `5` | **Date** | **`128px`** (`NoShrink(true)`) | Right (`s.End`) | `11px` Sans/Mono, `FontFeatures("tnum")`, `TextMuted`, Fork-formatted: `"Today at 17:15"`, `"Yesterday at 14:20"`, `"Dec 5, 2026 at 01:48"` (exact RFC3339 in tooltip) |

  - **Row States**:
    - Default: `BgCanvas`.
    - Hover: `BgHover.Over(BgCanvas)`.
    - Selected: `BgSelected.Over(BgCanvas)` + `2px` left `p.Accent` bar; node halo repaints in the exact resolved row background color so crossing lines stay seamless.

#### 3. Bottom Pane — Fork-Style Tabbed Commit Inspector (`46%` default, `SecondMin: 180`)
Replaces V2's tall stacked metadata block above the changed-files list with Fork's compact tabbed inspector so files and diffs get maximum vertical space:

1. **Inspector Tab Bar (`28px` height, `BgPane`, bottom `1px` `BorderHairline`, `Padding(0, 10)`, `Gap(6)`, `Align(Center)`)**:
   - **Left Tabs (`vm.InspectorTab`)**: **`Commit`** | **`Changes`** (**default active**, matching Fork's screenshot).
     - Each tab is `Height(22)`, `Padding(0, 10)`, `Radius(5)`, `12px` Sans:
       - Active: `BgElevated` (Light) / `BgControl` (Dark), `1px` `BorderStrong`, `FontWeight(Semibold)`, `TextPrimary`.
       - Inactive: `Transparent`, `FontWeight(Medium)`, `TextSecondary`, hover `BgHover`.
   - **Right Quick Actions (`Gap(4)`, `NoShrink(true)`)**:
     - `Copy SHA` (`MiniAction` / compact `20px` icon button, copies full 40-char hash + toast `"Copied <shortSHA>"`).
     - External launcher buttons (`Fork`, `Cursor` compact `20px` buttons or icon actions).

2. **`Changes` Tab (Default Active)**:
   - **Compact 1-Line Commit Summary Header (`28px` height, `BgCanvas`, bottom `1px` `BorderHairline`, `Padding(0, 10)`, `Gap(8)`, `Align(Center)`, `NoShrink(true)`)**:
     - Mirrors Fork's `刘宇轩  d1f5db4be  Dec 7, 2026 at 17:15  魔王塔优化`:
       - **Author**: `12px` Medium `TextPrimary`, `NoShrink(true)`, `MaxWidth(140)`, `Ellipsis`.
       - **Short Hash (9-char)**: `11.5px` Mono `tnum`, `TextMuted` (hover `p.Accent`, `CursorPointer`, click copies full SHA).
       - **Full Date**: `11.5px` Sans `tnum`, `TextMuted` (`"Dec 7, 2026 at 17:15"`, `NoShrink(true)`).
       - **Subject**: `12px` Medium `TextPrimary`, `Grow(1)`, `MinWidth(60)`, `SingleLine`, `Ellipsis("…")` (hover tooltip shows full subject + body preview).
       - **Diff Totals**: right-aligned `+A` (`p.Added`) `−D` (`p.Removed`) in `11px` Mono `tnum`, `NoShrink(true)`.
   - **Resizable Horizontal Split (`ui.Split(splits.CommitFilesWidth, fileTreePane, diffPane)`)**:
     - `Default / .Reset(300)`, `FirstMin: 200`, `FirstMax: 520`, `SecondMin: 340`.
     - **Left**: Collapsible Directory File Tree (§8.3) with `26px` mini filter bar (`Filter files…` + `Tree`/`Flat` toggle + file count).
     - **Right**: Diff Viewer with `26px` sticky path breadcrumb (middle-truncated for deep paths/renames, e.g. `project/assets/…/firebull/fire_bull.prefab.meta`, full path in tooltip) + unified / side-by-side toggle.

3. **`Commit` Tab**:
   - Full commit metadata card in a `ui.ScrollView` (`BgCanvas`, `Padding(14, 16)`, `Gap(10)`):
     - **Ref Pills Row** (if commit has refs): reuses exact §8.2 per-lane colored ref pills (`Wrap(true)`, `Gap(5)`).
     - **Subject**: `14px` Semibold `TextPrimary` (unclipped, wraps naturally).
     - **Commit Body**: shown when non-empty in an inset card (`BgInput`, `BorderHairline`, `Radius(6)`, `Padding(10, 12)`, `12px` Mono/Sans `TextPrimary`/`TextSecondary`, preserving line breaks).
     - **Metadata Grid (`Gap(6)`)**:
       - `Author`: `Name <email>` (`TextPrimary` + `TextSecondary`).
       - `Date`: `Dec 7, 2026 at 17:15 (+08:00 · 2h ago)` (`tnum`).
       - `Commit`: full 40-char mono SHA + `Copy` button.
       - `Parents`: clickable 7-char mono parent SHA pills (`BgControl`, clicking selects that parent commit in the graph).

---

### 8.2 Multi-Color Branch Graph & Per-Lane Colored Ref Pills (Fork Signature)

#### 1. 8-Color Fork-Inspired Lane Palette (`Light` & `Dark`)
Supersedes the §7.2 lane palette with a vivid, unmistakably distinct 8-lane progression modeled directly on the Fork screenshot (Amber/Gold for lane 0 active `dev`, Warm Sand/Orange for lane 1 `develop`, Crimson Red for lane 2, Emerald Green for lane 3, Sky Blue for lane 4, Rose/Magenta for lane 5, Violet Purple for lane 6, Cyan/Teal for lane 7).

Each lane entry defines a structured `LaneColor` token (`Stroke`, `PillBg`, `PillBorder`, `PillText`, `ActiveBg`, `ActiveBorder`, `ActiveText`) so rails and ref pills harmonize cleanly with WCAG AA contrast on both `BgCanvas` (`#FFFFFF` / `#141517`) and `BgSelected`:

**Dark Mode Palette (`BgCanvas = #141517`)**:

| Idx | Hue / Fork Role | Rail & Node Stroke | Pill Fill Tint | Pill Border | Pill Text | Current Branch (`HEAD`) Bg / Border / Text |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `0` | **Amber / Gold** (`dev`) | `#E5A033` | `#332612` (`rgba(229,160,51,0.20)`) | `#B87D22` | `#F6C667` | `#4D3510` / `#E5A033` / `#FFF3D6` |
| `1` | **Warm Sand / Orange** (`develop`) | `#D88A4B` | `#2F2116` (`rgba(216,138,75,0.18)`) | `#A86834` | `#F0B27A` | `#472D16` / `#D88A4B` / `#FFEAD6` |
| `2` | **Crimson Red** (`ios`) | `#E5534B` | `#331818` (`rgba(229,83,75,0.19)`) | `#B53D37` | `#FF8A82` | `#4D1D1B` / `#E5534B` / `#FFE4E2` |
| `3` | **Emerald Green** (`huawei`) | `#3FB950` | `#162C1B` (`rgba(63,185,80,0.18)`) | `#2E8A3B` | `#74E082` | `#1C3D23` / `#3FB950` / `#DCFCE7` |
| `4` | **Sky Blue** (`bytedance`) | `#3B9EFF` | `#152638` (`rgba(59,158,255,0.19)`) | `#2B77C4` | `#7CC4FF` | `#1B3857` / `#3B9EFF` / `#E0F2FE` |
| `5` | **Rose / Magenta** (`android`) | `#E05D97` | `#321926` (`rgba(224,93,151,0.19)`) | `#AD4272` | `#F792BE` | `#4A1F36` / `#E05D97` / `#FCE7F3` |
| `6` | **Violet Purple** | `#A371F7` | `#261C38` (`rgba(163,113,247,0.19)`) | `#7C52C4` | `#C7A6FF` | `#382657` / `#A371F7` / `#F3E8FF` |
| `7` | **Cyan / Teal** | `#2EC4B6` | `#132B29` (`rgba(46,196,182,0.18)`) | `#219489` | `#6DE3D7` | `#183F3C` / `#2EC4B6` / `#CCFBF1` |

**Light Mode Palette (`BgCanvas = #FFFFFF`)**:

| Idx | Hue / Fork Role | Rail & Node Stroke | Pill Fill Tint | Pill Border | Pill Text | Current Branch (`HEAD`) Bg / Border / Text |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `0` | **Amber / Gold** (`dev`) | `#C27803` | `#FEF3C7` (`rgba(194,120,3,0.13)`) | `#D99B26` | `#8A4F00` | `#FDE68A` / `#B4690E` / `#5C3400` |
| `1` | **Warm Sand / Orange** (`develop`) | `#C25E00` | `#FFEDD5` (`rgba(194,94,0,0.12)`) | `#DF8A43` | `#9A4300` | `#FED7AA` / `#C25E00` / `#662B00` |
| `2` | **Crimson Red** (`ios`) | `#DC2626` | `#FEE2E2` (`rgba(220,38,38,0.11)`) | `#E87171` | `#B91C1C` | `#FECACA` / `#DC2626` / `#7F1D1D` |
| `3` | **Emerald Green** (`huawei`) | `#15803D` | `#DCFCE7` (`rgba(21,128,61,0.11)`) | `#4EAD6F` | `#166534` | `#BBF7D0` / `#15803D` / `#14532D` |
| `4` | **Sky Blue** (`bytedance`) | `#0284C7` | `#E0F2FE` (`rgba(2,132,199,0.11)`) | `#4DA8DA` | `#0369A1` | `#BAE6FD` / `#0284C7` / `#0C4A6E` |
| `5` | **Rose / Magenta** (`android`) | `#DB2777` | `#FCE7F3` (`rgba(219,39,119,0.11)`) | `#E675A8` | `#9D174D` | `#FBCFE8` / `#DB2777` / `#701A43` |
| `6` | **Violet Purple** | `#7C3AED` | `#F3E8FF` (`rgba(124,58,237,0.11)`) | `#A77DF2` | `#6D28D9` | `#DDD6FE` / `#7C3AED` / `#4C1D95` |
| `7` | **Cyan / Teal** | `#0F766E` | `#CCFBF1` (`rgba(15,118,110,0.11)`) | `#45A89F` | `#115E59` | `#99F6E4` / `#0F766E` / `#134E4A` |

- **Lane Color Stability**: Assign each active branch lineage a persistent `Color` index (`0..7`) in the graph builder so a branch keeps its exact color across `--date-order` lane shifts (e.g. a red `origin/feature/v2.0.0-ios` rail remains red even when shifted horizontally).

#### 2. Per-Lane Colored Ref Pill Visual Spec
All ref pills share compact geometry: `Height(18)`, `Padding(0, 5)`, `Gap(4)` (glyph → text), `Radius(4)`, `BorderWidth(1)`, `MaxWidth(168)` (wider than V2's `130px` so long feature branch names remain readable), `11px` Sans/Mono, `SingleLine(true)`, `Ellipsis("…")`. Cap visible pills per row to `4`, appending a muted `+N` pill (`TextMuted` on `BgControl`, `BorderStrong`) with all hidden refs in its tooltip.

| Ref Type | Prefix / Glyph | Color Mapping | Font Weight | Label Normalization |
| :--- | :--- | :--- | :--- | :--- |
| **Current Branch (`HEAD -> <name>`)** | **`✓`** (`U+2713`, `10.5px` Bold) | Commit's lane **`ActiveBg` / `ActiveBorder` / `ActiveText`** (richer solid tint + strong lane border, matching Fork's amber `✓ dev`) | `Semibold` (`600`) | Strip `"HEAD -> "` → render `✓ dev`. (Detached `HEAD` renders `● HEAD` in lane `Active*` tokens.) |
| **Other Local Branch** | **Branch micro-glyph** (`10×10` `ui.Painter` fork icon in `PillText`, or Unicode `⑂`) | Commit's lane **`PillBg` / `PillBorder` / `PillText`** | `Medium` (`500`) | Raw local branch name (e.g. `master`). |
| **Remote Branch (`origin/*`, etc.)** | **Remote cloud micro-glyph** (`11×10` `ui.Painter` cloud outline in `PillText`) | Commit's lane **`PillBg` / `PillBorder` / `PillText`** — **adopts the exact color of its commit's graph lane** (red, green, blue, rose, sand, etc., matching Fork!) | `Medium` (`500`) | Full remote ref (`origin/develop`, `origin/feature/v2.0.0-ios`). |
| **Tag (`tag: v16.1.1`)** | **Tag micro-glyph** (`10×10` `ui.Painter` angled tag silhouette in `TagBadge`) | **Dedicated Cool Slate / Indigo** (decoupled from lane hue so tags pop next to branches):<br>• Light: Text `#4338CA`, Bg `rgba(99,102,241,0.11)`, Border `rgba(99,102,241,0.36)`<br>• Dark: Text `#A5B4FC`, Bg `rgba(129,140,248,0.16)`, Border `rgba(129,140,248,0.45)` | `Medium` (`500`) | Strip `"tag: "` → render `v16.1.1`. |

> **Glyph Rendering Note**: Draw the Branch, Cloud, and Tag `10×10` micro-glyphs with lightweight `ui.Box().Draw(func(p *ui.Painter, r ui.Rect) { ... })` paths (`1.25px` stroke in pill `fg`) rather than color emojis so pills remain razor-sharp monochrome vectors at `1x` and `2x` Retina with zero font-fallback tofu.

#### 3. Graph Geometry Polish
- **Pitch & Row Alignment**: `lanePitch = 13px` (`13–14px`), `leftPad = 10px`, `rowHeight = 24px`, node center `cy = r.Y + r.H/2` (`+12px`), `x(lane) = r.X + 10 + float32(lane)*13`.
- **Rails (`1.75px` stroke)**:
  - Straight vertical segments (`x0 == x1`): `p.Line(x0, y0-0.5, x0, y1+0.5, 1.75, stroke)` inside `p.Clip(r, 0, ...)` to eliminate hairline gaps between consecutive `24px` rows at Retina fractional scaling.
  - Curved lane transitions (`x0 != x1`): `ui.Path` with `Cap(ui.RoundCap)` and smooth cubic Bezier `MoveTo(x0, y0).CubeTo(x0, midY, x1, midY, x1, y1)` stroked with `p.StrokePath(&path, 1.75, stroke)`.
- **Node Dots & Crisp Crossing Halo (Back-to-Front)**:
  1. **Canvas-Background Halo (`1.5px` clearance)**: Paint `p.Fill(circle(5.0), rowBg, 5.0)` (or `circle(6.75)` for `HEAD`) immediately before the dot, where `rowBg` is the exact resolved row fill (`BgCanvas`, `BgHover.Over(BgCanvas)`, or `BgSelected.Over(BgCanvas)`). This carves Fork's signature crisp break around crossing rails.
  2. **Regular Commit**: `3.5px` radius solid circle (`p.Fill(circle(3.5), stroke, 3.5)`).
  3. **Merge Commit (`IsMerge`)**: `4.0px` radius hollow circle (`p.Fill(circle(4.0), rowBg, 4.0)` + `p.Border(circle(4.0), stroke, 1.75, 4.0)`).
  4. **`HEAD` Commit (`IsHead`)**: Double-ring anchor — outer `5.5px` ring (`p.Border(circle(5.5), stroke, 1.5, 5.5)`) + inner `2.75px` solid core (`p.Fill(circle(2.75), stroke, 2.75)`).

---

### 8.3 Collapsible Directory File Tree (`Changes` Tab & `Local Changes`)

Shared hierarchical file tree component used in **History → `Changes` tab** (default `Tree` mode), **`Local Changes`**, and **`Branch Review`**, replacing V2's flat single-level folder grouping:

#### 1. Tree Sub-Header (`26px`, `BgPane`, bottom `1px` `BorderHairline`, `Padding(0, 8)`, `Gap(6)`, `Align(Center)`)
- **File Filter Input**: `ui.SearchField` (`Grow(1)`, `Height(20)`, `BgInput`, `Radius(5)`, `FontSize(11.5)`, placeholder `"Filter files…"`).
- **View Mode Toggle**: `Tree` / `Flat` compact toggle button (`MiniAction`, tooltip `"Switch between folder tree and flat list"`).
- **Count Telemetry**: right-aligned `N` (or `M/N` when filtered) in `11px` Mono `tnum` `TextMuted`.

#### 2. Folder & File Row Geometry
- **Indentation**: **`14px` per folder depth**:
  - Folder row left padding: `leftPad = 8 + min(depth, 8)*14` DIPs.
  - File row left padding: `leftPad = 8 + min(depth, 8)*14 + 14` DIPs (aligns the file's status badge cleanly under its parent folder's icon).
  - *Deep-Path Guard (Unity / Asset Repos)*: Beyond depth `8` (e.g. `project/assets/bundle-fight-share/prefab/devil/firebull/…`), cap additional horizontal indent at `120px` (or increment by `6px`) so leaf filenames always retain `≥ 96px` readable width inside a `280–300px` pane, with single-line `Ellipsis("…")` and full repo-relative path in `Tooltip(f.Path)`.
- **Folder Row (`22px` height, `Margin(0, 4)`, `Padding(0, 8, 0, leftPad)`, `Gap(5)`, `Radius(5)`, `Align(Center)`)**:
  - **Disclosure Chevron (`12px` wide, centered)**: `▾` (expanded) / `▸` (collapsed) in `TextMuted`. Clicking anywhere on the folder row toggles collapse state (stored in a persistent local signal `map[string]bool`, defaulting to **all expanded** when a commit/repo loads).
  - **Subtle Folder Icon (`13×11` `ui.Painter` rounded folder tab + body, `NoShrink(true)`)**:
    - Light: `#3B82F6` (`FolderIcon` soft macOS sky blue).
    - Dark: `#5BA8F5` (`FolderIcon`, matching Fork's unmistakable blue folders).
  - **Folder Label**: `12px` Sans Medium `TextPrimary`, `SingleLine(true)`, `Ellipsis("…")`.
  - **Collapsed Count**: when collapsed, show right-aligned muted file count (`7`, `11px` Mono `tnum`, `TextMuted`).
- **File Row (`24px` height, `Margin(0, 4)`, `Padding(0, 8, 0, leftPad)`, `Gap(5)`, `Radius(5)`, `Align(Center)`)**:
  - **Compact Status Pill (`16×16`, `Radius(4)`, `10.5px` Bold Mono, `NoShrink(true)`)**:
    - Unselected: reuses `GitStatusBadge(p, code)` (`M` Amber, `A` Emerald, `D` Crimson, `R` Violet, `U` Crimson, `?` Slate).
    - Selected (on solid accent row fill): white glyph `#FFFFFF` on translucent `rgba(255, 255, 255, 0.22)` pill so status remains crisp against the selection bar.
  - **Filename**: `12px` Sans Regular (`TextPrimary` unselected; `TextInverse` `#FFFFFF` selected), `SingleLine(true)`, `Ellipsis("…")`.
    - For renamed files (`Status == "R"`), tooltip displays `"old/path → new/path"`.
  - **Trailing Metadata**:
    - In **History `Changes` / `Branch Review`**: compact `+A -D` stats (`10.5px` Mono `tnum`, hidden on narrow width; switches to `rgba(255,255,255,0.82)` when row is selected).
    - In **`Local Changes`**: preserve existing hover-revealed `+` / `−` stage/unstage quick action buttons.
- **Full-Row Selection Highlight (Fork Signature)**:
  - Selected file row renders a full-width rounded highlight pill (`Radius(5)`, `Margin(0, 4)`):
    - **`FileSelectedBg`**: Vibrant Fork-inspired blue/accent fill — Light **`#1A6FE0`** (or Grove `AccentFill` `#0F766E`) / Dark **`#1D6FD8`** (or Grove `AccentFill` `#168074`), paired with `#FFFFFF` (`TextInverse`) filename text. *(Recommended default: Fork-aligned vibrant blue `#1A6FE0` Light / `#1D6FD8` Dark for `FileSelectedBg` inside the file tree so it echoes Fork's blue folders & selection pill while keeping `p.Accent` Pine-Teal for Grove's global toolbar, tabs, and focus rings.)*
  - Hover on unselected row: `BgHover`.

#### 3. Diff Viewer Sticky Path Breadcrumb (Deep Unity / Asset Paths)
- Directly above the diff viewport (`26px` height, `BgPane`, bottom `1px` `BorderHairline`, `Padding(0, 10)`, `Gap(6)`, `Align(Center)`):
  - Displays repo-relative path in `11.5px` Mono (`SingleLine(true)`):
    - For regular files: muted directory path (`TextMuted`, middle-truncated when overflowing) + bold/medium filename (`TextPrimary`).
    - For renamed files: `<oldPath> → <newPath>` middle-truncated gracefully (matching Fork's `project/assets/Devil/…/fire_bull.prefab.meta → …/fire_bull.prefab.meta`), with full unclipped path on hover tooltip and click-to-copy.

---

### 8.4 V3 Theme Tokens, Split Signals & ViewModel Additions

| Layer | Symbol / Field | Specification |
| :--- | :--- | :--- |
| **`theme.go`** | `LaneColor` struct & `GraphLaneColors [8]LaneColor` | Holds `{Stroke, PillBg, PillBorder, PillText, ActiveBg, ActiveBorder, ActiveText}` per §8.2 tables (keep `GraphLanes [8]style.Color` derived from `.Stroke` for backwards compatibility). |
| **`theme.go`** | `TagBadge` / `TagBadgeBg` / `TagBadgeBorder` | Update to §8.2 Cool Slate/Indigo (Light `#4338CA` / `rgba(99,102,241,0.11)` / `rgba(99,102,241,0.36)`; Dark `#A5B4FC` / `rgba(129,140,248,0.16)` / `rgba(129,140,248,0.45)`). |
| **`theme.go`** | `FolderIcon` / `FileSelectedBg` | `FolderIcon`: Light `#3B82F6` / Dark `#5BA8F5`. `FileSelectedBg`: Light `#1A6FE0` / Dark `#1D6FD8`. |
| **`theme.go`** | Graph & Inspector constants | `CommitGraphRowHeight = 24`, `CommitGraphLanePitch = 13`, `CommitGraphMinWidth = 40`, `CommitGraphMaxWidth = 196`, `HistoryTopDefaultPct = 54`, `SidebarReposDefaultPct = 44`, `InspectorTabBarHeight = 28`, `CommitSummaryBarHeight = 28`, `FileTreeIndentStep = 14`. |
| **`root.go`** | `SplitState.SidebarReposPct` | `*ui.Signal[float32]` initialized to `44` (`ui.SplitVerticalPercent`, `.Limits(FirstMin: 140, SecondMin: 180)`, `.Reset(44)`). |
| **`viewmodel.go`** | History & Explorer fields | `HistorySortOrder` (`"date"` default `--date-order` vs `"topo"` `--topo-order`), `HistoryAllBranches` (default `true`), `InspectorTab` (`TabInspectorChanges` default vs `TabInspectorCommit`), `Tags []model.TagInfo` (or `[]string`), `FileFilter string`. |

---

## 9. V4 Power-User Interactions, Drag-and-Drop, Context Menus, Stashes & Scalable Typography (`cmd/grove-gui`)

> **Target**: Close the remaining daily-driver workflow gaps from V3 user feedback without introducing chrome bloat — (1) full untruncated branch pills with `*/HEAD` noise stripped, (2) Fork-style branch drag-and-drop (`Merge` / `Rebase` / `Fast-Forward`), (3) complete right-click `ui.ContextMenu` coverage on Branches, Commits, and Files (including `File History` with a dismissible filter pill), (4) `Stashes` explorer + minimal reusable action dialogs (`Reset`, `Quick Input`, `Delete Branch`), and (5) proportional UI + Code font scaling (`10..18` / `10..20`) via a toolbar `Aa` popover and `⌘=`/`⌘−`/`⌘0`.
> Every `mygo v1.0.0-beta.4` API below is verified against `$(go env GOMODCACHE)/github.com/egoist/mygo@v1.0.0-beta.4/ui/`.

### 9.1 Full Branch Name Pills & `origin/HEAD` Noise Filtering

Refines §8.2 (`cmd/grove-gui/views/history_graph.go` & `repo_explorer.go`):

1. **Symbolic `*/HEAD` Noise Filter**:
   - Helper `isSymbolicRemoteHead(ref string) bool`: returns `true` when `strings.HasSuffix(ref, "/HEAD") || strings.Contains(ref, "/HEAD -> ")` (matches `origin/HEAD`, `upstream/HEAD`, `origin/HEAD -> origin/master`, `refs/remotes/origin/HEAD`).
   - **Never filters** local `"HEAD"` or `"HEAD -> <branch>"`.
   - Apply this filter in `commitRefPills` **before** slicing to `visible = 4` so symbolic remote HEADs neither appear as redundant pills nor consume a visible pill slot / inflate `+N`.
   - Also omit symbolic `*/HEAD` entries from the Sidebar `Remotes` tree (`explorerRows`).
2. **Uncramped Branch Ref Pills**:
   - Remove `s.MaxWidth(168)` from `refPill` (`views/history_graph.go`).
   - Set `refPill` flex sizing to **`s.MaxWidth(360), s.MinWidth(44), s.Shrink(1)`** (height scales with `m.RefPillHeight`, default `18px`), while keeping the commit `Subject` at **`s.Shrink(100), s.MinWidth(28)`**.
   - **Layout guarantee**: In flexbox, no item shrinks while the row has room, so full branch names such as `origin/feature/v2.0.0-huawei`, `origin/feature/v2.0.0-bytedance`, and `origin/feature/v2.0.0-android` render completely untruncated. When a narrow window forces compression, `Subject` (`Shrink(100)`) yields first down to `28px` before pills ever begin ellipsizing (`Ellipsis("…")`); full raw ref always remains in `Tooltip(tip)`.
   - In the **`Commit`** inspector tab (wrapped pill row), omit `MaxWidth` entirely (`s.NoShrink(true)`) so full branch names wrap naturally.

---

### 9.2 Fork-Style Branch Drag-and-Drop (`ui.Drag` + `ui.OnDrop`)

#### Verified `mygo v1.0.0-beta.4` Drag & Drop APIs (`ui/dragdrop.go`, `ui/drop.go`)
- **Drag source**:
  - `el.Drag(value any) Element` — starts dragging once pointer moves `>= 4 DIP`; automatically paints a `0.75`-opacity floating copy of the row under the cursor, suppresses `OnClick`, and cancels on `Escape`.
  - `el.OnDragging(fn func(bool)) Element` — fires `true` on drag start and `false` on drag end/cancel.
- **Drop target** (Go 1.27 generic methods verified in `ui/drop.go:79,93`):
  - `el.OnDrop[T any](fn func(v T, at ui.Point)) Element`
  - `el.OnDragOver[T any](fn func(v T, over bool)) Element`
- **Typed payload**: `type branchDragPayload struct { Branch model.BranchInfo }` so branch rows only accept branch drops.

#### Visual & Reactive Contract (`views/repo_explorer.go`)
- **Signal ownership**: Create `draggingRef := ui.NewSignal("")` and `dragOverRef := ui.NewSignal("")` **once** in `repoExplorer` (outside `ui.List` row builders) so hover updates repaint smoothly without resetting drag state.
- **Eligible rows**: All local (`Branches`) and remote (`Remotes`) branch rows (`row.branch.FullRef != ""`). Tags and Stashes are neither branch drag sources nor branch drop targets.
- **Drag source feedback**: While `draggingRef.Get() == row.branch.FullRef`, dim the original row subtly (`s.Opacity(0.55)`); `mygo`'s built-in `0.75`-opacity ghost follows the pointer.
- **Drop target hover feedback**:
  - **Self-drop guard**: When `v.Branch.FullRef == row.branch.FullRef`, ignore both `OnDragOver` and `OnDrop` (**never highlight self**).
  - When `dragOverRef.Get() == row.branch.FullRef`: highlight the target row with **`1.5px` Pine-Teal `p.Accent` outline** (`s.BorderWidth(1.5), s.BorderColor(p.Accent)`) + **`p.AccentSubtle` fill** (`s.Background(p.AccentSubtle)`), keeping `Radius(5)` and fixed `m.ExplorerRowHeight`. Give normal branch rows `s.BorderWidth(1.5), s.BorderColor(s.Transparent)` so hovering a drop target causes **0px layout shift**.

#### Branch Drop Action Modal (`views/branch_drop_modal.go` or `branch_modal.go`)
Releasing branch `A` (`Source`) onto branch `B` (`Target`, `A.FullRef != B.FullRef`) opens a compact **`ui.DialogBase`** action sheet modeled on Fork's drop menu (`Width(390)`, `MaxHeight(min(380, winH-48))`, `BgElevated`, `Radius(12)`, `BorderStrong`, `modalShadow`, Escape/backdrop closes):

```text
┌────────────────────────────────────────────────────────┐
│  [⑂ develop]  →  [⑂ master]                        [×] │ Header (Padding 12, 16)
├────────────────────────────────────────────────────────┤
│  ▸ Merge 'develop' into 'master'…                      │ Action Row (Height >= 34)
│      [ ] Create merge commit (--no-ff)                 │ Indented compact toggle
│  ▸ Rebase 'develop' on 'master'…                       │ Action Row (Height >= 34)
│  ▸ Fast-Forward 'master' to 'develop'                  │ Shown when target is local
├────────────────────────────────────────────────────────┤
│  ℹ Grove will switch to 'master' before merging.       │ Checkout / Dirty note
│                                               [Cancel] │
└────────────────────────────────────────────────────────┘
```

- **Action enablement matrix**:
  1. **`Merge '<A>' into '<B>'…`** (with compact `--no-ff` checkbox directly below): Enabled when **`B` is local** (`!B.IsRemote`); disabled with tooltip `"Cannot merge into a remote-tracking branch"` when `B` is remote.
  2. **`Rebase '<A>' on '<B>'…`**: Enabled when **`A` is local** (`!A.IsRemote`); disabled with tooltip `"Cannot rebase a remote-tracking branch"` when `A` is remote.
  3. **`Fast-Forward '<B>' to '<A>'`**: Shown & enabled **only when `B` is local** (`!B.IsRemote`).
- **Checkout & Dirty-Tree Safety Callout**:
  - If executing an action requires switching branches (target `B` is not current for Merge/FF, or source `A` is not current for Rebase):
    - **Clean working tree**: Show calm info callout (`BgPane`, `BorderHairline`, `Radius(6)`, `Padding(8, 10)`, `m.Caption`, `TextSecondary`): `"Grove will switch to '<branch>' first and execute safely."`
    - **Dirty working tree (`len(vm.Changes) > 0`)**: Show warning callout (`BannerWarnBg`, `BannerWarnBorder`, `BannerWarnText`): `"Working tree has uncommitted changes. Commit or stash changes before switching branches."` and **disable** actions that require checkout (plus optional inline `"Stash Changes…"` button opening the Save Stash dialog).
  - Also disable actions when `vm.OperationState.InProgress`, `vm.BusyMessage != ""`, or when the branch to check out is already active in another linked worktree (with tooltip naming the worktree).

---

### 9.3 Context Menus (`ui.ContextMenu`) — Branch, Commit & File

#### Verified `mygo v1.0.0-beta.4` Menu & Clipboard APIs
- **Context menu**: `el.ContextMenu(func(m *ui.Menu) { ... })` (`ui/menu.go:406`), chaining `m.Item(label).Disabled(bool).Danger().Tooltip(s).OnClick(fn)` and `m.Separator()`.
- **Clipboard**: `ui.Current().WriteClipboard(text)` (`ui/services.go:19`, or `ui.Current().Clipboard().SetText(text)` per `ui/hooks.go:343,354`), always paired with a concise toast (`"Copied …"`). Capture `ctx := ui.Current()` inside the view builder before entering `OnClick` closures (matching existing `copyCommit` in `views/history_graph.go:435`).

#### 1. Branch Row Right-Click Menu (`views/repo_explorer.go`)
Attached to every local and remote branch row in `Branches` / `Remotes` (let `blocked = vm.BusyMessage != "" || vm.OperationState.InProgress`, `cur = checkedOutBranch(*vm)`):

| Order | Item Label | Visibility / Disabled Rule | Action |
| :--- | :--- | :--- | :--- |
| `1` | `Checkout '<branch>'` | Disabled if `blocked \|\| b.IsCurrent` (remote creates/switches local tracking branch) | `SwitchBranch(b.FullRef)` |
| `2` | `New Branch from '<branch>'…` | Disabled if `blocked` | Opens Quick Input Dialog (`mode: "new-branch"`, `base: b.FullRef`) |
| — | `m.Separator()` | | |
| `3` | `Fast-Forward to '<branch>'` | Disabled if `blocked \|\| b.IsCurrent` | `FastForwardBranch(b.FullRef)` |
| `4` | `Merge '<branch>' into '<cur>'` | Disabled if `blocked \|\| b.IsCurrent \|\| cur == ""` | `MergeBranch(b.FullRef, false)` |
| `5` | `Rebase '<cur>' onto '<branch>'` | Disabled if `blocked \|\| b.IsCurrent \|\| cur == ""` | `RebaseBranch(b.FullRef)` |
| — | `m.Separator()` | | |
| `6` | `Push '<branch>'` | Local only (`!b.IsRemote`); disabled if `blocked` | `PushBranch(b.Name)` |
| `7` | `Rename '<branch>'…` | Local only (`!b.IsRemote`); disabled if `blocked` | Opens Quick Input Dialog (`mode: "rename-branch"`, prefill `b.Name`) |
| `8` | `Delete '<branch>'` (`.Danger()`) | Local only (`!b.IsRemote`); disabled if `blocked \|\| b.IsCurrent \|\| b.WorktreePath != ""` | Opens Delete Branch Confirm Dialog |
| — | `m.Separator()` | | |
| `9` | `Copy Branch Name` | Always enabled | `WriteClipboard(b.Name)` + toast |

#### 2. Commit Row Right-Click Menu (`views/history_graph.go`)
Attached to `row` in `commitGraphRow` (right-clicking does not need to lose selection; optionally selects or acts directly on `c.Hash`):

| Order | Item Label | Disabled Rule | Action |
| :--- | :--- | :--- | :--- |
| `1` | `Cherry-Pick Commit` | Disabled if `blocked` | `CherryPickCommit(c.Hash)` |
| `2` | `Revert Commit` | Disabled if `blocked` | `RevertCommit(c.Hash)` |
| `3` | `Reset '<cur>' to Here…` | Disabled if `blocked \|\| cur == ""` | Opens Reset Dialog for `c` |
| — | `m.Separator()` | | |
| `4` | `New Branch Here…` | Disabled if `blocked` | Opens Quick Input Dialog (`mode: "new-branch"`, `base: c.Hash`) |
| `5` | `Create Tag Here…` | Disabled if `blocked` | Opens Quick Input Dialog (`mode: "create-tag"`, `target: c.Hash`) |
| — | `m.Separator()` | | |
| `6` | `Copy Commit SHA` | Always enabled | `WriteClipboard(c.Hash)` + toast `"Copied <7-char>"` |
| `7` | `Copy Commit Message` | Always enabled | Copies full subject (+ body if present) + toast `"Copied commit message"` |

#### 3. File Row Right-Click Menu (`views/file_tree.go`)
Attached to `row` in `fileChangeRow`:
- **Working Changes (`entry.editable == true`)**:
  1. `Stage` *(when `!f.Staged`)* / `Unstage` *(when `f.Staged`)*
  2. `Discard Changes…` *(`.Danger()`; shown/enabled when `!f.Staged`, calls `RequestDiscard(f.Path)`)*
  3. `Stash This File…` *(opens Quick Input Dialog in `"save-stash"` mode scoped to `[]string{f.Path}`)*
  4. `m.Separator()`
  5. `File History` *(sets `HistoryFilePath = f.Path`, `HistoryAllBranches = true`, `HistoryBranchRef = ""`, switches to `TabHistory`)*
  6. `Copy Relative Path` *(`WriteClipboard(f.Path)` + toast)*
  7. `Open in Cursor` *(opens absolute file path in configured editor)*
  8. `Reveal in Finder` *(reveals absolute file path in Finder via `open -R`)*
- **Commit / Branch / Stash Files (`entry.editable == false`)**:
  1. `File History`
  2. `Copy Relative Path`
  3. `Open in Cursor`
  4. `Reveal in Finder`

#### 4. File History Active Filter Pill (`views/history_graph.go`)
When `vm.HistoryFilePath != ""`, display a dismissible filter pill inside `historyFilters` (immediately before the commit search field):
- **Appearance**: `Height(max(22, m.SearchHeight-2))`, `Padding(0, 6)`, `Gap(4)`, `Radius(4)`, `Background(p.AccentSubtle)`, `BorderWidth(1)`, `BorderColor(p.Accent.Alpha(0.35))`, `MaxWidth(168)`, `MinWidth(76)`, `Shrink(1)`, `Align(Center)`.
- **Content**: `"File: " + path.Base(vm.HistoryFilePath)` (`m.Caption`, `FontWeight(Medium)`, `TextColor(p.Accent)`, `SingleLine`, `Ellipsis("…")`) + trailing **`✕`** (`11px`, `NoShrink(true)`). Full repo-relative path in `Tooltip("Filtering history by " + vm.HistoryFilePath + " — click to clear")`.
- **Behavior**: Clicking the pill clears `HistoryFilePath` (`SetHistoryFilePath("")`) and reloads unfiltered history.

---

### 9.4 Stash Explorer & Action Dialogs

#### 1. Collapsible `Stashes` Section in Active Repo Explorer (`views/repo_explorer.go`)
- Mounted in `explorerRows` **directly below `Tags`**.
- **Section Header**: `Stashes` with tabular count badge (`len(vm.Stashes)`). Default expanded when `len(vm.Stashes) > 0`; collapsed cleanly when `0` (or shows muted empty count `0`).
- **Stash Row (`Height(m.ExplorerRowHeight)`, `Margin(0, 4)`, `Padding(0, 8, 0, 18)`, `Radius(5)`, `Gap(5)`)**:
  - Compact `11×10` `ui.Painter` tray/box micro-glyph (`TextMuted`, or `p.Accent` when selected).
  - Monospace index tag `stash@{0}` (`m.FontMonoMeta`, `FontMono`, `tnum`, `TextMuted` or `p.Accent` when selected, `NoShrink(true)`).
  - Stash message (`m.FontBodySm`, `TextPrimary`, `Grow(1)`, `MinWidth(0)`, `SingleLine`, `Ellipsis("…")`). Full tooltip: `"stash@{0} — On <branch>: <message>\n<date>"`.
- **Left-Click (Inspect Stash)**:
  - Selects the stash (`SelectedStashRef = stash.Ref`), loads its changed files & diffs into the **History / Inspector** view (reusing `fileTree` + `DiffView`), and renders a compact 1-line **Stash Summary Strip** (`Height(m.CommitSummaryBarHeight)`, `BgPane`, bottom `1px` `BorderHairline`, `Padding(0, 10)`, `Gap(8)`):
    - `stash@{0}` (`Accent` badge) + `On <branch>` (`TextMuted`) + message (`TextPrimary`, `Grow(1)`, `Ellipsis`) + right-aligned quick actions: **`Apply`** (`BtnSecondary`), **`Pop`** (`BtnSecondary`), **`Drop`** (`BtnDanger`), **`×`** (exit stash preview).
- **Right-Click Context Menu (`ui.ContextMenu`)**:
  1. `Apply` (`git stash apply <ref>`)
  2. `Pop` (`git stash pop <ref>`)
  3. `m.Separator()`
  4. `Drop…` (`.Danger()`, opens `ui.AlertDialog` `"Drop stash@{N}?"` before `git stash drop <ref>`)

#### 2. `Stash` Trigger in Local Changes Header (`views/changes.go` / `views/file_tree.go`)
- Add a compact **`Stash`** `MiniAction` (`Height(max(20, m.SearchHeight-4))`, tooltip `"Stash local changes…"`) in the `Local Changes` sub-header beside the `Tree`/`Flat` toggle (visible only in `TabChanges`, disabled when `len(vm.Changes) == 0 || blocked`).
- Opens the reusable **Quick Input Dialog** in `"save-stash"` mode.

#### 3. Action Dialogs (macOS Sheet Chrome, Dynamically Height-Capped for `960×600`)
All three dialogs reuse `ui.DialogBase` with `backdrop: p.Backdrop, Padding(24)`, `panel: BgElevated, Radius(12), BorderWidth(1), BorderColor(p.BorderStrong), Shadow(modalShadow), Overflow(Clip)`, and **`MaxHeight(func() s.Length { return s.Px(min(capPx, size.Get().Height-48)) })`** (matching `BranchModal` in `views/branch_modal.go:39`).

1. **Reset Dialog (`Width(440)`, `capPx = 420`)**:
   - **Header**: `Reset '<current>' to <shortSHA>` + `×` close button.
   - **Target Commit Card** (`BgPane`, `BorderWidth(1)`, `BorderColor(p.BorderHairline)`, `Radius(6)`, `Padding(8, 10)`, `Gap(4)`): `shortSHA` (`p.Accent`, `FontMono`) + subject (`TextPrimary`, `Medium`, `SingleLine`, `Ellipsis`) + `author · date` (`TextMuted`, `m.FontCaption`).
   - **Mode Selector** (`ui.RadioGroup` + 3 `ui.Radio` / `ui.RadioBase` option rows in a `Gap(6)` column, each `Padding(8, 10)`, `Radius(6)`, `BorderWidth(1)`, selected border `p.Accent` + `p.AccentSubtle` fill, unselected `p.BorderHairline`):
     - **`Soft`** — `"Keep all changes staged in the index (--soft)."`
     - **`Mixed` *(default)*** — `"Keep changes in the working tree as unstaged (--mixed)."`
     - **`Hard`** — `"Discard all staged and unstaged changes (--hard)."`
   - **Hard-Reset Danger Callout** (shown only when `mode == "hard"`): `RemovedBg` fill, `1px` `Removed.Alpha(0.35)` border, `Radius(6)`, `Padding(8, 10)`, `Removed` text (`FontWeight(Medium)`): `"Destructive: all uncommitted local changes will be permanently discarded and cannot be recovered."`
   - **Footer**: `Cancel` (`BtnSecondary`) + Confirm (`BtnPrimary` `"Reset (Soft)"` / `"Reset (Mixed)"`; switches to **`BtnDanger`** `"Hard Reset"` when `Hard` is selected).

2. **Quick Input Dialog — Single Reusable Template (`Width(420)`, `capPx = 300`, Ponytail)**:
   Covers **`New Branch`**, **`Create Tag`**, **`Rename Branch`**, and **`Save Stash`** with zero duplicate modal chrome:
   - **Header**: Mode title + context pill (`from a1b2c3d`, `current: feat/foo`, or `File: diffview.go`) + `×` close.
   - **Body** (`Padding(12, 16)`, `Gap(8)`):
     - Single `ui.TextInput(value).AutoFocus().OnSubmit(submit)` (`BgInput`, `BorderStrong`, `Radius(6)`, `Height(m.SearchHeight+4)`, placeholder per mode).
     - Optional checkbox slot (rendered only for modes that use it):
       - `New Branch`: `ui.Checkbox(checkoutSig, "Checkout new branch")` (default `true`).
       - `Save Stash`: `ui.Checkbox(untrackedSig, "Include untracked files (-u)")` (default `false`).
     - Inline validation / server error line (`m.FontCaption`, `p.Danger`, shown when non-empty).
   - **Footer**: `Cancel` (`BtnSecondary`) + Primary submit button (`Create Branch` / `Create Tag` / `Rename` / `Stash`; disabled when required name is empty; message is optional for `Save Stash`).

3. **Delete Branch Confirm Dialog (`Width(420)`, `capPx = 320`)**:
   - **Header**: `Delete Branch '<branch>'` + `×`.
   - **Body**:
     - Safe default copy: `"Delete local branch '<branch>' using safe delete (git branch -d)."`
     - **Unmerged / Force Delete State** (when branch has unmerged commits or after safe `-d` returns unmerged error): warning callout (`RemovedBg`, `Removed.Alpha(0.35)` border, `Removed` text) explaining commits are not merged into HEAD/base, plus explicit checkbox **`Force delete unmerged branch (-D)`** (`forceSig`).
   - **Footer**: `Cancel` (`BtnSecondary`) + **`Delete Branch`** (`BtnDanger`; requires `forceSig == true` when unmerged, label becomes **`Force Delete (-D)`**).

---

### 9.5 Adjustable Font Size (`Aa` Display Popover & `⌘=` / `⌘−` / `⌘0`)

#### 1. Proportional Typography & Row Metrics (`cmd/grove-gui/theme/theme.go`)
Add `type Metrics struct` and `func MetricsForFontSize(uiSize, monoSize int) Metrics` (plus `DefaultMetrics()` returning `MetricsForFontSize(12, 12)`):
- **Clamped Ranges**:
  - `UIFontSize`: **`10..18`** (default **`12`**, persisted in `config.toml` as `[ui] ui_font_size`)
  - `MonoFontSize`: **`10..20`** (default **`12`**, persisted in `config.toml` as `[ui] mono_font_size`)
- **Derived Font Sizes & Proportional Row Heights** (every `ui.List.RowHeight(...)` / `EstimatedRowHeight(...)` and `FixedLineHeight(...)` reads from `Metrics` so `15px–18px` UI and `16px–20px` Code **never clip text or misalign virtualized rows**):

| Metric Field | Formula (`ui = clamp(uiSize, 10, 18)`, `mono = clamp(monoSize, 10, 20)`) | `@ 10/10` | `@ 12/12` *(Default)* | `@ 15/15` | `@ 16/16` | `@ 18/20` |
| :--- | :--- | :---: | :---: | :---: | :---: | :---: |
| `FontCaption` | `max(9, float32(ui - 1))` | `9` | `11` | `14` | `15` | `17` |
| `FontBodySm` | `float32(ui)` | `10` | `12` | `15` | `16` | `18` |
| `FontBody` | `float32(ui + 1)` | `11` | `13` | `16` | `17` | `19` |
| `FontModalTitle` | `float32(ui + 3)` | `13` | `15` | `18` | `19` | `21` |
| `FontMono` | `float32(mono)` *(diff code, commit body)* | `10` | `12` | `15` | `16` | `20` |
| `FontMonoMeta` | `max(9, float32(mono - 1))` *(SHA, gutter, badges)* | `9` | `11` | `14` | `15` | `19` |
| `RepoRowHeight` | `max(24, float32(28 + (ui-12)*2))` | `24` | `28` | `34` | `36` | `40` |
| `WorktreeRowHeight` | `max(20, float32(24 + (ui-12)*2))` | `20` | `24` | `30` | `32` | `36` |
| `ExplorerRowHeight` | `max(20, float32(22 + (ui-12)*2))` | `20` | `22` | `28` | `30` | `34` |
| `CommitRowHeight` | `max(22, float32(24 + (ui-12)*2))` | `22` | `24` | `30` | `32` | `36` |
| `RefPillHeight` | `max(16, CommitRowHeight - 6)` | `16` | `18` | `24` | `26` | `30` |
| `FileRowHeight` | `max(20, float32(24 + (ui-12)*2))` | `20` | `24` | `30` | `32` | `36` |
| `DiffLineHeight` | `float32(mono + 8) + max(0, float32(mono-12)*0.5)` *(round to int)* | `18` | `20` | `25` | `26` | `32` |
| `HunkHeaderHeight` | `max(24, DiffLineHeight + 8)` | `26` | `28` | `33` | `34` | `40` |
| `SearchHeight` | `max(22, float32(24 + (ui-12)*2))` *(sidebar search: `SearchHeight + 2`)* | `22` | `24` | `30` | `32` | `36` |
| `SubHeaderHeight` | `max(32, SearchHeight + 8)` | `32` | `32` | `38` | `40` | `44` |
| `InspectorBarHeight` | `max(28, CommitRowHeight + 4)` *(tab bar & 1-line summary)* | `28` | `28` | `34` | `36` | `40` |
| `DiffCharWidth` | `float32(mono) * 0.62` *(horizontal scroll `.RowWidth`)* | `6.2` | `7.44` | `9.3` | `9.92` | `12.4` |
| `GutterColWidth` | `max(40, ceil(FontMonoMeta * 3.9))` *(diff line # col)* | `40` | `43` | `55` | `59` | `75` |
| `HashColWidth` / `DateColWidth` | `max(66, ceil(FontMonoMeta*6.0))` / `max(128, ceil(FontCaption*11.6))` | `66`/`128` | `66`/`128` | `84`/`163` | `90`/`174` | `114`/`198` |

- **Theme integration**: Add `func (p Palette) UIThemeFor(m Metrics) *ui.Theme` setting `t.FontSize = m.FontBody` (keeping `p.UITheme()` as `p.UIThemeFor(DefaultMetrics())`). Pass `m := theme.MetricsForFontSize(vm.UIFontSize, vm.MonoFontSize)` into `ui.Themed(...)` and views.
- **Toolbar stability at `960px`**: Keep `ToolbarHeight` anchored at `max(36, titleBar.Height)` and clamp toolbar chrome label font size to `min(m.FontBodySm, 13)` so increasing UI font to `18px` never overflows the `960px` top bar.
- **Graph vertical alignment**: `paintCommitGraph` computes `mid = r.Y + r.H/2`, which automatically centers nodes on the scaled `m.CommitRowHeight` with zero hardcoded `24px` assumptions.

#### 2. Toolbar Display Popover (`Aa`) & Global Shortcuts
- **Toolbar Trigger (Zero `960px` Overflow)**: Place a single compact **`Aa`** ghost button (`Height(24)`, `Padding(0, 6)`, `NoShrink(true)`, tooltip `"Font Size (⌘= / ⌘− / ⌘0)"`) immediately to the left of the `Dark`/`Light` button in `views/toolbar.go`.
- **Anchored Popover (`ui.PopoverBase`, verified in `ui/overlay.go:83`)**:
  - **Reactive ownership note**: Hold `displayOpen := ui.NewSignal(false)` on `SplitState` (or in `root()`, **outside** `ui.Dynamic`) so stepping `+`/`−` inside the popover updates `vm` live **without** closing the popover!
  - Placement: `ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4}`.
  - Panel style: `Width(236)`, `Padding(10, 12)`, `Gap(8)`, `Background(p.BgElevated)`, `BorderWidth(1)`, `BorderColor(p.BorderStrong)`, `Radius(10)`, `Shadow(cardShadow)`.
  - **Popover Layout**:
    1. **UI Font Row**: `"UI Font"` (`TextSecondary`, `Grow(1)`) + `−` (`22×22` `BtnSecondary`, disabled at `10`) + `12px` (`38px` centered `FontMono` `tnum`) + `+` (`22×22` `BtnSecondary`, disabled at `18`).
    2. **Code Font Row**: `"Code Font"` (`TextSecondary`, `Grow(1)`) + `−` (`22×22` `BtnSecondary`, disabled at `10`) + `12px` (`38px` centered `FontMono` `tnum`) + `+` (`22×22` `BtnSecondary`, disabled at `20`).
    3. `HairlineH(p)`
    4. **Reset Row**: `"Reset to Default"` (`BtnGhost`, disabled when `ui == 12 && mono == 12`, `OnClick(act.ResetFontSize)`) + `ui.Spacer()` + muted shortcut badge `⌘0` (`FontMono`, `TextMuted`).
- **Verified Global Window Shortcuts (`cmd/grove-gui/main.go`, `ui/input.go:121`, `ui/keys.go:41-53`)**:
  ```go
  ui.Shortcut(ui.Cmd, ui.KeyEqual, actions.IncreaseFontSize)          // ⌘= (plus key)
  ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, actions.IncreaseFontSize) // ⌘+ (shifted)
  ui.Shortcut(ui.Cmd, ui.KeyMinus, actions.DecreaseFontSize)          // ⌘−
  ui.Shortcut(ui.Cmd, ui.Key0, actions.ResetFontSize)                 // ⌘0
  ```
  - `IncreaseFontSize` / `DecreaseFontSize` step both `UIFontSize` and `MonoFontSize` by `+1` / `-1` (each independently clamped to its bounds), persist to `~/.config/grove/config.toml` asynchronously, and show a brief toast (`"Font size: UI 14px · Code 14px"`).

---

### 9.6 V4 Theme, ViewModel, Action & Config Additions

| Layer | Symbol / Field | Specification |
| :--- | :--- | :--- |
| **`theme.go`** | `Metrics`, `MetricsForFontSize(uiSize, monoSize int)`, `DefaultMetrics()`, `(Palette).UIThemeFor(Metrics)` | Clamps `ui 10..18` / `mono 10..20` (default `12/12`); computes all font sizes, list row heights, diff line/char metrics, and column widths per §9.5. |
| **`config.go`** | `UIConfig` (`UIFontSize int`, `MonoFontSize int`) | TOML `[ui]` `ui_font_size = 12`, `mono_font_size = 12`; defaulted/clamped on `Load` and persisted on change. |
| **`root.go`** | `SplitState.DisplayPopoverOpen` | `*ui.Signal[bool]` kept outside `ui.Dynamic` so the `Aa` popover stays open while stepping font sizes. |
| **`viewmodel.go`** | V4 state fields | `UIFontSize`, `MonoFontSize`, `HistoryFilePath string`, `Stashes []model.StashEntry`, `SelectedStashRef string`, `StashFiles []model.FileChange`, `BranchDropSource` / `BranchDropTarget *model.BranchInfo`, `ResetDialogCommit *model.CommitItem`, `QuickInputModal *QuickInputState`, `DeleteBranchTarget *model.BranchInfo` (with `Unmerged bool`, `Error string`). |
| **`viewmodel.go`** | V4 `Actions` callbacks | `SetHistoryFilePath`, `OpenFileExternal`, `RevealFileInFinder`, `DropBranchAction`, `PushBranch`, `CreateBranch`, `RenameBranch`, `DeleteBranch`, `CreateTag`, `CherryPickCommit`, `RevertCommit`, `ResetBranch`, `SaveStash`, `SelectStash`, `ApplyStash`, `PopStash`, `DropStash`, `SetFontSize`, `IncreaseFontSize`, `DecreaseFontSize`, `ResetFontSize`. |
