<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<br />

<p align="center">
  <img src="assets/icon/Grove.svg" width="92" height="92" alt="Grove 图标" />
</p>

<h1 align="center">Grove</h1>

<p align="center">
  <strong>一套无头纯 Go Git 引擎，驱动五端精密工作面，贯通本机与多台远端主机。</strong><br />
  面向多主机、多仓库、并发 AI Worktree、策划配置表与美术资产的工程控制面——<br />
  统一交付原生桌面 GUI、原生移动端（Android &amp; iOS）、VS Code 系扩展、终端驾驶舱 TUI 与脚本化 CLI。
</p>

<p align="center">
  <a href="https://github.com/SunneeYang/grove/releases/latest"><img src="https://img.shields.io/github/v/release/SunneeYang/grove?style=flat-square&amp;color=14B8A6&amp;labelColor=181A1F" alt="最新版本" /></a>
  <img src="https://img.shields.io/badge/%E5%B9%B3%E5%8F%B0-macOS%20%C2%B7%20Windows%20%C2%B7%20Linux%20%C2%B7%20Android%20%C2%B7%20iOS-0D9488?style=flat-square&amp;labelColor=181A1F" alt="macOS、Windows、Linux、Android 与 iOS" />
  <img src="https://img.shields.io/badge/%E4%BA%94%E7%AB%AF-GUI%20%C2%B7%20Mobile%20%C2%B7%20VS%20Code%20%C2%B7%20TUI%20%C2%B7%20CLI-0F766E?style=flat-square&amp;labelColor=181A1F" alt="五端形态" />
  <img src="https://img.shields.io/badge/%E7%BA%AF%20Go-CGO__ENABLED%3D0-334155?style=flat-square&amp;labelColor=181A1F" alt="纯 Go 零 cgo" />
  <img src="https://img.shields.io/badge/Tree--sitter-18%20%E7%A7%8D%20MIT%20%E8%AF%AD%E6%B3%95-334155?style=flat-square&amp;labelColor=181A1F" alt="18 种 MIT Tree-sitter 语法" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-0D9488?style=flat-square&amp;labelColor=181A1F" alt="MIT 协议" /></a>
</p>

<p align="center">
  <a href="#五端形态一套核心">五端形态</a> ·
  <a href="#界面预览">界面预览</a> ·
  <a href="#核心能力">核心能力</a> ·
  <a href="#vs-code-系扩展">VS Code 扩展</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#架构与实测性能">架构与性能</a> ·
  <a href="#完整参考">完整参考</a>
</p>

<br />

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/workspace-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="docs/images/workspace-light.png" />
  <img src="docs/images/workspace-dark.png" alt="Grove 多主机三栏工作台深浅色预览" width="1440" />
</picture>

<p align="center">
  <sub>Quiet Precision 多主机三栏工作台（多主机编队 × 仓库导航 × 主舞台）· Uplink Blue 远端护栏 · 紧凑 <code>All Hosts ▾</code> 切换器 · 8 色提交图<br />
  <a href="docs/images/workspace-dark.png">深色 — 多主机工作台、提交图与并排 Diff</a> · <a href="docs/images/workspace-light.png">浅色 — Local Changes、Commit Composer 与 7 图标 Diff 工具栏</a></sub>
</p>

<br />

---

## 为什么做 Grove？

AI Agent 深度参与编码后，日常开发早已从单仓库演变为 **20+ 关联仓库并行**、**十余 GB 美术/配置大仓**、**并发 Git Worktree**，以及**分布在 macOS、Windows 与 Linux 多台机器上的研发环境**。传统单仓 GUI 依赖常驻轮询、容易被隐藏 Agent refs 污染提交图，面对 `.xlsx` 配置表和图片更是只剩一句 `Binary files differ`。

Grove 从底层出发坚持 **Quiet Precision**：零空闲轮询、零 `cgo`、零 `libgit2`，以一套彻底无头化的纯 Go 引擎（`internal/app` + `internal/core` + `internal/remote`）驱动五端，桌面版开箱内置 `Git 2.56.1` · `Git LFS 3.8.1` · `GCM 2.9.1`。

---

## 五端形态，一套核心

