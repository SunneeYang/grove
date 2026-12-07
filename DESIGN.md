# Grove — 多仓库 Git 控制面需求与架构设计文档

> **文档用途**：面向 AI Coding Agents（如 Orca 多 Agent 编排）与人类开发者的单一真相源（Single Source of Truth）。所有模块边界、Go 接口契约、数据结构、性能红线与安全护栏均在此定义，可直接据此拆分子任务并行开发。

## 1. 背景、定位与范围边界

### 1.1 问题背景
在 AI Agent 承担大部分代码编写的工作流下，开发者的真实工程形态已演变为：
- **多仓库并发**：本地工作目录下同时存在 20+ 个关联仓库（按业务域分组，如 `pineapple/`、`miwu/`、`common/` 等）。
- **大仓与重资产并存**：存在数万文件级客户端仓（~80k files / 8GB `.git`）和十余 GB 的配置/LFS 仓（~17GB `.git`）。
- **高频 Worktree 并发**：Orca 等 Agent 编排器会持续创建和切换大量 Git Worktree 与临时分支。

传统 Git GUI（Fork、Tower、GitKraken 等）是为“单仓、人类手写、逐行 stage、常驻多标签轮询”设计的，在此场景下会出现后台轮询卡顿、标签页切换繁琐、Worktree 堆积失控、隐藏 Agent refs 锁死 GC 等问题。

### 1.2 产品定位
**Grove** 是一款**纯 Go、零 WebView、零后台卡顿、逻辑与展示彻底分离**的多仓库 Git 控制面，通过**一套纯 Go 核心引擎**同时交付：
1. **原生桌面 GUI**（`grove-gui` / `Grove.app`）：基于 MyGo Native UI（`github.com/egoist/mygo/ui`），macOS Metal GPU 直绘，零 HTML/JS/WebView，零 cgo。
2. **终端 TUI + CLI**（`grove`）：基于 Go `Bubble Tea` + `Lipgloss`，与 GUI 共享核心引擎、配置文件与语法高亮管线。

### 1.3 目标与非目标（严格控制范围）

| 范围 | 内容 |
| :--- | :--- |
| **核心目标（必须做好）** | 1. 20+ 仓库分组总览与按需刷新（零后台轮询卡顿）<br>2. Worktree 一等公民管理（全生命周期查看、合并、安全清理）<br>3. 面向 Agent 产出的快速 Diff 审查、提交、Push 与一键提 MR<br>4. 分页懒加载提交历史与分支 vs 主干汇总 Diff<br>5. 仓库健康度体检与一键保养（LFS 缓存、僵尸 worktree、隐藏 refs、大仓提速配置）<br>6. 核心逻辑 100% 独立于 UI，TUI 与 GUI 行为、配置完全一致 |
| **明确非目标（首期不做）** | 1. 复杂三栏合并冲突编辑器（一键唤起 Cursor / Fork / `lazygit` 兜底）<br>2. 图片/二进制洋葱皮 Diff<br>3. 拖拽式复杂 Interactive Rebase<br>4. 完整 Git Flow 向导或内置代码编辑器 |

### 1.4 目标运行环境（已验证本机基线）
- **操作系统**：macOS（Apple Silicon `darwin/arm64` 为主，架构上保持跨平台兼容）
- **已就绪工具链**：`go 1.27.4`（满足 MyGo 要求 Go 1.27+）、`git 2.54.0`、`git-lfs 3.8.1`、`lazygit 0.67.0`
- **零额外前端依赖**：采用 MyGo Native UI，**无需 Bun、Node、Vite 或任何 JS/TS 工具链**，纯 `go build` 即可完成全端构建。

## 2. 完整功能需求（PRD）

### 2.1 P0 — 多仓总览与分组工作区
- **自动发现与分组**：
  - 扫描 `~/.config/grove/config.toml` 中配置的根目录（默认 `~/Documents/work`，最大扫描深度可配，默认 4），自动跳过 `node_modules`、`Library`、`Temp`、`Build`、`Builds`、`vendor`、`dist`、`target`、`.scratch` 等重型目录。
  - 默认按一级子目录名分组（如 `pineapple`、`miwu`、`common`，顶层独立仓归入 `other`）；支持在配置中自定义分组、置顶排序、隐藏/忽略指定仓库。
