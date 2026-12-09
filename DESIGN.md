# Grove — 多仓库 Git 控制面需求与架构设计文档

> **文档用途**：面向 AI Coding Agents（如 Orca 多 Agent 编排）与人类开发者的单一真相源（Single Source of Truth）。本版本已同步至当前主干（`v0.2.0+`）实际交付状态，覆盖 macOS 原生 GUI（V18–V27）、同品质终端驾驶舱 TUI/CLI（V24+）以及 Core/Diff/GUI/TUI 全链路性能架构升级；所有模块边界、Go 接口契约、纯 Go 富媒体/语义 Diff 架构、性能基线与安全护栏均与当前代码严格一致。

## 1. 背景、定位与范围边界

### 1.1 问题背景
在 AI Agent 承担大部分代码编写的工作流下，开发者的真实工程形态已演变为：
- **多仓库并发**：本地工作目录下同时存在 20+ 个关联仓库（按业务域分组，如 `pineapple/`、`miwu/`、`common/` 等）。
- **大仓与重资产并存**：存在数万文件级客户端仓（~80k files / 8GB `.git`）、重型美术图片与配置表（`.xlsx`/`.csv`/Mova 四行表与竖表），以及十余 GB 的 LFS 仓（~17GB `.git`）。
- **高频 Worktree 并发**：Orca 等 Agent 编排器会持续创建和切换大量 Git Worktree 与临时分支，并产生隐藏内部 refs。

传统 Git GUI（Fork、Tower、GitKraken 等）面向单仓、常驻轮询、纯文本差异而设计，在此场景下容易出现后台轮询卡顿、标签页切换繁琐、Worktree 堆积失控、隐藏 Agent refs 污染提交图与锁死 GC，以及图片/配置表只能看到 `Binary files differ` 等痛点。

### 1.2 产品定位
**Grove** 是一款**纯 Go、零 WebView、零 cgo、零后台轮询、逻辑与展示彻底分离**的多仓库 Git & Worktree 控制面，通过**一套纯 Go 核心引擎**同时交付：
1. **原生 macOS 桌面 GUI**（`cmd/grove-gui` / `dist/Grove.app`）：基于 MyGo Native UI（`github.com/egoist/mygo v1.0.0-beta.4`），macOS Metal GPU 直绘，零 HTML/JS/WebView，零 cgo。
2. **终端三栏驾驶舱 TUI + CLI**（`cmd/grove`）：基于 Go `Bubble Tea` + `Lipgloss`，与 GUI 共享核心引擎、配置文件、高亮/语义 Diff 管线与 `kqueue` 监听，提供 Quiet Precision 色板、命令面板（`Ctrl+K`/`:`）、全量鼠标交互、终端内设置与首次引导，以及完整的词级/AST/表格/图片 Diff。

### 1.3 目标与非目标（V24 边界）

| 范围 | 内容 |
| :--- | :--- |
| **核心能力（已完整实现）** | 1. 20+ 仓库分组总览、拖拽排序、`kqueue` 事件驱动刷新与零空闲轮询（GUI + TUI 双端）<br>2. Worktree 一等公民管理（全生命周期创建、切换、热缓存与安全清理）<br>3. Fork 级三栏 Git 工作台（8 色提交图、分支/标签/远端/Stash、Compare `A ↔ B`、Git Flow、Git LFS）<br>4. 全内置纯 Go 富媒体与语义 Diff（18 种 MIT `gotreesitter` 全文高亮 + 词级 Diff + 异步 AST 排版/注释/移动块分析 + JSON/YAML/TOML 键路径语义 Diff + GUI Metal 原生 / TUI TrueColor 半块图片 Diff + 纯 Go XLSX/CSV/Mova 竖表与组合主键表格 Diff）<br>5. 首次启动引导、终端内/桌面端设置中心、可配置外部 IDE/终端/Git GUI 自动发现、命令面板与全量鼠标交互、仓库健康度体检与安全保养<br>6. 核心逻辑 100% 独立于 UI，TUI 与 GUI 共享核心服务与配置 |
| **明确非目标** | 1. 复杂三栏交互式合并冲突编辑器（提供冲突检测横幅与 Continue/Abort，复杂冲突一键交由外部 IDE / Git GUI / `lazygit`）<br>2. 拖拽式复杂 Interactive Rebase 编辑器<br>3. 内置通用代码编辑器或 IDE 语言服务器（LSP） |

