# Grove — 多仓库 Git 控制面需求与架构设计文档

> **文档用途**：面向 AI Coding Agents（如 Orca 多 Agent 编排）与人类开发者的单一真相源（Single Source of Truth）。本版本已同步至当前主干实际交付状态，覆盖无头应用编排层（`internal/app`）、**多主机远程控制面（`internal/remote`：局域网 Peer mTLS + Linux SSH 自动引导 + 共享 `internal/remote/runtime`）**、跨平台原生桌面 GUI（macOS Metal + Windows 预览，含侧栏减噪与多目录远端配置）、终端驾驶舱 TUI/CLI（含 `--host` 与 `remote-serve`）、**VS Code 系扩展（`sunneeyang.grove-git`）与 `grove serve --stdio` JSON-RPC 2.0 Sidecar**、内置 `dugite-native` Git 运行时与 Auth/AskPass 体系，以及全链路缓存与性能基线；所有模块边界与安全护栏均与当前代码严格一致。

## 1. 背景、定位与范围边界

### 1.1 问题背景
在 AI Agent 承担大部分代码编写的工作流下，开发者的真实工程形态已演变为：
- **多仓库并发**：本地工作目录下同时存在 20+ 个关联仓库（按业务域分组，如 `pineapple/`、`miwu/`、`common/` 等）。
- **大仓与重资产并存**：存在数万文件级客户端仓（~80k files / 8GB `.git`）、重型美术图片与配置表（`.xlsx`/`.csv`/Mova 四行表与竖表），以及十余 GB 的 LFS 仓（~17GB `.git`）。
- **高频 Worktree 并发**：Orca 等 Agent 编排器会持续创建和切换大量 Git Worktree 与临时分支，并产生隐藏内部 refs。

传统 Git GUI（Fork、Tower、GitKraken 等）面向单仓、常驻轮询、纯文本差异而设计，在此场景下容易出现后台轮询卡顿、标签页切换繁琐、Worktree 堆积失控、隐藏 Agent refs 污染提交图与锁死 GC，以及图片/配置表只能看到 `Binary files differ` 等痛点。

### 1.2 产品定位
**Grove** 是一款**纯 Go、零 cgo、零后台轮询、核心与应用逻辑彻底无头化**的多仓库 Git & Worktree 控制面，通过**一套纯 Go 核心与无头应用层（`internal/core` + `internal/app`）**同时驱动四大展示面：
1. **原生桌面 GUI**（`cmd/grove-gui` / `Grove.app` & `grove-gui.exe`）：基于 MyGo Native UI（`github.com/egoist/mygo`），macOS Metal GPU 直绘 + Windows 预览支持，零 WebView、零 cgo，开箱内置 `dugite-native` Git/LFS/GCM 运行时，支持单行可搜索 `All Hosts ▾` Host Scope 切换器（持久化 `ui.PopoverBase`、6+ 主机筛选与 `Clear host scope`）、Uplink Blue 远端上下文护栏、3 组 6 页设置中心（含面板内 Master-Detail 主机详情与每主机隐藏项恢复）、置顶/活跃度排序与隐藏抽屉。
2. **终端三栏驾驶舱 TUI + CLI**（`cmd/grove`）：基于 Go `Bubble Tea` + `Lipgloss`，与 GUI 共享 `internal/app` 与 `internal/remote/runtime`、配置、高亮/语义 Diff 管线、`kqueue`/`ReadDirectoryChangesW`/`inotify` 监听与交互式 AskPass，提供 Quiet Precision 色板、Uplink Blue 远端标识（`HostRemoteBadge`）、可滚动 `@` Host Switcher 弹窗与紧凑 `Repos` + `[@All · Nh]` 作用域徽章、对齐 GUI 的 6 页设置中心、命令面板（`Ctrl+K`/`:`）、全量鼠标交互与脚本化子命令（含 `--host` 与 `remote-serve`）。
3. **VS Code 系扩展与 JSON-RPC Sidecar**（`cmd/grove/serve.go` + `extensions/vscode/`，详参见 [DESIGN_VSCODE.md](DESIGN_VSCODE.md)）：以 `sunneeyang.grove-git` 发布至 VS Code Marketplace 与 Open VSX（GitHub Actions OIDC Trusted Publishing），通过 `grove serve --stdio` 驱动 VS Code / Cursor / Windsurf / Antigravity，采用 Plan C「1 + 2」无缝三栏（Col 1 原生多主机 `Workspaces & Worktrees` 树 + 主编辑区 React 19 `Grove Workbench` / 富 Diff 透镜），配备 `--g-host-remote` Uplink Blue 远端上下文护栏与统一双标签控制设置（`ControlSettingsPanel`：`Hosts & Sharing` | `Git & Auth`），完整复用缓存、两阶段渐进 Diff、Git Flow、多主机远端与原生 AskPass。

