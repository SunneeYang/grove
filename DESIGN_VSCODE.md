# Grove for VS Code — 需求、UX/UI 与架构设计规范

> **文档状态**：已实现并端到端验证（`sunneeyang.grove-git` · Plan C `1 + 2` 无缝三栏 + 多主机远程控制面 + Git Flow + React 19 Webview + GitHub Actions OIDC Trusted Publishing）  
> **配套文档**：[DESIGN.md](DESIGN.md)（纯 Go 核心与无头应用层）· [DESIGN_VISUAL.md](DESIGN_VISUAL.md)（macOS/Windows GUI）· [DESIGN_TUI.md](DESIGN_TUI.md)（终端驾驶舱 TUI）· [docs/DESIGN_REMOTE_HOSTS.md](docs/DESIGN_REMOTE_HOSTS.md)（多主机远程架构）  
> **适用宿主**：VS Code 系全家族（Visual Studio Code / Cursor / Windsurf / Antigravity），按平台发布 4 个专属 VSIX（内置对应平台 `grove` 纯 Go Sidecar）。

---

## 1. 产品定位与核心原则

### 1.1 角色定位：独立多仓控制面 + 富 Diff 专家
- **不与 VS Code 原生 Source Control（SCM）抢地盘**：保留原生 SCM 正常运作；Grove 专注解决 VS Code 原生缺失的四大工程痛点：
  1. **20+ 关联仓库与并发 AI Agent Worktree 编队管理**（事件驱动零轮询、健康体检、安全清理）。
  2. **纯 Go 富媒体与语义 Diff**（XLSX/CSV/Mova 四行表与组合主键表格 Diff、PNG/SVG 棋盘格/Onion-Skin/懒计算像素热图 Diff、Tree-sitter AST 移动块与排版/注释降噪、JSON/YAML/TOML 键路径 Diff、LFS 指针操作卡）。
  3. **Fork 级提交图与完整 Git 工作流**（8 色提交图、区间 Compare `A ↔ B`、斜杠分支折叠树、拖拽 Merge/Rebase、**Git Flow 全生命周期**、Stash 预览、Git LFS）。
  4. **开箱即用的工具链与凭证体验**（复用 `~/.config/grove/config.toml`、Bundled/System/Custom Git 切换、OS Keychain HTTPS 凭证、SSH Key 管理与零额外二进制交互式 AskPass）。

### 1.2 三条不可违背的设计铁律
1. **单一归属原则（Single Source of Place）**：每个功能模块在界面中只存在**唯一固定位置**——绝不出现同一份 Worktree/仓库列表在全宽时位于 Tab、分屏时瞬移到侧栏的割裂体验，也绝不出现两层并排侧栏互相挤压。
2. **宿主外壳 × Grove 精密画布**：导航树、QuickPick、AskPass 密码框、批量进度通知、危险确认框、状态栏全部走 VS Code 原生 API；高密度工作台与富 Diff 画布用 Webview 承载，底色/边框/字体 100% 映射 VS Code 主题变量，视觉气质以 Grove **Quiet Precision** 精密仪器语法呈现。
3. **代码 Diff 原生优先，富媒体直达 Grove**：普通代码变更默认走 `vscode.diff`（完整保留 LSP 跳转、断点、行内编辑与 AI 行内对话），标题栏提供一键切换 **Grove Semantic AST Lens**；`.xlsx`/`.csv`/`.tsv`/`.png`/`.jpg`/`.webp`/`.svg` 与 Commit Graph 直接进入 Grove 专属画布。

---

## 2. 空间架构：Plan C「1 + 2」无缝三栏

Plan C 将 VS Code 原生 Primary Sidebar 直接作为 Grove 经典三栏布局的 **第 1 栏**，主编辑区单例 `Grove Workbench` Tab 固定承载 **第 2 栏 + 第 3 栏**。从左到右与现桌面 GUI / TUI 保持 `Workspace → Repo → Main Stage` 100% 同构秩序，且无任何重复列表或瞬移。