### 1.4 运行环境与构建基线
- **操作系统**：macOS（Apple Silicon `darwin/arm64` 为主，架构上保持纯 Go `CGO_ENABLED=0` 跨平台兼容）
- **工具链**：`go 1.27.4+`（满足 MyGo 要求）、系统 `git`（可选 `git-lfs`、`lazygit`）
- **零外部 Diff / 前端依赖**：无需 Node、Bun、Vite、`difft` 或 `gridiff`；单二进制自包含全部 18 种 MIT Tree-sitter 语法、图片解码与 XLSX/CSV 解析器。

## 2. 完整功能架构（PRD）

### 2.1 多仓总览、分组工作区与首次启动引导
- **首次启动引导**：无 `config.toml` 或 `roots` 为空时，先弹出 `Welcome to Grove` 引导面板，调用 macOS 原生 `NSOpenPanel`（`mygo.Dialog.Open`）选择一个或多个工作目录，保存后再启动首次扫描；不硬编码假设用户目录。
- **自动发现与分组**：按根目录一级子目录分组（顶层独立仓归入 `other`）；支持在侧栏拖拽分组标题实时调整顺序并持久化到 `[groups].order`，支持隐藏指定仓库与忽略目录（`skip_dirs`）。
- **单行定高态势行**：固定高度单行展示仓库名、分支/detached 标识、脏状态（`S`/`U`/`?`）、相对上游（`↑N ↓M`）、Worktree 计数（`Nwt`）及异常告警点（健康态保持视觉静默）。
- **事件驱动零轮询刷新**：
  - macOS 使用纯 Go `kqueue` 监听各仓库 `.git` 元数据变更（`internal/core/workspace/watcher_darwin.go`），自动忽略 `refs/orca/*` 写噪声并按仓防抖刷新。
  - 窗口重获焦点时静默同步当前仓库；写操作完成后局部刷新受影响仓库。
- **过滤与可取消批量同步**：支持 `All / Dirty / WT / Health` 过滤、模糊搜索（`⌘K`）、工作区级 `Fetch All`（`⌥⇧⌘F`）与 `Pull All FF`（`⌥⇧⌘P`），支持标题栏进度条、中途 `Stop` 取消及失败/跳过项可点击跳转的批量报告弹窗（`BatchReportModal`）。

### 2.2 Worktree 一等公民管理（面向并发 Agent 工作流）
- 仓库节点下树形展开主仓库与全部关联 Worktree，展示分支、脏状态、`Merged` / `Prunable` 徽章。
- 16 槽热缓存（`worktree_cache.go`）确保高频切换仓库/Worktree 回到已访问目标达到微秒级响应。
- 新建 Worktree 支持自定义路径模板（`worktree_template`）；安全删除默认拦截 dirty worktree（需显式二次确认强制删除），禁止删除主工作树，删除后自动 `git worktree prune`；支持 `⌫ / Del` 触发带确认框的安全删除。

### 2.3 Fork 级提交图、分支操作、Git Flow 与 Git LFS
- **All Commits（默认视图）**：范围严格限定为 `--branches --remotes --tags HEAD`（`--decorate-refs` 过滤隐藏 agent refs 如 `refs/orca/*`），支持按日期（`--date-order`）或拓扑（`--topo-order`）排序、分页懒加载（200 条/页）、8 色矢量提交图、按提交信息或完整/短 SHA 检索（`⌘F`）及双击检出。
- **Compare Mode（`A ↔ B`）**：`⇧ + Click` 或 `⌘ + Click` 任意两个提交/引用直接查看区间文件变更与 Diff。
- **分支 / 标签 / Stash 直接操作**：本地分支右键支持上游同步（Pull/FF/Rebase/Merge）、非当前分支快进（`FastForwardBranchTo`）、分支拖拽合并/变基、冲突状态横幅（Continue / Abort）、标签创建/推送/删除、独立全高 `Stash Preview`，以及全局受保护的 `⌫ / Del` 确认删除快捷键。
- **Git Flow & Git LFS**：纯 Go 封装标准 Git Flow 工作流（Init / Start / Finish Feature・Release・Hotfix）与 `git-lfs` 状态、指针卡预览、单文件 Pull、Track/Untrack、Locks 与 Prune。

### 2.4 全内置纯 Go 富媒体与语义 Diff 引擎（V22–V23）
- **两阶段异步渐进渲染（零主线程卡顿）**：
  - 所有 Git Diff、语法解析、词级 Diff、AST 结构分析、图片像素差与 XLSX 解析均在后台 goroutine 执行（带 `ctx` 取消与单调 generation 守卫，快速切文件自动取消旧任务）。
  - 大代码文件（`>= 64 KiB` 或 `>= 500` 行）先秒出原始文本 Diff，Phase 2 后台异步叠加全文 Tree-sitter 高亮、词级高亮与 AST 结构分析，且**不重置滚动位置**；大图 PNG/SVG 解码同样在后台线程完成。