### 1.3 目标与非目标（当前主干边界）

| 范围 | 内容 |
| :--- | :--- |
| **核心能力（已完整实现）** | 1. 20+ 仓库分组总览、拖拽排序、置顶与活跃度排序、隐藏仓/目录抽屉、跨平台事件驱动刷新（macOS `kqueue` / Windows `ReadDirectoryChangesW` / Linux `inotify`）与零空闲轮询（GUI + TUI + VS Code）<br>2. **多主机远程控制面与远端上下文护栏**（详参见 [docs/DESIGN_REMOTE_HOSTS.md](docs/DESIGN_REMOTE_HOSTS.md) 与 [docs/DESIGN_REMOTE_UI.md](docs/DESIGN_REMOTE_UI.md)）：macOS/Windows 局域网 Peer 直连（6 位邀请码 mTLS 配对、多目录子集收窄）+ Linux SSH 接入（纯 Go 探测/Ed25519 验签上传/Unix 守护进程复用、`ProxyJump`/JumpServer 兼容）；GUI / TUI / VS Code 三端共享 `internal/remote/runtime`、Uplink Blue 远端上下文护栏（Light `#1D4ED8` / Dark `#60A5FA`）与统一渐进式设置架构（GUI/TUI 3 组 6 页 IA、VS Code 双标签 `ControlSettingsPanel`）<br>3. Worktree 一等公民管理（全生命周期创建、切换、16 槽热缓存与安全清理）<br>4. Fork 级三栏 Git 工作台（8 色提交图、分支/标签/远端/Stash、Compare `A ↔ B`、Git Flow、Git LFS）<br>5. 全内置纯 Go 富媒体与语义 Diff（18 种 MIT `gotreesitter` 全文高亮 + 词级 Diff + 异步 AST 排版/注释/移动块分析 + JSON/YAML/TOML 键路径语义 Diff + 图片 Side-by-Side/Onion-Skin/懒像素热图 + 纯 Go XLSX/CSV/Mova 竖表与组合主键表格 Diff）<br>6. 开箱即用的内置 Git 工具链（`dugite-native` Git 2.56.1 / Git LFS 3.8.1 / GCM 2.9.1，`auto\|bundled\|system\|custom` 可配）、全局身份、OS Keychain HTTPS 凭证、SSH Key 管理与零额外二进制交互式 AskPass IPC<br>7. 彻底分离的无头应用层 `internal/app`、远程控制层 `internal/remote` 与核心层 `internal/core`，一套后端同时服务桌面 GUI、终端 TUI/CLI 与 VS Code 系插件 |
| **明确非目标** | 1. 在桌面端自造复杂三栏交互式合并冲突编辑器（提供冲突检测横幅与 Continue/Abort；桌面端一键交由外部 IDE，VS Code 插件版直接呼出原生 `Open Merge Editor`）<br>2. 拖拽式复杂 Interactive Rebase 编辑器<br>3. 在桌面端内置通用代码编辑器或语言服务器（LSP）<br>4. 对 macOS/Windows 远端走 SSH 自动上传二进制（统一引导至 Peer 模式）或跨主机执行合并/变基 |

