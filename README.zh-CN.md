<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p align="center">
  <img src="assets/icon/Grove.svg" width="96" height="96" alt="Grove 图标" />
</p>

<h1 align="center">Grove</h1>

<p align="center">
  <strong>克制、高密度的 macOS 多仓库 Git 与 Worktree 工程控制面。</strong><br />
  纯 Go · 零 WebView · 零 cgo · macOS 原生 Metal GUI + Bubble Tea 终端 TUI + CLI。
</p>

<p align="center">
  <a href="https://github.com/SunneeYang/grove/releases/latest"><img src="https://img.shields.io/github/v/release/SunneeYang/grove?style=flat-square&amp;color=14B8A6" alt="最新版本" /></a>
  <img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?style=flat-square&amp;logo=go&amp;logoColor=white" alt="Go 1.27+" />
  <img src="https://img.shields.io/badge/macOS-Metal%20%E5%8E%9F%E7%94%9F-14B8A6?style=flat-square&amp;logo=apple&amp;logoColor=white" alt="macOS Metal 原生" />
  <img src="https://img.shields.io/badge/CGO__ENABLED-0-0D9488?style=flat-square" alt="零 cgo" />
  <img src="https://img.shields.io/badge/Tree--sitter-18%20%E7%A7%8D%20MIT%20%E8%AF%AD%E6%B3%95-0F766E?style=flat-square" alt="18 种 MIT Tree-sitter 语法" />
  <img src="https://img.shields.io/badge/%E4%BA%A4%E4%BA%92-GUI%20%2B%20TUI%20%2B%20CLI-334155?style=flat-square" alt="GUI + TUI + CLI" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-0D9488?style=flat-square" alt="MIT 协议" /></a>
</p>

<p align="center">
  <a href="#为什么做-grove">为什么做 Grove？</a> ·
  <a href="#界面预览">界面预览</a> ·
  <a href="#核心亮点">核心亮点</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#架构与性能">架构与性能</a> ·
  <a href="#完整参考">完整参考</a>
</p>

<br />

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/workspace-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="docs/images/workspace-light.png" />
  <img src="docs/images/workspace-dark.png" alt="Grove 三栏工作台深浅色预览" width="1440" />
</picture>

<p align="center">
  <em>三栏工作台（工作区树 × 仓库导航 × 主舞台）· 斜杠分支折叠树 · Fork 风格 7 图标 Diff 工具栏 · 8 色提交图</em><br />
  <a href="docs/images/workspace-dark.png">深色 — All Commits 与并排 Diff</a> · <a href="docs/images/workspace-light.png">浅色 — Local Changes 与提交面板</a>
</p>

---

## 为什么做 Grove？

在 AI Agent 深度参与编码后，本地工程早已变成 **20+ 个关联仓库并行**、**十余 GB 美术/配置大仓**，以及由编排器频繁创建切换的 **并发 Git Worktree**。传统单仓 Git GUI 依赖常驻轮询、手工切标签页且只擅长纯文本差异，在这种工作流下极易卡顿杂乱。

Grove 从底层出发，打造**静谧而精准（Quiet Precision）的多仓库工程控制面**：