- **代码高亮与行内词级 Diff**：
  - 内置 **18 种 MIT 许可 `gotreesitter` 语法**（`bash / c / c_sharp / cpp / css / go / html / javascript / json / lua / proto / python / rust / sql / toml / tsx / typescript / yaml`），基于完整前后文件做上下文高亮，其余扩展名无缝回退 `chroma/v2`（补齐 `.meta/.prefab/.scene/.asset/.shader/.hlsl/.vue/.env`）。
  - 配对增删行自动计算词级差异（`AddedWordBg` / `RemovedWordBg`），同时保留语法前景色；支持 `Unified | Side-by-Side`（`⌘D`）、`Ignore Whitespace`（`-w`）与 `↑/↓` 跳变更块。
- **AST 语义/结构化 Diff（V23，参考 LogicMargin 契约）**：
  - 保守预算与安全边界（单侧 `500 KiB` / `10,000` 行 / `250ms` 超时 / `64 MiB` 内存 / 深度 `256`，遇语法错误或 Python/YAML 缩进敏感区绝不误判）。
  - 自动检测并支持隐藏**纯排版噪声（`Fmt`）**与**纯注释变更（`Cmt`）**，补全 Hunk 所属符号头（`Scope`）。
  - 自动检测顶层函数/方法/类的真实位移（区分纯移动与移动中修改），提供内联 **`Compare with original`** 原行号局部对照卡。
  - **JSON / YAML / TOML 键路径语义 Diff**：支持 `Text | Semantic` 切换，忽略键序与缩进变化，直接展示规范化路径（如 `ui.font_size: 12 → 15`）。
  - **阅读增强**：未变区域支持 `+20` / `Expand all` 折叠展开，画布右侧提供 `10px` 红/绿/青变更概览条（点击直达）。
- **原生图片 Diff**：`.png / .jpg / .jpeg / .webp / .gif / .bmp / .svg`（上限 `16 MiB`），支持棋盘格底纹上的 **Side-by-Side 并排 / Onion-Skin 叠层滑块 / 纯 Go Pixel Diff 像素差热图** + 分辨率与体积变化。
- **纯 Go 表格 Diff（XLSX / CSV / TSV / Mova）**：零外部依赖标准库 `archive/zip` + `encoding/xml` + `encoding/csv`（含防 Zip Bomb 限额）；自动识别 **Standard / Mova 四行表头 / Vertical 竖表（含跳过空行）/ Headerless 无表头**；自动选择唯一主键或双列组合主键，并在顶栏提供 `Format`、`Key`（支持单列/多列组合主键/按行号）、`Changed Only`、`Sheet` 与 `Table | Raw Text` 切换。
- **Local Changes 与提交流**：Fork 式左全高 `Unstaged` / `Staged` 上下分栏（支持目录级 Stage / Unstage / Discard 并清理空未跟踪目录）+ 右上 Diff + 右下纯 Commit/Amend 编排栏（超 50 字符琥珀色提醒，Push 与 Open MR 归口顶栏）。

### 2.5 仓库健康度体检、安全保养与桌面集成
- 体检 `.git/objects`、`.git/lfs`、僵尸 Worktree、可清理隐藏 Refs 及大仓提速项（`untrackedCache` / `commitGraph` / `manyFiles` / `fsmonitor`），支持 `--dry-run` 预览与按项执行。
- **可配置 Open In**：自动扫描 `/Applications`、`~/Applications`、`/System/Applications/Utilities` 识别本机已安装 IDE（Antigravity IDE、VS Code、Cursor、Zed、Xcode…）、终端（Ghostty、iTerm、Warp、Terminal…）与 Git GUI（Fork、Tower、Sublime Merge…），支持多编辑器列表，全界面零硬编码应用名。
- 8 组原生 macOS 菜单栏、clean 静默式状态栏托盘（仅脏仓 > 0 时显示数字）与全局唤起快捷键（`⇧⌘G`）。
- 持久化 Git 报错详情弹窗（`Details` + `Copy`）与自动消失（`3.5s`）成功提示。

## 3. 非功能性与性能基线