五端共享同一套 `internal/app` 工作流、`internal/remote/runtime` 多主机远程引擎、有界热缓存、`~/.config/grove/config.toml`、系统钥匙串凭证与零额外二进制交互式 AskPass IPC。

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>原生桌面 GUI</strong> <sub>macOS Metal · Windows 预览</sub><br />
      <p>基于 <a href="https://github.com/egoist/mygo">MyGo</a> 原生 GPU 直绘（零 WebView），配备 macOS 侧边栏毛玻璃、单行可搜索 <code>All Hosts ▾</code> 切换器、Uplink Blue 远端上下文护栏、移动端二维码配对、3 组 6 页设置中心与面板内主机详情、<code>⌘K</code> 全局命令面板、分支拖拽 Merge/Rebase 与内置 Git/LFS/GCM。</p>
    </td>
    <td width="50%" valign="top">
      <strong>VS Code 系扩展</strong> <sub>VS Code · Cursor · Windsurf · Antigravity</sub><br />
      <p>原生侧栏 + 主工作台无缝三栏：原生 Primary Sidebar 承载本机与远端 <code>Workspaces &amp; Worktrees</code> 编队树（支持 Host Scope、置顶、活跃度排序与隐藏抽屉），主编辑区 React 19 工作台配备 Uplink Blue 远端护栏、统一双标签控制设置（<code>Hosts &amp; Sharing</code> | <code>Git &amp; Auth</code>）、<code>Repo Navigator + Flow ▾</code> 与 <code>Main Stage</code>，底层由 <code>grove serve --stdio</code> 驱动。</p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <strong>终端驾驶舱 TUI</strong> <sub>Bubble Tea · 全量鼠标</sub><br />
      <p>三档响应式终端工作台（<code>Wide ≥132</code> / <code>Medium 96–131</code> / <code>Narrow &lt;96</code>），完整支持多主机树、<code>@</code> 可滚动 Host Switcher 弹窗与 <code>[@All · Nh]</code> 作用域徽章、Uplink Blue 远端提示、对齐 GUI 的 6 页设置中心、<code>Ctrl+K</code> 命令面板、斜杠分支树、AskPass、Minimap 拖拽及半块图片/表格 Diff。</p>
    </td>
    <td width="50%" valign="top">
      <strong>脚本化 CLI 与远端 Agent</strong> <sub>自动化 · Linux SSH</sub><br />
      <p>调用 <code>grove [--host &lt;id&gt;] status / dirty / fetch / health / clean</code> 融入脚本流水线，通过 <code>grove serve --stdio</code> 驱动 VS Code 扩展，或通过 <code>grove remote-serve</code> 提供远端托管服务。</p>
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <strong>原生移动端 App（Grove Mobile）</strong> <sub>Android &amp; iOS · 直板机与折叠屏 · 纯远端</sub><br />
      <p>基于 <a href="https://github.com/egoist/mygo">MyGo</a> 原生 Metal / OpenGL ES 渲染、零本地 Git 执行。按屏宽自适应直板机（<code>&lt;600dp</code>）与折叠屏展开内屏（<code>≥600dp</code> 可拖拽主从分栏 + 全幅 Diff），采用对齐桌面端的<strong>工作区抽屉 + 历史优先单仓 3-Tab 工作台</strong>（<code>历史</code> · <code>改动</code> · <code>分支</code>）。支持桌面二维码 mTLS 配对与系统密钥库保护私钥、弱网帧级 Deflate 压缩与 Slim Wire 本地水合、按 Hunk 暂存/丢弃、Commit/Amend/Push、分支/工作树/Stash 操作、代码/表格/图片 Diff 透镜与反向 AskPass。</p>
    </td>
  </tr>
</table>

---

## 界面预览