- **单行态势信息**：
  - 仓库名、当前分支（含 detached HEAD 标识）、工作区脏状态（区分 `staged` / `unstaged` / `untracked` 数量）、相对上游的领先/落后计数（`↑N ↓M`）、活跃 Worktree 数、健康度状态灯（正常 / 警告 / 异常）。
- **零后台轮询与按需刷新**：
  - 启动时并发扫描一次；平时空闲态 **0% 后台轮询**。
  - 仅在以下时机刷新：用户手动触发刷新（`r` / `Cmd+R`）、窗口重新获得焦点时仅刷新当前选中仓库、执行完写操作（commit/fetch/clean）后局部刷新受影响仓库。
- **过滤与批量操作**：
  - 快捷过滤开关：`仅看有改动 / 未同步 / 多 Worktree`。
  - 模糊搜索：按分组名、仓库名、分支名即时过滤。
  - 分组批量操作：对指定分组或全部仓库并发执行 `git fetch --prune` 或 `git pull --ff-only`，实时推送进度，完成后聚合汇报成功/失败/跳过清单。

### 2.2 P0 — Worktree 一等公民管理（专治 Orca 并发）
- **树形展开**：在每个仓库节点下直接展开全部 Worktree（主仓库 + 所有关联 Worktree），展示路径、所在分支/HEAD、是否 dirty、与默认主干（`develop` / `main` / `master` 自动探测）的合并状态、是否失效（prunable）。
- **核心操作**：
  - 新建 Worktree（指定分支名或基于主干新建分支，目标路径遵循可配置模板）。
  - 切换审查上下文：点击任意 Worktree，右侧 Diff 与提交视图立即切换到该 Worktree 目录。
  - **一键安全清理 Worktree**：
    1. 校验该 Worktree 无未提交改动（若有 dirty 文件则阻断，除非用户二次确认强制清理）。
    2. 执行 `git worktree remove <path>`。
    3. 若对应分支已合并进主干（或用户显式勾选），删除本地分支 `git branch -d <branch>`。
    4. 执行 `git worktree prune`。
  - 外部打开：一键用 Cursor / 终端 / Finder / `lazygit` / Fork 打开指定 Worktree。

### 2.3 P0 — 面向 Agent 产出的快速 Diff 审查流
- **变更文件树**：展示选中仓库/Worktree 的所有改动文件（按目录树或平铺切换），标明状态（`M` / `A` / `D` / `R` / `?`）与增删行数（`+N -M`）。
- **Diff 查看器**：
  - 支持 Unified 与 Side-by-Side 切换；语法高亮统一由纯 Go 的 `alecthomas/chroma` 完成（Token 化结果同时服务 GUI 原生绘制与 TUI 终端着色）。
  - **大仓保护机制**：单文件 Diff 超过阈值（默认 `> 500 KB` 或 `> 5,000 行`）或二进制文件默认折叠，提示大小并提供“强制加载”按钮，严禁卡死渲染线程。
- **快速操作**：
  - 文件级与 Hunk 级 `Stage` / `Unstage` / `Discard`（Discard 需二次确认）。
  - 快速 Commit（填写提交信息并支持 `--amend`；预留 Hook 接口用于后续接入本地/远端 LLM 生成 commit message）。
  - Push（支持自动 `-u origin <branch>`）。
  - **一键提 MR / PR**：自动解析 `origin` URL（支持 SSH `git@host:org/repo.git` 与 HTTPS），适配自建 GitLab（如 `git.hortorgames.com` 的 `/-/merge_requests/new?merge_request[source_branch]=...`）和 GitHub（`/compare/<base>...<branch>?expand=1`），在默认浏览器直接打开。

### 2.4 P1 — 轻量提交历史与本地 MR 预览
- **分页懒加载提交图**：默认只读取最近 `200` 条提交（`git log --skip=... --max-count=200`），滚到底部按需加载下一页；支持按关键字、作者、文件路径过滤。
- **提交详情**：点击任意 commit 展示改动文件列表和对应文件 Diff。
- **分支对比主干（Branch Review 模式）**：一键查看 `git diff <base>...HEAD` 的全量汇总文件树与 Diff，用于整批审查 Agent 在某个 Worktree 里完成的一整个任务。