| 指标 | 实测 / 红线标准 | 实现保障 |
| :--- | :--- | :--- |
| **冷启动与零轮询** | GUI 启动流畅、空闲 CPU `0%` | 纯 Go + Metal 原生渲染，`kqueue` 事件驱动，无 WebView / 无定时轮询 |
| **二进制体积** | CLI `~19 MB` / 签名 GUI `~30 MB`（含 18 种 MIT Tree-sitter 语法） | `CGO_ENABLED=0` + 按语言子包精选裁剪，排除全部上游 copyleft 语法 |
| **24 仓并发扫描** | `< 1.5s`（含 8 万文件大仓） | `errgroup` + 有界 Worker Pool + `git status --porcelain=v2 --branch` |
| **仓库切换响应** | 热切换 `< 0.1ms`（16 槽缓存），冷切异步加载 | 进程内内存缓存 + 按代取消的后台请求 |
| **Diff 渲染流畅度** | 60fps 零主线程阻塞 | `ui.List`/`ui.Table` 行列虚拟化、大文件两阶段渐进渲染、后台图片解码、250ms AST 熔断 |
| **Git 引擎兼容性** | 100% 兼容现代 Git / Worktree / LFS | **严禁 `libgit2`**，全部经 `internal/core/gitexec` 调用系统 `git` / `git-lfs` |

## 4. 总体架构：逻辑与展示彻底解耦（全纯 Go）

### 4.1 依赖方向规则（`internal/arch_test.go` 强制守卫）
- `cmd/grove-gui`（MyGo Native UI）与 `cmd/grove`（Bubble Tea TUI + CLI）共同依赖 `internal/core/*`。
- `internal/core/*` **严禁** `import` 任何 `mygo`、`bubbletea`、`lipgloss` 或窗口/终端包。
- `cmd/*` **严禁**直接调用 `"git"` 或 `"git-lfs"`，所有 Git 能力必须经由 `internal/core/*` Service 调用。
- 严禁引入 `libgit2`、`git2go`、WebView 或 cgo。

### 4.2 当前项目目录结构

