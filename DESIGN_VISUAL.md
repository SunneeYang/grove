# Grove — Visual Design System & UI/UX Architecture

> **Single Source of Truth for Visual Craft (`cmd/grove-gui` + `cmd/grove`)**
> Grounded in `DESIGN.md`. Sections 1–12 capture the foundational MyGo/Fork design evolution (V1–V10); **Sections 13–14 are the authoritative current spec for Grove macOS/Windows Desktop GUI**, covering the shipped Variant D Twin-Pine icon, *"Quiet Precision"* + Uplink Blue palette, macOS sidebar vibrancy & GPU motion, Fork-style responsive unified top bar & compressed multi-host sidebar header, global `⌘K` Command Palette, collapsible branch folders, anchored Merge/Rebase branch-drop popover, optional matching remote branch deletion, Fork-style Local Changes, V20–V21 feedback & destructive guards, rich/semantic Diff Workbench (including the Fork-style 7-icon diff toolbar & clickable gap rows), GUI rendering/state performance architecture, and the 3-group 6-tab `980×700` Settings (with in-pane Master-Detail host detail) & First-Launch Onboarding sheets. For the matching **TUI** terminal realization of this exact visual system, see [`DESIGN_TUI.md`](DESIGN_TUI.md) §8.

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

### 2.0 MyGo v1 API migration

The desktop and mobile apps share the [Go module pin](go.mod). The versioned API notes below record the original checks against `v1.0.0-beta.4`. Run `make bin/mygo` for a project-local CLI matching the current dependency.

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
| `BgInput` | Recessed search field, commit textarea, segmented track | `#EEEFF2` | `#0D0E11` | Custom input fill |
| `BgSettingsRail` | Settings sheet left navigation rail | `#F1F3F6` | `#14161B` | Custom Settings surface |
| `BgSettingsCanvas` | Settings sheet scrollable right canvas & header/footer | `#F7F8FA` | `#191B21` | Custom Settings surface |
| `BgCard` | Settings flush-row group container & active rail pill | `#FFFFFF` | `#1F222A` | Custom Settings surface |
| `BgInset` | Recessed Settings disclosure drawers & summary strips | `#EEF0F4` | `#13151A` | Custom Settings surface |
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
| `AccentPressed` | Primary button pressed | `#096960` | `#0D7D72` |
| `AccentSubtle` | Subtle pine-teal wash for local active chips & badges | `rgba(13, 148, 136, 0.10)` | `rgba(20, 184, 166, 0.14)` |
| `HostRemote` | **Uplink Blue** remote context guardrail (`2px` top bar, remote icons, pills & links) | `#1D4ED8` | `#60A5FA` |
| `HostRemoteSubtle` | Translucent Uplink Blue wash for remote host capsules, Col 2 prefix & scope button | `rgba(29, 78, 216, 0.10)` | `rgba(96, 165, 250, 0.13)` |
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

---

## 10. V5 Fork-Aligned 3-Column Architecture, Direct Manipulation & Compare Mode (`cmd/grove-gui`)

> **Target**: Eliminate every remaining navigation duplication and modal friction by adopting the **Workspace Rail × Fork Canvas** 3-column workbench — (1) full-height Col 1 Workspace Tree + dedicated Col 2 Fork Repo Navigator (`Local Changes`, `All Commits`, filter box, `Branches`, `Remotes`, `Tags`, `Stashes`) + pure Col 3 Main Stage (ZERO redundant `modeBar` `SegmentedControl`, ZERO `Branch Review` tab, ZERO separate `BranchModal`), (2) distilled 8-control `36px` toolbar with `Open In ▾` `SplitButton` and unified `Aa ▾` Display+Theme popover, (3) pure Fork direct manipulation (single-click Jump-to-Ref in an always-`--all` graph, double-click Checkout with `Stash & Switch` / `Jump to Worktree` / `Checkout Commit` safety dialogs, and **Shift/Cmd+Click dual-selection Compare Mode**), and (4) dedicated full-height `Stash Preview` Main Stage.
> Supersedes the dual-zone single-sidebar split (§8.1.1), `modeBar` `SegmentedControl` (§8.1.2), `TabBranch`, `All Branches / Current` toggle, `BranchModal`, and bottom-pane stash hijacking (§9.4.1).

---

### 10.1 Verified `mygo@v1.0.0-beta.4` APIs (Zero-Guesswork Contract)

All symbols below are verified directly against `$(go env GOMODCACHE)/github.com/egoist/mygo@v1.0.0-beta.4/ui/`:

| Capability | Exact Verified Symbol & Source | Usage Contract & Critical Gotchas |
| :--- | :--- | :--- |
| **Double-click detection** | `Element.OnPointer(fn func(ui.PointerEvent)) ui.Element` (`ui/engine.go:1678`)<br>`ui.PointerEvent{Kind, Button, Clicks, Mods, X, Y, Window}` (`ui/input.go:67-88`)<br>`ui.PointerPress` / `ui.PointerRelease` (`ui/input.go:93-98`)<br>`(*ui.ListElement[T, K]).OnActivate(fn func(item T))` (`ui/list.go:616`) | `OnPointer` chains (`beforePointer`) without clobbering `.OnClick(...)` or `.Drag(...)`. Fire double-click on `ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 && ev.Mods == 0`.<br>**CRITICAL NODE-STABILITY RULE (`ui/input.go:924-928`, `click_count_test.go:66`)**: If click #1 triggers a `ui.Dynamic` / `ui.DynamicOn` rebuild that **recreates** the row's `ui.ButtonBase` node, `mygo` sees a new `nodeID` (`target != last`) and **resets `ev.Clicks` back to `1`**! Keep the interactive `ButtonBase` **mounted outside `ui.Dynamic`** inside the `ui.List` row builder (binding reactive style closures `s.Background(func() s.Color { ... })` and reading `read()` inside handlers), or mount `OnPointer` on `r.Element()` (`ui/list.go:78`) when the row has no inner clickable child. |
| **Shift / Cmd modifier clicks** | `ui.Current().Modifiers() ui.Modifiers` (`ui/hooks.go:537`, `clickmods_test.go:14`)<br>`ui.Shift`, `ui.Cmd`, `ui.Ctrl`, `ui.Alt`, `ui.Super` (`ui/keys.go:246-260`) | Exact names are `ui.Shift` and `ui.Cmd` (NOT `ModShift`/`ModCmd`). Inside `OnClick`, `ui.Current().Modifiers()` returns the modifiers held when the pointer went down (and `0` for keyboard/AX clicks). Check `mods := ui.Current().Modifiers(); compare := mods&(ui.Shift|ui.Cmd) != 0` directly inside `OnClick` (capture `ctx := ui.Current()` at build time or call `ui.Current().Modifiers()` inside the handler). Also available on `PointerEvent.Mods` (`ui/input.go:943`). |
| **Programmatic list scroll-to-row** | `(*ui.ListElement[T, K]).ScrollTo(i int, align s.Alignment, a ...ui.Animation)` (`ui/list.go:631`)<br>`s.Center`, `s.Start`, `s.End`, `0` (minimal reveal)<br>`ui.Smooth` (`ui/motion.go:42`) | On explicit ref jump (Col 2 click), call `list.ScrollTo(idx, s.Center, ui.Smooth)` so the target commit lands centered in the graph viewport (automatically snaps instantaneously when system `ReduceMotion` is active). Use `list.ScrollTo(idx, 0)` for regular keyboard/selection sync. |
| **Programmatic search focus (`⌘B`)** | `Element.FocusBind[T comparable](sig *ui.Signal[T], value T) ui.Element` (`ui/focus.go:204`, `field_focus_test.go:8`)<br>`Element.Focus(options ...ui.FocusOptions)` (`ui/engine.go:1915`) | Hold `FocusTarget *ui.Signal[string]` on `SplitState` (default `""`). Bind Col 2's ref filter `ui.SearchField` with `.FocusBind(splits.FocusTarget, "ref-filter")`. Pressing `⌘B` ensures `splits.Col2Visible.Set(true)` and sets `splits.FocusTarget.Set("ref-filter")` — `FocusBind` automatically defers focus until Col 2 mounts on the next frame (`ui/focus.go:186,289`)! |
| **Global shortcuts** | `ui.Shortcut(mods ui.Modifiers, key ui.Key, fn func())` (`ui/input.go:121`)<br>`ui.Key1`, `ui.Key2`, `ui.KeyB`, `ui.KeyEscape` (`ui/keys.go:15,54,55,64`) | Register in `cmd/grove-gui/main.go`:<br>• `ui.Shortcut(ui.Cmd, ui.Key1, func() { splits.Col1Visible.Set(!splits.Col1Visible.Get()) })`<br>• `ui.Shortcut(ui.Cmd, ui.Key2, func() { splits.Col2Visible.Set(!splits.Col2Visible.Get()) })`<br>• `ui.Shortcut(ui.Cmd, ui.KeyB, func() { splits.Col2Visible.Set(true); splits.FocusTarget.Set("ref-filter") })`<br>• `ui.Shortcut(0, ui.KeyEscape, actions.ClearCompare)` (only acts when Compare Mode is active and no modal/text input claims Escape). |
| **Toolbar SplitButton** | `ui.SplitButton(label string) ui.SplitButtonParts` (`ui/splitbutton.go:11,93`) | Returns `{Group, Button, Arrow}`. Style `Group` with `s.Height(24), s.NoShrink(true)`; attach primary action to `Button.OnClick(...)` and dropdown menu to `Arrow.PopoverMenuButton(...)` (matching existing `Pull` SplitButton in `views/toolbar.go:156`). |

---

### 10.2 3-Column Nested `ui.Split` Topology & `960×600` Geometry Contract

```text
┌─────────────────────────────────────────────────────────────────────────────────────────────────┐
│ ● ● ● │ [◧][◨] group/repo › branch [wt] │ Fetch  Pull▾(↓2)  Push(↑1)  Stash │ Health● OpenIn▾ ↻ Aa▾│ 36px
├──────────────────┬──────────────────┬───────────────────────────────────────────────────────────┤
│ COL 1: WORKSPACE │ COL 2: REPO NAV  │ COL 3: MAIN STAGE (ZERO modeBar SegmentedControl!)        │
│ (Full Height,    │ (Pure Fork Nav,  │                                                           │
│  ⌘1 toggle)      │  ⌘2 toggle)      │  [ConflictBanner — only when OperationState.InProgress]   │
│                  │                  │                                                           │
│ [Search repos…]  │ ▸ Local Changes 4│  3 Mutually Exclusive Full-Height Canvases:               │
│ All Dirty WT ⚠   │ ● All Commits    │                                                           │
│ FetchAll PullFF  │ ──────────────── │  A. Local Changes:                                        │
│ ──────────────── │ [Filter refs… ⌘B]│     ui.Split(ChangesWidth): [FileTree+CommitDock | Diff]  │
│ ▾ pineapple  (8) │ ▾ Branches   (6) │                                                           │
│   ● server   dev │   ✓ dev          │  B. All Commits (ALWAYS --all; never filters branches):   │
│     ├─ feat-a  ● │   ⑂ master       │     Compact 32px Top Strip (ByDate|Topo, Search, chips)   │
│     └─ fix-b   ✓ │   ⑂ feat/ui      │     ui.SplitVerticalPercent(52%):                         │
│     + Worktree   │ ▾ Remotes        │       Top: Commit Graph Table (dual-select Compare aware) │
│   ● client  main │   ▾ origin  (12) │       Bot: Commit|Changes Inspector OR Compare Inspector  │
│ ▾ miwu       (5) │ ▾ Tags      (24) │                                                           │
│   ● vast     dev │ ▾ Stashes    (2) │  C. Stash Preview (when a Stash is clicked in Col 2):     │
│                  │   stash@{0} …    │     32px Stash Action Bar (Apply · Pop · Drop · ×)        │
│                  │                  │     ui.Split(ChangesWidth): [Stash FileTree | Diff]       │
└──────────────────┴──────────────────┴───────────────────────────────────────────────────────────┘
   240px (180..380)   205px (170..320)                    Fluid (Min 500px)
```

#### 1. `SplitState` & Theme Constants (`views/root.go`, `theme/theme.go`)
- **Signals on `SplitState`** (mounted outside `ui.Dynamic` so divider drags & toggles never reset scroll or focus):
  - `WorkspaceWidth *ui.Signal[float32]` — default **`240`** (`theme.WorkspaceWidth = 240`, `Min = 180`, `Max = 380`).
  - `RepoNavWidth *ui.Signal[float32]` — default **`205`** (`theme.RepoNavWidth = 205`, `Min = 170`, `Max = 320`).
  - `Col1Visible *ui.Signal[bool]` — default **`true`** (`⌘1`).
  - `Col2Visible *ui.Signal[bool]` — default **`true`** (`⌘2`).
  - `FocusTarget *ui.Signal[string]` — default **`""`** (`"ref-filter"` on `⌘B`).
  - `ChangesWidth *ui.Signal[float32]` — default **`260`** (`Min = 180`, `Max = 480`).
  - `HistoryTopPct *ui.Signal[float32]` — default **`52`** (`theme.HistoryTopDefaultPct = 52`, `FirstMin = 170`, `SecondMin = 180`).
  - `CommitFilesWidth *ui.Signal[float32]` — default **`260`** (`Min = 180`, `Max = 480`).
  - `DisplayPopoverOpen *ui.Signal[bool]` — default **`false`**.
  - **Removed**: `SidebarWidth`, `SidebarReposPct`, `SidebarExplorerCollapsed`.
- **Internal File-Tree / Diff Split Bounds (`MainStageMinWidth = 500`)**:
  - Relax `ChangesMinWidth` / `HistoryFilesMinWidth` to **`180`** (default `260`, max `480`) and `DiffMinWidth` / `HistoryDiffMinWidth` to **`300`** (`180 + 1 + 300 = 481px <= 500px`).

#### 2. Nested `ui.Split` Composition & Collapsed States (`views/root.go`)
Compose via a single reactive `ui.DynamicOn` keyed on `[2]bool{splits.Col1Visible.Get(), splits.Col2Visible.Get()}`:
1. **`[true, true]` (Default 3-Column)**:
   - Outer: `ui.Split(splits.WorkspaceWidth, col1Workspace, rightTwo).Limits(ui.SplitLimits{FirstMin: 180, FirstMax: 380, SecondMin: 671}).Reset(240)` *(where `671 = RepoNavMinWidth(170) + 1 + MainStageMinWidth(500)`)*.
   - Inner (`rightTwo`): `ui.Split(splits.RepoNavWidth, col2RepoNav, col3MainStage).Limits(ui.SplitLimits{FirstMin: 170, FirstMax: 320, SecondMin: 500}).Reset(205)`.
2. **`[true, false]` (Col 2 collapsed via `⌘2`)**:
   - Single `ui.Split(splits.WorkspaceWidth, col1Workspace, col3MainStage).Limits(ui.SplitLimits{FirstMin: 180, FirstMax: 380, SecondMin: 500}).Reset(240)`.
3. **`[false, true]` (Col 1 collapsed via `⌘1`)**:
   - Single `ui.Split(splits.RepoNavWidth, col2RepoNav, col3MainStage).Limits(ui.SplitLimits{FirstMin: 170, FirstMax: 320, SecondMin: 500}).Reset(205)`.
4. **`[false, false]` (Focus Mode — both collapsed)**:
   - Mount `col3MainStage()` directly at full window width (`paneStyle...`).

#### 3. Verified `960×600` Minimum-Window Budget (Zero Clipping Proof)
Per `ui/split.go:30-48` (`SplitLimits.fit` applies `min(v, room-secondMin)` then `max(v, firstMin)`):
- **At `1360px` default** (`[true, true]`): Col 1 = `240px` + `1px` + Col 2 = `205px` + `1px` → **Col 3 = `913px` (67.1%)**.
- **At `960px` minimum** (`[true, true]`, defaults `240 / 205`):
  - Outer (`room = 959`): `min(240, 959 - 671 = 288) = 240px`; `rightTwo = 719px`.
  - Inner (`room = 718`): `min(205, 718 - 500 = 218) = 205px`; **Col 3 = `513px`**.
  - Inside Col 3 (`room = 512`): File Tree (`default 260`, `FirstMin: 180`, `SecondMin: 300`) auto-clamps cleanly to **`212px` File Tree + `300px` Diff Viewer**.
  - Dragging Col 1 to max `380px` at `960px` auto-clamps at `288px` (Col 2 clamps to `170px`, Col 3 holds `500px`) — zero overflow or crushed panes!
- **All Commits graph column compression when Col 3 width `< 580px`**:
  - Measure Col 3 via `container.Size()`; when `w < 580`, compact `Author` to `84px` and `Date` to `104px`; when `w < 460`, hide `Author` so Graph + Ref Pills + Subject + Short Hash remain legible.

#### 4. Column Surface & Role Boundaries
- **Col 1 — Workspace Tree (`BgSidebar`)**: Dedicated full-height `workspaceSidebar` (Search, `All/Dirty/WT/Health` chips, `Fetch All`/`Pull FF`, collapsible Groups → Repos → Worktrees + `+ Worktree`). **Never** splits vertically with refs.
- **Col 2 — Fork Repo Navigator (`BgPane` or `BgSidebar` — use `BgPane` for subtle 2% tonal step between Col 1 `BgSidebar`, Col 2 `BgPane`, and Col 3 `BgCanvas`)**:
  - **Top Navigation (ONLY 2 rows, `Height(p.FileRowHeight)`, `Margin(0, 4)`, `Padding(0, 8)`, `Radius(5)`)**:
    1. **`Local Changes`** (`≡` glyph + dirty count badge `len(vm.Changes)` in `Modified` tint when `> 0`). Active when `vm.MiddleTab == TabChanges && vm.SelectedStash == nil`.
    2. **`All Commits`** (`●` glyph). Active when `vm.MiddleTab == TabHistory && vm.SelectedStash == nil`.
    - **`Branch Review` is REMOVED completely.**
  - `HairlineH(p)` (`Margin(4, 8)`).
  - **Ref Filter Box**: `ui.SearchField(query).Placeholder("Filter refs… (⌘B)").FocusBind(splits.FocusTarget, "ref-filter")`.
  - **Collapsible Sections** (`ui.List` with fixed `p.ExplorerRowHeight`): `Branches`, `Remotes` (excluding symbolic `*/HEAD`), `Tags` (capped at `50` with `"Show all N tags"` row), `Stashes`.