### 1.4 运行环境与构建基线
- **操作系统**：macOS 13+（`darwin/arm64`、`darwin/amd64`，ULFO `.dmg` 分发）、Windows 10/11 预览（`windows/amd64`、`windows/arm64`）与 Linux CLI/Agent（`linux/amd64`、`linux/arm64`），架构严格保持纯 Go `CGO_ENABLED=0` 跨平台兼容。
- **工具链**：`go 1.27.4+`（满足 MyGo 要求）；桌面发布包自带 `dugite-native`（Git / Git LFS / GCM），亦支持回落系统或自定义 `git`；VS Code 插件开发/打包需 Node.js 20+（CI 固定 Node 22）。
- **零外部 Diff 依赖**：单 Go 二进制自包含全部 18 种 MIT Tree-sitter 语法、图片解码与 XLSX/CSV/Mova 解析器。

## 2. 完整功能架构（PRD）

### 2.1 多仓总览、分组工作区与首次启动引导
- **首次启动引导**：无 `config.toml` 或 `roots` 为空时，先弹出 `Welcome to Grove` 引导面板，调用 macOS 原生 `NSOpenPanel`（`mygo.Dialog.Open`）选择一个或多个工作目录，保存后再启动首次扫描；不硬编码假设用户目录。
- **自动发现、分组与侧栏减噪**：按根目录一级子目录分组（顶层独立仓归入 `other`）；支持在侧栏拖拽分组标题实时调整顺序并持久化到 `[groups].order`，支持 **Host Scope 聚焦切换**（GUI 单行持久化可搜索 `ui.PopoverBase` 切换器 + `Clear host scope`；TUI `@` 可滚动 Host Switcher 弹窗 + 紧凑 `[@All · Nh]` 徽章；VS Code 原生 QuickPick）、**置顶仓库（`pinned_repos`）**、**按分组/活跃度排序（`repo_sort = group|active`）**、**一键全折叠/展开**、**隐藏仓库与隐藏目录（`hidden_repos` / `hidden_dirs`）及可展开恢复的隐藏抽屉**，以及 `skip_dirs` 扫描忽略。
- **多主机远程接入（Peer mTLS + Linux SSH）与远端护栏**：本机与多台远端电脑统一展示在 `Host → Group → Repo → Worktree` 4 层树中（未配置远端时零缩进退化）；macOS/Windows 走局域网 mTLS Peer 配对并支持客户端将扫描目录收窄至服务端根目录的校验子集（`pathguard.Guard.RestrictToSubset`），Linux 走纯 Go SSH 探测/验签上传/Unix Socket 守护进程复用；远程目录编辑器保持原始路径不做本地展开，兼容 POSIX、`~/` 与 Windows 盘符路径；选中远端仓库时三端同步激活 **Uplink Blue 远端上下文护栏**（GUI 顶栏 `2px` 蓝条 + 蓝色主机胶囊 + Col 2 远端主机前缀；TUI `HostRemoteBadge`；VS Code `--g-host-remote` 顶栏 `2px` 蓝条 + 胶囊/导轨蓝徽章），清晰区分本机与远端上下文。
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

## 4. 总体架构：无头应用层与多端展示彻底解耦