```text
grove/
├── go.mod                              # module grove (Go 1.27.4+, mygo, gotreesitter, chroma, bubbletea)
├── Makefile                            # GRAMMAR_TAGS (18 MIT grammars), production GUI build (-trimpath / mygo_noinspector), test, bench, app (codesign)
├── assets/icon/                        # Grove.svg & 10-slot Grove.icns (Variant D Vibrant Teal Twin-Pine)
├── docs/images/                        # Dark & Light showcase screenshots for README
├── internal/
│   ├── arch_test.go                    # 架构边界与依赖方向自动化测试
│   ├── config/config.go                # ~/.config/grove/config.toml 加载、校验与原子保存
│   └── core/
│       ├── model/                      # RepoSummary, WorktreeInfo, FileDiff, StructuralDiff, ImageDiff, TableDiff, Event
│       ├── eventbus/                   # 线程安全异步发布/订阅总线
│       ├── gitexec/                    # 2 级优先级（前台预留 + WithBackground）git/git-lfs 执行器、持久 cat-file --batch 连接池（catfile.go）、流式 RunTo、PATH 缓存与纯 Go .git 目录解析
│       ├── highlight/                  # gotreesitter 18 MIT 池化单次解析全文高亮 + AST 结构分析 + 流式 chroma/v2 回退
│       ├── workspace/                  # 流式并发多仓发现、单 Worktree 快路径、分组排序、批量 fetch/pull、路径缓存+批量注册 kqueue 监听、macOS 应用发现与外部打开
│       ├── worktree/                   # Worktree 列表、批量合并探测、轻量脏检查、新建与安全清理
│       ├── branch/                     # 分支/标签 CRUD（支持可选删同名远端分支）、零子进程 InProgressOperation、上游同步、快进、Merge/Rebase/Cherry-pick/Revert、冲突续行/中止
│       ├── diff/                       # 文本/词级/AST 结构/JSON-YAML-TOML 语义/并行图片/流式 XLSX-CSV-Mova 表格 Diff（含 HeaderNameRow 提升）、流式超大 Diff、字节限额 LRU 缓存（cache.go）、目录与 Hunk 级 Stage/Discard、Commit/Push/MR
│       ├── history/                    # 分页提交图（过滤隐藏 refs）、SHA 搜索、提交文件与区间对比
│       ├── stash/                      # Stash 列表、预览 Diff、Apply/Pop/Drop/Create
│       ├── gitflow/                    # 纯 Go Git Flow 配置与 Feature/Release/Hotfix 生命周期
│       ├── lfs/                        # git-lfs 状态、指针解析、单文件 Pull、Track/Untrack、Locks 与 Prune
│       └── health/                     # .git/LFS 体检、允许列表隐藏 Refs 清理、大仓提速配置与 GC
└── cmd/
    ├── grove-gui/
    │   ├── main.go                     # MyGo 窗口、8 组 macOS 菜单栏、状态栏托盘、全局快捷键、NSOpenPanel 绑定
    │   ├── state.go, *_state.go        # Controller 状态树、域级修订号（revision_state.go）、结构共享 RenderSnapshot、标签解耦、写后重叠刷新、16 槽不可变 diffCache + 空闲预取
    │   ├── worktree_cache.go           # 16 槽仓库/Worktree 切换热缓存
    │   ├── theme/theme.go              # Grove 2.0 Quiet Precision Light/Dark 调色板、SyntaxStyle 零分配样式与动态字号缩放
    │   └── views/                      # 3 栏工作台、DynamicOn/Selector 局部订阅、预解析 SVG 快路径、侧边栏 Vibrancy/GPU 动画、⌘K 命令面板、锚定分支拖拽 Popover、Fork 式 7 图标 Diff 工具栏与可点击展开行、精修确认弹窗与 980×700 设置/引导表面工艺
    └── grove/
        ├── main.go, cli.go             # Bubble Tea TUI 入口（全量鼠标 + 异步合并 kqueue 监听 + 实时 Appearance + Runner 退出清理）+ CLI 子命令
        ├── app.go, stage.go, views.go  # 3 档响应式 Quiet Precision 驾驶舱状态机、并行 loadRepo、16 槽 repoCache、斜杠分支折叠树、工作区分组折叠、\ 主舞台切换与 Fork 风格 Local Changes
        ├── diff_view.go, diff_semantic.go, diff_table.go, diff_image.go # 两阶段异步/词级/AST 移动块/JSON-YAML-TOML 语义/表格网格/并发半块图片 Diff、16 槽 tuiDiffCache、6 槽 ANSI 缩略图缓存、Diff / 查找、Hunk Discard 与可拖拽 1 列 Minimap
        ├── palette.go, settings.go, mouse.go, feedback.go # Ctrl+K 跨 repo/worktree/branch 命令面板、5 页 Settings + 首次引导、鼠标路由（含 Minimap 拖拽与可点击顶栏）、Toast/错误详情/批量报告
        └── dialogs.go, styles.go       # 安全 CJK/ANSI 暗化遮罩叠层弹窗（含可选删远端分支与 Commit Ctrl+P）、动态 Open In 与自适应 TrueColor/ANSI/NO_COLOR 样式
```

## 5. 共享配置（`~/.config/grove/config.toml`）

```toml
roots = ["~/Documents/work"]
max_scan_depth = 4
skip_dirs = ["node_modules", "Library", "Temp", "Build", "Builds", "vendor", "dist", "target", ".scratch"]
scan_concurrency = 12
fetch_concurrency = 8
worktree_template = "{repo}-{branch}"

[ui]
font_size = 12                  # 10–18
mono_font_size = 12             # 10–20
appearance = "system"           # system, light, dark
history_sort = "date"           # date, topo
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
workspace_width = 300
repo_nav_width = 245
changes_width = 260
changes_unstaged_pct = 52       # 20–80
commit_files_width = 260
history_top_pct = 52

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
order = ["pineapple", "miwu", "common", "other"]
hidden_repos = []
```

## 6. 核心 Service 接口契约

所有核心方法接受 `context.Context` 并返回 `(T, error)`，进程内直调：
- **WorkspaceService**：`ScanAll`、`RefreshRepo`、`BatchFetch`、`BatchPullFF`、`OpenExternal`、`OpenExternalApp`、`DiscoverInstalledApps`、`Watcher`
- **WorktreeService**：`List`、`Create`、`SafeRemove`
- **BranchService**：`ListBranches`、`ListTags`、`InProgressOperation`（零子进程状态探测）、`OperationState`、`CreateBranch`、`RenameBranch`、`DeleteBranch`（支持按 `MatchingRemoteBranch` 精确匹配同名远端分支的可选同步删除）、`Switch`、`CheckoutCommit`、`StashAndSwitch`、`FastForwardBranchTo`、`Pull`、`Merge`、`Rebase`、`MergeBranchInto`、`RebaseBranchOnto`、`ContinueOperation`、`AbortOperation`、`CreateTag`、`DeleteTag`、`PushTag`、`PushAllTags`
- **DiffService**：`ListChanges`、`GetFileDiff`、`GetBranchDiff`、`GetBranchFileDiff`、`GetRangeDiff`、`GetRangeFileDiff`、`StageFiles`、`UnstageFiles`、`StageHunk`、`DiscardHunk`、`DiscardFiles`（含空未跟踪目录 `os.Root` + `AT_REMOVEDIR` 安全清理）、`Commit`、`Push`、`BuildMRURL`
- **HistoryService**：`ListCommits`、`GetCommitFiles`、`GetCommitFileDiff`
- **StashService**：`List`、`Create`、`GetFiles`、`GetFileDiff`、`Apply`、`Pop`、`Drop`
- **GitFlowService / LFSService / HealthService**：Git Flow 全生命周期、Git LFS 指针/锁/清理、健康体检与保养