### 2.5 P1 — 仓库健康度体检与一键保养
- **体检指标**（阈值可在 `config.toml` 配置）：
  - `.git/objects` 体积与 `.git/lfs` 体积
  - 僵尸 Worktree 数量（`prunable`）
  - 历史遗留隐藏 Refs 数量（默认检测：`refs/t3/*`、`refs/jj/*`、`refs/codex/*`、`refs/codex-backup/*`）
  - 大仓提速配置是否已开启（`core.untrackedCache`、`core.commitGraph`、`feature.manyFiles`；文件数 `>= 10,000` 的仓库额外检查 `core.fsmonitor`）
- **一键保养操作（可勾选单项或全选）**：
  - 清理过期 LFS 缓存（`git lfs prune`）
  - 清理僵尸 Worktree（`git worktree prune`）
  - 清理指定隐藏 Refs（通过 `git update-ref --stdin` 批量删除，**强安全约束：永不触碰 `refs/heads/*`、`refs/remotes/*`、`refs/tags/*`、`refs/stash`、`refs/orca/*`、`refs/archive/*`**）
  - 重新打包引用与提交图（`git pack-refs --all` + `git commit-graph write --reachable --changed-paths`）
  - 一键启用大仓提速配置
  - 执行 `git gc --auto`（或用户显式触发 `git gc --prune=now`）

### 2.6 P2 — 桌面集成与外部兜底
- 任意仓库/Worktree 一键交由外部工具处理：`lazygit`（新终端标签页）、Cursor、Fork、默认终端、Finder。
- GUI 支持全局快捷键唤起（如 `Cmd+Shift+G`）和 macOS 菜单栏常驻图标（仅展示当前有改动的仓库数量）。

## 3. 非功能性与性能红线

| 指标 | 红线要求 | 实现保障 |
| :--- | :--- | :--- |
| **冷启动时间** | `< 300ms`（TUI `< 100ms`） | 纯 Go + MyGo Native UI（Metal GPU 直绘，零 WebView 初始化） |
| **空闲资源** | CPU `0%`，内存 `< 60MB`（GUI）/ `< 30MB`（TUI） | 严禁后台轮询，无浏览器进程，单二进制 ~7–12 MB |
| **24 仓并发扫描** | `< 1.5s`（含 8 万文件大仓） | Go `errgroup` + 有界 Worker Pool（默认并发 12）+ `git status --porcelain=v2 --branch` |
| **单仓切换延迟** | `< 50ms` | 进程内直调 Go 内存缓存，零 IPC 序列化开销 |
| **Git 引擎兼容性** | 100% 兼容现代 Git 特性 | **严禁引入 `libgit2`**，全部通过 `os/exec` 调用系统 `git` 与 `git-lfs` |
| **超大 Diff 防卡死** | 任何文件不得阻塞 UI | 后端流式读取并按字节/行数截断，UI 仅绘制可视区域行（窗口虚拟化） |

## 4. 总体架构：逻辑与展示彻底解耦（全纯 Go）

### 4.1 依赖方向规则（强制约束）
- `cmd/grove-gui` (MyGo Native UI) 与 `cmd/grove` (Bubble Tea + CLI) 共同依赖 `internal/core/*`，底层统一调用系统 `git` / `git-lfs` CLI。
- `internal/core` **严禁** `import` 任何 `mygo`、`bubbletea`、`lipgloss` 或窗口/终端相关包。
- `cmd/grove-gui` 与 `cmd/grove` **严禁**直接拼装或调用 `git` 命令，所有能力必须经由 `internal/core` 提供的 Service 接口调用。
- **MyGo Native UI 优先原则**：`cmd/grove-gui` 全部使用 `github.com/egoist/mygo/ui` 原生组件与 Metal GPU 渲染构建，**不引入 WebView / HTML / JS / Bun**。