### 4.1 依赖方向规则（`internal/arch_test.go` 强制守卫）
- `cmd/grove-gui`（桌面 GUI）、`cmd/grove-mobile`（iOS / Android 原生移动端，经 `internal/mobile` 控制器）、`cmd/grove`（TUI + CLI + `serve --stdio` Sidecar + `remote-serve`）与 `extensions/vscode`（经 JSON-RPC 2.0 调用 `grove serve`）共同建立在 `internal/app`、`internal/remote/runtime` 与 `internal/core/*` 之上。
- `internal/core/*`、`internal/app/*` 与 `internal/remote/*` **严禁** `import` 任何 `mygo`、`bubbletea`、`lipgloss` 或 `grove/cmd` 包（`TestCoreDoesNotImportUI` / `TestAppDoesNotImportUI` / `TestRemoteDoesNotImportUI` 强制校验）。
- `internal/core/*` **严禁**反向依赖 `internal/remote/*`（`TestCoreDoesNotImportRemote`）；前端层（GUI / Mobile / TUI / CLI / Sidecar）**必须**经由共享控制层 `internal/remote/runtime` 管理远程连接，严禁直接耦合底层传输包（`TestFrontendsUseRemoteRuntime`）。
- `cmd/*` 与 `internal/app/*` **严禁**直接通过 `os/exec` 调用 `"git"` 或 `"git-lfs"`，所有 Git/LFS 能力必须经由 `internal/core/*` 与 `gitexec.Runner` 执行（`TestCommandsUseCoreForGit`）。
- 严禁引入 `libgit2`、`git2go` 或 cgo（`TestNoLibgit2Modules`）；桌面 GUI 保持零 WebView。

### 4.2 当前项目目录结构