```text
┌────┬──────────────────────┬───────────────────────────────────────────────────────────────┐
│Act │ Col 1 · VS Code 原生 │ Main Editor Area · Grove Workbench Tab (WebviewPanel)         │
│Bar │ Primary Sidebar      ├───────────────────────────────────────────────────────────────┤
│    │ (100% 整列高度独占)   │ 36px 统一顶栏：[折Col2] Fetch Pull▾ Push Stash | 状态胶囊 ⌘K | 7图标 │
│ 📁 │                      ├───────────────────────┬───────────────────────────────────────┤
│ 🔀 │ WORKSPACES &         │ Col 2 · Repo Navigator│ Col 3 · Main Stage                    │
│[🌲]│ WORKTREES (24)       │ [repo]  [LFS] [Flow▾] │                                       │
│    │ [All|Dirty|WT|Health]│ ───────────────────── │  • Local Changes (Unstaged/Staged +   │
│    │ ▾ pineapple/         │ • Local Changes (3)   │    50/72 Composer + 实时 Diff Lens)   │
│    │   ● grove       main │ • All Commits         │  • All Commits (8 色提交图 + 底部详情 │
│    │     ↳ mooneye   [WT] │ • Compare A↔B         │    抽屉 + 直跳源码行)                 │
│    │   ● game-config  dev │ [Filter refs…]        │  • Compare A↔B (区间文件与 Diff)      │
│    │ ▸ miwu/              │ ▾ Branches            │  • Stash Preview                      │
│    │ ▸ common/            │   ▾ feature/          │  • 非阻塞冲突横幅 (Open Merge Editor) │
│    │                      │     ● mooneye  HEAD   │                                       │
│    │                      │ ▸ Remotes / Tags /    │                                       │
│    │                      │   Stashes             │                                       │
├────┴──────────────────────┴───────────────────────┴───────────────────────────────────────┤
│ Status Bar: 🌲 grove (feature/mooneye) ↓0 ↑1 · Follow: Active Editor · Git 2.56.1 Bundled │
└───────────────────────────────────────────────────────────────────────────────────────────┘
```

### 2.1 Col 1：VS Code 原生 Primary Sidebar（唯一归属：`Workspaces & Worktrees`）
- **API**：原生 `TreeView`（零 Webview 内存开销、秒开、切回写代码时依然常驻）。
- **View Title Actions**：
  - `Switch Host Scope`（`grove.selectHostScope`，多主机时切换 `All Hosts` 或聚焦单台主机）
  - `Toggle Sort (Group / Activity)`（`grove.toggleRepoSort`，持久化 `[ui].repo_sort`）
  - `Filter`（`All` / `Dirty` / `WT` / `Health` 切换）
  - `Follow Active Editor` 开关（默认开启：切换任意代码 Tab 自动高亮所属 repo/worktree 并同步状态栏；点击锁定后固定焦点仓）
  - `Fetch All` / `Pull All FF`（按当前 Host Scope 并排除隐藏项，走 `vscode.window.withProgress` 可取消进度通知，失败项汇总为可点击直跳列表）
  - `Open Grove Workbench`（一键聚焦/打开主 Tab）
- **单行态势信息与减噪分区**：顶部渲染当前 Host Scope 内的 **Pinned** 置顶区（支持 `Pin / Unpin Repository`），仓库行弱化展示分支名与状态徽章并收敛展示 Linked Worktrees，底部提供可折叠 **`Hidden (N)`** 抽屉（支持 `Hide Repository` / `Hide Group` 与一键 `Unhide`）。
- **行内与右键动作**：点击仓库同步主 Tab 上下文；Worktree 行内支持 **Open in New Window**（`vscode.openFolder(..., { forceNewWindow: true })`）、**Create Worktree**、**Safe Remove**（脏 Worktree 强制弹原生模态确认，禁止删主仓）；配置远端主机时树自动升维为 `Host → Group → Repo → Worktree`，提供主机级 `Refresh Host`、`Fetch All on Host`、`Reconnect / Disconnect`、`Upgrade Remote Grove…`、`Remove Remote Host` 与 `Copy Remote Path`，并在 Webview 内集成统一双标签控制设置 **`ControlSettingsPanel`**（`Hosts & Sharing` | `Git & Auth`，支持 Peer 与 SSH 多目录远端根路径原样编辑）。
- **收起侧栏时的无缝兜底**：当用户按 `⌘B` 隐藏 VS Code 侧栏（或单仓专注模式）时，主 Tab 顶栏中央的状态胶囊（`grove / feature/mooneye · ⌘K`）仍可通过原生 `QuickPick` 秒切仓库与 Worktree。

### 2.2 主编辑区：Grove Workbench（单例 `WebviewPanel`，可拆屏/固定）
1. **36px 统一顶栏（对齐 `cmd/grove-gui/views/toolbar.go`）**
   - **Uplink Blue 远端上下文护栏**：当当前工作台聚焦远端主机仓库（`hostId && hostId !== 'local'`）时，顶栏附加 `.is-remote-host` 样式绘制全宽 **`2px` `--g-host-remote` 顶部护栏线**（`box-shadow: inset 0 2px 0 var(--g-host-remote)`），状态胶囊切换 `--g-host-remote-border` 边框并在仓库名前嵌入蓝色远端主机胶囊（OS 图标 + 主机名）。
   - **左区**：`Toggle Repo Navigator (Col 2)` 按钮（左右分屏写代码时一键折叠 Col 2 释放主舞台宽度，绝不触碰外部 VS Code 侧栏）| 分隔线 | `Fetch`、`Pull ▾`（支持 Rebase/FF/Merge 策略选择）、`Push`（带 `↑N` 计数）、`Stash`。
   - **中区**：凹陷式 **状态胶囊**（`Grove Logo · [remote host] · repo / branch · ↑↓ · ⌘K`），点击唤起跨仓/分支/Worktree `QuickPick`；后台刷新或健康告警时原地展示轻量指示。
   - **右区**：Fork 式 **7 图标 Diff 工具栏**（上下文位于 Diff 视图时激活）+ `···` 菜单（仓库 Health 体检、统一控制设置 `Hosts & Sharing` | `Git & Auth`）。