| 核心原则 | Grove 的实现 |
| :--- | :--- |
| **原生 Metal，零臃肿** | macOS 原生 [MyGo](https://github.com/egoist/mygo) Metal GUI + Bubble Tea TUI + 脚本化 CLI 共享一套 `CGO_ENABLED=0` 纯 Go 核心（`internal/core`），配备侧边栏毛玻璃与克制 GPU 动画。 |
| **事件驱动，零空闲轮询** | 批量注册 macOS `kqueue` `.git` 监听，自动过滤 `refs/orca/*` 等 Agent 检查点噪声，只刷新受影响仓库，交互操作始终优先于后台扫描。 |
| **全内置富媒体与语义 Diff** | 零第三方工具依赖：单二进制自带 **18 种 MIT Tree-sitter 语法**、异步 AST 结构与移动块对照、JSON/YAML/TOML 键路径语义 Diff、Metal 原生图片 Diff 与纯 Go XLSX/CSV/Mova 表格 Diff。 |

---

## 界面预览

<table>
  <tr>
    <td width="50%">
      <a href="docs/images/palette-dark.png">
        <img src="docs/images/palette-dark.png" alt="全局 Cmd+K 命令面板" />
      </a>
      <p align="center"><strong>全局命令面板（<code>⌘K</code>）</strong><br />模糊秒切仓库、关联 Worktree、分支（跳转与检出）、工作区命令与主题。</p>
    </td>
    <td width="50%">
      <a href="docs/images/workspace-light.png">
        <img src="docs/images/workspace-light.png" alt="浅色模式 Local Changes 与 7 图标 Diff 工具栏" />
      </a>
      <p align="center"><strong>Local Changes 与 Diff 工作台</strong><br />全高 Unstaged/Staged 分栏、Fork 风格 7 图标 Diff 工具栏、可点击展开行与 Commit 分裂按钮。</p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/settings-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/settings-light.png" />
        <img src="docs/images/settings-dark.png" alt="重新设计的设置中心深浅色预览" />
      </picture>
      <p align="center"><strong>精修设置中心与弹窗工艺</strong><br />可视化主题缩略卡、双栏字号滑块与实时 Diff 预览，渐变边框与分层高光阴影（<a href="docs/images/settings-dark.png">深色</a> · <a href="docs/images/settings-light.png">浅色</a>）。</p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/tui-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/tui-light.png" />
        <img src="docs/images/tui-dark.png" alt="Grove 2.0 TUI 三栏终端驾驶舱深浅色预览" />
      </picture>
      <p align="center"><strong>Grove 2.0 TUI 驾驶舱</strong><br />1:1 Quiet Precision 终端体验，支持分支折叠树、<code>Ctrl+K</code> 命令面板、Diff 内 <code>/</code> 查找、Minimap 拖拽与富 Diff（<a href="docs/images/tui-dark.png">深色</a> · <a href="docs/images/tui-light.png">浅色</a>）。</p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <a href="docs/images/tools-dark.png">
        <img src="docs/images/tools-dark.png" alt="本机已安装应用选择器与 Diff 开关" />
      </a>
      <p align="center"><strong>可配置 Open In 与 Diff 偏好</strong><br />自动发现本机 IDE、终端与 Git GUI，实时同步多编辑器菜单与大文件保护阈值。</p>
    </td>
    <td width="50%">
      <a href="docs/images/onboarding-dark.png">
        <img src="docs/images/onboarding-dark.png" alt="首次启动选择工作目录引导" />
      </a>
      <p align="center"><strong>首次启动引导</strong><br />未配置工作目录时自动弹出，调用 macOS 原生 <code>NSOpenPanel</code> 多选目录后再开始扫描。</p>
    </td>
  </tr>
</table>

---

## 核心亮点

### 1. 多仓总览与 Worktree 一等公民
- **分组工作区树** — 递归发现仓库并按一级目录分组，支持拖拽分组标题重排并自动持久化，支持 `All / Dirty / WT / Health` 即时筛选。
- **Worktree 全生命周期** — 树形展开所有关联 Worktree 与 `merged / prunable` 徽章，支持右键菜单（含失效 Worktree 复制路径与移除）；内置 16 槽热缓存极速切换；安全删除默认拦截未提交改动并禁止误删主工作树。
- **可取消批量同步** — 全局 `Fetch All`（`⌥⇧⌘F`）与 `Pull All FF`（`⌥⇧⌘L`），配备标题栏实时进度条、随时 `Stop` 取消与可点击跳转失败/跳过仓库的批量报告弹窗。

### 2. 全内置纯 Go 富媒体与语义 Diff 引擎（零外部依赖）
全部 Diff 计算在后台 goroutine 异步执行并支持随时 `cancel`，底层依托**持久 `git cat-file --batch` 连接池**、前后台优先级调度、单次解析 Tree-sitter 复用、流式超大 Diff/XLSX 解析与字节限额 LRU 缓存；大文件、图片与表格采用**两阶段渐进渲染**——首屏秒出原始文本或早期预览，后台无缝叠加语法高亮、AST 结构分析与像素热图，全程不丢滚动位置。

| 能力模块 | 内置特性 |
| :--- | :--- |
| **全文 Tree-sitter 高亮 + 词级 Diff** | 内嵌 18 种 MIT 许可 `gotreesitter` 语法（`go / ts / tsx / js / c_sharp / lua / python / rust / c / cpp / json / yaml / toml / html / css / proto / sql / bash`），冷门扩展名无缝流式回退 Chroma；配对增删行自动叠加行内词级高亮。 |
| **AST 结构分析与移动块原位对照** | 自动识别 `Formatting only` 与 `Comments only`（支持 `Fmt / Cmt` 一键过滤）、补全 Hunk 所属函数/类作用域头，并检测顶层函数/类移动（纯移动或移动中修改），支持内联 **Compare with original** 原行号对照。 |
| **JSON / YAML / TOML 键路径语义 Diff** | 支持 `Text \| Semantic` 切换，忽略键序与缩进噪声，直出规范化路径差异（如 `ui.font_size: 12 → 15`）。 |
| **Metal 原生图片 Diff** | 后台并发解码 `.png / .jpg / .webp / .gif / .bmp / .svg`，带棋盘格透明底、双侧图注、**Fit / 100%** 缩放，支持 **Side-by-Side 并排**、**Onion Skin 叠层滑块** 与按需计算的纯 Go **Pixel Diff 像素差热图**。 |
| **纯 Go XLSX / CSV / Mova 表格 Diff** | 标准库流式解析 `.xlsx / .csv / .tsv`（含防 Zip Bomb 限额），自动识别 **Standard / Mova 四行表头**（字段名行自动提升为主表头）**/ Vertical 竖表 / Headerless 无表头**，支持自动主键与组合主键、移动行标记、Sheet 切换、内容自适应列宽与溢出单元格堆叠对照、`Changed Only` 变更行/列过滤、`Table \| Raw Text`、单元格详情检查器（GUI `Esc`/`⌘C`、TUI `y`/`Y` 复制新旧值）与顶栏 `Format / Key` 手动切换。 |
| **阅读增强** | Fork 风格 7 图标 Diff 工具栏（**忽略空白 / 显示不可见字符 / 自动换行 / 减少与增加上下文 / 显示完整文件 / 并排视图** `⌘D`）、Diff 内 `FindBar` 查找（`⌥⌘F`）、纯代码选区复制（`⌘C`，显示不可见字符时仍自动还原原始 Tab/空格）、`↑/↓` 变更块跳转、可点击未变区域展开行、Table/LFS/Image/Semantic 统一顶栏，以及右侧 `10px` 概览条（实时视口滑块 + 拖拽定位）。 |

### 3. Fork 级 Git 工作流、表面工艺与安全护栏
- **全局命令面板（`⌘K`）与 macOS 原生质感** — 模糊搜索仓库、关联 Worktree、分支（跳转 + 检出）、工作区命令与主题切换；支持 macOS 左侧栏原生毛玻璃（Vibrancy）透传、克制 GPU 过渡动画、活跃窗格焦点层级、统一 Pull/Commit 分裂按钮与可交互中央状态胶囊。
- **All Commits、分支折叠树与分支操作** — 限定 `--branches --remotes --tags HEAD`（过滤隐藏 agent refs）、斜杠分支自动归组为可折叠目录树、8 色提交图、SHA/消息搜索（`⌘F`）、双击检出（自动提示 `Stash & Switch` 或 `Jump to Worktree`）、分支拖拽锚定式 **Merge / Rebase** 气泡菜单、删除本地分支可选同步删除同名远端分支，以及 `⇧` / `⌘` 点击区间对比。
- **Local Changes 与精修确认弹窗** — 左全高 `Unstaged / Staged` 上下分栏与批量变更操作栏、目录级 Stage / Unstage / 确认 Discard（含 `os.Root` 安全清理空未跟踪目录）、Hunk 级 `Stage Hunk` 与带确认框的 `Discard Hunk`、Amend 自动回填提交说明（`>72` 字符预警）、列表多选（`⌘A`/`⌘C`）、带焦点守卫的全局 `⌫ / Del` 确认删除，以及带结构化目标上下文卡与高对比危险主按钮的全新确认弹窗。
- **Git Flow、Git LFS 与健康保养** — 纯 Go Git Flow、`git-lfs` 状态/指针卡/锁/清理、仓库体积与大仓提速体检；硬编码永不误删 `refs/heads/*`、`refs/remotes/*`、`refs/tags/*`、`refs/stash`、`refs/orca/*`、`refs/archive/*`。
- **对齐 Fork 2.72 且可实时自定义的快捷键** — 默认键位对齐 Fork 2.72（`⌘1`/`⌘2`、`⌘0`、`⌘S`、`⇧⌘L`/`⇧⌘P`/`⇧⌘H`、`⌘↩`/`⇧⌘↩`）；支持在 **设置 → Keyboard Shortcuts**（`⌘/`）点击录制改绑或清空、冲突拒绝提示，并即时同步窗口、顶部菜单栏、托盘菜单、全局热键与 Tooltip，以差量 `[shortcuts]` 写入 `config.toml`。

### 4. Grove 2.0 终端驾驶舱与 CLI
直接运行 `bin/grove` 即可进入与 GUI 同品质标准的 **Quiet Precision** 三档响应式 Bubble Tea 驾驶舱（`Wide ≥132` / `Medium 96–131` / `Narrow <96`）：内置 **`Ctrl+K` / `:` 命令面板**（支持仓库/Worktree/分支模糊跳转与检出）、**斜杠分支折叠树**、**工作区分组折叠**、**`\` 主舞台快速切换**、**全量鼠标点击/拖拽/滚轮**（含 Minimap 拖拽与可点击顶栏/内联条）、**`,` 终端内设置与首次引导**、**暗化遮罩浮层**、**动态 `o` Open In 选择器**、**Fork 风格 `Unstaged → Staged` 目录级与 Hunk 级丢弃**、删除本地分支可选同步删远端、**macOS `kqueue` 实时刷新** 与并行 `repoCache`/`diffCache`/缓存 ANSI 图片缩略图，以及完整的纯 Go **词级 / AST 结构与移动块 / JSON-YAML-TOML 语义 / XLSX-Mova 表格 / TrueColor 半块图片 Diff + Diff 内 `/` 查找 + 1 列 Minimap**；同时保留 `status / dirty / fetch / health / clean` 子命令无缝接入脚本。

---

## 快速开始

**环境要求**：macOS 13+（Apple Silicon `arm64` 或 Intel `amd64`）、系统 `git`（可选：`git-lfs`、`lazygit`）。

### 方式一：下载预编译 Release

前往 [GitHub Releases](https://github.com/SunneeYang/grove/releases/latest) 下载对应架构的压缩包：

- **macOS GUI（`Grove.app`）**：下载 `Grove-v*-darwin-arm64.zip`（Apple Silicon）或 `Grove-v*-darwin-amd64.zip`（Intel），解压后将 `Grove.app` 拖入 `/Applications`。
  > 预编译包为 ad-hoc 签名（未经 Apple 公证），首次打开若遇到 macOS 安全性拦截，执行以下命令解除隔离即可：
  > ```sh
  > xattr -dr com.apple.quarantine /Applications/Grove.app
  > ```
- **终端 TUI / CLI（`grove`）**：下载 `grove-cli-v*-darwin-arm64.tar.gz` 或 `grove-cli-v*-darwin-amd64.tar.gz`，解压后将 `grove` 放入 `$PATH`（如 `/usr/local/bin/grove`）。

### 方式二：从源码编译

需要 Go `1.27.4+`。

```sh
git clone https://github.com/SunneeYang/grove.git
cd grove
make build             # 编译 bin/grove（TUI/CLI）与生产模式 bin/grove-gui（18 种 MIT Tree-sitter 语法）
make app               # 打包并 ad-hoc 签名 dist/Grove.app
open dist/Grove.app    # 启动 macOS GUI（首次无配置时会先引导选择工作目录）
bin/grove              # 启动终端驾驶舱
```

如需常驻安装，将 `dist/Grove.app` 拖入 `/Applications` 即可。

---

## 架构与性能

```mermaid
flowchart LR
    GUI["cmd/grove-gui\nMyGo 原生 Metal UI\nDynamicOn · SVG · 菜单栏 · 托盘"]
    TUI["cmd/grove\nBubble Tea TUI + CLI\n命令面板 · 鼠标 · repoCache · kqueue"]

    subgraph CORE["internal/core（100% 独立纯 Go · CGO_ENABLED=0）"]
        WS["workspace\n流式扫描 · 批量同步 · kqueue · 本机应用发现"]
        WT["worktree & branch\nWorktree · 分支/标签 · 零子进程状态探测"]
        DIFF["diff & highlight\n单次解析 18 MIT TS · LRU · 流式 XLSX"]
        HIST["history · stash · gitflow · lfs · health"]
        EXEC["gitexec & eventbus\n2 级优先级调度 · 持久 cat-file 连接池"]
    end

    GUI --> CORE
    TUI --> CORE
    WS --> EXEC
    WT --> EXEC
    DIFF --> EXEC
    HIST --> EXEC
```

| 架构层 | 性能与工程护栏 |
| :--- | :--- |
| **Core 与 Git I/O** | 2 级优先级信号量（前台预留 + `WithBackground`）、4 仓持久 `git cat-file --batch` 连接池、流式多根并发发现、零子进程 `InProgressOperation`、路径缓存+批量注册 `kqueue` 监听。 |
| **Diff 与高亮引擎** | 池化单次解析 `gotreesitter`、流式超大 Diff（零临时文件）与流式 XLSX 解析、并行图片/表格/Patch 管线，以及字节限额 LRU 缓存（`32 MiB` 表格 / `16 MiB` Blob）。 |
| **macOS GUI** | 域级修订号（`Sidebar`/`Refs`/`Changes`/`Shortcuts`）+ `ui.DynamicOn` / `ui.NewSelector`、预解析 `*ui.SVG` 恢复 `copyMoved` 滚动快路径、结构共享 `RenderSnapshot()`、`ListTags` 异步解耦、16 槽不可变 Diff 缓存 + 100ms 空闲预取，以及 `-trimpath` / `mygo_noinspector` 生产构建。 |
| **终端 TUI** | 6 路并行 `loadRepo`、合并式异步 `RepoWatcher.SetRepos`（写后 450ms 回声抑制）、16 槽 `repoCache`、16 槽 `tuiDiffCache`，以及 6 槽 ANSI 半块图片缩略图缓存。 |

- **严格分层守卫（`internal/arch_test.go`）**：`internal/core/*` 严禁依赖任何 UI 框架；`cmd/*` 严禁直调 `git`/`git-lfs`；拒绝 `libgit2`，始终通过有界并发调用系统 Git。
- **纯净许可**：`Makefile` 仅勾选 18 个经核验的 MIT `gotreesitter` 语法包并启用 `gotreesitter_no_copyleft`，不包含任何上游 GPL 语法。

---

## 完整参考

<details>
<summary><strong>GUI 快捷键速查（默认对齐 Fork 2.72 · 支持自定义）</strong></summary>

所有应用内命令与全局热键均可在 **设置 → Keyboard Shortcuts**（`⌘/`）点击录制改绑或按 `⌫` 清空，即时同步窗口、顶部菜单栏、托盘菜单与全部 Tooltip；改动仅以差量覆盖写入 `config.toml` 的 `[shortcuts]`。

| 默认快捷键 | 功能 |
| :--- | :--- |
| `⌘K` | 全局命令面板（仓库、Worktree、分支、命令、主题模糊搜索） |
| `⌘1` / `⌘2` | 切换 Local Changes*（再按聚焦提交框）* / All Commits*（再按跳到 HEAD）* |
| `⌘0` | 跳到 HEAD |
| `⌘P` / `⌘B` / `⌘F` / `⌥⌘F` | 搜索仓库 / 过滤分支与标签 / 搜索提交消息或 SHA / Diff 内查找（`FindBar`） |
| `⌘D` / `⌘A` / `⌘C` / `Esc` | 切换并排 Diff / 列表全选 / 复制代码或选区 / 关闭弹窗、浮层或 Compare 模式 |
| `⌘R` / `⇧⌘R` | 刷新当前仓库 / 刷新全部仓库 |
| `⇧⌘F` / `⇧⌘L` / `⇧⌘P` | Fetch / Pull*（默认 Rebase）* / Push |
| `⌥⇧⌘F` / `⌥⇧⌘L` | 全局 Fetch All / 全局 Pull All*（仅 Fast-Forward）* |
| `⇧⌘H` | Stash 储藏 |
| `⌘S` / `⌥⇧⌘S` / `⇧⌘U` | 暂存或取消暂存选中文件 / 全部暂存 / 全部取消暂存 |
| `⇧⌘D` / `⌫ / Del` | 带确认框丢弃选中文件*（`⌫ / Del` 同步支持删除选中分支 / 标签 / Stash / Worktree）* |
| `⇧⌘C` / `⌘↩` / `⇧⌘↩` | 聚焦提交框 / 提交或 Amend / 提交并推送 |
| `⇧⌘B` / `⇧⌘G` | 新建分支 / 新建标签 |
| `⇧⌘O` / `⌃⌘T` / `⌃⌘O` | 用默认编辑器打开 / 在终端打开 / 在 Finder 中显示 |
| `⇧⌘M` / `⇧⌘E` | 发起 MR 或 PR / 仓库健康体检 |
| `⌘=` / `⌘-` / `⌥⌘0` | 放大 / 缩小 / 重置界面与代码字号 |
| `⌘,` / `⌘/` / `⌥⌘G` | 设置中心 / 快捷键设置 / 全局唤起或隐藏 Grove |

*默认未绑定（可在设置页自由绑键）：`Toggle Workspace Tree`、`Toggle Repo Navigator`、`Toggle File Tree / Flat`、`New Worktree…`、`Git LFS…`、`Push All Tags` 与 `Open in External Git GUI`。*

</details>

<details>
<summary><strong>CLI 子命令与 TUI 键位</strong></summary>

#### CLI 命令
| 命令 | 作用 |
| :--- | :--- |
| `bin/grove [group]` | 打开 Bubble Tea 终端驾驶舱 |
| `bin/grove status [group]` | 输出仓库状态、领先/落后计数与 Worktree |
| `bin/grove dirty [group]` | 仅输出有本地改动或未同步的仓库 |
| `bin/grove fetch [group]` | 并发 fetch 并清理失效远端跟踪分支 |
| `bin/grove health [group]` | 体检 `.git`/LFS 体积、Worktree、隐藏 Refs 与提速配置 |
| `bin/grove clean [options] [group]` | 执行保养（支持 `--dry-run`、`--prune-lfs`、`--prune-worktrees`、`--perf-config`、`--clean-agent-refs`、`--full-gc`） |

#### TUI 键位（默认对齐 Lazygit）
| 按键 | 区域 | 作用 |
| :--- | :--- | :--- |
| `Ctrl+K` / `:` / `,` / `!` | 全局 | 命令面板（仓库/Worktree/分支跳转与命令，`Ctrl+N/P/J/K`）/ 设置中心 / 错误详情或批量同步报告 |
| `1` / `2` / `3` / `Tab` / `\` | 全局 | 聚焦工作区 / 仓库导航 / 主舞台 / 循环子窗格 / 切换 Local Changes ↔ All Commits（支持鼠标点击、拖拽与滚轮） |
| `[` / `]` / `z` / `/` / `y` / `Esc` | 全局 | 显隐侧栏 / 全屏缩放当前窗格 / 上下文或 Diff 内查找（`n`/`N`）/ 跨窗格统一复制 / 取消或关闭 |
| `j` / `k` / `Space` / `Enter` | 列表 | 上下移动 / Checkout、应用 Stash 或文件·目录暂存 / 折叠分组·目录、打开、跳到图谱或查看 Commit 文件 |
| `g` / `0` / `d` / `W` / `w` / `B` | 工作区 | 轮换分组 / 全部显示 / 仅看脏仓 / 仅看多 Worktree / Worktree 管理器 / 批量同步 |
| `M` / `r` / `f` / `R` / `d` / `T` | Refs | Merge / Rebase / Fast-forward / 重命名分支 / 删除分支*（可选删同名远端）*·标签或丢弃 Stash / 打 Tag（`g` Pop，`P`/`U` 推 Tag） |
| `v` / `X` / `g` / `C` / `t` / `T` | Commits | 标记对比 `A ↔ B` / 互换对比 / Reset / Cherry-pick / Revert / 打 Tag（`Space` Checkout，`Enter` 看文件） |
| `a` / `c` / `A` / `d` / `D` / `s` / `` ` `` | Local Changes | 切换全选暂存（`u` 全部取消）/ Commit*（`Ctrl+P` 提交并推送、`Ctrl+W` 删词）* / Amend / 丢弃文件·目录 / 全部丢弃 / Stash（`S` 单文件）/ 树·平铺 |
| `/` / `n` / `N` / `d` / `w` / `f` / `I` / `m` / `t` / `V` | Diff | Diff 内查找与上下跳转 / 丢弃未暂存 Hunk / 忽略空白 / 隐藏格式块（`Fmt`）/ 忽略注释块（`Cmt`）/ 移动块抽屉 / 语义或纯文本 / 并排 Diff |
| `e` / `+` / `-` / `←` / `→` | Diff 与表格 | 展开上下文 `+20` / 全部展开 / 折叠 / 横向平移（`^` 复位；表格 `d`/`D` 变更行·列、`m` 多行表头、`f`/`K` 格式·主键、`y`/`Y` 复制新·旧值；图片热图 `v`） |
| `f` / `p` / `P` / `R` / `Ctrl+R` | 当前仓库 | Fetch（全局 `F`）/ Pull 策略选择 / Push / 刷新当前仓 / 全量重扫 |
| `o` / `E` / `G` / `L` / `H` | 工具 | 动态 `Open In` 选择器 / `lazygit` / Git Flow / Git LFS / 健康体检（冲突中 `C` 继续 / `A` 中止） |

</details>

<details>
<summary><strong>完整配置文件（<code>~/.config/grove/config.toml</code>）</strong></summary>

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
order = ["projects", "tools", "other"]
hidden_repos = []

# 可选：GUI 快捷键差量覆盖（跨平台 CmdOrCtrl 写法；"" 表示显式禁用）
# [shortcuts]
# toggle_workspace_tree = "Alt+CmdOrCtrl+1"
# global_toggle_window = ""
```

</details>

<details>
<summary><strong>开发、测试与设计文档</strong></summary>

```sh
CGO_ENABLED=0 go vet ./...
make test                                        # 18 种 MIT Tree-sitter 语法全量 -race 测试与架构守卫
CGO_ENABLED=0 go test -race ./...                # Chroma 回退模式全量 -race 测试
make bench                                       # 合成与真实工作区扫描基准（支持 GROVE_BENCH_ROOT=...）
make build && make app
codesign --verify --deep --strict dist/Grove.app
```

- [需求与架构设计（`DESIGN.md`）](DESIGN.md)
- [macOS GUI 视觉与交互规范（`DESIGN_VISUAL.md`）](DESIGN_VISUAL.md)
- [终端 TUI 设计规范（`DESIGN_TUI.md`）](DESIGN_TUI.md)
- [领域术语表（`GLOSSARY.md`）](GLOSSARY.md)
- [ADR 0001：对齐 Fork 2.72 且可自定义的 GUI 快捷键](docs/adr/0001-fork-aligned-customizable-gui-shortcuts.md)

</details>

---

## 开源协议

基于 [MIT License](LICENSE) 开源发布。