## 7. 双端展示层概要
- **GUI（`cmd/grove-gui`，详参见 `DESIGN_VISUAL.md` §14）**：Grove 2.0 *"Quiet Precision"* 3 栏布局（`Workspace Tree` × `Repo Navigator` × `Main Stage`）、macOS 侧边栏原生 Vibrancy 与克制 GPU 动画、Fork 式全宽响应式顶栏（统一 Pull/Commit 分裂按钮、可交互中央状态胶囊与齐平三栏副顶栏）、全局 `⌘K` Command Palette、斜杠分支折叠目录树、锚定式分支拖拽 Merge/Rebase Popover、可选删同名远端分支、Fork 式 `Local Changes`（批量操作栏、Amend 自动回填、Hunk 级 Stage/Discard）、Fork 式 7 图标 Diff 工具栏与可点击上下文展开行（`⌥⌘F` FindBar、`⌘C` 代码选区复制、minimap 拖拽）、域级修订号与 `DynamicOn`/LRU 缓存高性能渲染管线、`980×700` 响应式设置页与首次启动目录引导。
- **TUI + CLI（`cmd/grove`，详参见 `DESIGN_TUI.md` §8）**：与 GUI 对齐的 Grove 2.0 *"Quiet Precision"* 3 档响应式终端驾驶舱（Wide ≥132 / Medium 96–131 / Narrow <96），涵盖安全暗化遮罩弹窗、`Ctrl+K`/`:` 跨仓库/Worktree/分支命令面板、斜杠分支折叠树、工作区分组折叠、`\` 主舞台切换、全量鼠标点击/拖拽/滚轮（含 Minimap 拖拽与可点击顶栏）、跨窗格统一 `y` 复制、`,` 5 页设置与首次引导、动态 `o` Open In、Fork 风格目录与 Hunk 级暂存/丢弃、可选删同名远端分支、并行 `loadRepo` + `repoCache`/`tuiDiffCache`/缓存 ANSI 缩略图、异步合并 `kqueue` 实时刷新，以及全套纯 Go 词级/AST/语义/表格/半块图片 Diff + Diff 内 `/` 查找 + 1 列 Minimap，同时保留 `status / dirty / fetch / health / clean` 脚本友好 CLI。

## 8. 安全护栏与测试策略
1. **隐藏 Refs 双重保护**：仅删除匹配 `cleanable_ref_prefixes` 且不在受保护集合中的引用；`refs/heads/*`、`refs/remotes/*`、`refs/tags/*`、`refs/stash`、`refs/orca/*`、`refs/archive/*` 代码层硬编码保护。
2. **破坏性操作防护**：Worktree 拒绝删主仓、dirty worktree 强制二次确认；目录 Discard 经 `os.Root` 防越界并仅删空父目录；`⌫ / Del` 快捷键严格校验文本焦点、弹窗与阻塞态并全路由确认框。
3. **解析与内存安全**：图片上限 `16 MiB`、XLSX 防 Zip Bomb 解压限额、AST 解析 `500 KiB / 10k 行 / 250ms / 64 MiB` 熔断、外部打开严格拒绝空值或 `-` 开头参数注入。
4. **全链路自动化测试**：`CGO_ENABLED=0 go vet ./...`、双构建模式（Chroma 兜底 + 18 MIT `gotreesitter`）全量 `-race` 套件、`internal/arch_test.go`、真实临时 Git 仓集成测试、多分辨率/深浅色/多字号无头 GUI 布局矩阵测试、6 尺寸 × 3 色彩配置（Dark / Light / `NO_COLOR`）TUI 几何与交互回归，以及 `codesign --verify --deep --strict dist/Grove.app`。