2. **Col 2 · Repo Navigator（默认 `224px`，宽 `180–340px` 可拖，分屏自动/手动折叠）**
   - **子顶栏（32px）**：`[remote host 蓝色徽章]`（仅远端主机态展示，`max-width: 108px` 自动截断）+ `[repo name]` + `[LFS (N)]`（LFS 启用时出现）+ **`[Flow ▾]`**（Git Flow 主入口，详见 §3）。
   - **模式导航**：`Local Changes (N)`、`All Commits`、`Compare A↔B`（当通过 `⇧/⌘+Click` 选中双提交时高亮）。**自适应落点**：打开或切换仓库时，若有未提交改动默认进入 `Local Changes`，工作区干净则自动进入 `All Commits`。
   - **Ref 树**：`Filter refs…` 即时过滤 + 斜杠分隔折叠分支目录树（`feature/`、`release/`、`hotfix/`）+ `Remotes`、`Tags`、`Stashes`。支持分支双击检出（脏工作区弹出 `Stash & Switch` / `Jump to Worktree`）、分支拖拽至目标分支触发锚定式 **Merge / Rebase Popover**、右键含删除本地分支时可选同步删同名远端分支。
3. **Col 3 · Main Stage**
   - **`Local Changes` 态**：左窄（`230px`）上下分栏 `Unstaged` / `Staged`（支持平铺/目录树切换、目录级 Stage/Unstage/Discard）+ 底部轻量 **Commit Composer**（单行摘要带 `50/72` 实时字符表盘、可展开正文、`Amend` 勾选自动回填上次提交信息、`Commit ⌘↩`）；右侧为实时 Diff 透镜（支持右上角 `Open in VS Code Diff` 或 `Pop Out Tab`）。
   - **`All Commits` 态**：上 52% 提交图（SHA/消息检索、`Date | Topo`、自动过滤 `refs/orca/*` 等隐藏 Agent refs、8 色低饱和矢量泳道、200 条分页懒加载、`⇧/⌘+Click` 进入区间 Compare）+ 下 48% 提交详情抽屉（变更文件树 + `Open Working Copy` 直跳编辑器行号 + `Cherry-Pick` + `Create Worktree Here`）。
   - **非阻塞冲突横幅（32px）**：检测到 Rebase / Merge / Cherry-pick / Git Flow Finish 冲突时在顶栏下方滑出琥珀色横幅，提供 **`Open Merge Editor`**（直接调用 VS Code 原生三栏合并编辑器）、`Continue`、`Abort`。

---

## 3. Git Flow 全生命周期设计