<table>
  <tr>
    <td width="50%">
      <a href="docs/images/vscode-dark.png">
        <img src="docs/images/vscode-dark.png" alt="VS Code 工作台深色模式 — 提交图与语义 AST Diff" />
      </a>
      <p align="center"><strong>VS Code 工作台 — 提交图与语义 AST Diff</strong><br /><sub>原生编队侧栏、Git Flow、8 色 SVG 提交图、移动块对照与 Minimap。</sub></p>
    </td>
    <td width="50%">
      <a href="docs/images/vscode-light.png">
        <img src="docs/images/vscode-light.png" alt="VS Code 工作台浅色模式 — 远端 Peer Uplink Blue 护栏与 Mova 四行表格 Diff" />
      </a>
      <p align="center"><strong>VS Code 工作台 — 远端 Peer 与 Mova 表格 Diff</strong><br /><sub>远端 Peer 的 Uplink Blue 顶部护栏、100% VS Code Light+ 主题桥接与 Mova 四行 <code>.xlsx</code> 透镜。</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <a href="docs/images/palette-dark.png">
        <img src="docs/images/palette-dark.png" alt="全局 Cmd+K 命令面板" />
      </a>
      <p align="center"><strong>全局命令面板（<code>⌘K</code>）</strong><br /><sub>模糊秒切仓库、关联 Worktree、分支（跳转/检出）、命令与主题。</sub></p>
    </td>
    <td width="50%">
      <a href="docs/images/workspace-light.png">
        <img src="docs/images/workspace-light.png" alt="浅色模式 Local Changes、Commit Composer 与 7 图标 Diff 工具栏" />
      </a>
      <p align="center"><strong>Local Changes、提交面板与 7 图标 Diff 栏</strong><br /><sub>全高 Unstaged/Staged 分栏、Commit Composer、未变区展开与 7 图标 Diff 工具栏。</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/settings-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/settings-light.png" />
        <img src="docs/images/settings-dark.png" alt="3 组 6 页设置中心 — Hosts & Roots（深色）与 Appearance（浅色）" />
      </picture>
      <p align="center"><strong>3 组 6 页设置中心与面板内主机详情</strong><br /><sub><code>Hosts &amp; Roots</code>（<a href="docs/images/settings-dark.png">深色</a>）与 <code>Appearance</code>（<a href="docs/images/settings-light.png">浅色</a>），渐进式披露、齐平细线行与实时 Diff 预览。</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/tui-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/tui-light.png" />
        <img src="docs/images/tui-dark.png" alt="终端驾驶舱 TUI — Host Switcher 作用域徽章 [@All · 3h] 与 Uplink Blue 远端提示" />
      </picture>
      <p align="center"><strong>终端驾驶舱 TUI — 多主机与富 Diff</strong><br /><sub>Host Switcher 作用域徽章（<code>[@All · 3h]</code>）、Uplink Blue 远端提示与鼠标 Minimap（<a href="docs/images/tui-dark.png">深色</a> · <a href="docs/images/tui-light.png">浅色</a>）。</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <a href="docs/images/mobile-phone.png">
        <img src="docs/images/mobile-phone.png" alt="Grove Mobile 手机端 — 工作区抽屉、历史优先三页签工作台与逐段代码 Diff" />
      </a>
      <p align="center"><strong>Grove Mobile — 手机端工作区抽屉、历史与代码 Diff</strong><br /><sub>对齐桌面端的工作区抽屉、单仓 3-Tab（历史 · 改动 · 分支）与逐 Hunk 暂存/丢弃。</sub></p>
    </td>
    <td width="50%">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/mobile-fold-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/images/mobile-fold-light.png" />
        <img src="docs/images/mobile-fold-dark.png" alt="Grove Mobile 折叠屏展开内屏 — 自适应分栏工作台、并排 Diff 与内联提交栏" />
      </picture>
      <p align="center"><strong>Grove Mobile — 折叠屏展开分栏工作台</strong><br /><sub>52dp 侧轨、可拖拽主从分栏、并排 Diff 与可折叠提交栏（<a href="docs/images/mobile-fold-dark.png">深色</a> · <a href="docs/images/mobile-fold-light.png">浅色</a>）。</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <a href="docs/images/tools-dark.png">
        <img src="docs/images/tools-dark.png" alt="Workflow & Diff 设置页 — 同步默认项、统一 Diff 显示与自动发现外部应用" />
      </a>
      <p align="center"><strong><code>Workflow &amp; Diff</code> — 同步、Diff 与外部应用</strong><br /><sub>Pull / 历史默认策略、单一 Diff 显示控制及 macOS / Windows 自动发现外部应用。</sub></p>
    </td>
    <td width="50%">
      <a href="docs/images/onboarding-dark.png">
        <img src="docs/images/onboarding-dark.png" alt="首次启动选择工作目录引导" />
      </a>
      <p align="center"><strong>首次启动引导</strong><br /><sub>无配置时自动引导通过系统原生文件夹选择器添加工作目录。</sub></p>
    </td>
  </tr>
</table>

---

## 核心能力