### 4.2 推荐项目目录结构

    grove/
    ├── go.mod                        # module grove (Go 1.27+，锁定 github.com/egoist/mygo 版本)
    ├── DESIGN.md                     # 本设计文档
    ├── internal/
    │   ├── config/
    │   │   └── config.go             # 加载/保存 ~/.config/grove/config.toml
    │   └── core/
    │       ├── model/                # RepoSummary, WorktreeInfo, FileDiff, CommitItem, HealthReport, Event
    │       ├── eventbus/bus.go       # 线程安全异步发布/订阅总线（无 UI 依赖）
    │       ├── gitexec/              # 有界并发 git/git-lfs 执行器、PATH 注入、超时取消、输出解析器
    │       ├── highlight/chroma.go   # 纯 Go 语法高亮 Token 化（GUI 与 TUI 共享）
    │       ├── workspace/service.go  # 多仓发现、分组、并发扫描、批量 fetch/pull、外部打开
    │       ├── worktree/service.go   # Worktree 列表、合并状态判断、新建与安全清理
    │       ├── diff/service.go       # 文件变更、Diff 解析、Stage/Unstage/Discard/Commit/Push/MR URL
    │       ├── history/service.go    # 分页提交日志、分支 vs 主干汇总 Diff
    │       └── health/service.go     # 体检扫描、LFS prune、隐藏 refs 清理、提速配置与 GC
    └── cmd/
        ├── grove-gui/
        │   ├── main.go               # MyGo Native App 入口、窗口/托盘/全局快捷键注册
        │   ├── state.go              # GUI 内存状态树（接收 EventBus 更新并触发重绘）
        │   ├── theme.go              # 浅色/深色系统主题色板与等宽字体配置
        │   └── views/                # sidebar.go, changes.go, diffview.go(窗口虚拟化), health_modal.go
        └── grove/
            ├── main.go               # 无参数进 Bubble Tea TUI，带子命令（status/dirty/fetch/health/clean）走 CLI
            ├── app.go                # Bubble Tea Model / Update / View 主状态机
            ├── styles.go             # Lipgloss 配色与布局样式
            └── views/                # 列表视图、Worktree 弹窗、Diff 预览窗格、健康度弹窗

## 5. 共享配置（`~/.config/grove/config.toml`）

    roots = ["/Users/hcm-b0677/Documents/work"]
    max_scan_depth = 4
    skip_dirs = ["node_modules", "Library", "Temp", "Build", "Builds", "vendor", "dist", "target", ".scratch"]
    scan_concurrency = 12
    fetch_concurrency = 8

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
    editor = "Cursor"
    git_gui = "Fork"
    terminal = "Terminal"

    [groups]
    order = ["pineapple", "miwu", "common", "other"]
    hidden_repos = []

## 6. 核心 Service 接口契约

所有方法均接受 `context.Context`，返回 `(T, error)`，GUI 与 TUI 均在进程内直接调用：
- **WorkspaceService**：`ScanAll`、`RefreshRepo`、`BatchFetch`、`BatchPullFF`、`OpenExternal`
- **WorktreeService**：`List`、`Create`、`SafeRemove`（默认拒绝删除 dirty worktree，删除后自动 `prune`）
- **DiffService**：`ListChanges`、`GetFileDiff`、`GetBranchDiff`、`StageFiles`、`UnstageFiles`、`StageHunk`、`DiscardFiles`、`Commit`、`Push`、`BuildMRURL`
- **HistoryService**：`ListCommits(skip, limit, query)`、`GetCommitFiles`、`GetCommitFileDiff`
- **HealthService**：`CheckAll`、`CheckRepo`、`RunMaintenance`

## 7. 双端展示层设计

### 7.1 GUI（MyGo Native UI — 纯 Go + Metal GPU 渲染）
- **左栏（~280px）**：搜索框 + 过滤芯片（全部 / 有改动 / 多 Worktree / 告警）+ 批量 Fetch + 可折叠分组仓库与 Worktree 树。
- **中栏（~260px）**：Tab 切换（变更 / 分支对比 / 历史）+ Staged/Unstaged 文件树 + 底部紧凑 Commit / Push / 提 MR 栏。
- **右栏（主区）**：可视区域窗口虚拟化 Diff 查看器（每帧只绘可见的 ~60–100 行，直接消费 `chroma` 着色 Token，支持 Unified / Side-by-Side 切换与 Hunk 级 Stage/Unstage）+ 外部打开按钮与健康度指示灯。
- **线程安全约定**：耗时 Git 操作全放后台 goroutine，通过 `EventBus` 更新 `state.go` 并触发重绘，严禁在 `view(c *ui.Context)` 内做阻塞 I/O。