- **Col 3 — Main Stage (`BgCanvas`, ZERO top `modeBar` `SegmentedControl`)**:
  - Mounts `ConflictBanner` only while `vm.OperationState.InProgress`.
  - Cleanly switches among 3 mutually exclusive canvases:
    - **Canvas A — `Local Changes`** (`vm.SelectedStash == nil && vm.MiddleTab == TabChanges`): `ui.Split(splits.ChangesWidth, ChangesPane, diffView)` (File Tree + Commit/Amend/Push/MR Dock | Diff Viewer).
    - **Canvas B — `All Commits`** (`vm.SelectedStash == nil && vm.MiddleTab == TabHistory`):
      - **Compact Top Strip (`Height(p.SubHeaderHeight)` = `32px`, `BgPane`, bottom `1px` `BorderHairline`, `Padding(0, 10)`, `Gap(6)`, `Align(Center)`)**:
        - Left: **`By Date | Topo`** `SegmentedControl` (always runs `--all`; **remove** `All Branches / Current` toggle and `Branch: All` dropdown!).
        - Optional dismissible chips (only when active):
          - **`File: <base> ✕`** (`fileHistoryChip`, §9.3.4)
          - **`Compare <labelA> ↔ <labelB> ✕`** (§10.4.3)
        - `ui.Spacer()`
        - Right: Commit `ui.SearchField` (`Width(200)`, `MinWidth(100)`, `Shrink(1)`, placeholder `"Search commits, author:, path:…"`).
      - **Vertical Split**: `ui.SplitVerticalPercent(splits.HistoryTopPct, HistoryGraph, bottomInspector).Limits(FirstMin: 170, SecondMin: 180).Reset(52)`.
        - `bottomInspector` renders **Compare Inspector** (§10.4.3) when `vm.CompareCommitHash != ""`, otherwise standard **`Commit | Changes` Inspector** (§8.1.3).
    - **Canvas C — `Stash Preview`** (`vm.SelectedStash != nil`): Dedicated full-height canvas (§10.5).

---

### 10.3 Distilled 8-Control Toolbar (`36px` Height)

```text
┌─────────────────────────────────────────────────────────────────────────────────────────────────┐
│ ● ● ● │ [◧] [◨]  group / repo › branch [wt]  [⟳] │ Fetch  Pull▾(↓2)  Push(↑1)  Stash │ Health● OpenIn▾ ↻ Aa▾ │
└─────────────────────────────────────────────────────────────────────────────────────────────────┘
  ~82px    52px      Fluid (Grow 1, ~260px @ 960px)     Center: Fork Core 4 (~265px)     Right (~240px)
```

Keep toolbar chrome height `max(36, titleBar.Height)` and clamp toolbar font sizes to `min(m.FontBodySm, 13)` so scaling UI fonts up to `18px` never overflows `960px`:

| Zone | # | Control | Spec & Visual Treatment |
| :--- | :-: | :--- | :--- |
| **Left** | `1` | **`[◧]` Col 1 Toggle** | `24×24` `ui.ButtonBase`, `Radius(6)`, tooltip `"Toggle Workspace Tree (⌘1)"`, `AccessSelected(col1Visible)`. Draw crisp `13×11` rounded-rect sidebar icon via `ui.Painter` (`1.25px` outer rect + left vertical divider at `x+4.25` + subtle fill on left strip when `col1Visible`, stroke `p.Accent` when active / `p.TextMuted` when collapsed — avoids Unicode glyph tofu). |
| **Left** | `2` | **`[◨]` Col 2 Toggle** | Same `24×24` vector toggle, tooltip `"Toggle Repo Navigator (⌘2)"`, `AccessSelected(col2Visible)`. Draws `13×11` icon with **inner-left second rail** (`x+3.5` and `x+7.5`, middle strip filled when `col2Visible`) so Col 1 vs Col 2 icons are unmistakably distinct at a glance. |
| **Left** | — | **Breadcrumb + BusyPill** | `group / repo › branch [wt]` (`Grow(1)`, `MinWidth(90)`, `Ellipsis`) + transient `BusyPill` (`MaxWidth(84)`, rendered **only** while `Scanning \|\| BusyMessage != "" \|\| BatchRunning`). Remove `groveMark` from toolbar to reclaim `21px`. |
| **Center** | `3` | **`Fetch`** | `ActionButton(p, "Fetch", BtnSecondary, disabled, act.FetchSelected)`, tooltip `"Fetch remotes (--prune)"`. |
| **Center** | `4` | **`Pull ▾ (↓N)`** | `ui.SplitButton("Pull")` / `ui.SplitButton("Pull ↓N")` (`Height(24)`). Primary click runs `PullFFOnly`; dropdown (`PopoverMenuButton`) offers `Pull (Fast-Forward Only)`, `Pull (Rebase)`, `Pull (Merge)`, `Fast-Forward to Upstream`. Uses `p.Behind` / `p.BehindBg` tint when `behind > 0`. |
| **Center** | `5` | **`Push (↑N)`** | `ActionButton(p, label, BtnSecondary, disabled, act.Push)` (`"Push"` or `"Push ↑N"` with `FontFeatures("tnum")`). When `ahead > 0`, tint button subtly with `p.Ahead` text + `p.Ahead.Alpha(0.12)` bg + `p.Ahead.Alpha(0.30)` border so pending pushes stand out calmly. Disabled when `!hasTarget \|\| blocked \|\| (hasUpstream && ahead == 0)`. |
| **Center** | `6` | **`Stash`** | `ActionButton(p, "Stash", BtnSecondary, disabled, openSaveStash)`. Disabled when `!hasTarget \|\| blocked \|\| len(vm.Changes) == 0`. Opens Quick Input Dialog in `ActionSaveStash` mode. |
| **Right** | `7` | **`Health ●`** | Compact `24px` pill with `6px` `StatusDot` + `Health` / `Warn` / `Error` label (`toolbarHealthPill`). Click opens `HealthModal`. |
| **Right** | `8` | **`Open In ▾`** | **`ui.SplitButton("Open In")`** (`Height(24)`, `NoShrink(true)`, `Group.Disabled(!hasTarget)`).<br>• **Primary segment (`Button`)**: tooltip `"Open in Cursor (default)"`, `OnClick` invokes `act.OpenExternal(workspace.ToolEditor)`.<br>• **Dropdown segment (`Arrow`)**: `PopoverMenuButton` (`SideBottom`, `Align: s.End`, `Offset: 4`) listing: `Cursor` *(subtitle `"Default editor"`, `ToolEditor`)*, `m.Separator()`, `lazygit` (`ToolLazygit`), `Fork` (`ToolGitGUI`), `Terminal` (`ToolTerminal`), `Finder` (`ToolFinder`). |
| **Right** | — | **`↻` Refresh** | `24×24` `BtnGhost`, tooltip `"Refresh all repositories (⌘R)"`. |
| **Right** | — | **`Aa ▾` Display & Theme** | `ActionButton(p, "Aa ▾", BtnGhost, ...)`, tooltip `"Display & Appearance (⌘= / ⌘− / ⌘0)"`. Anchors **`ui.PopoverBase`** (`Width(244)`, `Padding(10, 12)`, `Gap(8)`, `BgElevated`, `Radius(10)`, `Shadow(cardShadow)`, `DisplayPopoverOpen` owned on `SplitState`) containing:<br>1. **UI Font**: `"UI Font"` + `−` (`22×22`) + `12px` (`tnum`) + `+` (`22×22`) (`10..18`).<br>2. **Code Font**: `"Code Font"` + `−` (`22×22`) + `12px` (`tnum`) + `+` (`22×22`) (`10..20`).<br>3. **Reset row**: `"Reset to Default"` (`BtnGhost`) + `⌘0`.<br>4. `HairlineH(p)`<br>5. **Appearance Row**: `"Appearance"` (`TextSecondary`, `Grow(1)`) + **`SegmentedControl(p, []string{"Light", "Dark"}, activeIdx, false, setAppearance)`** (calls `act.ToggleTheme` when changed; keeps popover open so the user sees the theme flip live!). |

---

### 10.4 Fork Direct Manipulation & Compare Mode