### 1. 多主机编队、侧栏减噪与 Worktree 一等公民
- **多主机远程控制面与弱网协议优化** — 在同一棵 `Host → Group → Repo → Worktree` 树中纳管本机仓库、**macOS / Windows 局域网 Peer 主机**（6 位邀请码或二维码扫描 mTLS 配对，支持多目录子集收窄）以及 **Linux SSH 服务器**（纯 Go 探测、Ed25519 验签自动上传/复用 Agent、`inotify` 实时监听、Unix 守护进程复用，兼容 `~/.ssh/config`、`ProxyJump` 与 JumpServer），GUI / 移动端 / VS Code / TUI / CLI（`--host`）全端贯通。通过能力协商支持帧级 **Deflate 压缩**、**Slim Wire** 精简载荷与本地提交图/高亮水合、紧凑表格/缩放图片预览、分片写超时重置及弱网心跳宽限。
- **高信噪比侧栏管理（GUI · VS Code · TUI 全端一致）** — 支持 **Host Scope** 切换（查看全部或聚焦单台主机）、按主机**置顶常用仓**、**分组 / 活跃度**一键切换排序、一键全折叠/展开、**隐藏单仓或整个目录**（`hidden_repos` / `hidden_dirs`，附底部可折叠隐藏抽屉随时恢复），以及多目录远端根路径编辑（原样兼容 POSIX、`~/` 与 Windows 盘符路径）。
- **跨平台事件驱动零轮询** — macOS `kqueue`、Windows `ReadDirectoryChangesW` 与 Linux `inotify` 监听 `.git` 变更，自动过滤 `refs/orca/*` 等 Agent 检查点噪声，只刷受影响仓库，交互操作始终优先于后台扫描。
- **Worktree 全生命周期与可取消批量同步** — 仓库下收敛展示关联 Worktree 与 `merged / prunable` 徽章，内置 16 槽热缓存极速切换、自定义路径模板与脏 Worktree 安全保护；支持按当前 Host Scope 执行 `Fetch All` / `Pull All FF`、实时进度、一键 `Stop` 中止及失败直跳报告。

### 2. 全内置纯 Go 富媒体与语义 Diff 引擎
全部 Diff 在后台异步执行并支持随时取消，底层依托**持久 `git cat-file --batch` 连接池**、单次解析 Tree-sitter 池化、字节限额 LRU 缓存与**渐进渲染管线**——首屏秒出原始预览，后台叠加高亮与结构分析且**不重置滚动位置**。

| 差异透镜 | 零外部依赖内置能力 |
| :--- | :--- |
| **Tree-sitter 高亮 + 词级 Diff** | 内嵌 18 种 MIT `gotreesitter` 语法（`go / ts / tsx / js / c_sharp / lua / python / rust / c / cpp / json / yaml / toml / html / css / proto / sql / bash`）+ 流式 Chroma 兜底与行内词级高亮。 |
| **AST 结构分析与移动块** | 识别纯排版（`Fmt`）与纯注释（`Cmt`）变更并一键过滤、补全 Hunk 符号作用域头，检测顶层函数/类位移并提供内联 **Compare with original** 原行号对照。 |
| **JSON / YAML / TOML 语义 Diff** | `Text \| Semantic` 一键切换，忽略键序与缩进噪声，直出规范键路径 delta（`ui.font_size: 12 → 15`）。 |
| **图片 Diff** | `.png / .jpg / .webp / .gif / .bmp / .svg` 棋盘格透明底 + **Fit / 100% / 200%** 缩放，支持 **Side-by-Side**、**Onion Skin** 叠层滑块与懒计算纯 Go **Pixel Diff** 热图（2K 实测 `91.7 ms`）。 |
| **XLSX / CSV / Mova 表格 Diff** | 标准库流式解析（含 Zip Bomb 限额），自动识别 **Standard / Mova 四行表头 / Vertical 竖表 / Headerless**，支持单列/组合主键、移动行追踪（`↕`）、`Changed Only`、`Table \| Raw` 与单元格检查器。 |

### 3. 开箱即用的 Git 工具链、凭证与完整工作流
- **内置 Git 运行时（`auto | bundled | system | custom`）** — 桌面发布包内置经 SHA-256 校验的 `dugite-native`（`Git 2.56.1`、`Git LFS 3.8.1`、`Git Credential Manager 2.9.1`），新机器无需预装 Xcode CLT 或 Git for Windows 即可开箱拉推。
- **凭证管理与零额外二进制 AskPass** — 可视化管理全局 Git 身份、OS Keychain HTTPS 凭证（经 stdin 写入，密码永不落盘与进日志）及 `ed25519` SSH Key 生成/连通测试；前台远程操作自动经自托管 AskPass IPC 弹窗询问。
- **Fork 级工作流** — 8 色提交图、`A ↔ B` 区间对比、斜杠分支折叠树、拖拽 Merge/Rebase、删本地分支可选同步删同名远端、纯 Go **Git Flow**（`Feature / Release / Hotfix`）、**Git LFS** 指针卡与锁、以及硬编码保护核心 refs 的 **仓库健康体检**。