```text
grove/
├── go.mod                              # module grove (Go 1.27.4+, mygo, gotreesitter, chroma, bubbletea)
├── Makefile                            # GRAMMAR_TAGS (18 MIT grammars), build, build-linux, build-windows, app, dmg, release, test, vscode-{build,test,vsix,publish}
├── .github/workflows/
│   ├── ci.yml                          # Go vet/test (-race) 与 VS Code Extension 自动化 CI
│   └── publish-vscode.yml              # GitHub Actions OIDC Trusted Publishing（4 平台 VSIX 自动发布至 Marketplace & Open VSX）
├── DESIGN.md / DESIGN_VISUAL.md / DESIGN_TUI.md / DESIGN_VSCODE.md
├── assets/icon/                        # Grove.svg & 10-slot Grove.icns (Vibrant Teal Twin-Pine + Amber Sun)
├── docs/
│   ├── DESIGN_MOBILE.md                # Grove Mobile 移动端（iOS / Android / 折叠屏）交互、视觉与自适应架构规范（已实现）
│   ├── DESIGN_REMOTE_HOSTS.md          # 多主机远程控制面架构与协议规范（已实现）
│   ├── DESIGN_REMOTE_UI.md             # 多主机远程控制面 UI/UX 规范（已实现）
│   ├── adr/                            # 架构决策记录（ADR）
│   └── images/                         # Dark & Light showcase screenshots（Desktop / VS Code / TUI / Mobile）
├── scripts/                            # build-icon.sh, fetch-bundled-git.sh, package-app.sh, package-dmg.sh, package-release.sh, package-vscode.sh, publish-vscode.sh
├── internal/
│   ├── arch_test.go                    # 架构边界、零 UI 依赖、远程控制层委托与 Git 执行守卫自动化测试
│   ├── config/config.go                # ~/.config/grove/config.toml 加载、校验与原子保存（含 [git]、[remote_server]、[[hosts]] 与每主机可见性/置顶字段）
│   ├── app/                            # 无头应用编排层（纯投影、有界缓存、并行加载、运行态、工作流、主机键路由与可见性过滤）
│   │   ├── runtime.go, services.go, config_store.go, watcher_coord.go
│   │   ├── host_key.go, remotepath/    # 跨主机路径隔离、跨 OS 路径规范化与服务接口抽象
│   │   ├── cache.go, loader.go         # WorktreeCache, DiffCache[M], CommitFilesCache, LoadRepoSnapshot/Tags/ScanOperations
│   │   ├── diff_layout.go, table_view.go, trees.go, workspace_filter.go
│   │   └── checkout.go, branch_ops.go, lfs.go
│   ├── mobile/                         # 移动端纯 Go 远端控制器（沙盒配置、改动摘要核验、只读/写入操作与弱网紧凑选项）
│   ├── remote/                         # 多主机远程控制面（纯 Go，零 UI 依赖）
│   │   ├── rpc/                        # 双向多路复用帧协议、协商式帧级 Deflate 压缩、分片写超时重置、流式预览与 ctx 取消透传
│   │   ├── pathguard/                  # 服务端根目录防逃逸守卫与 Peer 子集收窄（RestrictToSubset）
│   │   ├── netscan/                    # 本机局域网可信网卡扫描
│   │   ├── peer/                       # mTLS 配对邀请、证书指纹绑定与客户端撤销
│   │   ├── ssh/                        # Linux SSH 探测、Ed25519 验签上传、复用与 JumpServer 兼容引导
│   │   ├── server/ & client/           # 远端 RPC 服务端（含 Unix Daemon、Slim Wire 裁剪与 live UpdateRoots）与代理客户端（含本地水合与弱网心跳宽限）
│   │   └── runtime/                    # 五端共享多主机运行时管理器（含 RemoteOnly、Pause()/ResumeNow() 移动生命周期、可见性过滤与批量同步）
│   └── core/
│       ├── model/                      # RepoSummary, WorktreeInfo, FileDiff, StructuralDiff, ImageDiff, TableDiff, Event
│       ├── eventbus/                   # 线程安全异步发布/订阅总线
│       ├── gitexec/                    # 优先级调度、持久 cat-file --batch 连接池、Bundled/System/Custom Git 探测、SSH 注入、零额外二进制 AskPass IPC、Windows HideWindow
│       ├── auth/                       # 全局 Git 身份、OS Keychain HTTPS 凭证（stdin 零明文落盘）、SSH Key 列表/生成/测试
│       ├── highlight/                  # gotreesitter 18 MIT 池化单次解析全文高亮 + AST 结构分析 + 流式 chroma/v2 回退
│       ├── workspace/                  # 流式并发多仓发现（含 hidden_dirs 过滤）、分组排序、批量 fetch/pull、跨平台 kqueue/ReadDirectoryChangesW/inotify 监听、本机应用发现
│       ├── worktree/                   # Worktree 列表、批量合并探测、轻量脏检查、新建与安全清理
│       ├── branch/                     # 分支/标签 CRUD、零子进程 InProgressOperation、上游同步、Merge/Rebase/Cherry-pick/Revert、冲突续行/中止
│       ├── diff/                       # 文本/词级/AST/JSON-YAML-TOML/并行图片（SkipPixelDiff + 懒计算 ComputePixelDiff）/流式 XLSX-CSV-Mova 表格 Diff、目录与 Hunk 级操作、Commit/Push/MR
│       ├── history/                    # 分页提交图（共享 diff.Service，过滤隐藏 refs）、SHA 搜索、提交文件与区间对比
│       ├── stash/                      # Stash 列表、预览 Diff（共享 diff.Service）、Apply/Pop/Drop/Create
│       ├── gitflow/                    # 纯 Go Git Flow 配置与 Feature/Release/Hotfix 生命周期
│       ├── lfs/                        # git-lfs 状态、指针解析、单文件 Pull、Track/Untrack、Locks/Lock/Unlock 与 Prune
│       └── health/                     # .git/LFS 体检、允许列表隐藏 Refs 清理、大仓提速配置与 GC
├── cmd/
│   ├── grove-gui/                      # MyGo 原生桌面 GUI（macOS Metal + Windows 预览，多主机侧栏减噪、Remote/Git & Auth 设置页、二维码配对与 AskPass 弹窗）
│   ├── grove-mobile/                   # MyGo 原生移动端（Android / iOS 直板机与折叠屏自适应、工作区抽屉 + 历史优先 3-Tab 工作台、扫码 mTLS 配对与 4 套富媒体 Diff 透镜）
│   └── grove/                          # Bubble Tea TUI + 脚本 CLI（含 --host）+ serve.go (VS Code Sidecar) + remote_serve.go (Peer/SSH 远端服务)
└── extensions/vscode/                  # VS Code / Cursor / Windsurf / Antigravity 扩展（sunneeyang.grove-git：Col 1 多主机原生树 + React 19 Workbench & 4 Diff 透镜）
```