#### 1. Single-Click Jump-to-Ref (Col 2 `Branches` / `Remotes` / `Tags`)
- **Rule**: The `All Commits` graph **ALWAYS** displays `--all`. Clicking any local branch, remote branch, or tag in Col 2 **NEVER** filters away other branches.
- **Behavior (`act.JumpToRef(ref, tipSHA)`)**:
  1. Clears `SelectedStash` and `CompareCommitHash`, switches Col 3 to `TabHistory` (`All Commits`) if currently on `Local Changes` or `Stash Preview`.
  2. Resolves the ref's tip commit SHA (`branch.Hash` / `tag.Hash`, or via `git rev-parse <ref>^{commit}` if empty).
  3. Sets `HighlightedRef = row.id` (gives that Col 2 row `BgSelected` + `Semibold`) and `SelectedCommitHash = tipSHA` + increments a `ScrollToCommitSeq uint64` counter so repeated clicks on the same ref still re-center the viewport.
  4. In `HistoryGraph`, `ui.Watch` on `ScrollToCommitSeq` finds `idx := slices.IndexFunc(commits, ...)` and calls **`list.ScrollTo(idx, s.Center, ui.Smooth)`**.
  5. **Pagination / Deep-History Guard**: If `tipSHA` is not yet in the loaded `vm.Commits` window, the controller fetches/extends commit history until `tipSHA` is loaded (or loads `tipSHA`'s commit detail + files directly while showing a calm toast `"Commit outside current log window — showing details"` if beyond the cap) so the bottom inspector always populates cleanly.

#### 2. Double-Click Checkout & Safety Dialogs
All double-click dialogs extend the existing `ActionDialog` / `actionModal` sheet in `cmd/grove-gui/views/action_modals.go` (`ui.DialogBase`, `Width(420)`, `MaxHeight(min(capPx, size.Height-48))`, `BgElevated`, `Radius(12)`, `BorderStrong`, `modalShadow`):

| Target | Trigger | Clean / Normal Path | Guard / Confirmation Dialog |
| :--- | :--- | :--- | :--- |
| **Col 2 · Local Branch** | Double-click (`Clicks == 2`, `Mods == 0`) | If `b.IsCurrent`: no-op (toast `"Already on '<name>'"`).<br>If clean & not held by another worktree: immediate `git switch <name>` + toast `"Switched to '<name>'"`. | • **Held by another linked worktree** (`wtPath != ""`): open **`ActionJumpWorktree`** (`capPx = 240`):<br>  Title: `Branch Already Checked Out`<br>  Body: `"Branch '<name>' is currently open in worktree '<wtDir>'."` + recessed mono path pill.<br>  Footer: `Cancel` (`BtnSecondary`) \| **`Jump to Worktree`** (`BtnPrimary`, switches Col 1 selection to that worktree!).<br>• **Dirty working tree** (`len(vm.Changes) > 0`): open **`ActionStashSwitch`** (`capPx = 260`):<br>  Title: `Uncommitted Changes`<br>  Body: warning banner (`BannerWarnBg`) `"You have N uncommitted change(s) on '<current>'. Stash them before switching to '<target>'?"` + optional compact checkbox `Include untracked files (-u)` (default `true`).<br>  Footer: `Cancel` (`BtnSecondary`) \| **`Stash & Switch`** (`BtnPrimary`, runs atomic `StashAndSwitch` and toasts `"Stashed changes and switched to '<target>'"`). |
| **Col 2 · Remote Branch (`origin/feat`)** | Double-click (`Clicks == 2`, `Mods == 0`) | Runs `Checkout & Track` (`git switch --track origin/feat`, or switches to existing local `feat` if already present) + toast. | Passes through the **exact same** `ActionJumpWorktree` (if local `feat` is open in another worktree) and `ActionStashSwitch` (if working tree is dirty) guards! |
| **Col 3 · Commit Row** OR **Col 2 · Tag** | Double-click (`Clicks == 2`, `Mods == 0`) | Always opens lightweight confirmation dialog so users never enter detached HEAD by accident. | **`ActionCheckoutCommit`** (`capPx = 290`):<br>  Title: `Checkout Commit` (or `Checkout Tag '<tag>'`)<br>  Body: recessed target commit card (`BgPane`, `BorderHairline`, `Radius(6)`, `Padding(8, 10)`) showing `shortSHA` (`p.Accent`, `FontMono`) + subject (`TextPrimary`) + `author · date` (`TextMuted`), plus calm caption `"Checking out a commit puts this repository in a detached HEAD state."` (If working tree is dirty, show inline `BannerWarnBg` note `"Working tree has N uncommitted changes — commit or stash first."` and disable Checkout.)<br>  Footer: `Cancel` (`BtnSecondary`) \| **`New Branch Here…`** (`BtnSecondary`, transitions immediately into `ActionNewBranch` with `Base = sha`) \| **`Checkout (Detached HEAD)`** (`BtnPrimary`, executes `git switch --detach <sha>`). |

> **Drag Branch A → Drop on Branch B**: Unchanged from §9.2 (`ActionBranchDrop`: `Merge 'A' into 'B'`, `Rebase 'A' on 'B'`, `Fast-Forward 'B' to 'A'`).

#### 3. Shift+Click / Cmd+Click Compare Mode (`git diff <A> <B>`)
Works seamlessly on **two commits in the Commit Graph** OR **two branches/tags in Col 2** (even mixing a branch in Col 2 with a commit in the graph, because both resolve to commit SHAs!):

- **Selection State Machine**:
  - `ViewModel` fields:
    - `SelectedCommitHash string` — Anchor **`A`** (normal single selection).
    - `CompareCommitHash string` — Target **`B`** (non-empty **iff** Compare Mode is active).
    - `CompareLabelA, CompareLabelB string` — Display names (branch/tag name when picked from Col 2, else 7-char short SHA).
    - `CompareRefA, CompareRefB string` — Optional Col 2 `row.id` keys so both refs highlight in Col 2 when comparing refs.
    - `CompareFiles []model.FileChange`, `CompareFilesLoading bool`.
  - **Transitions**:
    1. **Plain Click** (`mods&(ui.Shift|ui.Cmd) == 0`): sets `A` (and `CompareRefA`), clears `CompareCommitHash` / `CompareRefB` (exits Compare Mode).
    2. **Shift+Click or Cmd+Click** (`mods&(ui.Shift|ui.Cmd) != 0`):
       - If no anchor `A` exists yet: behaves like plain click (sets `A`).
       - If clicked target equals `A` or `B`: clears `B` (exits Compare Mode).
       - Otherwise: keeps `A`, sets `B` = clicked commit/ref tip, switches Col 3 to `All Commits`, scrolls if needed, and runs `git diff --numstat -M <A> <B>` + loads the first file's diff (`git diff <A> <B> -- <file>`).
    3. **`Swap ↔`**: swaps `(A, LabelA, RefA) ↔ (B, LabelB, RefB)` and re-runs `git diff <A> <B>`.
    4. **`Clear ✕`** or **`Escape`**: clears `CompareCommitHash` / `CompareRefB` / `CompareFiles`, returning the bottom inspector to single-commit `Commit | Changes` for `A`.

- **Visual Treatment — Dual-Selection Highlight (Graph & Col 2)**:
  - **Palette tokens** (add to `theme.Palette`):
    - `CompareBg`: Light `rgba(15, 118, 110, 0.14)` / Dark `rgba(46, 196, 182, 0.18)` (cohesive multi-select wash for both `A` and `B` rows; distinct subtle warmth via endpoint badges).
    - `CompareBadgeA` / `CompareBadgeABg`: Pine-Teal `p.Accent` on `p.AccentSubtle` (`1px` `p.Accent.Alpha(0.45)` border).
    - `CompareBadgeB` / `CompareBadgeBBg`: Indigo/Violet (Light `#6D28D9` on `rgba(109, 40, 217, 0.12)` / Dark `#C4B5FD` on `rgba(167, 139, 250, 0.16)`, `1px` border) so **`A` (Base)** and **`B` (Target)** are instantly distinguishable in both Graph and Col 2!
  - **Graph Rows (`views/history_graph.go`)**:
    - Both row `A` and row `B` paint `CompareBg.Over(BgCanvas)` (updating `paintCommitGraph` node halo `rowBG` identically!) + `2px` left accent bar (`p.Accent` on `A`, `CompareBadgeB` on `B`) + compact **`A`** / **`B`** pill (`16×16`, `Radius(4)`, `10.5px` Bold Mono, `NoShrink(true)`) placed cleanly between the Graph column and Ref Pills/Subject.
  - **Col 2 Ref Rows (`views/repo_explorer.go`)**:
    - When `CompareRefA == row.id` or `CompareRefB == row.id`, tint row with `CompareBg` and render trailing `16×16` **`A`** / **`B`** badge pill on the right edge.
  - **All Commits Top Strip Chip**:
    - When `vm.CompareCommitHash != ""`, show compact dismissible pill beside `By Date | Topo`:
      `Compare <labelA> ↔ <labelB>  ✕` (`Bg: CompareBadgeABg`, `Border: p.Accent.Alpha(0.35)`, `MaxWidth(240)`, `Ellipsis`).

- **Bottom Inspector — Compare Mode Layout** (replaces `Commit | Changes` tab bar while `vm.CompareCommitHash != ""`):
  ```text
  ┌──────────────────────────────────────────────────────────────────────────────────────────┐
  │ Comparing  [A dev] ↔ [B feat/ui]   14 files  +312 −88           [Swap ↔]      [Clear ✕]  │ 28–32px
  ├─────────────────────────────────┬────────────────────────────────────────────────────────┤
  │ [Filter files…] [Tree]       14 │ internal/core/diff/parser.go           M +42 −8 [U|S]  │
  │ ▾ 📁 internal                   │ @@ -104,6 +104,14 @@                                   │
  │   ▾ 📁 core                     │  104  104   func ParseDiff(r io.Reader) {              │
  │     [M] parser.go       +42 −8  │ +105        return parseStreaming(r)                   │
  └─────────────────────────────────┴────────────────────────────────────────────────────────┘
  ```
  - **Header Bar** (`Height(p.InspectorBarHeight)`, `BgPane`, bottom `1px` `BorderHairline`, `Padding(0, 10)`, `Gap(6)`, `Align(Center)`):
    - `"Comparing"` (`TextMuted`, `FontCaption`) + **`A`** mini-badge + `<labelA>` (`FontMono`, `TextPrimary`, `MaxWidth(140)`, `Ellipsis`) + `↔` (`TextMuted`) + **`B`** mini-badge + `<labelB>` (`FontMono`, `TextPrimary`, `MaxWidth(140)`, `Ellipsis`) + tabular file count & `+X −Y` (`fileStats`) + `ui.Spacer()` + **`Swap ↔`** (`BtnSecondary`, `Height(max(20, p.SearchHeight-4))`) + **`Clear ✕`** (`BtnGhost`, tooltip `"Exit Compare Mode (Esc)"`).
  - **Body**: Reuses `ui.Split(splits.CommitFilesWidth, fileTree(CompareFiles), diffView)` (`FirstMin: 180, FirstMax: 480, SecondMin: 300`). Empty state when identical: `"No differences between <labelA> and <labelB>"`.

---

### 10.5 Dedicated `Stash Preview` Main Stage & Explicit Deletion List

#### 1. Dedicated Full-Height `Stash Preview` Canvas (`Col 3`)
Clicking any stash in Col 2 `Stashes` sets `vm.SelectedStash` and switches **all of Col 3** to `StashPreview` (never hijacking `All Commits`' bottom pane):
- **Top Stash Action Bar (`Height(p.SubHeaderHeight)` = `32px`, `BgPane`, bottom `1px` `BorderHairline`, `Padding(0, 10)`, `Gap(8)`, `Align(Center)`, `NoShrink(true)`)**:
  - `Badge(p, item.Ref, p.Accent, p.AccentSubtle)` (`stash@{0}`) + `·` + `stashBranch(item)` (`TextMuted`, `FontCaption`, `MaxWidth(130)`, `Ellipsis`) + `·` + `item.Message` (`TextPrimary`, `FontBodySm`, `Grow(1)`, `MinWidth(60)`, `Ellipsis`, full message in tooltip).
  - Right actions (`Gap(4)`, `NoShrink(true)`): **`Apply`** (`BtnSecondary`), **`Pop`** (`BtnSecondary`), **`Drop`** (`BtnDanger`, opens `ActionDropStash` confirmation), and **`×`** (`BtnGhost`, `Label("Close stash preview")`, calls `act.CloseStash` to return cleanly to `Local Changes` or `All Commits`).
- **Body (`Grow(1)`)**:
  - Full-height `ui.Split(splits.ChangesWidth, stashFileTree, diffView).Limits(ui.SplitLimits{FirstMin: 180, FirstMax: 480, SecondMin: 300}).Reset(260)`.
  - Clicking `Local Changes`, `All Commits`, or any branch/tag in Col 2 automatically clears `SelectedStash` and returns Col 3 to that canvas.

#### 2. Explicit Deletion & Retirement List (For Sol)

| Category | Target File / Symbol | Action |
| :--- | :--- | :--- |
| **Delete File** | `cmd/grove-gui/views/branch_modal.go` | **DELETE entire file** (and remove any `BranchModal*` tests referencing it). |
| **Remove UI Chrome** | `cmd/grove-gui/views/root.go`: `modeBar` (`SegmentedControl`), `separateFilters`, `BranchModal(...)` mount | **REMOVE** completely. Col 2 is the sole navigation source of truth. |
| **Remove Vertical Split** | `SplitState.SidebarWidth`, `SidebarReposPct`, `SidebarExplorerCollapsed` (`root.go`, `sidebar.go`, `repo_explorer.go`: `explorerHeader`) | **REPLACE** with 3-column `WorkspaceWidth`, `RepoNavWidth`, `Col1Visible`, `Col2Visible`, `FocusTarget`. |
| **Remove Toolbar Clutter** | `cmd/grove-gui/views/toolbar.go`: `Branches` button, 5 individual `externalLauncher` buttons (`Cursor`/`lazygit`/`Fork`/`Term`/`Finder`), standalone `Dark`/`Light` button, `groveMark` | **REPLACE** with `[◧]` `[◨]` toggles, `Fetch · Pull ▾ · Push · Stash`, `Health ●`, `Open In ▾` `SplitButton`, `↻`, unified `Aa ▾` popover. |
| **Remove `Branch Review`** | `MiddleTab` constant **`TabBranch`**, `ViewModel.BranchBase`, `ViewModel.BranchChanges`, `repo_explorer.go` `"Branch Review"` nav row, `changes.go` `TabBranch` / `branchComparison` block, `branch_state.go` / `state.go` branch-review loader | **DELETE** completely (users compare any two branches/commits on demand via Shift/Cmd+Click Compare Mode!). |
| **Remove Graph Filtering Controls** | `history_graph.go`: `All Branches / Current` `SegmentedControl`, `Branch: All` popover dropdown, bottom-pane `stashInspector` mount inside `TabHistory` | **REMOVE** (`All Commits` always runs `--all`; Stashes render in dedicated Col 3 `StashPreview`). |
| **Remove Obsolete `ViewModel` / `Actions` Fields** | `HistoryAllBranches`, `HistoryBranchRef`, `BranchModalOpen`, `BranchModalAction`, `BranchModalNoFF`, `BranchModalError`, `OpenBranchModal`, `CloseBranchModal`, `SetBranchModalAction`, `SetBranchModalNoFF`, `ToggleHistoryAllBranches`, `SetHistoryBranch` | **DELETE** from `views/viewmodel.go` and controller wiring (`state.go`, `branch_state.go`, `main.go`). |

#### 3. V5 Theme, ViewModel & Actions Additions Summary

| Layer | Additions |
| :--- | :--- |
| **`theme/theme.go`** | Constants: `WorkspaceWidth = 240`, `WorkspaceMinWidth = 180`, `WorkspaceMaxWidth = 380`, `RepoNavWidth = 205`, `RepoNavMinWidth = 170`, `RepoNavMaxWidth = 320`, `MainStageMinWidth = 500`, `HistoryTopDefaultPct = 52`; relax `ChangesDefaultWidth = 260`, `ChangesMinWidth = 180`, `DiffMinWidth = 300`, `HistoryFilesDefaultWidth = 260`, `HistoryFilesMinWidth = 180`, `HistoryDiffMinWidth = 300`. Palette tokens: `CompareBg`, `CompareBadgeB`, `CompareBadgeBBg`. |
| **`views/viewmodel.go`** | `ActionKind`: `ActionStashSwitch`, `ActionJumpWorktree`, `ActionCheckoutCommit`. `ActionDialog`: `WorktreePath string`. `ViewModel`: `HighlightedRef string`, `ScrollToCommitSeq uint64`, `CompareCommitHash`, `CompareLabelA`, `CompareLabelB`, `CompareRefA`, `CompareRefB string`, `CompareFiles []model.FileChange`, `CompareFilesLoading bool`. `Actions`: `JumpToRef func(ref, tipSHA string)`, `ActivateRef func(branch model.BranchInfo)`, `ActivateTag func(tag model.TagInfo)`, `ActivateCommit func(commit model.CommitItem)`, `CompareSelectCommit func(hash string)`, `CompareSelectRef func(ref, label, tipSHA string)`, `SwapCompare func()`, `ClearCompare func()`, `SelectCompareFile func(path string)`. |
| **`internal/core/branch` & `history`** | `CheckoutCommit(ctx, repoPath, sha)` (`git switch --detach <sha>`), `StashAndSwitch(ctx, repoPath, targetRef, includeUntracked)` (atomic stash then switch), `ListCompareFiles(ctx, repoPath, revA, revB)` & `GetCompareFileDiff(ctx, repoPath, revA, revB, path)` (`git diff <A> <B>`). |
| **`cmd/grove-gui/main.go`** | Shortcuts: `⌘1` (`Col1Visible`), `⌘2` (`Col2Visible`), `⌘B` (`Col2Visible = true` + `FocusTarget = "ref-filter"`), `Escape` (`ClearCompare` when active). |

---

## 11. V6 Tag Operations, Git Flow & Git LFS UX Architecture (`cmd/grove-gui`)

> **Target**: Add complete daily-driver **Tag Operations** (create annotated/lightweight, push single/all, delete local/remote), **Git Flow** (init/configure, start/finish feature/release/hotfix with Fork-familiar branch context menus), and **Git LFS** (purpose-built for multi-GB game asset repos while silent on non-LFS repos) **without adding a single pixel to the distilled V5 8-control `36px` Toolbar**.
> **Core Placement Principle**: Tags, Git Flow, and Git LFS are **repository-scoped** workflows — they live in **Col 2 (`Repo Navigator`)**, **Col 3 (`DiffView` / `file_tree`)**, and reusable `ui.DialogBase` sheets, keeping `views/toolbar.go` 100% untouched at `960×600`.
> Every `mygo@v1.0.0-beta.4` API below is verified against `$(go env GOMODCACHE)/github.com/egoist/mygo@v1.0.0-beta.4/ui/`.

---

### 11.1 Tag Operations UX (Col 2 `Tags` + Create / Delete / Push)

#### 1. Tag Row Right-Click Menu (`views/repo_explorer.go`)
Attached to every tag row (`row.tag.Name != ""`) inside `explorerRef`. Also add `button.Label("Tag " + row.tag.Name)` for accessibility parity with branch rows. Let `blocked = actionsBlocked(read())`, `tag = row.tag`, `quoted = "'" + tag.Name + "'"`, and `remote = cmp.Or(vm.DefaultRemote, "origin")`:

| Order | Menu Item (`*ui.Menu`) | Disabled / Style Rule | Action |
| :---: | :--- | :--- | :--- |
| `1` | `Checkout '<tag>' (Detached HEAD)…` | `.Disabled(blocked \|\| act.ActivateTag == nil)` | `act.ActivateTag(tag)` (opens `ActionCheckoutCommit`) |
| `2` | `New Branch from '<tag>'…` | `.Disabled(blocked \|\| act.OpenActionDialog == nil)` | Opens `ActionNewBranch` with `Base: "refs/tags/" + tag.Name` |
| — | `m.Separator()` | | |
| `3` | `Push '<tag>' to origin` | `.Disabled(blocked \|\| act.PushTag == nil)` *(displays configured `remote` when != `"origin"`)* | `act.PushTag(tag.Name)` (`git push <remote> refs/tags/<tag>`) |
| `4` | `Delete '<tag>'…` | `.Danger().Disabled(blocked \|\| act.OpenActionDialog == nil)` | Opens `ActionDeleteTag` with `Tag: tag` |
| — | `m.Separator()` | | |
| `5` | `Copy Tag Name` | Always enabled | `WriteClipboard(tag.Name)` + toast `"Copied tag name"` |

#### 2. `Tags` Section Header Affordances (`views/repo_explorer.go`)
Upgrade the `Tags` section row (`row.id == "tags"`) in `explorerSection` without introducing nested clickable buttons:
- **Layout Structure**: Wrap `row.id == "tags"` in a `ui.Row()` (`Height(p.ExplorerRowHeight)`, `Margin(0, 4)`, `Padding(0, 4, 0, 6)`, `Radius(5)`, `Align(s.Center)`, `Gap(4)`, `OnHover(hovered.Set)`, `Background(hovered ? p.BgHover : s.Transparent)`) with:
  1. **Left Collapse Trigger** (`ui.ButtonBase()`, `Grow(1)`, `MinWidth(0)`, `Height(s.Fill)`, `Gap(5)`, `Align(s.Center)`, `Expanded(row.open)`, `OnClick(toggle)`): chevron + `"Tags"` (`Semibold`) + right-aligned count (`telemetryNum`).
  2. **Right Hover `+` Micro-Button**: `MiniAction(p, "+", "Create tag on HEAD…", false, openCreateTagHEAD)` styled with reactive `s.Opacity(func() float32 { if hovered.Get() { return 1 }; return 0 })`, `s.Hover(s.Opacity(1))`, `s.FocusVisible(s.Opacity(1))`, `.Disabled(blocked || act.OpenActionDialog == nil)`. Keeps **0px layout shift** and full keyboard accessibility.
- **Right-Click Context Menu** (`.ContextMenu` on the `Tags` section row):
  1. `Create Tag on HEAD…` — `.Disabled(blocked || act.OpenActionDialog == nil)` → opens `ActionCreateTag` with `Base: "HEAD"`.
  2. `Push All Tags to origin` — `.Disabled(blocked || len(vm.Tags) == 0 || act.PushAllTags == nil)` → `act.PushAllTags()` (`git push <remote> --tags`).

#### 3. Enhanced `Create Tag` Sheet (`views/action_modals.go`, `ActionCreateTag`)
Promotes `ActionCreateTag` out of `QuickInputModal` into a dedicated `CreateTagModal` reusing `actionHeader` / `actionBody` / `actionFooter` (`Width(420)`, `capPx = 360`, dynamic `MaxHeight(min(capPx, size.Height-48))`):

```text
┌────────────────────────────────────────────────────────┐
│ Create Tag                           [at a1b2c3d]  [×] │ Header (actionHeader)
├────────────────────────────────────────────────────────┤
│ Tag name                                               │
│ [ v16.2.0                                            ] │ ui.TextInput (AutoFocus)
│                                                        │
│ Annotation message (optional)        [Annotated (-a)]  │ Live Lightweight/Annotated pill
│ ┌────────────────────────────────────────────────────┐ │
│ │ Release 16.2.0 hotfix build                        │ │ ui.TextArea.Lines(2, 4)
│ └────────────────────────────────────────────────────┘ │
│ [ ] Push tag to origin                                 │ ui.Checkbox (default false)
├────────────────────────────────────────────────────────┤
│                              [Cancel]  [Create Tag]    │ Footer (actionFooter)
└────────────────────────────────────────────────────────┘
```

- **Header**: Title `"Create Tag"` + context badge `"at " + cmp.Or(actionRefLabel(d), "HEAD")` + `×`.
- **Body (`Gap(8)`)**:
  1. `"Tag name"` (`FontCaption`, `Medium`, `TextSecondary`) + `ui.TextInput(nameSig).Placeholder("v1.0.0").AutoFocus().OnSubmit(send)` (`Height(p.SearchHeight+4)`, `BgInput`, `BorderStrong`, `Radius(6)`).
  2. Label row (`Align(s.Center)`): `"Annotation message (optional)"` (`Grow(1)`, `FontCaption`, `TextSecondary`) + live mode indicator badge:
     - When `strings.TrimSpace(msgSig.Get()) == ""`: `Badge(p, "Lightweight", p.TextMuted, p.BgControl)`.
     - When non-empty: `Badge(p, "Annotated (-a)", p.TagBadge, p.TagBadgeBg)` — communicates exact Git behavior (`git tag <name>` vs `git tag -a <name> -m <msg>`) with zero extra checkboxes.
  3. `ui.TextArea(msgSig).Lines(2, 4).Placeholder("Leave empty for lightweight tag, or enter annotation…")` (`Width(s.Fill)`, `Padding(6, 8)`, `BgInput`, `BorderWidth(1)`, `BorderColor(p.BorderStrong)`, `Radius(6)`, `FontSize(p.FontBodySm)`).
  4. `ui.Checkbox(pushSig, "Push tag to origin")` — **default `false`**.
- **Footer**: `Cancel` (`BtnSecondary`) + **`Create Tag`** (`BtnPrimary`; updates label to **`Create & Push`** when `pushSig.Get()` is `true`; disabled when `blocked || strings.TrimSpace(nameSig.Get()) == ""`).

#### 4. `Delete Tag` Confirm Sheet (`views/action_modals.go`, `ActionDeleteTag`)
Reuses `actionHeader` / `actionBody` / `actionFooter` (`Width(420)`, `capPx = 300`):
- **Header**: `"Delete Tag '" + d.Tag.Name + "'"` + `×`.
- **Body (`Gap(8)`)**:
  - Copy: `"Delete local tag '" + d.Tag.Name + "' from this repository (git tag -d)."` (`FontBodySm`, `TextSecondary`).
  - `ui.Checkbox(deleteRemoteSig, "Also delete from origin")` — **default `false`**.
  - Conditional callout (`ui.Show(deleteRemoteSig.Get, ...)`): `actionCallout(p, "Deleting a remote tag updates origin immediately and affects collaborators.", p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText)`.
- **Footer**: `Cancel` (`BtnSecondary`) + **`Delete Tag`** (`BtnDanger`, disabled when `blocked`).

---

### 11.2 Git Flow UX (Col 2 Header Entry, Fork Branch Menu & Sheets — Zero Toolbar Bloat)

#### 1. Col 2 Repo Navigator Header Strip (`28px`, Repo-Scoped Home for `Flow ▾` & `LFS`)
Mount a single compact header bar at the **very top of Col 2 (`views/repo_explorer.go`)**, immediately above `Local Changes` / `All Commits` and separated by `HairlineH(p)`:

```text
┌───────────────────────────┐   ┌───────────────────────────┐
│ assets    [LFS ○3][Flow▾] │   │ grove             [Flow▾] │  28px Repo Nav Header
├───────────────────────────┤   ├───────────────────────────┤
│ ▸ Local Changes         4 │   │ ▸ Local Changes         2 │  Top Nav (2 rows)
│ ● All Commits             │   │ ● All Commits             │
├───────────────────────────┤   ├───────────────────────────┤
│ [Filter refs… (⌘B)      ] │   │ [Filter refs… (⌘B)      ] │  Ref Search
```

- **Geometry & `960×600` / `18px` Font-Scale Guard**:
  - Container: `ui.Row().Style(s.Width(s.Fill), s.Height(func() s.Length { return s.Px(max(28, min(palette().SearchHeight+4, 34))) }), s.Padding(0, 8), s.Gap(4), s.Align(s.Center), s.NoShrink(true))`.
  - Clamp pill typography inside this `28px` strip to `pillFont := min(p.FontCaption, 13)` and title typography to `min(p.FontBodySm, 14)` (identical to `toolbar.go:19-21`) so `RepoNavMinWidth = 170px` at `18/10` never overflows or clips controls!
  - **Left — Repo Title**: `vm.SelectedRepo.Name` (or `"No repository"` in `TextMuted` when nil), `s.Grow(1), s.MinWidth(0), s.FontWeight(s.Semibold), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…")`, full `group / repo` in `Tooltip`.
  - **Right (`Gap(4)`, `NoShrink(true)`)**:
    1. Conditional **`LFS`** pill (rendered **only** when `vm.LFSStatus.Enabled` is `true` — see §11.3.1).
    2. **`Flow ▾`** trigger (`ui.ButtonBase()` + verified `.PopoverMenuButton(build, repoNavMenu(p))` from `ui/menu.go:433`, disabled when `vm.SelectedWorktreePath == ""`):
       - Height `22px`, `Padding(0, 6)`, `Gap(4)`, `Radius(5)`, `FontSize(pillFont)`, `FontWeight(s.Medium)`.
       - *Not initialized*: chromeless subtle ghost style (`TextSecondary`, transparent bg, `Hover: BgHover`).
       - *Initialized*: quiet `BgControl` pill with `1px` `BorderHairline` and a `5px` circular `p.Accent` dot (switches to `p.AccentSubtle` bg + `p.Accent` text when the currently checked-out branch matches a Git Flow prefix).
       - Popover placement: `ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4}, Panel: toolbarMenu(p).Panel}`.

#### 2. `Flow ▾` Popover Menu Items (`*ui.Menu`)
Let `cfg = vm.GitFlow`, `blocked = actionsBlocked(vm)`, `cur = checkedOutBranch(*vm)`, and `curKind, curShort, onFlow := matchGitFlowBranch(cfg, cur)`:

- **When `!cfg.Initialized`**:
  1. `Initialize Git Flow…` — `.Disabled(blocked || act.OpenActionDialog == nil)` → opens `ActionGitFlowInit`.
  2. *(When `!vm.LFSStatus.Enabled`)*: `m.Separator()` + **`Git LFS…`** (`.Subtitle("Not enabled · Track or Install")`, `.Disabled(vm.SelectedWorktreePath == "" || act.OpenLFSModal == nil)`) → opens Git LFS Sheet (§11.3).
- **When `cfg.Initialized`**:
  1. `Start Feature…` — `.Trailing(cfg.FeaturePrefix).Disabled(blocked || act.OpenActionDialog == nil)` → opens `ActionGitFlowStart` (`FlowKind: FlowFeature`).
  2. `Start Release…` — `.Trailing(cfg.ReleasePrefix).Disabled(blocked || act.OpenActionDialog == nil)` → opens `ActionGitFlowStart` (`FlowKind: FlowRelease`).
  3. `Start Hotfix…` — `.Trailing(cfg.HotfixPrefix).Disabled(blocked || act.OpenActionDialog == nil)` → opens `ActionGitFlowStart` (`FlowKind: FlowHotfix`).
  4. `m.Separator()`
  5. **Context-aware Finish item**:
     - If `onFlow`: **`Finish <Kind> '<curShort>'…`** (e.g. `Finish Feature 'login'…`, `Finish Release '16.2.0'…`, `Finish Hotfix '16.1.2'…`), `.Disabled(blocked || act.OpenActionDialog == nil)` → opens `ActionGitFlowFinish` targeting current branch `cur`.
     - If `!onFlow`: **`Finish Current Branch…`** `.Disabled(true).Subtitle("Checkout a feature, release, or hotfix branch")`.
  6. `m.Separator()`
  7. `Configure Git Flow…` — `.Disabled(blocked || act.OpenActionDialog == nil)` → opens `ActionGitFlowInit` prefilled with `cfg`.
  8. *(When `!vm.LFSStatus.Enabled`)*: `m.Separator()` + **`Git LFS…`** (`.Subtitle("Not enabled · Track or Install")`) → opens Git LFS Sheet.

#### 3. Contextual Branch Right-Click Integration (`views/repo_explorer.go`)
Inside `explorerBranchMenu`, when `vm.GitFlow.Initialized && !b.IsRemote`, check `kind, shortName, ok := matchGitFlowBranch(vm.GitFlow, b.Name)`. When `ok`:
- Insert immediately after `New Branch from '<branch>'…` (before the Merge/Rebase separator — matching Fork's top-of-menu muscle memory):
  - `menu.Separator()`
  - **`Finish <Kind> '<shortName>'…`** (e.g., `Finish Feature 'my-task'…`, `Finish Release '16.2.0'…`, `Finish Hotfix '16.1.2'…`)
  - `.Disabled(blocked || held != "" || act.OpenActionDialog == nil)` (tooltip `"Checked out in " + held` when held by another linked worktree).
  - Click opens `ActionGitFlowFinish` with `Target: b`, `FlowKind: kind`, `FlowName: shortName`.

#### 4. Git Flow Sheets (`views/gitflow_modal.go` mounted via `actionModal`)
All three sheets reuse `ui.DialogBase` + `actionHeader` / `actionBody` (`ui.ScrollView`) / `actionFooter` with dynamic `MaxHeight(min(capPx, size.Height-48))`:

1. **`Init / Configure Git Flow` (`ActionGitFlowInit`, `Width(440)`, `capPx = 440`)**:
   - **Header**: `"Initialize Git Flow"` (or `"Configure Git Flow"` when `vm.GitFlow.Initialized`) + repo name badge + `×`.
   - **Body (`Gap(10)`)**: 3 crisp 2-column rows (`ui.Row().Style(s.Width(s.Fill), s.Gap(8))`, each field `Grow(1), Basis(0), MinWidth(0)` so inputs stay evenly proportioned and scroll cleanly at `18px`):
     - Row 1 (Main branches): **`Production branch`** (default `"master"`, or `"main"` if local `main` exists and `master` does not) | **`Development branch`** (default `"develop"`).
     - Row 2 (Prefixes): **`Feature prefix`** (default `"feature/"`) | **`Release prefix`** (default `"release/"`).
     - Row 3 (Prefixes & Tags): **`Hotfix prefix`** (default `"hotfix/"`) | **`Version tag prefix`** (default `"v"`, placeholder `"e.g. v (optional)"`).
   - Caption (`FontCaption`, `TextMuted`): `"Writes gitflow.* entries to repository .git/config (compatible with Fork & git-flow CLI)."`
   - **Footer**: `Cancel` (`BtnSecondary`) + **`Initialize Git Flow`** / **`Save Configuration`** (`BtnPrimary`, disabled when `blocked || prod == "" || dev == "" || prod == dev`).

2. **`Start Feature / Release / Hotfix` (`ActionGitFlowStart`, `Width(420)`, `capPx = 320`)**:
   - **Header**: `"Start Feature"` / `"Start Release"` / `"Start Hotfix"` + context badge `"from " + baseBranch` (`develop` for feature/release; `master`/`main` for hotfix) + `×`.
   - **Body (`Gap(8)`)**:
     - Label (`"Feature name"` / `"Release version"` / `"Hotfix name"`) + `ui.TextInput(nameSig).AutoFocus().OnSubmit(send)` (`Height(p.SearchHeight+4)`).
     - **Live Preview Pill Row** (`BgPane`, `BorderHairline`, `Radius(6)`, `Padding(8, 10)`, `Gap(6)`, `Align(s.Center)`, `Wrap(true)`):
       - `"Creates"` (`FontCaption`, `TextMuted`) + `Badge(p, prefix+previewName, p.Accent, p.AccentSubtle, s.MaxWidth(240), s.Ellipsis("…"))` (e.g. `feature/my-task` or `hotfix/v16.1.2`) + `"from " + baseBranch` (`FontCaption`, `TextMuted`).
     - If working tree is dirty (`dirty`): `actionCallout(p, "Working tree has uncommitted changes — commit or stash before starting a Git Flow branch.", p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText)`.
   - **Footer**: `Cancel` (`BtnSecondary`) + **`Start Feature` / `Start Release` / `Start Hotfix`** (`BtnPrimary`, disabled when `blocked || dirty || strings.TrimSpace(nameSig.Get()) == ""`).

3. **`Finish Feature / Release / Hotfix` (`ActionGitFlowFinish`, `Width(440)`, `capPx = 420`)**:
   - **Header**: `"Finish Feature"` / `"Finish Release"` / `"Finish Hotfix"` + context badge `d.Target.Name` + `×`.
   - **Body (`Gap(8)`)**:
     - **Merge Plan Summary Card** (`BgPane`, `BorderHairline`, `Radius(6)`, `Padding(8, 10)`, `Gap(4)`):
       - Uppercase eyebrow `"MERGE PLAN"` (`FontCaption`, `Semibold`, `LetterSpacing(0.6)`, `TextMuted`).
       - Explicit readable pipeline summary (reactive to `deleteSig.Get()`):
         - *Feature*: `Merge <feature/x> → <develop>` *(+ `→ Delete <feature/x>` when checked)*.
         - *Release*: `Merge <release/x> → <master> → Tag <tagPrefix><x> → Back-merge into <develop>` *(+ `→ Delete <release/x>` when checked)*.
         - *Hotfix*: `Merge <hotfix/x> → <master> → Tag <tagPrefix><x> → Back-merge into <develop>` *(+ `→ Delete <hotfix/x>` when checked)*.
     - **Tag Message Input** *(rendered **only** for `Release` and `Hotfix`)*:
       - Label row: `"Tag message (optional)"` (`Grow(1)`, `FontCaption`, `TextSecondary`) + `Badge(p, cfg.VersionTagPrefix+d.FlowName, p.TagBadge, p.TagBadgeBg)`.
       - `ui.TextArea(tagMsgSig).Lines(2, 3).Placeholder("Release notes or tag annotation…")` (`BgInput`, `BorderStrong`, `Radius(6)`).
     - `ui.Checkbox(deleteSig, "Delete branch '" + d.Target.Name + "' after finish")` — **default `true`**.
     - If working tree is dirty: warning callout (`BannerWarnBg`) + disable confirm button.
   - **Footer**: `Cancel` (`BtnSecondary`) + **`Finish Feature` / `Finish Release` / `Finish Hotfix`** (`BtnPrimary`, disabled when `blocked || dirty`).
   - **Conflict Handoff Contract**: If any merge or back-merge step hits a conflict (`HasConflicts == true`), **close the Finish sheet cleanly**, refresh `OperationState`, emit a calm warning toast (`"Merge conflict while finishing '<branch>' — resolve conflicts and click Continue"`), and let Grove's amber **`ConflictBanner`** (`views/branch_helpers.go:45`) take over immediately.

---

### 11.3 Git LFS UX (Built for Heavy Asset Repos, Silent on Non-LFS Repos)

#### 1. Repo Navigator Header Indicator (`views/repo_explorer.go`)
- **On LFS-enabled repos (`vm.LFSStatus.Enabled == true`)**:
  - Render a compact **`LFS`** button (`Height(22)`, `Padding(0, 6)`, `Gap(4)`, `Radius(5)`, `NoShrink(true)`, `Font(theme.FontMono)`, `FontSize(min(p.FontCaption, 13))`, `FontFeatures("tnum")`) directly to the left of `Flow ▾` in Col 2's `28px` header bar:
    - **All local pointers downloaded (`vm.LFSStatus.PointerCount == 0`)**: subtle Pine-Teal / slate pill — `TextColor(p.Accent)`, `Background(p.AccentSubtle)`, `BorderWidth(1)`, `BorderColor(p.Accent.Alpha(0.28))`, text `"LFS"`. Tooltip: `"Git LFS active — click to manage tracked patterns & files"`.
    - **Undownloaded pointers exist (`vm.LFSStatus.PointerCount > 0`)**: calm amber pill — `Background(p.HealthWarn.Alpha(0.12))`, `BorderWidth(1)`, `BorderColor(p.HealthWarn.Alpha(0.32))`, displaying `"LFS"` (`TextPrimary`) + **`○ N`** (`p.HealthWarn`, `FontWeight(s.Semibold)`, e.g. `LFS ○3`). Tooltip: `"Git LFS — N undownloaded pointer(s) · Click to pull or manage"`.
  - Clicking opens the **Git LFS Sheet** (`act.OpenLFSModal`).
- **On non-LFS repos (`vm.LFSStatus.Enabled == false`)**:
  - **Zero** pill in the Col 2 header strip (completely silent, zero visual noise).
  - Still reachable via the quiet **`Git LFS…`** item at the bottom of Col 2's `Flow ▾` menu (§11.2.2) so users can initialize LFS or track their first pattern on demand.

#### 2. Git LFS Sheet (`views/lfs_modal.go`)
Mounted at root alongside `HealthModal` (`vm.LFSModalOpen`) using `ui.DialogBase` with `Width(580)`, `MaxWidth(s.Fill)`, `MaxHeight(func() s.Length { return s.Px(min(540, max(340, windowSize.Get().Height-48))) })`, `BgElevated`, `Radius(theme.RadiusModal)`, `BorderStrong`, `modalShadow`, `Overflow(s.Clip)`:

```text
┌─────────────────────────────────────────────────────────────────────────┐
│ Git LFS — assets                          [Prune] [Fetch] [LFS Pull] [×]│ Fixed Header
├─────────────────────────────────────────────────────────────────────────┤
│ [ Tracked & Files | Locks ]              142 files · 3 pointers  [⟳]    │ Fixed Tab Bar
├─────────────────────────────────────────────────────────────────────────┤
│ TRACKED PATTERNS                                                        │
│ [*.png ×] [*.prefab ×] [*.fbx ×] [*.wav ×]                              │ Wrap Chip Row
│ [ *.ext (e.g. *.psd, *.fbx)                             ] [Track]       │ Inline Track
├─────────────────────────────────────────────────────────────────────────┤
│ [🔍 Filter LFS files…                           ] [Pointers only (3)]   │ Filter Strip
│ ● assets/textures/hero_albedo.png                            14.2 MB    │
│ ○ assets/models/boss_rig.fbx                         86.4 MB  [Pull]    │ Virtualized
│ ● assets/audio/bgm_boss.wav                                   9.1 MB    │ ui.List
│ ○ assets/prefabs/arena_main.prefab                    3.8 MB  [Pull]    │ (FileRowHeight)
└─────────────────────────────────────────────────────────────────────────┘
```

- **Fixed Header (`Padding(12, 16)`, `Gap(6)`, `Align(s.Center)`, `NoShrink(true)`, bottom `1px` `BorderHairline`)**:
  - Title: `"Git LFS — " + repoName` (`FontModalTitle`, `Semibold`, `Grow(1)`, `MinWidth(0)`, `SingleLine`, `Ellipsis`).
  - Right actions (font clamped `min(p.FontBodySm, 13)` so `18px` UI font never overflows `580px`, disabled when `!vm.LFSStatus.Installed || !vm.LFSStatus.Enabled || vm.LFSBusy`):
    - **`Prune`** (`BtnSecondary`, tooltip `"Remove stale unreferenced LFS objects (git lfs prune)"`, `act.LFSPrune`)
    - **`Fetch`** (`BtnSecondary`, tooltip `"Fetch LFS objects for current ref (git lfs fetch)"`, `act.LFSFetch`)
    - **`LFS Pull`** (`BtnPrimary`, tooltip `"Fetch and checkout LFS files (git lfs pull)"`, `act.LFSPull`)
    - `MiniAction(p, "×", "Close Git LFS", false, act.CloseLFSModal)`
- **Install / Binary Guard Strip** *(shown directly below header only when needed)*:
  - If `!vm.LFSStatus.Installed`: `actionCallout(p, "git-lfs is not installed on PATH. Install with 'brew install git-lfs' to use Git LFS.", p.BannerWarnBg, p.BannerWarnBorder, p.BannerWarnText)` inside `Padding(8, 16, 0, 16)`.
  - Else if `!vm.LFSStatus.Enabled`: calm inline row (`Padding(8, 16)`, `BgPane`, bottom `1px` `BorderHairline`, `Gap(8)`, `Align(s.Center)`): `"Git LFS is not initialized in this repository."` (`Grow(1)`, `FontBodySm`, `TextSecondary`) + **`Install LFS`** (`BtnPrimary`, runs `git lfs install --local`).
- **Compact Segmented Sub-Tab Row (`Padding(8, 16)`, `Gap(8)`, `Align(s.Center)`, `NoShrink(true)`, bottom `1px` `BorderHairline`)**:
  - Left: `SegmentedControl(p, []string{"Tracked & Files", "Locks"}, activeTab, false, onTabChange)` (strictly 2 tabs).
  - Right (`ui.Spacer()` + telemetry):
    - While `vm.LFSBusy`: `ui.Spinner().Style(s.FontSize(p.FontCaption), s.TextColor(p.Accent))` + `vm.LFSBusyMessage` (`FontCaption`, `TextMuted`).
    - Otherwise: tabular summary (`fmt.Sprintf("%d files · %d pointers", len(vm.LFSFiles), vm.LFSStatus.PointerCount)` in `FontMono`, `FontCaption`, `tnum`, `TextMuted`).
- **Tab 0 — `Tracked & Files`**:
  1. **Tracked Patterns Strip (`Padding(8, 16)`, `Gap(6)`, `NoShrink(true)`, bottom `1px` `BorderHairline`)**:
     - Eyebrow `"TRACKED PATTERNS"` (`FontCaption`, `Semibold`, `LetterSpacing(0.6)`, `TextMuted`).
     - Wrapped pill row (`s.Wrap(true), s.Gap(4)`): each pattern chip (`Height(max(22, p.SearchHeight-2))`, `Padding(0, 3, 0, 7)`, `Gap(4)`, `Radius(4)`, `BgControl`, `BorderWidth(1)`, `BorderColor(p.BorderHairline)`, `Align(s.Center)`) holds pattern text (`FontMono`, `FontCaption`, `TextPrimary`) + subtle `16×16` **`✕`** button (`TextMuted`, `Hover: DangerBg / Danger`, `Tooltip("Untrack " + pattern)`, `act.LFSUntrack(pattern)`). Empty caption when none: `"No patterns tracked in .gitattributes yet."` (`TextMuted`).
     - Inline Track Input Row (`Gap(6)`, `Align(s.Center)`): `ui.TextInput(patternSig).Placeholder("*.ext (e.g. *.png, *.prefab, *.fbx)").OnSubmit(track)` (`Grow(1)`, `Height(p.SearchHeight)`, `BgInput`, `BorderStrong`, `Radius(6)`) + **`Track`** (`ActionButton`, `BtnSecondary`, disabled when `vm.LFSBusy || !vm.LFSStatus.Installed || trimmed == ""`).
  2. **File Filter Row (`Padding(6, 16, 4, 16)`, `Gap(6)`, `Align(s.Center)`, `NoShrink(true)`)**:
     - `ui.SearchField(filterSig).Placeholder("Filter LFS files…")` (`Grow(1)`, `Height(p.SearchHeight)`).
     - When `vm.LFSStatus.PointerCount > 0`: toggleable `FilterChip(p, "Pointers only", pointersOnly.Get(), vm.LFSStatus.PointerCount, togglePointersOnly)`.
  3. **Virtualized Tracked Files List (`ui.List`, `RowHeight(palette().FileRowHeight)` + `ui.Watch` on `FileRowHeight`, `Overscan(10)`, `Grow(1)`, `MinHeight(120)`)**:
     - Each row (`Padding(0, 16)`, `Gap(8)`, `Align(s.Center)`, `Hover: BgHover`):
       - **Status Dot (`12px` centered, `NoShrink(true)`)**:
         - Downloaded (`f.Downloaded`): **`●`** in **`p.HealthOK`** (`Tooltip("Downloaded locally")`).
         - Pointer (`!f.Downloaded`): **`○`** in **`p.HealthWarn`** (`Tooltip("Pointer only — not downloaded")`).
       - **Middle-Truncated Relative Path** (`Grow(1)`, `MinWidth(0)`, `Overflow(s.Clip)`, `Tooltip(f.Path)`): split `dir` (`Shrink(100)`, `Ellipsis("…")`, `TextMuted`) + `base` (`Shrink(1)`, `Ellipsis("…")`, `TextPrimary`), `FontMono`, `FontCaption`.
       - **Tabular Size**: `Width(66)`, `TextAlign(s.End)`, `FontMono`, `FontCaption`, `FontFeatures("tnum")`, `TextMuted`, `NoShrink(true)` (`FormatBytes(f.Size)`).
       - **Fixed `44px` Trailing Action Slot (`Width(44)`, `Justify(s.End)`, `NoShrink(true)`)**: renders compact **`Pull`** pill (`HunkActionPill`-styled, `TextColor(p.Accent)`, `Background(p.AccentSubtle)`, calls `act.LFSPullFile(f.Path)`) when `!f.Downloaded`, and remains empty when downloaded so tabular sizes stay strictly vertically aligned across every row.
     - Loading state: centered `ui.Spinner()` + `"Listing LFS files…"`. Empty state: `EmptyState(p, "No LFS files tracked", "Track a file pattern above to store large assets with Git LFS.")`.
- **Tab 1 — `Locks` (Strictly On-Demand Lazy Fetch)**:
  - **Performance Invariant (`<50ms` Repo Switch)**: **NEVER** invoke `git lfs locks` during repo scanning, repo selection, or opening Tab 0. Fetch locks **only** when the user clicks the **`Locks`** tab (if not yet loaded for the active repo) or clicks **`Refresh Locks`**.
  - **Locks Action Row (`Padding(8, 16, 6, 16)`, `Gap(8)`, `Align(s.Center)`, `NoShrink(true)`, bottom `1px` `BorderHairline`)**:
    - Count label (`"N active locks"` or `"No active locks"`, `FontCaption`, `TextMuted`, `Grow(1)`) + **`Refresh Locks`** (`ActionButton`, `BtnSecondary`, disabled when `vm.LFSLocksLoading || vm.LFSBusy`, calls `act.LFSRefreshLocks`).
  - **Virtualized Locks List (`ui.List`, `RowHeight(max(28, palette().FileRowHeight+4))`, `Overscan(8)`, `Grow(1)`, `MinHeight(120)`)**:
    - Each row (`Padding(0, 16)`, `Gap(8)`, `Align(s.Center)`, `Hover: BgHover`):
      - `10×11` `ui.Painter` padlock micro-glyph in `p.HealthWarn` (`NoShrink(true)` — zero emoji tofu).
      - Middle-truncated `lock.Path` (`Grow(1)`, `MinWidth(0)`, `FontMono`, `FontCaption`, full path in `Tooltip`).
      - `lock.Owner` (`MaxWidth(104)`, `SingleLine`, `Ellipsis`, `FontCaption`, `TextSecondary`) + `#<id>` (`FontMono`, `FontCaption`, `tnum`, `TextMuted`, `NoShrink(true)`).
      - **`Unlock`** (`MiniAction` / compact `BtnDanger` pill, `NoShrink(true)`, disabled when `vm.LFSBusy`, calls `act.LFSUnlock(lock.Path, false)`).
  - Loading state: centered `ui.Spinner()` + `"Fetching LFS locks…"`. Error state: inline `errorBanner(p, vm.LFSLocksError)` with `Retry`. Empty state: `EmptyState(p, "No active locks", "Lock binary assets from the file tree context menu to prevent merge conflicts.")`.

#### 3. DiffView Git LFS Pointer Card (`views/diffview.go`)
When a file diff represents a **Git LFS pointer** (lines matching `version https://git-lfs.github.com/spec/v1`, `oid sha256:<hex>`, `size <bytes>`, detected in `internal/core/diff` into `diff.LFSPointer *model.LFSPointerDiff`), render a calm, structured **Git LFS Pointer Card** instead of raw 3-line pointer text (checked right alongside `diff.IsBinary || diff.TooLarge`, keeping `diffFileHeader` intact above it):

```text
          ┌────────────────────────────────────────────────────────┐
          │ Git LFS Pointer                                 [LFS]  │
          │                                                        │
          │ 1.4 MB  →  1.8 MB   [+412 KB]                          │
          │ ┌────────────────────────────────────────────────────┐ │
          │ │ OID  sha256:9f86d081884c… → sha256:4b227777d4dd…   │ │
          │ └────────────────────────────────────────────────────┘ │
          │ Local file is still an LFS pointer — pull to download. │
          │                                                        │
          │ [Pull LFS File]   [Manage LFS…]      Show Raw Pointer  │
          └────────────────────────────────────────────────────────┘
```

- **Card Container**: Centered inside a vertical `ui.ScrollView()` (`Grow(1)`, `Padding(24)`) so it never clips at `600px` height or `18px` font: `Width(440)`, `MaxWidth(s.Fill)`, `Padding(20)`, `Gap(10)`, `Radius(theme.RadiusLg)`, `BgElevated`, `BorderWidth(1)`, `BorderColor(p.BorderStrong)`, `Shadow(cardShadow)`.
- **Header Row**: `"Git LFS Pointer"` (`FontModalTitle`, `Semibold`, `TextPrimary`, `Grow(1)`) + `Badge(p, "LFS", p.Accent, p.AccentSubtle)`.
- **Size Delta Row** (`Gap(6)`, `Align(s.Center)`, `Wrap(true)`, `Font(theme.FontMono)`, `FontFeatures("tnum")`):
  - *Modified* (`oldSize > 0 && newSize > 0`): `FormatBytes(oldSize)` (`TextSecondary`) + `"→"` (`TextMuted`) + `FormatBytes(newSize)` (`TextPrimary`, `Semibold`) + delta badge (`+FormatBytes(delta)` in `p.Added` / `p.AddedBg`, or `−FormatBytes(-delta)` in `p.Removed` / `p.RemovedBg` when non-zero).
  - *Added* (`oldSize == 0`): `FormatBytes(newSize)` (`TextPrimary`, `Semibold`) + `Badge(p, "New LFS object", p.Added, p.AddedBg)`.
  - *Deleted* (`newSize == 0`): `FormatBytes(oldSize)` (`TextSecondary`) + `Badge(p, "Removed LFS object", p.Removed, p.RemovedBg)`.
- **Short OID Strip** (`BgPane`, `BorderWidth(1)`, `BorderColor(p.BorderHairline)`, `Radius(6)`, `Padding(6, 10)`, `Gap(6)`, `Align(s.Center)`):
  - Label `"OID"` (`FontCaption`, `Semibold`, `TextMuted`, `NoShrink(true)`) + short `sha256:<first-12-hex>…` (or `oldShort → newShort` when changed) in `FontMono`, `FontCaption`, `tnum`, `TextSecondary`, `SingleLine`, `Ellipsis`, click-to-copy full OID with full 64-char SHA in `Tooltip`.
- **Local Download Status**:
  - When `!ptr.Downloaded`: `"Local file is still an LFS pointer — pull to download binary content."` (`FontCaption`, `TextColor(p.HealthWarn)`).
  - When `ptr.Downloaded`: `"Binary content is downloaded locally."` (`FontCaption`, `TextColor(p.TextMuted)`).
- **Actions Row (`Gap(8)`, `MarginTop(4)`, `Align(s.Center)`, `Wrap(true)`)**:
  - **`Pull LFS File`** (`BtnPrimary`, disabled when `actionsBlocked(&vm) || ptr.Downloaded || act.LFSPullFile == nil`, calls `act.LFSPullFile(diff.Path)`).
  - **`Manage LFS…`** (`BtnSecondary`, disabled when `act.OpenLFSModal == nil`, calls `act.OpenLFSModal`).
  - **`Show Raw Pointer`** (`BtnGhost`, local toggle signal flipping between the structured card and the standard `ui.List` raw pointer diff for power-user debugging).

#### 4. File Tree Right-Click Menu (`views/file_tree.go`)
Inside `fileChangeRow`'s `.ContextMenu(func(m *ui.Menu) { ... })`, add a single clean **`Git LFS`** submenu using verified `m.Submenu("Git LFS", func(sub *ui.Menu) { ... })` (`ui/menu.go:94`):
- **Visibility**: Mounted **only** when `vm.LFSStatus.Enabled || vm.LFSStatus.Installed` (completely omitted when `git-lfs` is unavailable so non-LFS repos keep zero extra menu clutter).
- **Placement**: Immediately after `File History` and before the `Copy Relative Path` / `Open in Cursor` / `Reveal in Finder` separator.
- **Submenu Items** (let `ext := filepath.Ext(f.Path)`, `pattern := "*" + ext` when `ext != ""` else `filepath.Base(f.Path)`, `tracked := vm.IsLFSPatternTracked(pattern)`):
  1. `Pull LFS File` — `.Disabled(blocked || !vm.LFSStatus.Enabled || act.LFSPullFile == nil)` → `act.LFSPullFile(f.Path)`.
  2. `Track Pattern (<pattern>)` *(or `"Already Tracked (<pattern>)"` disabled when `tracked`)* — `.Disabled(blocked || tracked || !vm.LFSStatus.Installed || act.LFSTrack == nil)` → `act.LFSTrack(pattern)`.
  3. `sub.Separator()`
  4. `Lock File` — `.Disabled(blocked || !vm.LFSStatus.Enabled || isKnownLocked || act.LFSLock == nil)` → `act.LFSLock(f.Path)`.
  5. `Unlock File` — `.Disabled(blocked || !vm.LFSStatus.Enabled || (locksLoaded && !isKnownLocked) || act.LFSUnlock == nil)` → `act.LFSUnlock(f.Path, false)` *(stays enabled before locks are lazily fetched so users can unlock directly without opening the Locks tab first)*.

---

### 11.4 V6 Verified `mygo@v1.0.0-beta.4` APIs, Responsive Proof & Data Contract Summary

#### 1. Verified `mygo@v1.0.0-beta.4` APIs Used in Section 11
- `(*ui.Menu).Submenu(label string, build func(m *ui.Menu)) *ui.MenuItem` (`ui/menu.go:94`) — File Tree `Git LFS ▸` submenu.
- `(*ui.MenuItem).Trailing(s string)` / `.Subtitle(s string)` / `.Danger()` / `.Disabled(bool)` (`ui/menu.go:188-235`) — Tag menu, `Flow ▾` prefix hints (`feature/`, `release/`, `hotfix/`), and disabled Finish guidance.
- `(ui.Element).PopoverMenuButton(build func(m *ui.Menu), options ...ui.PopoverMenuButtonOptions)` (`ui/menu.go:433`) — Col 2 `Flow ▾` repo-scoped popover trigger.
- `ui.TextArea(sig).Lines(min, max).Placeholder(...)` (`ui/textarea.go:31,78,90`) — `Create Tag` annotation and `Finish Release/Hotfix` tag message inputs.
- `ui.DialogBase(open, fn)` (`ui/overlay.go:200`), `ui.ScrollView()` (`ui/widgets.go:347`), `ui.List(...)` (`ui/list.go:200`), `ui.Checkbox(sig, label)` (`ui/widgets.go:74`), `ui.Spinner()` (`ui/indicators.go:466`).

#### 2. `960×600` & Font-Scaling (`10/20`, `18/10`) Invariants
- **Toolbar (`views/toolbar.go`)**: **0px added** — all 8 V5 controls remain untouched.
- **Col 2 Header (`170..205px` wide)**: Title (`Grow(1), MinWidth(0), Ellipsis`) + clamped `22px` pills (`FontSize <= 13px`) fit cleanly with `>= 44px` title clearance even at `RepoNavMinWidth = 170px` with `LFS ○12` + `Flow ▾` both visible and `UISize = 18`.
- **All Sheets**: `MaxWidth(s.Fill)` + `MaxHeight(min(capPx, max(280, windowSize.Height-48)))` with `ui.ScrollView()` body (or `ui.List` watching `palette().FileRowHeight` in `Git LFS`) guarantees zero clipping at `960×600`, `10/20`, and `18/10`.

#### 3. V6 Model, ViewModel & Actions Additions Summary (For Sol)

| Layer | Additions |
| :--- | :--- |
| **`internal/core/model`** | `GitFlowKind` (`FlowFeature`, `FlowRelease`, `FlowHotfix`), `GitFlowConfig` (`Initialized bool`, `Master`, `Develop`, `FeaturePrefix`, `ReleasePrefix`, `HotfixPrefix`, `VersionTagPrefix string`), `LFSStatus` (`Installed`, `Enabled bool`, `PointerCount int`, `TrackedPatterns []string`), `LFSFile` (`Path`, `OID string`, `Size int64`, `Downloaded bool`), `LFSLock` (`ID`, `Path`, `Owner string`), `LFSPointerDiff` (`OldOID`, `NewOID string`, `OldSize`, `NewSize int64`, `Downloaded bool`), plus `FileDiff.LFSPointer *LFSPointerDiff`. |
| **`views/viewmodel.go`** | `ActionKind`: `ActionDeleteTag`, `ActionGitFlowInit`, `ActionGitFlowStart`, `ActionGitFlowFinish`. `ActionDialog`: `Tag model.TagInfo`, `FlowKind model.GitFlowKind`, `FlowName string`. `ActionInput`: `SecondaryText string`, `FlowConfig model.GitFlowConfig`. `ViewModel`: `DefaultRemote string`, `GitFlow model.GitFlowConfig`, `LFSStatus model.LFSStatus`, `LFSModalOpen`, `LFSFilesLoading`, `LFSLocksLoaded`, `LFSLocksLoading`, `LFSBusy bool`, `LFSBusyMessage`, `LFSLocksError string`, `LFSFiles []model.LFSFile`, `LFSLocks []model.LFSLock`. |
| **`views/viewmodel.go` (`Actions`)** | Tags: `PushTag func(name string)`, `PushAllTags func()`. LFS: `OpenLFSModal func()`, `CloseLFSModal func()`, `LFSInstall func()`, `LFSPull func()`, `LFSPullFile func(path string)`, `LFSFetch func()`, `LFSPrune func()`, `LFSTrack func(pattern string)`, `LFSUntrack func(pattern string)`, `LFSRefreshLocks func()`, `LFSLock func(path string)`, `LFSUnlock func(path string, force bool)`. *(Tag Create/Delete & Git Flow Init/Start/Finish flow through existing `OpenActionDialog` / `SubmitActionDialog`.)* |
| **New View Files (Optional Ponytail Split)** | `views/gitflow_modal.go` (Git Flow Init/Start/Finish sheets mounted from `actionModal`) and `views/lfs_modal.go` (Git LFS Sheet mounted alongside `HealthModal` in `root.go`). |

---

## 12. V8 Dedicated Settings Sheet (`⌘,`) & Ultra-Clean 7-Control Main Toolbar (`cmd/grove-gui`)

> **Historical Note**: Section 12 documents the initial V8 5-tab Settings sheet and 7-control toolbar. For the authoritative shipped 3-group 6-tab Settings IA, surface tokens, and multi-host workbench toolbar/sidebar chrome, see **§14.1, §14.6, and §14.8** below.
> **Target**: Move all appearance, typography, workspace scan, external tool, diff limit, health threshold, and shortcut reference controls out of the main chrome into a native macOS **Settings (`⌘,`)** sheet (`views/settings_modal.go`), leaving the `36px` main toolbar ultra-calm and focused exclusively on high-frequency Git actions.
> Every `mygo@v1.0.0-beta.4` API below is verified directly against `$(go env GOMODCACHE)/github.com/egoist/mygo@v1.0.0-beta.4/`.

---

### 12.1 Ultra-Clean 7-Control Main Toolbar (`views/toolbar.go`)

```text
┌─────────────────────────────────────────────────────────────────────────────────────────────────┐
│ ● ● ● │ [◧] [◨]  group / repo › branch [wt] [●]  [⟳] │ Fetch  Pull▾(↓2)  Push(↑1)  Stash │ OpenIn▾ ↻ ⚙ │
└─────────────────────────────────────────────────────────────────────────────────────────────────┘
  ~82px    53px       Fluid (Grow 1, ~398px @ 960px)        Center: Fork Core 4 (~255px)    Right (~150px)
```

#### 1. Removals from Main Toolbar
- **Remove `Aa ▾` display popover completely**: Delete `displayPopover` from `views/toolbar.go` and remove `DisplayPopoverOpen` from `SplitState`.
- **Remove permanent `Health` text pill (`toolbarHealthPill`)**: Replace with an **alert-only compact status dot (`toolbarHealthAlert`)** mounted inline at the trailing edge of the Left Breadcrumb (immediately after `[wt]` or the workspace summary):
  - **Visibility**: Rendered **ONLY** when:
    - `vm.SelectedRepo != nil && (vm.SelectedRepo.HealthStatus == model.HealthWarn || vm.SelectedRepo.HealthStatus == model.HealthError)`, **OR**
    - `vm.SelectedRepo == nil && vm.WarnRepos > 0`.
  - **Completely absent when healthy** (`HealthOK` / `HealthUnknown` or `WarnRepos == 0` with no repo selected) — **zero visual clutter**.
  - **Geometry & Paint**: `20×20` `ui.ButtonBase` (`Radius(theme.RadiusSm)`, `Align(s.Center)`, `Justify(s.Center)`, `NoShrink(true)`, `Cursor(s.CursorPointer)`, `Hover(s.Background(p.BgHover))`, `Pressed(s.Background(p.BgPressed))`). Draws a crisp `7px` status dot (`p.HealthWarn` or `p.HealthErr`) centered inside a subtle `11px` translucent halo (`col.Alpha(0.20)`) via `ui.Painter` (or nested `StatusDot` + halo box) so it reads as an intentional alert affordance rather than a stray pixel.
  - **Click & Accessibility**:
    - When `vm.SelectedRepo != nil`: clicks call `act.OpenHealthModal`; `Label("Repository health warning")` / `Label("Repository health error")`; `Tooltip("Health warning — inspect repository (⇧⌘E)")` / `"Health error — inspect repository (⇧⌘E)"`.
    - When `vm.SelectedRepo == nil && vm.WarnRepos > 0`: clicks set `splits.Col1Visible.Set(true)` + `act.SetFilter(FilterHealth)` so warned repos appear immediately; `Label(fmt.Sprintf("%d repositories with health warnings", vm.WarnRepos))`; `Tooltip("Show repositories with health warnings")`.

#### 2. Final 7-Control Toolbar Spec (`36px` Height, Ultra-Spacious at `960px`)
Retain `max(theme.ToolbarHeight, titleBar.Height)` and the existing toolbar font clamp (`FontBodySm <= 13`, `FontBody <= 13`, `FontCaption <= 12`).

| Zone | # | Control | Spec & Visual Treatment |
| :--- | :-: | :--- | :--- |
| **Left** | `1` | **`[◧]` Col 1 Toggle (`⌘1`)** | Existing `24×24` vector `railToggle` (`splits.Col1Visible`), tooltip `"Toggle Workspace Tree (⌘1)"`. |
| **Left** | `2` | **`[◨]` Col 2 Toggle (`⌘2`)** | Existing `24×24` vector `railToggle` (`splits.Col2Visible`), tooltip `"Toggle Repo Navigator (⌘2)"`. |
| **Left** | — | **Breadcrumb + Alert Dot + BusyPill** | `group / repo › branch [wt]` (`Grow(1)`, `MinWidth(90)`, `Ellipsis`) + optional alert-only `toolbarHealthAlert` dot + transient `BusyPill` (`MaxWidth(84)`, only while `Scanning \|\| BusyMessage != "" \|\| BatchRunning`). |
| **Center** | `3` | **`Fetch`** | `ActionButton(p, "Fetch", BtnSecondary, disabled, act.FetchSelected)`, tooltip `"Fetch (⇧⌘F)"`. |
| **Center** | `4` | **`Pull ▾ (↓N)`** | Existing `ui.SplitButton("Pull")` / `"Pull ↓N"` (`PullFFOnly` primary, strategy dropdown, `p.Behind` tint when `behind > 0`), tooltip `"Pull (⇧⌘P)"`. |
| **Center** | `5` | **`Push (↑N)`** | Existing `ActionButton` (`"Push"` / `"Push ↑N"`, `p.Ahead` tint when `ahead > 0`), tooltip `"Push (⌘P)"`. |
| **Center** | `6` | **`Stash`** | Existing `ActionButton` (`ActionSaveStash`), tooltip `"Stash (⇧⌘S)"`. |
| **Right** | `7` | **`Open In ▾`** | Existing `ui.SplitButton("Open In")` (primary click opens configured `external.editor`; dropdown lists `Cursor`, `lazygit`, `Fork`, `Terminal`, `Finder`), tooltip `"Open in <editor> (⇧⌘O)"`. |
| **Right** | — | **`↻` Refresh** | Existing `24×24` `BtnGhost`, tooltip `"Refresh all repositories (⌘R)"`. |
| **Right** | — | **`⚙` Settings (`⌘,`)** | **`24×24` Vector Gear Button (`toolbarSettingsButton`)**: `ui.ButtonBase`, `Radius(6)`, `NoShrink(true)`, `Cursor(s.CursorPointer)`, `Label("Settings")`, `Tooltip("Settings… (⌘,)")`, `AccessSelected(splits.settingsOpen.Get)`, `OnClick(func() { splits.toggleSettings(SettingsTabAppearance) })`, `Hover(s.Background(p.BgHover))`, `Pressed(s.Background(p.BgPressed))`.<br>**Vector Painter Craft (zero Unicode `⚙` tofu)**: Centered at `(cx, cy)` inside `24×24`, using `fg = p.TextSecondary` (or `p.Accent` + subtle `p.Accent.Alpha(0.14)` fill while `splits.settingsOpen.Get()`): draw 8 radial teeth via `painter.Line(cx+cos(θ)*4.2, cy+sin(θ)*4.2, cx+cos(θ)*6.1, cy+sin(θ)*6.1, 1.7, fg)` for `θ = i·π/4` (`i = 0..7`), outer pitch circle `painter.Border(Rect{cx-4.6, cy-4.6, 9.2, 9.2}, fg, 1.4, 4.6)`, and inner bore `painter.Border(Rect{cx-2.0, cy-2.0, 4.0, 4.0}, fg, 1.25, 2.0)`. Wire `ui.Watch(splits.settingsOpen.Get, func(_, _ bool) { button.Repaint() })`. |

> **`960px` Width Budget**: Traffic lights (`82px`) + toggles (`53px`) + 2 dividers (`22px`) + Center Core 4 (`~255px`) + Right (`Open In ▾` `82px` + `↻` `24px` + `⚙` `24px` + gaps/pad `20px` = `~150px`) = `~562px` fixed → **`~398px`** free for Breadcrumb + optional alert dot + transient BusyPill (`+138px` more breathing room than V5).

---

### 12.2 Dedicated Settings Sheet (`⌘,`, `cmd/grove-gui/views/settings_modal.go`)

```text
┌────────────────────────────────────────────────────────────────────────────┐
│  Settings         │  Appearance                                        [×] │
│  ───────────────  ├────────────────────────────────────────────────────────┤
│  ▌ ◐ Appearance   │  THEME                                                 │
│    ▢ Workspace    │  ┌──────────────────────────────────────────────────┐  │
│    ◫ Tools & Diff │  │ Theme                  [System | Light | Dark]   │  │
│    ∿ Health       │  │ Follow macOS appearance or lock light/dark.      │  │
│    ⌘ Shortcuts    │  └──────────────────────────────────────────────────┘  │
│                   │  TYPOGRAPHY                                            │
│                   │  ┌──────────────────────────────────────────────────┐  │
│                   │  │ UI Font Size               [−]   12px   [+]      │  │
│                   │  │ ──────────────────────────────────────────────── │  │
│                   │  │ Code & Diff Font Size      [−]   12px   [+]      │  │
│                   │  │ ──────────────────────────────────────────────── │  │
│                   │  │ Reset Typography         [Reset to Default]  ⌘0  │  │
│                   │  └──────────────────────────────────────────────────┘  │
│                   │  PREVIEW                                               │
│                   │  ┌──────────────────────────────────────────────────┐  │
│                   │  │ ● grove / main   3 changed files            [↑2] │  │
│                   │  │ │+ func LoadConfig("~/.config/grove/config.toml")│  │
│                   │  └──────────────────────────────────────────────────┘  │
├───────────────────┴────────────────────────────────────────────────────────┤
│  ~/.config/grove/config.toml                      [Revert] [Save & Rescan] │
└────────────────────────────────────────────────────────────────────────────┘
      164px Rail                        Flex 1 Scrollable Content
```

#### 1. Sheet Geometry, Reactivity & State Ownership
- **State on `SplitState` (`views/root.go`)**:
  - `settingsOpen *ui.Signal[bool]` (default `false`)
  - `settingsTab *ui.Signal[SettingsTab]` (`SettingsTabAppearance`, `SettingsTabWorkspace`, `SettingsTabToolsDiff`, `SettingsTabHealth`, `SettingsTabShortcuts`)
  - Methods: `openSettings(tab SettingsTab)`, `toggleSettings(tab SettingsTab)` (closes if already open on `tab`, else opens/switches to `tab`), `closeSettings()`.
  - Mounted once in `root.go` via `settingsModal(read, palette, act, splits)` (replacing `shortcutsModal(palette, splits)`).
- **Proportions & Surface (`ui.DialogBase(splits.settingsOpen, ...)`)**:
  - `size := ui.Current().Size()`
  - `backdrop.Style(s.Padding(24), s.Background(func() s.Color { return palette().Backdrop }))`
  - `panel.Label("Settings").Style(...)`:
    - `s.Width(func() s.Length { return s.Px(min(720, max(320, size.Get().Width-48))) })`
    - `s.Height(func() s.Length { return s.Px(min(560, max(380, size.Get().Height-48))) })`
    - `s.Radius(theme.RadiusLg)` (`10px`)
    - `s.Background(func() s.Color { return palette().BgElevated })`
    - `s.BorderWidth(1)`, `s.BorderColor(func() s.Color { return palette().BorderStrong })`
    - `s.Shadow(cardShadow)`, `s.Overflow(s.Clip)`
- **Live Reactivity Invariant (Zero Scroll / Focus Loss)**:
  - Structural containers (`backdrop`, `panel`, left rail, `HairlineV`, content header, `ui.ScrollView`, footer) use reactive `func() s.Color { return palette().* }` style closures rather than remounting the entire dialog on every theme/font change.
  - Draft signals for config-backed tabs (`Workspace`, `Tools & Diff`, `Health`) are hydrated from `read().Config` via `ui.Watch(splits.settingsOpen.Get, ...)` only when transitioning `false → true` (or when clicking `Revert` / after a successful save), so toggling Theme or adjusting Font Size in Tab 1 updates the sheet live while preserving scroll offset, focus, and any unsaved draft edits on Tabs 2–4!
- **In-Sheet Shortcuts**:
  - `ui.Shortcut(ui.Cmd, ui.KeyComma, splits.closeSettings)` — `⌘,` toggles Settings closed.
  - `ui.Shortcut(ui.Cmd, ui.KeySlash, func() { splits.toggleSettings(SettingsTabShortcuts) })` — `⌘/` jumps to `Shortcuts` (or closes if already on `Shortcuts`).
  - `Esc` — closes Settings cleanly via `ui.DialogBase` native Escape handling.

#### 2. Two-Pane Shell & Grouped macOS Setting Row Primitives
- **Left Navigation Rail (`Width(164)`, `Height(s.Fill)`, `NoShrink(true)`, `BgSidebar`, `Padding(14, 10, 12, 10)`, `Gap(3)`)**:
  - Title `"Settings"` (`FontSize(min(p.FontModalTitle, 17))`, `Semibold`, `TextPrimary`, `Padding(0, 8, 8, 8)`).
  - 5 nav items (`Height(max(28, min(p.RepoRowHeight, 34)))`, `Padding(0, 8)`, `Gap(8)`, `Radius(theme.RadiusMd)`, `Align(s.Center)`, `Cursor(s.CursorPointer)`, `AccessSelected(active)`):
    1. `Appearance` — `14×14` `ui.Painter` half-filled contrast circle (`Border` + right half `Fill`)
    2. `Workspace` — `14×14` `ui.Painter` minimal folder outline (`Border` + top tab `Line`)
    3. `Tools & Diff` — `14×14` `ui.Painter` split-pane glyph (`Border` + center vertical `Line` + two short horizontal lines)
    4. `Health` — `14×14` `ui.Painter` heartbeat pulse (`StrokePolyline` 5-point wave)
    5. `Shortcuts` — `14×14` `ui.Painter` keycap glyph (`Border` rounded rect + inner horizontal key bars)
  - Active item: `Background(p.BgSelected)`, `TextColor(p.TextPrimary)`, `FontWeight(s.Semibold)`, icon `p.Accent`, plus a **`2.5px × 14px` Pine-Teal left accent pill** (`p.Accent`, `Radius(1.5)`). Inactive: transparent bg (`Hover: p.BgHover`), `TextSecondary`, `Medium`, icon `p.TextMuted`.
  - Rail labels clamp font to `min(p.FontBodySm, 15)` with `SingleLine(true), Ellipsis("…")`.
- **Right Pane (`Grow(1)`, `Basis(0)`, `MinWidth(0)`, `Height(s.Fill)`, `MinHeight(0)`)**:
  - **Fixed Tab Header** (`Height(max(40, min(p.SubHeaderHeight+8, 46)))`, `Padding(0, 16, 0, 20)`, `Align(s.Center)`, `NoShrink(true)` + `HairlineH`): displays active tab title (`Appearance` / `Workspace` / `Tools & Diff` / `Health & Maintenance` / `Keyboard Shortcuts`) in `FontModalTitle`, `Semibold`, `TextPrimary`, plus right-aligned `MiniAction(p, "×", "Close Settings (Esc)", false, splits.closeSettings)`.
  - **Scrollable Body**: `ui.ScrollView()` (`Width(s.Fill)`, `Grow(1)`, `MinHeight(0)`) wrapping `ui.Column()` (`Width(s.Fill)`, `Padding(16, 20, 20, 20)`, `Gap(14)`).
  - **Grouped Section Card (`settingGroup(p, eyebrow, rowsFn)`)**: uppercase eyebrow (`FontCaption`, `Semibold`, `LetterSpacing(0.6)`, `TextMuted`) above a calm `BgPane` container (`Radius(theme.RadiusMd)`, `BorderWidth(1)`, `BorderColor(p.BorderHairline)`, `Padding(10, 12)`, `Gap(10)`) with `HairlineH(p)` between sibling rows.
  - **Inline Setting Row (`settingRow(p, label, caption, controlFn)`)**: `ui.Row()` (`Width(s.Fill)`, `Align(s.Center)`, `Gap(12)`, `Wrap(true)`): left label column (`Grow(1)`, `Basis(200)`, `MinWidth(160)`, `Gap(2)`) holding `label` (`FontBodySm`, `Medium`, `TextPrimary`) + muted `caption` (`FontCaption`, `TextMuted`); right control slot (`Align(s.Center)`, `Justify(s.End)`, `Gap(6)`, `NoShrink(true)`).
  - **Stacked Setting Row (`settingFieldRow(p, label, caption, inputFn)`)**: `ui.Column()` (`Width(s.Fill)`, `Gap(6)`) for full-width inputs (`Skip Directories`, `Worktree Path Template`, `Group Order`, `Hidden Repositories`, `Cleanable Agent Ref Prefixes`) so wide paths and comma-separated lists never squeeze against labels.

#### 3. Tab-by-Tab Specification (100% Backed by `internal/config/config.go`)

1. **Tab 1 · `Appearance`** *(Applies & persists to `config.toml` immediately — no Save button required)*:
   - **Group `THEME`**:
     - **`Theme`** (`ui.appearance`): `SegmentedControl(p, []string{"System", "Light", "Dark"}, activeIdx, false, setAppearance)`. Helper: `"Follow macOS appearance or lock a theme."`
       - Persists `[ui] appearance = "system" | "light" | "dark"` in `config.toml` (empty `""` treated as `"system"`).
       - `"system"` follows `mygo.Theme.IsDark()` live via `mygo.Theme.OnUpdated`; `"light"` and `"dark"` override immediately and survive restarts.
   - **Group `TYPOGRAPHY`**:
     - **`UI Font Size`** (`ui.font_size`, `10..18`): `−` (`24×24` `BtnSecondary`, disabled at `10`) + `fmt.Sprintf("%dpx", m.UISize)` (`Width(44)`, centered, `FontMono`, `tnum`) + `+` (`24×24`, disabled at `18`). Helper: `"Navigation, labels, and control density (10–18px)."`
     - **`Code & Diff Font Size`** (`ui.mono_font_size`, `10..20`): `−` (`24×24`, disabled at `10`) + `fmt.Sprintf("%dpx", m.MonoSize)` (`Width(44)`, centered, `FontMono`, `tnum`) + `+` (`24×24`, disabled at `20`). Helper: `"Diff code, line numbers, and monospace badges (10–20px)."`
     - **`Reset Typography`**: `ActionButton(p, "Reset to Default", BtnSecondary, m.UISize == 12 && m.MonoSize == 12, act.ResetFontSizes)` + mono keycap `⌘0`. Helper: `"Restore default 12px UI and 12px code typography."`
   - **Group `PREVIEW` (Live Mini Preview Strip)**:
     - Rounded `BgCanvas` box (`BorderWidth(1)`, `BorderColor(p.BorderStrong)`, `Radius(theme.RadiusMd)`, `Overflow(s.Clip)`):
       - **Line 1 (UI Sans)**: `BgPane` strip (`Padding(7, 10)`, `Gap(6)`, `Align(s.Center)`, bottom `HairlineH`) — `StatusDot(p, model.HealthOK)` + `"grove / main"` (`FontBody`, `Semibold`, `TextPrimary`) + `"3 changed files"` (`FontCaption`, `TextMuted`, `Grow(1)`, `SingleLine`, `Ellipsis`) + `Badge(p, "↑2", p.Ahead, p.Ahead.Alpha(0.12))`.
       - **Line 2 (Monospace Diff)**: `Height(p.DiffLineHeight)`, `Background(p.AddedBg)`, `Align(s.Center)` — `2px` `p.Added` left bar + `16px` `+` (`p.Added`, `FontMono`, `p.FontMono`) + syntax-colored `ui.Spans` (`func ` `SynKeyword` + `LoadConfig` `SynFunction` + `(` `SynPunctuation` + `"~/.config/grove/config.toml"` `SynString` + `)` `SynPunctuation`) at live `p.FontMono`.
   - Quiet bottom caption (`FontCaption`, `TextMuted`): `"Appearance and typography changes apply and save immediately to " + displayPath`.

2. **Tab 2 · `Workspace`** *(Draft-edited; applied via `Save & Rescan`)*:
   - **Group `WORKSPACE ROOTS` (`roots`)**:
     - Helper caption: `"Directories scanned recursively for Git repositories. Click Save & Rescan to apply."`
     - Vertical list (`Gap(4)`): each root row (`BgElevated`, `BorderWidth(1)`, `BorderColor(p.BorderHairline)`, `Radius(5)`, `Padding(4, 6, 4, 8)`, `Gap(6)`, `Align(s.Center)`) renders path (`FontMono`, `FontCaption`, `TextPrimary`, `Grow(1)`, `MinWidth(0)`, `SingleLine`, `Ellipsis`, full path in `Tooltip`) + `MiniAction(p, "✕", "Remove root", true, removeAt(i))`. If list is empty, show calm muted note `"No roots configured — add a directory below."`
     - Inline Add Row (`Gap(6)`, `Align(s.Center)`): `ui.TextInput(newRootSig).Placeholder("~/Documents/work").OnSubmit(addRoot)` (`Grow(1)`, `Height(monoInputHeight(p))`, `BgInput`, `BorderStrong`, `Radius(6)`) + `ActionButton(p, "Add", BtnSecondary, strings.TrimSpace(newRootSig.Get()) == "", addRoot)` (trims whitespace, deduplicates, appends to draft roots, clears input).
   - **Group `SCANNING & CONCURRENCY`**:
     - **`Max Scan Depth`** (`max_scan_depth`, integer `>= 0`): numeric `ui.TextInput` (`Width(76)`, `FontMono`, `tnum`). Helper: `"Maximum directory depth below each workspace root (default 4)."`
     - **`Scan Concurrency`** (`scan_concurrency`, integer `>= 1`): numeric `ui.TextInput` (`Width(76)`, `FontMono`, `tnum`). Helper: `"Parallel Git workers during workspace scanning (default 12)."`
     - **`Fetch Concurrency`** (`fetch_concurrency`, integer `>= 1`): numeric `ui.TextInput` (`Width(76)`, `FontMono`, `tnum`). Helper: `"Parallel network fetches during batch fetch (default 8)."`
     - **`Skip Directories`** (`skip_dirs`): stacked full-width comma-separated `ui.TextInput` (`Height(monoInputHeight(p))`, `FontMono`), placeholder `"node_modules, Library, Temp, Build, vendor, dist, target"`, helper `"Comma-separated directory names skipped during scanning."`
   - **Group `WORKTREES & GROUPING`**:
     - **`Worktree Path Template`** (`worktree_template`): stacked full-width `ui.TextInput` (`FontMono`), placeholder `"../{repo}-{branch}"`, helper `"Optional template for new worktrees; leave empty for Grove's default sibling directory."`
     - **`Group Order`** (`groups.order`): stacked full-width comma-separated `ui.TextInput`, placeholder `"pineapple, miwu, common, other"`, helper `"Top-to-bottom group ordering in the Workspace Tree."`
     - **`Hidden Repositories`** (`groups.hidden_repos`): stacked full-width comma-separated `ui.TextInput` (`FontMono`), placeholder `"~/work/archived-repo, /path/to/repo"`, helper `"Comma-separated repository paths excluded from the Workspace Tree."`

3. **Tab 3 · `Tools & Diff`** *(Draft-edited; applied via `Save & Rescan`)*:
   - **Group `EXTERNAL APPLICATIONS` (`[external]`)**:
     - **`Default Editor`** (`external.editor`): `ui.TextInput` (`Width(180)`, placeholder `"Cursor"`). Helper: `"Used by Open In primary click and ⇧⌘O."`
     - **`External Git GUI`** (`external.git_gui`): `ui.TextInput` (`Width(180)`, placeholder `"Fork"`). Helper: `"Application name or executable path."`
     - **`Terminal`** (`external.terminal`): `ui.TextInput` (`Width(180)`, placeholder `"Terminal"`). Helper: `"Terminal app launched for shell and lazygit actions."`
   - **Group `LARGE DIFF PROTECTION` (`[diff]`)**:
     - **`Large Diff Byte Limit`** (`diff.max_file_bytes`, integer `>= 1`): numeric `ui.TextInput` (`Width(104)`, `FontMono`, `tnum`) + live formatted suffix (`"= " + FormatBytes(parsed)` in `FontMono`, `FontCaption`, `TextMuted`, `NoShrink(true)` so `524288` displays `= 512.0 KB` live). Helper: `"Files above this byte limit collapse to preserve 60fps rendering (default 524288)."`
     - **`Large Diff Line Limit`** (`diff.max_file_lines`, integer `>= 1`): numeric `ui.TextInput` (`Width(104)`, `FontMono`, `tnum`) + `"lines"` (`FontCaption`, `TextMuted`). Helper: `"Diffs exceeding this line count collapse until Force Load (default 5000)."`

4. **Tab 4 · `Health & Maintenance`** *(Draft-edited; applied via `Save & Rescan`)*:
   - **Group `HEALTH THRESHOLDS` (`[health]`)**:
     - **`Warn .git Size (MB)`** (`health.warn_git_mb`, integer `>= 0`): `ui.TextInput` (`Width(88)`, `FontMono`, `tnum`) + `"MB"`. Helper: `"Flag repositories whose .git/objects exceeds this size (default 2048 MB)."`
     - **`Warn LFS Size (MB)`** (`health.warn_lfs_mb`, integer `>= 0`): `ui.TextInput` (`Width(88)`, `FontMono`, `tnum`) + `"MB"`. Helper: `"Flag repositories whose .git/lfs cache exceeds this size (default 1024 MB)."`
     - **`fsmonitor Min Files`** (`health.fsmonitor_min_files`, integer `>= 0`): `ui.TextInput` (`Width(88)`, `FontMono`, `tnum`) + `"files"`. Helper: `"Recommend core.fsmonitor once tracked files reach this count (default 10000)."`
   - **Group `AGENT REF CLEANUP` (`[health]`)**:
     - **`Cleanable Agent Ref Prefixes`** (`health.cleanable_ref_prefixes`): stacked full-width comma-separated `ui.TextInput` (`FontMono`), placeholder `"refs/t3/, refs/jj/, refs/codex/, refs/codex-backup/"`, helper `"Hidden ref namespaces eligible for cleanup during maintenance."`
     - **Read-Only Calm Safety Callout** (`BgPane`, `BorderWidth(1)`, `BorderColor(p.BorderHairline)`, `Radius(theme.RadiusMd)`, `Padding(10, 12)`, `Gap(4)`):
       - Title: `"Protected Refs (Hardcoded Safe List)"` (`FontCaption`, `Semibold`, `TextPrimary`).
       - Caption: `"Always preserved by Grove maintenance and never pruned:"` (`FontCaption`, `TextMuted`).
       - Monospace list: `"refs/heads/*, refs/remotes/*, refs/tags/*, refs/stash, refs/orca/*, refs/archive/*"` (`FontMono`, `FontCaption`, `TextSecondary`).
   - **Group `REPOSITORY INSPECTION`**:
     - Action Row (`settingRow`):
       - Label: `"Active Repository Health"`
       - Caption: when `vm.SelectedRepo != nil`: `fmt.Sprintf("Inspect .git size, LFS cache, prunable worktrees, and maintenance for '%s'.", vm.SelectedRepo.Name)`; when nil: `"Select a repository in the workspace tree to inspect its health."`
       - Control: **`Inspect Active Repository Health…`** (`ActionButton`, `BtnSecondary`, disabled when `vm.SelectedRepo == nil || act.OpenHealthModal == nil`, clicks call `splits.closeSettings()` then `act.OpenHealthModal()`) + mono keycap `⇧⌘E`.

5. **Tab 5 · `Shortcuts`** *(Replaces standalone `views/shortcuts_modal.go`)*:
   - Embeds the full keyboard shortcuts cheatsheet directly inside Settings (`⌘/` opens Settings straight to Tab 5; pressing `⌘/` again closes Settings).
   - **Canonical Apple HIG Modifier Order (`⌃ ⌥ ⇧ ⌘`)**: Normalize every shift+cmd shortcut from `⌘⇧X` to **`⇧⌘X`** (`⇧⌘L`, `⇧⌘H`, `⇧⌘F`, `⇧⌘P`, `⇧⌘S`, `⇧⌘A`, `⇧⌘U`, `⇧⌘R`, `⇧⌘M`, `⇧⌘O`, `⇧⌘E`, `⇧⌘G`) so Tab 5 matches toolbar tooltips and macOS native menus 100%.
   - Add **`Settings…`** (`⌘,`) directly above **`Keyboard Shortcuts`** (`⌘/`) in the `Diff, Tools & Display` section.
   - Layout: 2-column grid when right pane inner width `>= 460px && p.UISize < 16`, automatically stacking into 1 column when narrower or at large UI font sizes (`UISize >= 16`).

#### 4. Persistent Config Footer (Tabs 2, 3, 4)
Mounted below `HairlineH(p)` at the bottom of the right pane whenever the active tab is `Workspace`, `Tools & Diff`, or `Health`:
- If draft validation or `act.SaveConfig` returns an error, render a compact inline `errorBanner` (`p.DangerBg`, `p.Danger` text, `FontCaption`, `Padding(6, 16)`) directly above the footer.
- **Footer Row (`Padding(10, 16, 10, 20)`, `Gap(8)`, `Align(s.Center)`, `Background(p.BgPane)`, `NoShrink(true)`)**:
  - Left: config file path (`cmp.Or(vm.ConfigPath, "~/.config/grove/config.toml")`, collapsing `$HOME` prefix to `~/` for readability, `FontMono`, `FontCaption`, `TextMuted`, `Grow(1)`, `MinWidth(0)`, `SingleLine`, `Ellipsis`, full absolute path in `Tooltip`).
  - Right (`Gap(6)`, `NoShrink(true)`):
    - When `dirty`: **`Revert`** (`ActionButton`, `BtnGhost`, resets draft fields from `vm.Config`) + **`Save & Rescan`** (`ActionButton`, `BtnPrimary`, disabled while `vm.Scanning`, parses/validates draft → calls `act.SaveConfig(next)` which atomically writes `config.toml`, updates live service config, triggers `RefreshAll`, and toasts `"Settings saved — rescanning workspace"`).
    - When `!dirty`: **`Save & Rescan`** (`ActionButton`, `BtnSecondary`, disabled).

#### 5. Native macOS Menu Integration (`cmd/grove-gui/main.go` & `views/shortcuts.go`)
- **`views/shortcuts.go` (`WorkspaceCommands`)**:
  - Add `{"App", "Settings…", ",", ui.Cmd, ui.KeyComma, func() { splits.toggleSettings(SettingsTabAppearance) }}`.
  - Update `{"Help", "Keyboard Shortcuts", "/", ui.Cmd, ui.KeySlash, func() { splits.toggleSettings(SettingsTabShortcuts) }}`.
  - Update command modal guard: while `splits.settingsOpen.Get()` is true, allow `"App"` (`⌘,`), `"Help"` (`⌘/`), and font-size commands (`⌘=`, `⌘−`, `⌘0`) while blocking repo/view commands behind the sheet.
  - Update `Escape` clear-compare guard to check `!splits.settingsOpen.Get()` (removing `!splits.DisplayPopoverOpen.Get() && !splits.shortcutsOpen.Get()`).
- **`cmd/grove-gui/main.go` (`groveMenu`)**:
  - Per `mygo@v1.0.0-beta.4/menu.go:491-493,957-968`, passing an explicit `Submenu` on `{Role: mygo.RoleAppMenu, Submenu: appMenu}` preserves the macOS `"Grove"` app menu while inserting **`Settings…`** (`Accelerator: "CmdOrCtrl+,"`, verified by `internal/accelerator/accelerator.go:164`) directly below `{Role: mygo.RoleAbout}` and a separator, followed by `Separator`, `RoleServices`, `Separator`, `RoleHide`, `RoleHideOthers`, `RoleUnhide`, `Separator`, `RoleQuit`.

---

### 12.3 Responsive & Asymmetric Font Scaling Contract (`960×600`, `10/20`, `18/10`)

#### 1. Verified `mygo@v1.0.0-beta.4` APIs Used in Section 12
- `ui.KeyComma` (`ui/keys.go:43`, `ui/menu.go:1665`) — window shortcut `ui.Shortcut(ui.Cmd, ui.KeyComma, ...)`.
- `accelerator.Parse("CmdOrCtrl+,", "darwin")` (`internal/accelerator/accelerator.go:164`) — native macOS `⌘,` menu accelerator.
- `mygo.RoleAppMenu` with explicit `Submenu` (`menu.go:491-493,957-968`) — native `Grove ▸ Settings…` menu item placement.
- `ui.DialogBase(open *Signal[bool], fn func(backdrop, panel Element))` (`ui/overlay.go:200`) — centered Settings sheet with native `Esc` dismissal and backdrop dimming.
- `ui.ScrollView()` (`ui/widgets.go:347`) — vertical scrollable right content pane preserving scroll offset across live appearance/font updates.
- `ui.TextInput(value *Signal[string]) *TextInputElement` (`ui/textinput.go:106`) — path, numeric, tool, and comma-separated config inputs.
- `(*ui.Painter).Border` (`ui/paint.go:1130`), `(*ui.Painter).Line` (`ui/paint.go:1206`), `(*ui.Painter).Fill` (`ui/paint.go:1125`), `(*ui.Painter).StrokePolyline` (`ui/polyline.go:19`) — vector toolbar gear glyph, alert dot halo, and left-rail section icons.
- Existing Grove components (`views/components.go`): `SegmentedControl`, `ActionButton`, `MiniAction`, `Badge`, `StatusDot`, `HairlineH`, `HairlineV`, `FormatBytes`, `cardShadow`.

#### 2. `960×600` & Asymmetric Font-Scaling (`10/20`, `18/10`) Invariants
- **Toolbar at `960×600` (`10/20` and `18/10`)**: Toolbar chrome clamps typography (`FontBodySm <= 13`, `FontCaption <= 12`). All 7 controls + `↻` + `⚙` occupy `~562px`, leaving **`~398px`** for Breadcrumb + alert dot + transient BusyPill — zero clipping or wrapping.
- **Settings Sheet at `960×600`**: Resolves to `720 × 552` (`24px` viewport clearance on every side): `164px` rail + `1px` hairline + `555px` right pane (`515px` inner content width).
- **At `10/20` (`UISize=10`, `MonoSize=20`)**:
  - Monospace inputs size height via `monoInputHeight(p) = max(26, p.SearchHeight+2, p.FontMono+10)` so `20px` monospace text never clips vertically inside `ui.TextInput`.
  - Tab 1's live diff preview row uses `Height(p.DiffLineHeight)` (`32px` at `MonoSize=20`) with `Overflow(s.Clip)` so syntax-highlighted code scales smoothly without crowding Line 1.
- **At `18/10` (`UISize=18`, `MonoSize=10`)**:
  - Left rail clamps nav labels to `min(p.FontBodySm, 15)` (`SingleLine`, `Ellipsis`) so all 5 section titles fit comfortably inside `164px` with zero clipping.
  - Every `settingRow` uses `s.Wrap(true)` with `Basis(200), MinWidth(160), Grow(1)` on the label column and `NoShrink(true)` on the control container: wide controls (`SegmentedControl`, steppers, `"Inspect Active Repository Health…"`) wrap cleanly onto a second line instead of clipping or crushing labels.
  - Tab 5 (`Shortcuts`) drops from 2 columns to 1 column whenever `rightInnerW < 460 || p.UISize >= 16`.
  - Right pane `ui.ScrollView()` (`Grow(1), MinHeight(0)`) keeps every setting row and the sticky footer reachable at `600px` window height.

#### 3. V8 Implementation & Deletion Summary (For Sol)

| Layer | Changes |
| :--- | :--- |
| **`internal/config/config.go`** | Add `Appearance string` (`toml:"appearance,omitempty"`) to `UIConfig` (default `"system"`; `validate()` allows `""`, `"system"`, `"light"`, `"dark"`). |
| **`cmd/grove-gui/views/viewmodel.go`** | `ViewModel`: add `Appearance string`, `Config config.Config`, `ConfigPath string`. `Actions`: add `SetAppearance func(mode string)`, `SaveConfig func(cfg config.Config) error`. |
| **`cmd/grove-gui/state.go`** | Apply `cfg.UI.Appearance` on startup (`"system"` tracks `mygo.Theme.IsDark()`, `"light"`/`"dark"` override). Implement `SetAppearance` (immediate update + async `config.Save`) and `SaveConfig` (validate, atomic `config.Save`, update live `*c.cfg` in place under lock so all services pick up new roots/thresholds/diff limits/tools/groups, trigger `RefreshAll`, emit success toast). |
| **`cmd/grove-gui/views/settings_modal.go`** | **NEW**: Two-pane `Settings` sheet (`⌘,`) covering Appearance, Workspace, Tools & Diff, Health & Maintenance, and Shortcuts (with canonical `⇧⌘` Apple HIG modifier order). |
| **`cmd/grove-gui/views/toolbar.go`** | Remove `displayPopover` and `toolbarHealthPill`; add inline alert-only `toolbarHealthAlert` in Breadcrumb and vector `24×24` `toolbarSettingsButton` (`⚙`, `⌘,`) on the right. |
| **`cmd/grove-gui/views/root.go` & `shortcuts.go` & `main.go`** | Replace `DisplayPopoverOpen` / `shortcutsOpen` / `toggleShortcuts` with `settingsOpen` / `settingsTab` / `openSettings` / `toggleSettings` / `closeSettings`; mount `settingsModal`; wire `⌘,` in `WorkspaceCommands` and `Grove ▸ Settings…` in `groveMenu`. |
| **Delete File** | **DELETE** `cmd/grove-gui/views/shortcuts_modal.go` (folded into `views/settings_modal.go` Tab 5). |

---

## 13. App Icon & Menu Bar Mark (`assets/icon/Grove.svg` & `trayIcon` — V15 Shipped)

> **Master Artwork**: [`assets/icon/Grove.svg`](assets/icon/Grove.svg) (`1024×1024` canvas, rasterized into 10-slot [`assets/icon/Grove.icns`](assets/icon/Grove.icns)).
> **Concept — Variant D "Vibrant Teal" Twin-Pine Mark**: Replaced the earlier V9 three-tree frosted glass draft with a bold, high-legibility **Twin-Pine** silhouette over a deep obsidian-teal macOS squircle tile, tuned for crisp recognition at 16px Dock/Spotlight through 1024px Retina sizes.

- **App Icon (`assets/icon/Grove.svg` → `Grove.icns`)**: Continuous macOS HIG squircle (`100px` safe optical margin), luminous Jade-Teal twin evergreen silhouettes grounded on a shared horizontal rail, rasterized across all 10 HIG iconset slots (`16`..`512@2x`) and bundled via `CFBundleIconFile = Grove`.
- **Menu Bar Template Mark (`trayIcon()` in `cmd/grove-gui/main.go`)**: Anti-aliased `32×32px` monochrome alpha-only Twin-Pine template icon so AppKit tints it automatically across Light and Dark macOS menu bars.
- **Clean-Hiding Tray Discipline (V19)**: Tray title is empty (`""`) when all repositories are clean (`0` dirty repos) and displays only the dirty repository integer count when `> 0`, paired with a native `groveTrayMenu`.

---

## 14. "Quiet Precision" Palette, Responsive Multi-Host Workbench, Rich/Semantic Diff & 6-Tab Settings (Authoritative Spec)

Sections 14.1–14.8 supersede conflicting earlier V1–V12 layout/color details and match the shipped codebase 1:1.

### 14.1 Quiet Precision Palette, Uplink Blue Guardrails, Responsive Top Bar & Vector Chrome
- **60/30/10 Neutral Restraint + Pine-Teal Accent + Uplink Blue Remote Guardrail (`cmd/grove-gui/theme/theme.go`)**:
  - **Dark**: Neutral graphite surfaces (`BgCanvas #111215`, `BgPane #15171B`, `BgSidebar #181A1F`, `BgElevated #1D1F25`, `BgControl #20232A`, `BgInput #0D0E11`, `BgSettingsRail #14161B`, `BgSettingsCanvas #191B21`, `BgCard #1F222A`, `BgInset #13151A`) with primary accent `Accent #14B8A6` (`AccentSubtle rgba(20,184,166,0.14)`) and remote context guardrail `HostRemote #60A5FA` (`HostRemoteSubtle rgba(96,165,250,0.13)`).
  - **Light**: Crisp porcelain surfaces (`BgCanvas #FFFFFF`, `BgPane #F8F9FA`, `BgSidebar #F2F3F5`, `BgElevated #FFFFFF`, `BgControl #E9EBEE`, `BgInput #EEEFF2`, `BgSettingsRail #F1F3F6`, `BgSettingsCanvas #F7F8FA`, `BgCard #FFFFFF`, `BgInset #EEF0F4`) with primary accent `Accent #0D9488` (`AccentSubtle rgba(13,148,136,0.10)`) and remote context guardrail `HostRemote #1D4ED8` (`HostRemoteSubtle rgba(29,78,216,0.10)`).
  - Healthy repos stay visually silent (dots appear only for warnings/errors/dirty states); remote host context uses `HostRemote` exclusively so local vs. remote state is unmistakable without clashing with Pine-Teal selection or Git diff hues.
- **Fork-Style Responsive Unified Top Bar & Remote Guardrails (`cmd/grove-gui/views/toolbar.go`, `root.go`, `main.go`)**:
  - Single full-width macOS unified toolbar (`TitleBarHiddenInset`) scaling cleanly with `UISize (10–18px)` via `MetricsForFontSize`: `ToolbarHeight` (`48→64px`, `52px` default), `ToolbarIconSize` (`14→19px`), `ToolbarCapsuleHeight` (`29→41px`), and un-capped `FontCaption`/`FontBodySm` labels.
  - **Remote Top Guardrail**: When `vm.IsRemoteSelected()` is true, renders a full-width non-interactive **`2px` `HostRemote` bar** along the top edge of the toolbar.
  - **Left Zone**: Stable non-teleporting Col 1 & Col 2 rail toggles plus borderless Fork-style icon-above-label primary actions (`Fetch`, `Pull ▾` with split strategy menu, `Push`, `Stash`) with compact numeric count badges.
  - **Center Zone**: Inset **Status Capsule** (`BgInput`, `MaxWidth(440)`) displaying `repo / branch [wt]` and alert-only health dot when idle — and adding a `HostRemote` border tint (`0.35` / `0.55` hover), blue branch icon, and **`HostRemoteSubtle` remote host pill** (`OS icon + host name`) whenever a remote repo is active — transitioning in-place to spinner + progress message + `Stop` cancel button while busy.
  - **Right Zone**: Host-aware **`Open In ▾`** (Local) / **`Remote SSH ▾`** (SSH, Uplink Blue icon) / direct **`Copy Path`** (LAN Peer, Uplink Blue icon), persistent **Remote Quick Popover** pill (`Remote · N` / `online/total` / `Sharing`, showing per-host `Focus`/`Reconnect`, `Start / Stop Remote Sharing`, `+ Add Computer…`, and `Remote Settings…`), and `Settings` (`⌘,`).
  - **Aligned `SubHeaderHeight` Strip Beneath**:
    - **Col 1 (`sidebar.go`)**: Single-line `SubHeaderHeight` header holding either quiet `REPOS` (single host) or the persistent `ui.PopoverBase` **Host Scope Switcher** (`All Hosts ▾` or scoped host pill with `Clear host scope` `×` and 6+ host search filter) paired with consolidated **`Sync`** (`Fetch / Pull FF / Refresh`) and **`View`** (`Sort by Group / Activity` + `Collapse / Expand All`) popover buttons.
    - **Col 2 (`repo_explorer.go`)**: `[remote host prefix pill]` (Uplink Blue `HostRemoteSubtle` when remote, `MaxWidth(88)` / `54px` tight) + `repo name` + `LFS` badge when enabled + `Flow ▾`.
    - **Col 3**: `ALL COMMITS` + in-pane `Filter commit history (⌘F)` search.
- **100% Native Scaled Vector Icons (`cmd/grove-gui/views/icons.go`)**: All toolbar, sidebar, modal, Compare Clear, and LFS status glyphs draw crisp `ui.Painter` stroke paths (`ui.Scaling` for responsive toolbar icons, zero fallback Unicode `✕`/`○`/`●`), plus a muted Twin-Pine watermark in empty Diff states.
- **Native 8-Menu macOS App Menu Bar (`cmd/grove-gui/main.go`)**: `Grove | File | Edit | View | Repository | Branch | Window | Help`.
- **Fixed-Height Sidebar Rows (`views/sidebar.go`)**: Strict single-line `RepoRowHeight` (no wrapping/phantom blank lines across narrow splits).

### 14.2 Fork-Style `Local Changes`, Folder Ops & Guarded Destructive Shortcuts (V18, V20)
- **`Local Changes` Layout (`views/changes.go`)**: Left column hosts full-height resizable vertical split (`Unstaged` top / `Staged` bottom, persisted via `changes_unstaged_pct`); right column stacks `DiffView` above a clean `Commit subject` (with `>50` char amber counter) + `Description` + `Amend` + `Commit` composer (Push and Open MR live in the top toolbar).
- **Folder & Header Actions (`views/file_tree.go`, `changes.go`, `internal/core/diff/operations.go`)**: Right-clicking directories supports `Stage Folder`, `Unstage Folder`, and confirmed `Discard Changes in Folder…` (pruning empty untracked parent directories safely via `os.Root` + `AT_REMOVEDIR`); `Unstaged` header offers `Discard All Unstaged…`.
- **Contextual `⌫ / Del` Shortcuts (`views/shortcuts.go`)**: Guarded against text focus (`FocusTakesText()`), active modals, and in-progress Git operations; routes unstaged files, non-current local branches, tags, stashes, and linked non-main worktrees through explicit confirmation dialogs while protecting the current branch and main worktree.

### 14.3 Feedback, Persistent Error Details & Cancellable Sync Progress (V21)
- **Toasts (`views/toast.go`, `state.go`)**: Success/info notices auto-dismiss after `3.5s` (verified via `LiveRoot` overlay unmount regression); Git errors (`formatGitError`) and batch warnings stay persistent until dismissed, offering `Details` (monospace error modal + `Copy`) or `View Report` (`BatchReportModal` with click-to-jump on both failed and skipped repositories).
- **Cancellable Progress (`views/toolbar.go`)**: Full-width `2px` Jade-Teal progress indicator along the bottom edge of the unified toolbar during sync/batch operations plus in-place progress text (`>=140px` readable width even at `960×600` & `UISize=18`) and `Stop` cancel button inside the center Status Capsule.

### 14.4 Configurable `Open In` & Zero Hardcoded App Labels (V22)
- `internal/core/workspace/apps.go` scans `/Applications`, `~/Applications`, and `/System/Applications/Utilities` for installed Editors, Terminals, and Git GUIs.
- Every UI surface (`toolbar.go`, `sidebar.go`, `file_tree.go`, `diffview.go`, `branch_helpers.go`, `history_graph.go`) renders configured app names dynamically; `Open In ▾` lists default editor, `ExtraEditors`, `lazygit`, configured Git GUI, configured Terminal, `Finder`, and `Configure Apps…` (jumping straight to `Settings → Workflow & Diff`).

### 14.5 Pure-Go Rich & Semantic Diff Canvas (V22–V23)
- **Two-Phase Async Diff Pipeline**: Background goroutine execution with `ctx` cancellation; large text diffs render raw text immediately in Phase 1 and overlay Tree-sitter full-document highlighting, intra-line word diff (`AddedWordBg`/`RemovedWordBg`), and AST structural analysis in Phase 2 without losing scroll position.
- **Responsive Two-Row Diff Header (`views/diffview.go`)**: Row 1 keeps Status badge, filename breadcrumb (`MinWidth(64)`), `+N -M` stats, and the compact **Fork-style 7-icon diff toolbar** (or `Text | Semantic` on structured data); Row 2 wraps inspection controls (`Fmt`, `Cmt`, `↕ N moved`, `Formatting only`, `↑ 1/N ↓`, `truncated`) cleanly inside `309px` narrow viewports across `UISize=12..18`.
- **AST Structural Diff & Reading Aids (`views/diff_semantic.go`)**:
  - `Formatting only` / `Comments only` detection banners and hunk filters (`Fmt`, `Cmt`).
  - Collapsible **Moved Block Cards** (`↕ Moved <kind> <Name>`) with `Pure move` / `Modified during move` badges and inline `Compare with original` local diff preview.
  - **JSON / YAML / TOML Semantic View**: `Text | Semantic` toggle showing dot/bracket key-path deltas (`+added`, `-removed`, `~modified`) independent of key order.
  - **Clickable Context Gap Rows** between hunks (expanding 20 lines from the nearest hunk edge, or all remaining lines when `<= 20`, while remaining `Unselectable()` so drag-copy never leaks divider text) and a `10px` right-edge **Overview Minimap Rail** with static marks + live viewport thumb overlay and pointer drag scrubbing.
- **Native Metal Image Diff (`views/diff_image.go`)**: Off-UI-thread decoding for `.png/.jpg/.webp/.gif/.bmp/.svg`, checkerboard backdrop, `Side-by-Side` / `Onion Skin` (opacity slider) / `Pixel Diff` heatmap modes, dimensions & byte delta badges.
- **Pure-Go Spreadsheet / Table Diff (`views/diff_table.go`)**: Virtualized `ui.Table` (rows + columns) for `.xlsx`/`.csv`/`.tsv`, sheet selector chips, `Changed Only`, `Table | Raw Text`, automatic `Standard` / `Mova 4-row` / `Vertical` / `Headerless` detection, composite primary keys, and interactive `Format` & `Key` popover pickers.

### 14.6 Redesigned 3-Group 6-Tab `980×700` Settings & First-Launch Onboarding
- **3-Group 6-Tab Information Architecture (`views/settings_modal.go`, `settings_remote.go`, `settings_git_auth.go`, `settings_appearance.go`, `settings_fields.go`, `remote_modals.go`)**:
  - Responsive `980×700` (`888×536` at `960×600`) sheet with dedicated surface hierarchy: `BgSettingsRail` (`220px`/`196px` left nav rail with real build version footer `"Grove v" + cmp.Or(vm.AppVersion, server.DefaultVersion)` + config path tooltip), `BgSettingsCanvas` scrollable right pane (`MaxWidth(720 + 2*pad)`), `BgCard` single-layer section surfaces (zero card-in-card), and `BgInset` recessed disclosure drawers/summary strips.
  - **3 Nav Groups / 6 Tabs** (with live cross-tab `Filter settings…` search and sentence-case section titles):
    1. **`Workspace`**: **`Hosts & Roots`** (`This computer` flush hairline workspace folders, collapsed-when-Off `Share this computer` with collapsible `Network & port` & `Paired devices`, collapsible `Hidden items & group order`, plus `Remote computers` with in-pane Master-Detail `settingsHostDetailPane` drill-down & per-host `Hidden on this host` unhide) and **`Git & Auth`** (local-scope notice strip, `Git toolchain` with `Custom Git Path` hidden unless `Custom`, `Global Git identity`, `HTTPS credentials (OS Keychain)` with collapsible `+ Manage Credential` drawer, `SSH keys` with collapsible `+ Generate Key` / `Test Connection` drawers and flush hairline `~/.ssh` key list).
    2. **`Workflow`**: **`Workflow & Diff`** (`Sync & history` pull/sort defaults & worktree template, single `Diff Layout` control + whitespace/formatting/comment switches + collapsible `Large-file safeguards`, and `External apps (Open In)` auto-detected selector chips) and **`Health & Scanning`** (`Discovery & concurrency` tagged `Triggers rescan`, `Health thresholds`, `Agent ref cleanup` + protected refs).
    3. **`App`**: **`Appearance`** (`Auto-saved`, clipped 50/50 `System` + `Light` + `Dark` Theme Preview Cards, 2-column Typography scale-track sliders, live 3-line Diff Preview) and **`Shortcuts`** (`Auto-saved`, click-to-record Fork-aligned defaults + `Reset All`).
  - Floating contextual save bar (`Discard` + `Save Changes` / `Save & Rescan`) appears only on draft-backed tabs when dirty/saving/errored.
- **First-Launch Workspace Onboarding (`views/onboarding_modal.go`)**: Triggered on startup when `config.toml` is absent or `roots` is empty; defers initial scan until at least one folder is chosen via native macOS `NSOpenPanel` (`Choose Folder…`) or manual path entry, then saves `config.toml` and starts scanning.

### 14.7 Native macOS Craft, Global Command Palette & Diff Workbench Elevations (V26 / v0.2.0)
- **Sidebar Vibrancy, GPU Motion & Vector Icons (`main.go`, `views/motion.go`, `views/icons.go`)**: Enables native `mygo.VibrancySidebar` with calibrated Light/Dark `VibrancyTint` passing through only the left Workspace sidebar while keeping Repo Explorer and Main Stage opaque. Adds restrained GPU transition primitives (`controlTransition`, `hoverRevealTransition`, `miniActionTransition`, `modalPanelTransition`, `toastTransition`) and Light/Dark adaptive shadows (`modalShadowFor`, `cardShadowFor`), plus vector icons (`vecTreeView`, `vecWarnTriangle`, `vecPlus`, `vecMinus`, `vecArrowUp`, `vecArrowDown`, `vecGrip`) replacing Unicode fallbacks in `ConflictBanner` and row chrome.
- **Active Pane Focus Hierarchy (`views/root.go`, `sidebar.go`, `changes.go`, `history_graph.go`)**: Inactive panes step selection fills down to `BgSelectedInactive` while only the focused pane displays the `2px` accent rail (preserving distinct Compare endpoint badges); short redundant tooltips switch to `TooltipTruncated` with `110ms` hover-reveal transitions on row actions, worktree remove buttons, and group drag grips.
- **Unified Toolbar Chrome & Interactive Status Capsule (`views/toolbar.go`, `views/changes.go`)**: Unifies the Pull action and Pull-strategy chevron inside a clipped rounded split frame (`ToolbarHeight - 8`) that disables during in-progress operations; converts the idle center Status Capsule into a clickable trigger for the Command Palette (with trailing shortcut badge when `width >= 1160` and `UISize <= 14`, keeping `toolbarHealthAlert` as a sibling). Adds a compact branch + staged-count strip, `>72`-character danger warning, Amend message auto-fill, and a joined `Commit options` split popover (`Commit` / `Amend Commit` / `Commit & Push`) plus a `140ms` animated Settings Ignore Whitespace toggle.
- **Global `⌘K` Command Palette (`views/command_palette.go`)**: Mounts `mygo/ui/command.Palette` for fuzzy search across repositories, linked worktrees, branches (jump + checkout), workspace commands, and appearance themes; customizable via `CmdCommandPalette` in `[shortcuts]`, guarded so background workspace shortcuts do not fire while open.
- **Branch Folders, Worktree Context Menu & Modal Safety (`views/branch_helpers.go`, `sidebar.go`, `changes.go`, `modals.go`)**: Groups slash-delimited branches into collapsible directory folders; adds a worktree right-click context menu (including `Copy Worktree Path` and `Remove Worktree` on prunable rows while keeping left-click inert), a batch Changes action bar, and list `⌘A`/`⌘C` shortcuts. Delete confirmation modals route `AutoFocus()` onto the force checkbox for dirty/unmerged targets so `Enter` cannot confirm accidentally.
- **Diff Workbench Upgrades (`views/diffview.go`, `diff_table.go`, `diff_image.go`, `internal/core/diff/operations.go`)**:
  - **Per-Hunk `Discard Hunk`**: Shared `buildHunkPatch` in `internal/core/diff` wired to a confirmation dialog for unstaged tracked hunks.
  - **Selectable Code & In-Diff `FindBar`**: Wraps virtualized diff rows in a `Selectable` scope with unselectable gutters, signs, hunk headers, and gap rows so `⌘C` copies clean code; mounts `ui.FindBar` (`⌥⌘F` / Find in diff) with match jumping and row highlights.
  - **Unified Headers, Image Zoom & Scrubbing Minimap**: Standardizes Table/LFS/Image/Semantic headers without row jumps, adds `Esc`/`⌘C` to the table cell inspector, promotes Mova scope-first `HeaderNameRow` (omitting `VirtualColumns()` for `<=64` visible columns to keep exact Frame-1 row heights), adds per-side image captions and **Fit / 100%** zoom, and upgrades the overview minimap with a live viewport thumb and pointer drag scrubbing.

### 14.8 Fork-Style Diff Toolbar, Anchored Branch Drop Popover, Remote Branch Delete & Performance Architecture (V27)
- **Fork-Style 7-Icon Diff Header Toolbar & Clickable Gap Rows (`views/diffview.go`, `internal/config/config.go`)**:
  - Replaces the Row 1 `Unified | Side-by-Side` segmented control and Row 2 `Ws` pill with 7 compact `20px`-wide icons (`18..22px` height so Row 1 keeps `breadcrumb.W >= 64` at `960×600` & `UISize=18`): **Ignore Whitespace**, **Show Invisibles**, **Word Wrap**, **Fewer / More Context** (`0 ↔ 1 ↔ 3 ↔ 6 ↔ 12 ↔ 25 ↔ 50…`), **Show Entire File**, and **Side-by-Side** (`⌘D`).
  - `show_invisibles` and `word_wrap` persist in `[ui]` of `config.toml` without reloading the diff; context line count and full-file mode stay session-scoped in `liveDiffView` and compute purely in `flattenDiffRows` over Phase-2 `OldLines`/`NewLines` so `Stage Hunk`, `Discard Hunk`, hunk navigation, and `Fmt`/`Cmt` stay independent.
  - **Show Invisibles Copy Fidelity**: Maps display rune offsets back to raw source runes via `Selectable` `CopyData` (cleaned up via `ui.OnCleanup`) so `⌘C` restores exact tabs, spaces, and literal middle dots without trailing pilcrows.
- **Anchored Branch-Drop Merge/Rebase Popover (`views/repo_explorer.go`)**: Replaces the centered `BranchDropModal` with a Fork-style two-action `ui.PopoverBase` (**Merge** / **Rebase**) anchored to the right of the drop target row (`MergeBranchInto` / `RebaseBranchOnto`), rejecting remote-to-remote drops before highlight/open; action buttons mount outside `ui.Dynamic` with reactive paint bindings so hover/focus transitions never rebuild nodes mid-press.
- **Optional Matching Remote Branch Deletion & Redesigned Confirmation/Settings Craft (`views/action_modals.go`, `motion.go`, `components.go`, `settings_modal.go`, `internal/core/branch/service.go`)**:
  - `DeleteBranchModal`, `DeleteTagModal`, and `DropStashConfirm` display structured target context cards (branch/tag name, short SHA, ahead count, last commit subject, remote ref) rather than echoing raw git CLI boilerplate; `DeleteBranchModal` offers an opt-in checkbox to delete the same-named remote branch (`refs/remotes/<remote>/<name>` via `MatchingRemoteBranch`, omitting differently named upstreams such as `origin/main` created by `branch.autoSetupMerge`), resolves `remoteRef` once via `ui.Untrack(read)` so unmerged-force transitions preserve checkbox state and focus, and never pushes a remote delete when local deletion fails.
  - **Surface & Control Elevation**: `modalPanelSurface` retains flat `p.BgElevated` for exact Dark/Light theme fidelity while layering directional `BorderGradient`, multi-stop ambient/contact shadows, and a `1px` inset top highlight; large sheets (`Settings`, `Onboarding`) use opacity-only `modalSheetChrome` (`150ms` enter / `100ms` exit) so frame-0 bounds stay exact after `⌘,`; `BtnDangerPrimary` separates solid destructive modal CTAs (with danger-tinted focus rings) from restrained inline `BtnDanger` toolbar/banner controls; `dialogOptionBox` binds active styles via `s.Dynamic` so checkboxes keep keyboard focus when toggled.
- **GUI State & MyGo Rendering Performance Architecture (`state.go`, `revision_state.go`, `views/`, `Makefile`)**:
  - **Domain Revisions & Narrow Subscriptions**: Gates sidebar, repo explorer, history branch refs, changes, file tree, and Command Palette memos on `SidebarRevision`, `RefsRevision`, `ChangesRevision`, and `ShortcutsRevision`; replaces bare `ui.Dynamic` blocks with narrow `ui.DynamicOn` keys and `ui.NewSelector` (diff FindBar, table cells), and keys the commit subject counter on severity bucket for 0 widget rebuilds per keystroke.
  - **Scroll & Paint Fast Paths**: Pre-parses vector icons as `*ui.SVG` via `ui.Icon` (`Transform.Set == false`) to restore MyGo's `Painter.copyMoved` scroll fast-path; routes `diffSpans` through allocation-free `Palette.SyntaxStyle`; splits `diffOverview` into static marks + thumb overlay; caches lowercased diff lines, checkerboard bitmaps, and O(1) `StagedChangeCount` / `tableCellInspector` lookups.
  - **Async Concurrency, Caches & Production Build**: Uses structural sharing in `RenderSnapshot()`, decouples `ListTags` (`TagsLoading`), overlaps post-write pane reloads with `workspace.RefreshRepo`, runs zero-subprocess `InProgressOperation`, tags background work with `gitexec.WithBackground`, caches immutable commit/compare diffs in a 16-entry / 16 MiB LRU (excluding LFS pointers) with 100ms cancellable idle prefetch, decodes Old/New images concurrently with lazy `DiffPNG` on Pixel Diff selection, and builds `bin/grove-gui` with `-trimpath -tags mygo_noinspector -ldflags="-X github.com/egoist/mygo.production=1"`.
- **Multi-Host Remote Control Plane & Compressed Sidebar Chrome (`views/sidebar.go`, `views/toolbar.go`, `views/repo_explorer.go`, `views/remote_modals.go`, `views/settings_remote.go`, see [`docs/DESIGN_REMOTE_UI.md`](docs/DESIGN_REMOTE_UI.md))**:
  - **Compressed Multi-Host Header & Persistent Host Scope Switcher**: Single-line `SubHeaderHeight` Col 1 header combining a persistent `ui.PopoverBase` Host Scope Switcher (`All Hosts ▾` / scoped host pill with `Clear host scope` and 6+ host search filter) with consolidated `Sync` and `View` popovers; zero single-host regression when `len(cfg.Hosts) == 0`.
  - **Host Row Rhythm & Sidebar Declutter**: L1 `sidebarHost` rows use Uplink Blue OS icons, separated total (muted tabular) + amber dirty count badges, hover-revealed `Focus` and refresh/reconnect mini-actions, per-host **Pinned Repos**, **Group vs. Activity** sort (`[ui].repo_sort`), **Hidden Repos & Hidden Directories** (`hidden_repos` / `hidden_dirs`) with a collapsible recovery drawer, and visually converged worktree rows.
  - **Uplink Blue Remote Context Guardrails & In-Pane Host Detail**: Active remote selection paints a `2px` `HostRemote` top toolbar guardrail, blue remote host capsule, Col 2 remote host prefix, host-aware `Copy Path` (Peer) / `Remote SSH ▾` (SSH) / `Open In ▾` (Local) action, and a persistent Remote Quick Popover; host configuration lives inside `Settings → Hosts & Roots` with in-pane Master-Detail drill-down (`settingsHostDetailPane`) and verbatim multi-directory remote roots editing.