---

## VS Code 系扩展

专为 **VS Code / Cursor / Windsurf / Antigravity** 打造（扩展 ID `sunneeyang.grove-git`，已上架 [VS Code Marketplace](https://marketplace.visualstudio.com/items?itemName=sunneeyang.grove-git) 与 [Open VSX](https://open-vsx.org/extension/sunneeyang/grove-git)），采用原生侧栏 + 主工作台无缝三栏布局，零重复侧栏、零导航瞬移：

```text
┌──────────┬────────────────────────────────────────────────────────────────┐
│ 原生侧栏  │ 主编辑区 · Grove Workbench（React 19 虚拟化工作台）             │
│          ├─────────────────────┬──────────────────────────────────────────┤
│ 本机与远端│ Repo Navigator      │ Main Stage                               │
│ 多仓编队  │ [repo] [LFS] [Flow▾]│ • Local Changes + 50/72 Composer + 透镜   │
│ 与       │ • Local Changes (N) │ • All Commits（8 色 SVG 提交图）          │
│ Worktree │ • All Commits       │ • Compare A ↔ B                          │
│ (Follow) │ • 分支 / 标签 /     │ • 非阻塞冲突横幅                          │
│          │   Stash / LFS       │   （一键直调 VS Code 原生三栏合并编辑器）   │
└──────────┴─────────────────────┴──────────────────────────────────────────┘
```

- **代码 Diff 原生优先 + 一键语义透镜**：普通代码默认走可编辑的 `vscode.diff`（保留 LSP 跳转、断点与 AI 行内对话），标题栏一键切 Grove AST/移动块/Minimap 透镜；`.xlsx` / `.csv` / `.png` / `.svg` 直接进 Grove 表格与图片透镜。
- **编辑器内直管多台远端主机**：原生编队树支持本机、局域网 Peer 与 Linux SSH 主机，工作台配备 Uplink Blue 远端上下文护栏，内置统一双标签控制设置面板（**`Hosts & Sharing`** | **`Git & Auth`**）完成配对、增删、重连、升级与凭证配置。
- **100% 宿主皮肤融合与亚毫秒热路径**：底色、边框、滚动条与字体全量映射 `--vscode-*` 变量，配合 `104 KB` 紧凑 Diff 帧、`asWebviewUri` 零 Base64 图片直读、16 槽热缓存与 `0.5 ms` 流式侧栏首屏。

---

## 快速开始

### 安装与下载预编译发布包（[GitHub Releases](https://github.com/SunneeYang/grove/releases/latest)）

| 目标平台 / 形态 | 安装包 / 插件 | 使用方式 |
| :--- | :--- | :--- |
| **macOS 桌面 GUI** | `Grove-v*-darwin-{arm64,amd64}.dmg` | 打开 `.dmg` 并将 `Grove.app` 拖入 `Applications` *（内置 Git + LFS + GCM）* |
| **Windows 桌面 GUI** *（预览版）* | `Grove-v*-windows-{amd64,arm64}.zip` | 解压后直接运行 `grove-gui.exe` *（内置 Git + LFS + GCM）* |
| **终端 TUI / CLI** | `grove-cli-v*-{darwin,windows}-{arch}.{tar.gz,zip}` | 解压并将 `grove` / `grove.exe` 放入 `$PATH` |
| **Linux CLI / 远端 Agent** | `grove-cli-v*-linux-{amd64,arm64}.tar.gz` | 解压并将 `grove` 放入 `$PATH`（或由 Grove SSH 自动引导部署） |
| **VS Code 系扩展** | `sunneeyang.grove-git` *（Marketplace · Open VSX · `.vsix`）* | 在扩展市场搜索 **`Grove`**（`sunneeyang.grove-git`），或执行 `code --install-extension sunneeyang.grove-git` *（同样支持 `cursor` / `windsurf` / `antigravity-ide`）* |
| **Android 移动端 App** *（预览版）* | `grove-mobile-v*-android-arm64.apk` | 安装 ARM64 预览版 APK *（debug 签名）*，通过局域网或 Tailscale 扫描桌面端 Grove 配对二维码接入 |

> **macOS 首次启动提示**：预编译 `.app` 为 ad-hoc 签名，若遇系统拦截可执行 `xattr -dr com.apple.quarantine /Applications/Grove.app`。

### 从源码编译

需要 Go `1.27.4+`（编译 VS Code 扩展另需 Node.js `20+`）。

```sh
git clone https://github.com/SunneeYang/grove.git
cd grove

# 桌面 GUI + 终端 TUI/CLI
make build                  # 编译 bin/grove 与生产版 bin/grove-gui（18 种 MIT 语法）
make app                    # 打包并 ad-hoc 签名 dist/Grove.app
bin/grove                   # 启动终端驾驶舱

# VS Code 系扩展（.vsix）
make vscode-test            # 编译 Sidecar + Host + React 19 Webview 并运行单元与真实端到端测试
make vscode-vsix            # 打包 dist/grove-vscode-v*-<platform>.vsix

# 移动端 App（使用 go.mod 锁定的 MyGo CLI 构建 Android / iOS 模拟器）
make bin/mygo
./bin/mygo build -platform android/arm64 -o "$PWD/dist/mobile" ./cmd/grove-mobile
./bin/mygo build -platform ios/simulator -o "$PWD/dist/mobile" ./cmd/grove-mobile
```

---

## 架构与实测性能

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/architecture-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/images/architecture-light.svg" />
  <img src="docs/images/architecture-dark.svg" alt="Grove 架构图 — 四端形态、无头应用层、多主机远程控制面与纯 Go 核心引擎" width="1040" />
</picture>

| 关键路径 | 实测表现 | 核心机制 |
| :--- | :--- | :--- |
| **VS Code 编队树首屏（26 仓）** | **`0.5 ms`** | `workspace.discovered` 秒出骨架 + `workspace.repoUpdated` 流式回填 |
| **VS Code 热切仓 / 热切文件** | **`0.6 ms`** | Sidecar 16 槽 `WorktreeCache` / `DiffCache` + 前 3 文件后台预取 |
| **VS Code 高亮 Diff 单帧体积** | **`104 KB`** | 紧凑 Diff 帧裁剪 + O(1) 分块帧解析 + `asWebviewUri` 图片直读 |
| **核心 2K 图片像素差** | **`91.7 ms`** | 原地 RGBA/NRGBA 复用、未变行快路径与池化 PNG 编码器 |
| **应用层 Diff 查找** | **`13.3 ns`** | O(1) `BuildDiffLowerCache`、零分配 ASCII 大小写折叠与预分配展平 |
| **GUI 表格布局 / TUI 引用行** | **`18.2 ns`** / **`19.3 ns`**（`0 allocs`） | GUI 8 槽布局环缓存 + TUI 校验型 `refRowsCache` |

分层红线由 [`internal/arch_test.go`](internal/arch_test.go) 自动化守卫：`internal/core/*`、`internal/app/*` 与 `internal/remote/*` 严禁依赖 UI 框架；`internal/core/*` 严禁反向依赖 `internal/remote/*`；各前端统一委托 `internal/remote/runtime` 管理远程连接；`cmd/*` 与 `internal/app/*` 严禁直接 `os/exec` 调用 `git`/`git-lfs`；严禁引入 `libgit2`；全部 18 种内置 `gotreesitter` 语法均严格锁定 MIT 许可（`gotreesitter_no_copyleft`）。

---

## 完整参考

<details>
<summary><strong>VS Code 扩展快捷键、命令与配置</strong></summary>

| 快捷键 / 入口 | 作用 |
| :--- | :--- |
| `⌥⇧G`（`Alt+Shift+G`） | 打开 / 聚焦单例 **Grove Workbench** |
| `⌘K G`（`Ctrl+K G`） | QuickPick 秒切仓库、分支、关联 Worktree、Git Flow 与工作区命令 |
| Diff 编辑器标题栏 `Grove Semantic Diff` | 一键将原生 `vscode.diff` 切入 AST / 移动块 / Minimap 语义透镜 |
| 编队侧栏（`grove.fleet`） | `All / Dirty / WT / Health` 过滤、`Host Scope` 聚焦、`Group / Activity` 排序、置顶区、隐藏仓/目录与折叠隐藏抽屉、`Follow Active Editor` 锁定、`Fetch All`、`Pull All FF`、远端主机操作（刷新/拉取/重连/升级/复制路径）、Worktree 新窗打开与安全清理 |
| Repo Navigator `Flow ▾` / QuickPick | `Initialize / Configure Git Flow`、`Start Feature / Release / Hotfix`、`Finish Current Branch` |
| 命令面板 `Grove: Remote Computers & Access` / `Git & Auth Settings` | 打开统一双标签控制设置（`Hosts & Sharing` \| `Git & Auth`），配对局域网 Peer、管理 Linux SSH 主机、切换 `auto / bundled / system / custom` Git、配置全局身份、系统钥匙串 HTTPS 凭证与 SSH Key |

配置项：`grove.binaryPath`（自定义 Sidecar 路径）· `grove.followActiveEditor`（默认 `true`）。

</details>

<details>
<summary><strong>GUI 键盘快捷键（Fork 风格默认 · 支持实时自定义）</strong></summary>

可在 **Settings → Shortcuts**（`⌘/`）中点击录制改绑或清空，实时同步菜单栏、托盘与 Tooltip，并以差量 `[shortcuts]` 写入 `config.toml`。

| 默认快捷键 | 作用 |
| :--- | :--- |
| `⌘K` | 全局命令面板（仓库、Worktree、分支、命令、主题） |
| `⌘1` / `⌘2` / `⌘0` | Local Changes / All Commits / 定位 HEAD |
| `⌘P` / `⌘B` / `⌘F` / `⌥⌘F` | 搜仓库 / 过滤分支与标签 / 搜提交或 SHA / Diff 内 `FindBar` |
| `⌘D` / `⌘A` / `⌘C` / `Esc` | 并排 Diff / 全选 / 复制代码选区 / 关闭浮层或 Compare |
| `⌘R` / `⇧⌘R` | 刷新当前仓 / 刷新全部仓 |
| `⇧⌘F` / `⇧⌘L` / `⇧⌘P` / `⇧⌘H` | Fetch / Pull *（默认 Rebase）* / Push / Stash |
| `⌥⇧⌘F` / `⌥⇧⌘L` | Fetch All / Pull All *（仅快进）* |
| `⌘S` / `⌥⇧⌘S` / `⇧⌘U` / `⇧⌘D` | 暂存·取消暂存 / 全部暂存 / 全部取消暂存 / 确认丢弃 |
| `⇧⌘C` / `⌘↩` / `⇧⌘↩` | 聚焦提交说明 / Commit 或 Amend / Commit & Push |
| `⇧⌘B` / `⇧⌘G` / `⌫ / Del` | 新建分支 / 创建标签 / 确认删除选中分支·标签·Stash·Worktree |
| `⇧⌘O` / `⌃⌘T` / `⌃⌘O` / `⇧⌘M` / `⇧⌘E` | 外部编辑器 / 终端 / 访达·资源管理器 / 创建 MR·PR / 健康体检 |
| `⌘=` / `⌘-` / `⌥⌘0` / `⌘,` / `⌘/` / `⌥⌘G` | 缩放字号 / 设置 / 快捷键 / 全局显隐窗口 |

</details>

<details>
<summary><strong>CLI 子命令与 TUI 键位速查</strong></summary>

#### CLI 子命令
| 命令 | 作用 |
| :--- | :--- |
| `grove [group]` | 启动 Bubble Tea 终端驾驶舱 |
| `grove [--host <id>] status [group]` | 输出本机或指定远端主机的仓库状态、上下游计数与 Worktree |
| `grove [--host <id>] dirty [group]` | 仅输出含本地改动或上下游分歧的仓库 |
| `grove [--host <id>] fetch [group]` | 批量 Fetch 并清理失效远程追踪引用 |
| `grove [--host <id>] health [group]` | 检查 `.git`/LFS 体积、Worktree、refs 与大仓提速配置 |
| `grove [--host <id>] clean [options] [group]` | 执行保养（`--dry-run` / `--prune-lfs` / `--prune-worktrees` / `--perf-config` / `--clean-agent-refs` / `--full-gc`） |
| `grove serve [--config <path>] --stdio` | 启动 Content-Length JSON-RPC 2.0 Sidecar（供 VS Code 扩展调用） |
| `grove remote-serve (--stdio \| --daemon \| --listen <addr>... \| --protocol-info)` | 运行多主机远端 Agent / Peer 服务 |

#### TUI 键位（对齐 Lazygit 习惯）
| 按键 | 范围 | 作用 |
| :--- | :--- | :--- |
| `Ctrl+K` / `:` / `,` / `!` | 全局 | 命令面板 / 设置中心（含 Git & Auth）/ 报错详情或批量报告 |
| `1` / `2` / `3` / `Tab` / `\` | 驾驶舱 | 切工作区 / 引用树 / 主舞台 / 循环子窗格 / Changes ↔ Commits |
| `[` / `]` / `z` / `/` / `y` / `Esc` | 驾驶舱 | 显隐侧栏 / 放大窗格 / 查找（`n`/`N`）/ 统一复制 / 关闭 |
| `j` / `k` / `Space` / `Enter` | 列表 | 上下移动 / 检出·应用·暂存 / 折叠·打开·跳转 |
| `g` / `0` / `d` / `W` / `w` / `B` | 工作区 | 切分组 / 全部 / 仅脏仓 / 多 Worktree / Worktree 管理 / 批量同步 |
| `@` / `*` / `s` / `x` / `-` / `+` | 工作区 | 打开 Host Switcher 弹窗 / 置顶仓 / 分组·活跃度排序 / 隐藏仓·分组 / 全折叠·展开 |
| `M` / `r` / `f` / `R` / `d` / `T` | 引用 | Merge / Rebase / Fast-forward / 重命名 / 删除 *（可选删远端）* / 标签 |
| `v` / `X` / `g` / `C` / `t` / `T` | 提交 | 区间对比 `A ↔ B` / 交换对比 / Reset / Cherry-pick / Revert / 打标签 |
| `a` / `c` / `A` / `d` / `D` / `s` / `` ` `` | 改动 | 全部暂存（`u` 取消）/ 提交（`Ctrl+P` 并推送）/ Amend / 丢弃 / Stash / 树·平铺 |
| `/` / `w` / `f` / `I` / `m` / `t` / `V` | Diff | 内查找 / 忽略空白 / 隐藏 `Fmt` / 隐藏 `Cmt` / 移动块 / 语义·原文 / 分屏 |
| `o` / `E` / `G` / `L` / `H` | 工具 | 动态 `Open In` / `lazygit` / Git Flow / Git LFS / 健康体检（`C`/`A` 冲突续行/中止） |

</details>

<details>
<summary><strong>共享配置（<code>~/.config/grove/config.toml</code>）</strong></summary>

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
```

</details>

<details>
<summary><strong>开发、测试与设计文档</strong></summary>

```sh
GIT_EDITOR=true make test             # Go 全量 -race 套件（18 种 MIT 语法 + arch_test）
make vscode-test                      # Extension Host + 真实 Sidecar 端到端 + React 19 Webview 测试
make release                          # 打包 macOS / Windows 桌面与 Linux CLI/Agent 发布包及 VSIX
make vscode-vsix                      # 打包平台 VSIX（VSCODE_TARGET=darwin-arm64|darwin-x64|win32-x64|win32-arm64）
```

- [核心架构与需求总文档（`DESIGN.md`）](DESIGN.md)
- [Grove Mobile 移动端设计规范（`docs/DESIGN_MOBILE.md`）](docs/DESIGN_MOBILE.md)
- [多主机远程架构规范（`docs/DESIGN_REMOTE_HOSTS.md`）](docs/DESIGN_REMOTE_HOSTS.md)
- [多主机远程 UI/UX 规范（`docs/DESIGN_REMOTE_UI.md`）](docs/DESIGN_REMOTE_UI.md)
- [VS Code 系扩展设计规范（`DESIGN_VSCODE.md`）](DESIGN_VSCODE.md)
- [桌面 GUI 视觉规范（`DESIGN_VISUAL.md`）](DESIGN_VISUAL.md)
- [终端 TUI 规范（`DESIGN_TUI.md`）](DESIGN_TUI.md)
- [领域术语表（`GLOSSARY.md`）](GLOSSARY.md)
- [ADR 0001：对齐 Fork 的可自定义 GUI 快捷键](docs/adr/0001-fork-aligned-customizable-gui-shortcuts.md)

</details>

---

## 开源协议

基于 [MIT License](LICENSE) 发布。