完全复用纯 Go 核心 [internal/core/gitflow/service.go](internal/core/gitflow/service.go)（`Detect` / `MatchBranch` / `Init` / `Start` / `Finish`）与 [internal/app/branch_ops.go](internal/app/branch_ops.go)（`ValidateGitFlowInit`），且保留与 GUI（[repo_explorer.go](cmd/grove-gui/views/repo_explorer.go#L241-L270) / [gitflow_modal.go](cmd/grove-gui/views/gitflow_modal.go)）一致的入口心智。

### 3.1 四大触发入口
1. **Col 2 子顶栏 `Flow ▾` 按钮（主入口）**：
   - 未初始化：中性态 `Flow ▾` → 菜单仅展示 `Initialize Git Flow…`。
   - 已初始化但不在 Flow 分支：中性态 `Flow ▾` → `Start Feature…`、`Start Release…`、`Start Hotfix…` | 分隔线 | `Configure Git Flow…`。
   - **当前检出匹配 Flow 分支**（由 `MatchBranch` 判定，如 `feature/mooneye`、`release/0.5.0`、`hotfix/auth-fix`）：`Flow ▾` **松青色高亮**，菜单首位固定置顶 **`Finish Feature 'mooneye'…`**（或 `Release` / `Hotfix`），其下再列 Start 与 Configure。
2. **Col 2 分支右键菜单**：对任意匹配 `feature/*`、`release/*`、`hotfix/*` 的本地分支右键，直接提供 `Finish <Kind> '<name>'…`。
3. **`⌘K` VS Code QuickPick 命令族**：`Grove: Git Flow — Start Feature / Release / Hotfix`、`Finish Current Branch`、`Initialize / Configure Git Flow`。
4. **顶部状态胶囊与状态栏**：当处于活跃 Flow 分支时，分支前缀以对应语义色调柔和标识（Feature 松青 / Release 琥珀 / Hotfix 绯红），不增加额外噪声文字。

### 3.2 交互流程与防错护栏

| 操作 | 触发 UI 载体 | 校验与实时预览 | 后端调用 |
| :--- | :--- | :--- | :--- |
| **Initialize / Configure** | Workbench 内轻量配置弹层（两列 6 字段，对齐 `gitflow_modal.go`） | 自动探测 `main` vs `master` 预填；经 `app.ValidateGitFlowInit` 拦截空值及 `production == develop`；明确提示写入 `.git/config` 标准 `gitflow.*` | `gitflow.init` → `gitflow.Service.Init` |
| **Start Feature / Release / Hotfix** | VS Code 原生 `showInputBox`（标题含 `from <base>` 与实时前缀预览 `feature/<name>`）或 Workbench 内联确认卡 | 脏工作区前置拦截（`ErrDirtyWorkingTree`），一步提供 `Stash Changes & Start` 或取消；校验合法分支名 | `gitflow.start` → `gitflow.Service.Start` |
| **Finish Feature / Release / Hotfix** | 紧凑确认面板（展示合并流向：`feature/x → develop`；`release/v → main + develop + tag`；`hotfix/x → main + develop + tag`） | 暴露 `FinishOptions`：`Delete branch`（默认勾选）、Release/Hotfix 可选 `No tag` 与 `Tag message` 输入；若合并发生冲突，保留现场并自动激活顶部 Conflict Banner（`Open Merge Editor` / `Continue` / `Abort`） | `gitflow.finish` → `gitflow.Service.Finish` |

---

## 4. 四大 Diff 透镜与渐进渲染规范

| 介质类型 | 默认路由 | 透镜工具条控件 | 核心体验细节 |
| :--- | :--- | :--- | :--- |
| **表格**（`.xlsx` / `.csv` / `.tsv`） | 自动打开 Grove Table Lens（支持独立 `CustomReadonlyEditor` 页签） | `Sheet` · `Format (Auto / Mova 4-Row / Standard / Vertical / Headerless)` · `Key (PK / 组合主键 / Row)` · `Changed Only` · `Table \| Raw` | 删除线旧值 + 加粗新值；位移行标 `↕ #old→#new`；点击任意改动行底部滑出 **Cell Inspector**（展示 Mova scope/字段注释与一键复制新/旧值）；复用 [table_view.go](internal/app/table_view.go) |
| **图片**（`.png` / `.jpg` / `.webp` / `.gif` / `.bmp` / `.svg`） | 自动打开 Grove Image Lens | `Side-by-Side` · `Onion Skin` · `Pixel Diff (Lazy)` · `Fit \| 100% \| 200%` | 棋盘格透明底 + 1px 中性内描边；Onion Skin 支持滑块与 `←/→` 微调；Pixel Diff 仅在用户点击时懒算 `diff.ComputePixelDiff` 并展示差异像素占比 `%` 与尺寸/体积变化 |
| **代码**（18 种 MIT Tree-sitter + Chroma 兜底） | **默认 `vscode.diff`**（原生可编辑 + LSP）；标题栏一键切 **Grove Semantic AST Lens** | `VS Code Native` ↔ `Grove Semantic AST` · `Hide Fmt` · `Hide Cmt` · Fork 7 图标 Diff 栏 | 词级高亮保留语法前景色；Moved Block 折叠提示 + 内联 **`Compare with original`** 原行号对照卡；未变区可点击 `+20 / Expand all`；右侧 `10px` 概览 Minimap 可拖拽定位；复用 [diff_layout.go](internal/app/diff_layout.go) |
| **结构配置 & LFS** | JSON/YAML/TOML：原生 Diff + 顶部 `Text \| Semantic` 切换；LFS 指针：直接渲染指针卡 | `Text \| Semantic Key-Path`；LFS：`Pull Object` / `Lock` / `Unlock` | 忽略键序/缩进直接输出规范路径 delta（`ui.font_size: 12 → 15`）；未拉取 LFS 指针显示 OID、体积、锁定人与一键操作 |

**两阶段渐进渲染（零主线程卡顿）**：大代码文件（`>= 64 KiB` / `>= 500` 行）、2K 大图、重型 XLSX 打开时立即输出 Phase 1 骨架或原始文本，顶栏细线指示后台解析进度，Phase 2 完成后原地替换高亮/AST/表格数据且**严禁重置滚动位置**；快速切文件立即 `ctx` 取消旧 RPC 请求。

---

## 5. 视觉、图标与宿主 Token 桥接规范

### 5.1 图标体系（100% 复用现有资产，禁止另造一套）
1. **插件市场图标（`package.json#icon`）**：直接由 [assets/icon/Grove.svg](assets/icon/Grove.svg)（双松树 + 右上琥珀太阳 + 底部地平胶囊）导出 `256×256` PNG。
2. **Activity Bar 图标（`viewsContainers`）**：从 [assets/icon/Grove.svg](assets/icon/Grove.svg) 提取单色 `currentColor` 模板 SVG（去方圆背景，保留双松树 + 太阳 + 地平胶囊轮廓，满足 VS Code 模板规范）。
3. **Webview 内所有功能图标**：直接提取并复用 [cmd/grove-gui/views/icons.go](cmd/grove-gui/views/icons.go#L48-L160) 的 `1.25px` 线性矢量 SVG Path（`icFetch`、`icPull`、`icPush`、`icStash`、`vecLocalChanges`、`vecAllCommits`、`branchIconSVG`、`vecMerge`、`vecRebase` 及全部 7 个 Diff 工具栏图标 `vecIgnoreWhitespace` / `vecInvisibles` / `vecWordWrap` / `vecContextLess` / `vecContextMore` / `vecContextFull` / `vecSideBySide`）。
4. **VS Code 原生 TreeView / StatusBar**：遵循宿主规范使用 Codicons（`ThemeIcon`）或配套单色 SVG，严禁使用 Emoji 或 Unicode 符号充当图标。

### 5.2 VS Code 宿主 CSS Token 桥接
Webview 严禁硬编码独立深色/浅色背景；全部中性表面、边框、文字、滚动条与选中态映射宿主变量，仅品牌焦点与提交图泳道按 `body.vscode-dark` / `body.vscode-light` 校准对比度（正文 ≥ `4.5:1`，图标/大字 ≥ `3:1`）：

| 语义角色 | Webview 变量 | 宿主映射 / 校准值 |
| :--- | :--- | :--- |
| 主画布 / 面板 / 顶栏 | `--g-bg-canvas` / `--g-bg-panel` | `var(--vscode-editor-background)` / `var(--vscode-sideBar-background)` |
| 凹陷输入 / 抬升控件 | `--g-bg-input` / `--g-bg-elevated` | `var(--vscode-input-background)` / `var(--vscode-editorWidget-background)` |
| 极细分隔线 | `--g-border` | `var(--vscode-panel-border)`（辅以 `rgba` 弱化，禁粗框） |
| 4 级文本明度 | `--g-fg-1..4` | `editor-foreground` / `descriptionForeground` / `disabledForeground` |
| Grove 松青焦点 | `--g-pine` / `--g-pine-soft` | Dark `#14B8A6` (`14%`) · Light `#0D9488` (`11%`) |
| Uplink Blue 远端护栏 | `--g-host-remote` / `--g-host-remote-soft` / `--g-host-remote-border` | Dark `#60A5FA` (`13%` / `36%`) · Light `#1D4ED8` (`10%` / `30%`)；高对比度自动衔接 `--vscode-contrastActiveBorder` |
| 8 组矿物泳道色 | `--g-lane-0..7` | 直接同步 [cmd/grove-gui/theme/theme.go](cmd/grove-gui/theme/theme.go#L286-L295) |
| 增删改位移语义 | `--g-add` / `--g-del` / `--g-mod` / `--g-move` | 同步 `theme.go` 深浅色校准值（含词级高亮底色） |

### 5.3 排版、密度与动效纪律
- **字体**：UI 继承 `var(--vscode-font-family)`（`12px` 基准，靠 `400 / 500 / 600` 字重与明度分层）；代码、SHA、表格、计数强制 `var(--vscode-editor-font-family)` + `font-variant-numeric: tabular-nums`。
- **空间网格**：`4px` 基准格；列表行高 `24px`，顶栏 `36px`，子栏/透镜条 `32px`，圆角 `4px / 6px / 8px`（遵循同心圆角 `outer = inner + padding`）。
- **动效**：高频操作（切文件、切模式、Stage/Unstage、`⌘K`）**0ms 瞬切**；抽屉/横幅/Popover 使用 `150–200ms cubic-bezier(0.23, 1, 0.32, 1)` 仅动画 `transform`/`opacity`；按钮 `:active` `scale(0.97)`；严格遵循 `prefers-reduced-motion`。
- **减法边界与统一双标签控制设置（`ControlSettingsPanel.tsx`）**：不重做桌面端的 Appearance 主题页、Shortcuts 快捷键录制页、Onboarding 独立窗口与外部 Editor 发现页——分别交由 VS Code 原生主题、Keybindings、侧栏空态引导与当前 IDE 自身接管；将远端与认证收敛为一个统一双标签控制设置面板 **`ControlSettingsPanel`**（`Hosts & Sharing` | `Git & Auth`），采用单一外框 `.g-settings-surface` + 齐平细线行 `.g-settings-row`（严禁卡片套卡片）与渐进式披露：
  - **`Hosts & Sharing`（`RemoteSettingsView.tsx`）**：优先置顶 **`Remote computers`**（含内联 Add/Edit Peer & SSH 抽屉与齐平主机列表），将 **`Share this computer`** 置于下方且关闭态折叠为单行（开启后经 `.g-disclosure-btn` 按需展开 `Network & port` 与 `Paired devices`）。
  - **`Git & Auth`（`AuthSettingsView.tsx`）**：顶部静默说明本机作用域（`Applies to Git commands on this computer.`）；`Custom Git path` 仅在选中 `Custom` 时显示；`HTTPS credentials`（`Manage credentials`）、`Generate Ed25519 key` 与 `Test SSH connection` 均采用按需展开抽屉 `.g-settings-drawer` 与齐平 `~/.ssh` 密钥列表。

---

## 6. 边界状态与安全护栏

| 状态/场景 | 呈现与交互策略 | 安全/可靠性保障 |
| :--- | :--- | :--- |
| **首次安装（无 `roots`）** | Col 1 侧栏显示轻量引导空态：`Add Current Workspace Folder` 或 `Import ~/.config/grove/config.toml` | 不硬编码扫描目录，不弹全屏阻断窗 |
| **干净仓库** | 切换仓时自动落 `All Commits`；手动点 `Local Changes` 展示平静空态与 `Inspect Commit Graph` 按钮 | 零无效空表单 |
| **凭证提示（HTTPS / SSH）** | Sidecar 触发 `askpass.prompt` → 扩展宿主拉起 `vscode.window.showInputBox({ password: true, ignoreFocusOut: true })` | 复用 [askpass.go](internal/core/gitexec/askpass.go) 零明文落盘/不进日志/后台扫描静默抑制 |
| **危险操作** | Discard、强制删脏 Worktree、同步删远端分支走 `showWarningMessage({ modal: true })` | 复用后端硬编码保护（禁删主工作树、禁清 `refs/heads/*` / `refs/orca/*` 等受保护 refs） |
| **Sidecar 崩溃或断连** | Status Bar 切琥珀色 `Grove: Reconnecting…` | 指数退避自动重启 `grove serve --stdio` 并重连 Watcher 订阅，支持命令手动重启 |
| **权限/解析上限** | 图片 `>16 MiB`、XLSX Zip Bomb、AST 超 `500 KiB / 10k 行 / 250ms` 自动熔断降级原始文本并展示内联说明条 | 完整继承 [DESIGN.md](DESIGN.md) §8 安全护栏 |

---

## 7. 技术架构：Sidecar RPC 与插件工程布局

### 7.1 架构守卫（保持 `internal/arch_test.go` 全部红线）
- `internal/core/*` 与 `internal/app/*` **严禁**引入任何 VS Code 或前端协议依赖。
- 仅新增极薄通信入口 **`cmd/grove/serve.go`**（`grove serve --stdio`），通过 `stdin/stdout` 承载 **JSON-RPC 2.0（Content-Length 帧头，同 LSP）**，零端口占用、随 VS Code 进程退出自动清理子进程与 `cat-file --batch` 连接池。

### 7.2 核心 JSON-RPC 2.0 方法契约（初版边界）

| 命名空间 | Request（Extension → Sidecar） | Notification（Sidecar → Extension） | 对应后端模块 |
| :--- | :--- | :--- | :--- |
| `workspace.*` | `scan`, `refreshRepo`（含 `fetch`）, `addRoot`, `batchFetch`（支持 `hostScope`）, `batchPullFF`（支持 `hostScope`）, `cancelBatch`, `setRepoSort`, `togglePinRepo`, `hideRepo`, `hideDir`, `unhideEntry` | `workspace.discovered`, `workspace.repoUpdated`, `watcher.repoChanged`, `batch.progress` | [runtime.go](internal/app/runtime.go), [watcher_coord.go](internal/app/watcher_coord.go), [workspace_filter.go](internal/app/workspace_filter.go) |
| `repo.*` | `loadSnapshot`（含 `forceRefresh`/`includeTags`）, `loadTags`, `scanOperations` | — | [loader.go](internal/app/loader.go), [cache.go](internal/app/cache.go) |
| `diff.*` | `listChanges`, `getFile`（含 `fullFile`/`status`/`oldPath`）, `computePixel`, `getCommitFiles`, `getRangeFiles`, `getContent`, `stage`, `unstage`, `stageHunk`, `discardHunk`, `discardFiles`, `commit`, `push`, `buildMRURL` | `diff.preview`（Phase 1 两阶段渐进推送） | `internal/core/diff`, [diff_layout.go](internal/app/diff_layout.go), [table_view.go](internal/app/table_view.go) |
| `history.*` | `listCommits`, `searchCommits` | — | `internal/core/history` |
| `branch.*` | `checkout`, `stashAndSwitch`, `create`, `rename`, `delete`, `merge`, `rebase`, `fastForward`, `pull`, `continueOp`, `abortOp`, `cherryPick`, `tagCreate`, `tagDelete`, `tagPush` | — | [checkout.go](internal/app/checkout.go), [branch_ops.go](internal/app/branch_ops.go), `internal/core/branch` |
| `worktree.*` | `list`, `create`, `safeRemove` | — | `internal/core/worktree` |
| `gitflow.*` | `detect`, `init`, `start`, `finish` | — | `internal/core/gitflow`, [branch_ops.go](internal/app/branch_ops.go) |
| `stash.*` / `lfs.*` / `health.*` | `stash.{list,create,apply,pop,drop,files}`, `lfs.{status,files,locks,lock,unlock,pull,track,untrack,prune}`, `health.{inspect,apply}` | — | `internal/core/{stash,lfs,health}`, [lfs.go](internal/app/lfs.go) |
| `auth.*` / `config.*` | `config.{get,save}`, `auth.{toolchainStatus,identityGet,identitySet,credentialsList,credentialsStore,credentialsDelete,sshKeysList,sshKeyGenerate,sshKeyTest}` | `askpass.prompt`（双向 JSON-RPC 请求） | `internal/core/auth`, [config_store.go](internal/app/config_store.go), [askpass.go](internal/core/gitexec/askpass.go) |
| `remote.*` | `listHosts`, `refreshHost`, `fetchHost`, `reconnectHost`, `disconnectHost`, `upgradeHost`, `pairPeer`, `probeSSH`, `saveHost`, `removeHost`, `toggleHost`, `serverStatus`, `rescanInterfaces`, `toggleServer`, `saveServer`, `generatePairingInvite`, `cancelPairingInvite`, `revokeClient` | 主机状态与远端仓库流式变更通知 | `internal/remote/runtime` |

### 7.3 仓库目录规划与分发策略
```text
grove/
├── cmd/grove/
│   ├── serve.go                 # `grove serve --stdio` JSON-RPC 2.0 传输、取消、AskPass 双向桥接与缓存协调
│   ├── serve_handlers.go        # 全命名空间方法分发、非全文件载荷裁剪、16 槽热缓存与写操作精确失效
│   └── serve_test.go            # -race 单元与真实临时仓集成测试
├── scripts/
│   ├── package-vscode.sh        # 多平台 VSIX 打包脚本（内置 bin/<platform>-<arch>/grove[.exe]）
│   └── publish-vscode.sh        # VSIX 校验与 GitHub Actions OIDC Trusted Publishing 发布脚本
├── .github/workflows/
│   └── publish-vscode.yml       # tag / 手动触发：测试、打包 4 平台 VSIX 并并行发布至 Marketplace & Open VSX
└── extensions/vscode/
    ├── package.json             # Extension 清单（sunneeyang.grove-git）、contributes (Activity Bar/TreeView/Commands/Keybindings/CustomEditors/Settings)
    ├── media/                   # Grove.svg 导出图标 (grove-icon.png) + Activity Bar 单色模板 SVG (grove-activity.svg)
    ├── shared/protocol.ts       # 前后端共享 JSON-RPC 与 Host↔Webview 消息契约
    ├── src/
    │   ├── extension.ts         # 激活入口、Follow Active Editor（80ms 防抖）、Status Bar、QuickPick、AskPass 桥接、写后回刷
    │   ├── sidecar.ts           # grove serve 子进程管理、O(1) 分块帧解析器、断线自愈与流式事件分发
    │   ├── fleetTree.ts         # Col 1 原生多主机 Workspaces & Worktrees TreeView
    │   ├── contentProvider.ts   # `grove-git://` 虚拟文档（驱动原生 vscode.diff）
    │   ├── customEditors.ts     # 独立 Table / Image / Semantic Diff 页签注册
    │   ├── gitFlowCommands.ts   # 原生 QuickPick/InputBox Git Flow 命令族
    │   └── workbenchPanel.ts    # 单例 Plan C 主工作台 (Col 2 + Col 3)、打开并行预取、图片 URI 改写与写操作通知钩子
    ├── test/                    # Vitest 单元测试 + 真实 `bin/grove serve --stdio` 端到端套件 (`e2e_sidecar.test.ts`)
    └── webview/                 # React 19 + TypeScript + Vite 单 bundle（@tanstack/react-virtual + 原生 CSS 变量）
        ├── src/tokens.css       # --vscode-* → --g-* 宿主融合桥接与 Quiet Precision 样式
        ├── src/icons/           # GroveIcons.tsx（内联对齐 cmd/grove-gui/views/icons.go 的 1.25px 线性图标）
        ├── src/store/           # 细粒度 `useSyncExternalStore` 切片（含 `snapshotRevision` 实时驱动提交图同步）
        ├── src/components/      # TopToolbar / RepoNavigator (含 Flow▾) / ChangesStage / CommitGraphStage / CompareStage / GitFlowDialog / HealthDialog / ControlSettingsPanel / AuthSettingsView / RemoteSettingsView
        └── src/lenses/          # TableLens (Mova + Inspector) / ImageLens (Onion + Pixel) / SemanticAstLens / LfsPointerCard
```

### 7.4 Webview 前端技术栈与已落地的全链路性能护栏
- **定案技术栈**：**React 19 + TypeScript + Vite（单 bundle 输出）+ 原生 CSS Variables（100% 映射 `--vscode-*`，零重型 UI/CSS 框架）+ `@tanstack/react-virtual`**。
- **全链路性能与同步机制（已实现并实测）**：
  1. **非全文件 Diff 载荷裁剪 + 图片零 Base64**：仅在 `fullFile: true` 时下发 `Raw/OldLines/NewLines/OldTokens/NewTokens`，单文件高亮 Diff 体积从 `2.76 MB` 降至 `104 KB`（**-96.2%**）；图片全部写入临时目录经 `webview.asWebviewUri` 直读。
  2. **O(1) 分块帧解析器**：`ContentLengthFramer` 以 chunk 队列替代逐块 `Buffer.concat`，彻底消除大帧 O(N²) 内存拷贝。
  3. **Sidecar 三级热缓存 + 写操作强失效**：复用 `internal/app` 16 槽 `WorktreeCache`、`DiffCache`、`CommitFilesCache` 与后台前 3 改动文件预取；任何写操作（`diff.push` / `commit` / `stage` / `branch.*` / `gitflow.*` / `worktree.*` / `stash.*` / `lfs.*`）与 Watcher 事件立即清空受影响缓存，且扩展宿主即时回刷 Col 1 树与状态栏 `↓↑`。
  4. **无瀑布流 + SWR 静默刷新 + 两阶段渐进 Diff**：`openWorkbench()` 并行预取 `initialSnapshot`；`CommitGraphStage` 直接跟随 `snapshot.Commits` / `snapshotRevision` 同步（彻底解决 Push 后历史不刷新）；大文件先发 `diff.preview` Phase 1 秒出原文，Phase 2 原地增强且不重置滚动位置；同仓切换与 Watcher 刷新零白屏。
  5. **流式首屏编队树**：`workspace.scan` 先推 `workspace.discovered` 秒出仓库骨架（26 仓 **`0.5 ms`**），再经 `workspace.repoUpdated` 逐仓流式回填。

**分发与 Bundled Git 协同**：
- 通过 `make vscode-vsix`（`scripts/package-vscode.sh`）产出 4 个平台专属 VSIX（`darwin-arm64` / `darwin-x64` / `win32-x64` / `win32-arm64`，约 `10 MB`），内置对应平台的 `grove` 可执行文件；由 `.github/workflows/publish-vscode.yml` 经 GitHub Actions OIDC Trusted Publishing（零长期 PAT）并行发布至 **VS Code Marketplace** 与 **Open VSX**（扩展 ID `sunneeyang.grove-git`）；自动探测系统 Git 或已安装的 `Grove.app` 内置 Git，与桌面端共享 `~/.config/grove/config.toml`。

---

## 8. 交付状态与实测基线

| 里程碑 / 指标 | 状态 | 实测结果 |
| :--- | :--- | :--- |
| **全链路功能、多主机远端与 OIDC 发布** | 已完成 | `cmd/grove/serve*.go` + `extensions/vscode`（Col 1 多主机树、Plan C 主工作台、Remote Settings、Git Flow、4 大 Diff 透镜、Git & Auth、OIDC Trusted Publishing CI）全量落地，4 平台 VSIX 均通过校验并发布为 `sunneeyang.grove-git` |
| **自动化验证** | 全绿 | `go test -race ./...`（含 `arch_test`）、`make vscode-test`（Host + 真实 Sidecar E2E `39/39`，Webview `20/20`） |
| **性能基线（26 仓实测）** | 已达标 | Col 1 侧栏首屏 `0.5 ms`（原 `241.3 ms`，**480×**）；热切仓 `0.6 ms`（原 `22.0 ms`，**36×**）；单文件 Diff 体积 `104 KB`（原 `2.76 MB`，**-96.2%**）；热切文件 `0.6 ms`（原 `80.0 ms`，**133×**） |