## 5. 共享配置（`~/.config/grove/config.toml`）

```toml
roots = ["~/Documents/work"]
max_scan_depth = 4
skip_dirs = ["node_modules", "Library", "Temp", "Build", "Builds", "vendor", "dist", "target", ".scratch"]
scan_concurrency = 12
fetch_concurrency = 8
worktree_template = "{repo}-{branch}"

[git]
source = "auto"                 # auto, bundled, system, custom
git_path = ""
ssh_key_path = ""

[ui]
font_size = 12                  # 10–18
mono_font_size = 12             # 10–20
appearance = "system"           # system, light, dark
history_sort = "date"           # date, topo
repo_sort = "group"             # group, active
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
hidden_dirs = []
pinned_repos = []
collapsed_groups = []
collapsed_hosts = []

[remote_server]
enabled = false
port = 29418
listen_addrs = []

# [[hosts]]
# id = "linux-dev"
# name = "Linux Build Box"
# kind = "ssh"                  # peer, ssh
# enabled = true
# ssh_target = "dev@build-box"
# roots = ["~/work"]
# allow_auto_start = false
# hidden_repos = []
# hidden_dirs = []
# pinned_repos = []
# collapsed_groups = []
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

## 7. 多端展示层概要
- **桌面 GUI（`cmd/grove-gui`，详参见 [DESIGN_VISUAL.md](DESIGN_VISUAL.md) 与 [docs/DESIGN_REMOTE_UI.md](docs/DESIGN_REMOTE_UI.md)）**：Grove *"Quiet Precision"* 3 栏布局（`Workspace Tree` × `Repo Navigator` × `Main Stage`），支持 macOS Metal 原生（含侧边栏 Vibrancy）与 Windows 预览，配备单行 `SubHeaderHeight` 持久化可搜索 `Host Scope` 切换器（6+ 主机筛选与 `Clear host scope`）、合并 `Sync` + `View` 操作按钮、分体式总数与琥珀脏数计数、悬停 `Focus`、Uplink Blue 远端上下文护栏（顶栏 `2px` 蓝条、蓝色远端主机胶囊、Col 2 远端主机前缀、Peer 直出 `Copy Path` / SSH `Remote SSH ▾` / Local `Open In ▾` 与持久化 Remote Quick Popover）、3 组 6 页设置中心（`Workspace` [`Hosts & Roots`, `Git & Auth`]、`Workflow` [`Workflow & Diff`, `Health & Scanning`]、`App` [`Appearance`, `Shortcuts`]）及面板内 Master-Detail 主机详情（含每主机隐藏项恢复）、渐进式披露与零卡片套卡片、全局 `⌘K` 命令面板、斜杠分支折叠树、锚定式分支拖拽 Merge/Rebase Popover、7 图标 Diff 工具栏、8 槽表格布局环缓存与懒加载 FindBar 渲染管线。
- **终端 TUI + CLI（`cmd/grove`，详参见 [DESIGN_TUI.md](DESIGN_TUI.md)）**：3 档响应式 Quiet Precision 终端驾驶舱（Wide ≥132 / Medium 96–131 / Narrow <96），涵盖多主机 4 层树、可滚动 `@` Host Switcher 弹窗（`j/k` 移动、`Enter` 选择、`0` 重置全部、`Esc/q` 关闭）、紧凑 `Repos` + 防截断 `[@All · Nh]` / `[@Host…]` 作用域徽章、跨 Dark/Light/`NO_COLOR` 的 Uplink Blue `HostRemoteBadge` 远端提示、对齐 GUI 的 6 页设置中心（支持渐进式披露）、置顶 `*` / 分组与活跃度排序 `s` / 隐藏仓与组 `x` + 折叠隐藏抽屉 / 全折叠展开 `-`+`+`、`Ctrl+K`/`:` 命令面板、全量鼠标交互、validated `refRowsCache` 与单遍 ANSI 宽度拟合、SSH 显式同意确认框与 AskPass 遮罩浮层，以及支持 `--host <id>` 的 `status / dirty / fetch / health / clean` 与 `serve / remote-serve` 子命令。
- **VS Code 系扩展（`extensions/vscode/`，详参见 [DESIGN_VSCODE.md](DESIGN_VSCODE.md)）**：以 `sunneeyang.grove-git` 发布至 Marketplace 与 Open VSX（GitHub Actions OIDC 自动发布 4 平台 VSIX），采用 Plan C「1 + 2」无缝三栏（Col 1 原生多主机 `Workspaces & Worktrees` 树，含 Host Scope、分组/活跃度排序、置顶区、隐藏仓/分组与折叠隐藏抽屉 + 主编辑区单例 React 19 `Grove Workbench` / 独立富 Diff 透镜），通过 `grove serve --stdio` JSON-RPC 2.0 驱动，配备 `--g-host-remote` Uplink Blue 顶部 `2px` 护栏与 `TopToolbar`/`RepoNavigator` 蓝色远端徽章、统一双标签 `ControlSettingsPanel`（`Hosts & Sharing` | `Git & Auth`，远端电脑优先、Peer 共享关闭态折叠、认证抽屉按需展开、齐平细线行）、非全文件 96.2% Diff 载荷裁剪、16 槽热缓存 + 写操作精确失效、O(1) 分块帧解析、两阶段 `diff.preview` 渐进渲染与流式首帧（`0.5 ms`）。
- **原生移动端（`cmd/grove-mobile` + `internal/mobile`，详参见 [docs/DESIGN_MOBILE.md](docs/DESIGN_MOBILE.md)）**：全栈 Go + MyGo Native UI（零 WebView、零本地 `git` 执行、不启用本地 Tree-sitter），支持 Android / iOS 直板机（`Compact <600dp`）与折叠屏展开内屏（`Unfolded ≥600dp`，含可拖拽分隔条与一键全幅 Diff）。采用对齐桌面端的**工作区抽屉（Col 1）+ 历史优先单仓 3-Tab（历史 / 改动 / 分支）**交互，支持扫码 mTLS 配对、系统密钥存储保护私钥、前后台 `Pause()/ResumeNow()` 连接礼仪、帧级 Deflate + Slim Wire 弱网优化、统一列距 8 色提交图、按 Hunk 暂存/丢弃、Commit/Amend/Push、分支/工作树/Stash 管理与反向 AskPass。

## 8. 安全护栏与测试策略
1. **隐藏 Refs 双重保护**：仅删除匹配 `cleanable_ref_prefixes` 且不在受保护集合中的引用；`refs/heads/*`、`refs/remotes/*`、`refs/tags/*`、`refs/stash`、`refs/orca/*`、`refs/archive/*` 代码层硬编码保护。
2. **破坏性操作防护**：Worktree 拒绝删主仓、dirty worktree 强制二次确认；目录 Discard 经 `os.Root` 防越界并仅删空父目录；`⌫ / Del` 快捷键严格校验文本焦点、弹窗与阻塞态并全路由确认框。
3. **解析与内存安全**：图片上限 `16 MiB`、XLSX 防 Zip Bomb 解压限额、AST 解析 `500 KiB / 10k 行 / 250ms / 64 MiB` 熔断、外部打开严格拒绝空值或 `-` 开头参数注入。
4. **全链路自动化测试**：`CGO_ENABLED=0 go vet ./...`、双构建模式（Chroma 兜底 + 18 MIT `gotreesitter`）全量 `-race` 套件、`internal/arch_test.go`、真实临时 Git 仓集成测试、多分辨率/深浅色/多字号无头 GUI 布局矩阵测试、6 尺寸 × 3 色彩配置（Dark / Light / `NO_COLOR`）TUI 几何与交互回归，以及 `codesign --verify --deep --strict dist/Grove.app`。