### 7.2 TUI + CLI（Bubble Tea + Lipgloss）
- 命令：`grove [group]`（全屏 TUI）、`grove status [group]`、`grove dirty [group]`、`grove fetch [group]`、`grove health [group]`、`grove clean [--dry-run] [--full-gc] [--clean-agent-refs]`。
- 快捷键：`j/k` 移动、`Enter` 进 `lazygit`、`Space` 展开 Worktree、`w` Worktree 清理、`f` Fork、`o` Cursor、`d` 仅看改动、`/` 搜索、`F` 单仓 fetch、`r` 刷新、`H` 健康度保养、`1/2/3/0` 切分组、`q` 退出。

## 8. 安全护栏与测试策略
1. **隐藏 Refs 清理双保险**：仅删除匹配 `cleanable_ref_prefixes` 且不在 `protected_ref_prefixes` 中的引用；`refs/orca/*`、`refs/archive/*`、`refs/heads/*`、`refs/remotes/*`、`refs/tags/*`、`refs/stash` 在代码层硬编码保护。
2. **Worktree 安全删除**：默认校验 `git status --porcelain` 为空，非空返回 `ErrWorktreeDirty`。
3. **环境变量兜底**：`gitexec` 自动补全 `PATH`（含 `/opt/homebrew/bin`），确保 Finder 启动 `Grove.app` 时可正常调用 `git-lfs` 与 `lazygit`。
4. **测试**：用 `t.TempDir()` 构造真实临时 Git 仓库覆盖解析器、安全护栏、大 Diff 截断与着色管线，并提供 24 仓只读扫描 `go test -bench`。

## 9. Orca 多 Agent 并行开发拆分计划

| 阶段 | 任务 ID | 目标模块与文件边界 | 验收标准 | 可并行 |
| :--- | :--- | :--- | :--- | :--- |
| **M1 底座** | `T1-scaffold` | `go.mod`, `internal/config/`, `internal/core/model/`, `internal/core/eventbus/`, `internal/core/gitexec/` | 编译通过，配置加载与 `gitexec` 并发执行器单测全绿 | 串行起点 |
| **M2 核心引擎** | `T2-workspace-wt` | `internal/core/workspace/`, `internal/core/worktree/` | 多仓发现、分组、并发扫描、批量 fetch、Worktree 列表与安全清理 + 单测 | 与 T3、T4 并行 |
| **M2 核心引擎** | `T3-diff-history` | `internal/core/diff/`, `internal/core/history/`, `internal/core/highlight/` | Diff 解析、`chroma` 着色、大文件保护、Stage/Commit/Push、MR URL、分页 Log + 单测 | 与 T2、T4 并行 |
| **M2 核心引擎** | `T4-health` | `internal/core/health/` | `.git`/LFS 体积体检、隐藏 refs 白名单清理、一键提速与 GC + 安全单测 | 与 T2、T3 并行 |
| **M3 双端展示** | `T5-tui-cli` | `cmd/grove/` | Bubble Tea 多仓 TUI + `status`/`dirty`/`fetch`/`health`/`clean` CLI | 与 T6 并行 |
| **M3 双端展示** | `T6-gui-mygo` | `cmd/grove-gui/` | MyGo Native UI 三栏原生界面（含虚拟化 Diff 与健康度弹窗）并成功打包 `Grove.app` | 与 T5 并行 |
| **M4 收尾** | `T7-polish` | 全局快捷键、菜单栏角标、24 仓性能基准验证与 README | 冷启动 `< 300ms`，24 仓扫描 `< 1.5s`，空闲 CPU `0%`，内存 `< 60MB` | 合并后收尾 |