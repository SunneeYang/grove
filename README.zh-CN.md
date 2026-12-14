<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p align="center">
  <img src="assets/icon/Grove.svg" width="64" height="64" alt="Grove 图标" />
</p>

<h1 align="center">Grove</h1>

<p align="center">
  在一处管理多台机器上的 Git 仓库和工作树。
</p>

<p align="center">
  <a href="https://github.com/SunneeYang/grove/releases/latest"><img src="https://img.shields.io/github/v/release/SunneeYang/grove?style=flat-square&amp;color=14B8A6&amp;labelColor=181A1F" alt="最新版本" /></a>
  <a href="https://github.com/SunneeYang/grove/actions/workflows/ci.yml"><img src="https://github.com/SunneeYang/grove/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-0D9488?style=flat-square&amp;labelColor=181A1F" alt="MIT 协议" /></a>
</p>

<p align="center">
  <a href="https://github.com/SunneeYang/grove/raw/refs/heads/main/docs/media/grove-canopy.mp4" title="完整有声演示（MP4）">▶ 20 秒演示</a> ·
  <a href="https://github.com/SunneeYang/grove/releases/latest">下载</a> ·
  <a href="https://marketplace.visualstudio.com/items?itemName=sunneeyang.grove-git" title="VS Code 扩展市场">VS Code</a> ·
  <a href="#快速开始">快速开始</a>
</p>

<p align="center">
  <a href="docs/media/grove-canopy.mp4?raw=true">
    <picture>
      <source media="(prefers-reduced-motion: no-preference)" srcset="docs/images/grove-canopy.webp" />
      <source media="(prefers-color-scheme: dark)" srcset="docs/images/workspace-dark.png" />
      <img src="docs/images/workspace-light.png" alt="观看 20 秒有声演示。用手机在电脑上新建工作树，保留原工作树中未提交的修改。" />
    </picture>
  </a><br />
  <sub>桌面截图 · <a href="docs/images/workspace-dark.png">提交历史（深色）</a> · <a href="docs/images/workspace-light.png">暂存更改（浅色）</a></sub>
</p>

## 快速开始

| 入口 | 平台与状态 | 安装后第一步 |
| :--- | :--- | :--- |
| **桌面 GUI** | macOS（`arm64` / `amd64` `.dmg`）· Windows 预览（`amd64` / `arm64` `.zip`）· 内置 Git、LFS 与 GCM | 打开 `Grove.app`（或 `grove-gui.exe`），选择仓库父目录 |
| **VS Code 扩展** | VS Code · Cursor · Windsurf · Antigravity（[Marketplace](https://marketplace.visualstudio.com/items?itemName=sunneeyang.grove-git) · [Open VSX](https://open-vsx.org/extension/sunneeyang/grove-git) · macOS/Windows `.vsix`） | 按 `⌥⇧G`（`Alt+Shift+G`）打开 Grove Workbench |
| **移动端 App** | Android ARM64 预览（[Releases](https://github.com/SunneeYang/grove/releases/latest) debug 签名 `.apk`）· iOS 仅支持[源码构建模拟器](#完整参考) | 在局域网或 Tailscale 下扫描桌面端 **设置 → Remote** 中的配对二维码 |
| **终端 TUI** | macOS · Windows（[Releases](https://github.com/SunneeYang/grove/releases/latest) 的 `grove-cli` 压缩包） | 解压 `grove` 放入 `PATH` 后运行 `grove` |
| **CLI 与远端 Agent** | macOS · Windows · Linux（`amd64` / `arm64`，Linux 仅 CLI/Agent，无桌面版） | 本机运行 `grove status`，或在 Linux 主机通过 SSH 自动引导 `grove remote-serve` |

命令行安装 VS Code 扩展：

```sh
code --install-extension sunneeyang.grove-git
```

> 全部预编译安装包与 `SHA256SUMS.txt` 见 [GitHub Releases](https://github.com/SunneeYang/grove/releases/latest)。macOS 预编译 `.app` 为 ad-hoc 签名，首次启动如遇系统拦截请执行 `xattr -dr com.apple.quarantine /Applications/Grove.app`。

## 跨机器找改动

- **多机统一视图**：在一棵树中同时管理本机仓库、macOS/Windows 局域网 Peer（6 位邀请码或扫码 mTLS 配对，严格校验共享根目录子集）以及 Linux SSH 主机（兼容 `~/.ssh/config`、`ProxyJump` 与自动部署的 `inotify` Agent）。
- **聚焦有改动的仓库与工作树**：按主机筛选范围、置顶常用仓库、隐藏低频目录，并把关联工作树收敛在主仓下，直接标出 `merged` / `prunable` 状态。
- **按范围批量同步或脚本排查**：对当前主机范围执行可中止的 `Fetch All` / `Pull All FF`，或在终端直接只读巡检：

```sh
grove dirty
grove --host linux-build status
```

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/tui-dark.png" />
  <img src="docs/images/tui-light.png" alt="Grove 终端 TUI 展示按主机分组的仓库、提交历史与并排差异" />
</picture>

<sub>终端驾驶舱 TUI，顶部带主机作用域徽章与 Linux Build 远端提示 — <a href="docs/images/tui-dark.png">深色</a> · <a href="docs/images/tui-light.png">浅色</a></sub>

## 看懂代码、表格和图片改动

<img src="docs/images/vscode-light.png" alt="VS Code 工作台展示远端 Peer 护栏与按 hero_id 对齐的 hero_stats.xlsx 表格差异" />

<sub>VS Code 工作台 — 远端 Peer 护栏与按 <code>hero_id</code> 对齐的 <code>hero_stats.xlsx</code> 表格差异，标出行移动与单元格数值变化（<a href="docs/images/vscode-light.png">原图</a>）</sub>

- **AST 结构与移动块代码差异**：内置 18 种 MIT Tree-sitter 语法与行内词级高亮，支持隐藏格式/注释噪声（`Fmt` / `Cmt`），并识别跨位置移动的函数/类块，提供行内 *Compare with original*（[截图](docs/images/vscode-dark.png)）。
- **结构化配置与表格差异**：JSON/YAML/TOML 可在原文与语义键路径间切换（`ui.font_size: 12 → 15`）；`.xlsx` / `.csv` / Mova 配置表按主键对齐，支持 `Changed Only` 与移动行追踪。
- **图片差异与 Git LFS**：支持 `.png`、`.jpg`、`.webp`、`.gif`、`.bmp`、`.svg` 的并排对比、洋葱皮透明度滑块与懒计算像素差热图，以及 LFS 指针卡片和单文件拉取。

## 手机接着审

Grove Mobile 是纯远端移动端（零本地 Git 执行），通过 mTLS 直连已配对的桌面 Peer（不直接走 SSH，所有写操作均在远端工作树上执行）。从左上角「工作区」抽屉选好主机、仓库或工作树后，直接进入对齐桌面端的单仓 3-Tab 工作台（**历史** · **改动** · **分支**），支持按块暂存/丢弃、提交/Amend/推送、分支/工作树/Stash 操作及反向 AskPass。链路层协商帧级 Deflate 压缩与 Slim Wire 本地水合以适配弱网；配置存于应用私有沙盒（不共享桌面 `config.toml`），私钥由 iOS Keychain / Android Keystore 保护。

<img src="docs/images/mobile-phone.png" alt="Grove Mobile 手机端三屏：工作区抽屉、历史三页签工作台与按块暂存代码差异" />

<sub>手机端主路径：工作区抽屉 → 历史 → 按块暂存代码差异（<a href="docs/images/mobile-phone.png">原图</a>）。折叠屏展开分栏：<a href="docs/images/mobile-fold-dark.png">深色（945×838）</a> · <a href="docs/images/mobile-fold-light.png">浅色（838×945）</a></sub>

## 工作原理

一套无头纯 Go 核心（`internal/core`、`internal/app`、`internal/remote`）驱动全部五端：桌面 GUI 与移动端通过 MyGo 原生 GPU 渲染，VS Code 扩展以 React 19 Webview 对接 `grove serve --stdio`，TUI 与 CLI 直接在终端运行。各平台原生 `.git` 文件监听（`kqueue`、`ReadDirectoryChangesW`、`inotify`）仅刷新变动仓库、零空闲轮询，差异预览渐进渲染且不打断滚动。

架构与分端规范：[DESIGN.md](DESIGN.md) · [DESIGN_VSCODE.md](DESIGN_VSCODE.md) · [docs/DESIGN_MOBILE.md](docs/DESIGN_MOBILE.md)

## 完整参考

<details>
<summary><strong>CLI 子命令与 TUI 键位速查</strong></summary>

#### CLI 子命令

| 命令 | 作用 |
| :--- | :--- |
| `grove [group]` | 启动 Bubble Tea 终端驾驶舱 |
| `grove [--host <id>] status [group]` | 输出仓库状态、上下游计数与工作树 |
| `grove [--host <id>] dirty [group]` | 仅输出含本地改动或上下游分歧的仓库 |
| `grove [--host <id>] fetch [group]` | 批量 Fetch 并清理失效远程追踪引用 |
| `grove [--host <id>] health [group]` | 检查 `.git`/LFS 体积、工作树、refs 与大仓提速配置 |
| `grove [--host <id>] clean [options] [group]` | 执行保养（`--dry-run` / `--prune-lfs` / `--prune-worktrees` / `--perf-config` / `--clean-agent-refs` / `--full-gc`） |
| `grove serve [--config <path>] --stdio` | 启动 JSON-RPC 2.0 Sidecar（供 VS Code 扩展调用） |
| `grove remote-serve (--stdio \| --daemon \| --listen <addr> \| --protocol-info)` | 运行远端 Agent 或 Peer 服务 |

#### TUI 键位（对齐 Lazygit 习惯）

| 按键 | 范围 | 作用 |
| :--- | :--- | :--- |
| `Ctrl+K` / `:` / `,` / `!` | 全局 | 命令面板 / 设置中心 / 报错或批量报告 |
| `1` / `2` / `3` / `Tab` / `\` | 布局 | 切工作区 / 引用树 / 主舞台 / 循环子窗格 / Changes ↔ Commits |
| `[` / `]` / `z` / `/` / `y` / `Esc` | 布局 | 显隐侧栏 / 放大窗格 / 查找（`n`/`N`）/ 复制 / 关闭 |
| `j` / `k` / `Space` / `Enter` | 列表 | 移动 / 检出·应用·暂存 / 折叠·打开·跳转 |
| `@` / `*` / `s` / `x` / `-` / `+` | 工作区 | Host Switcher / 置顶 / 分组·活跃度排序 / 隐藏 / 全折叠·展开 |
| `g` / `0` / `d` / `W` / `w` / `B` | 工作区 | 切分组 / 全部 / 仅脏仓 / 多工作树 / 工作树管理 / 批量同步 |
| `M` / `r` / `f` / `R` / `d` / `T` | 引用 | Merge / Rebase / Fast-forward / 重命名 / 删除 / 标签 |
| `v` / `X` / `g` / `C` / `t` / `T` | 提交 | 区间对比 `A ↔ B` / 交换 / Reset / Cherry-pick / Revert / 打标签 |
| `a` / `c` / `A` / `d` / `D` / `s` / `` ` `` | 改动 | 全部暂存（`u` 取消）/ 提交（`Ctrl+P` 推送）/ Amend / 丢弃 / Stash / 树·平铺 |
| `/` / `w` / `f` / `I` / `m` / `t` / `V` | 差异 | 内查找 / 忽略空白 / 隐藏 `Fmt` / 隐藏 `Cmt` / 移动块 / 语义·原文 / 分屏 |
| `o` / `E` / `G` / `L` / `H` | 工具 | Open In / `lazygit` / Git Flow / Git LFS / 健康体检（`C`/`A` 冲突） |

</details>

<details>
<summary><strong>GUI 键盘快捷键（可在 Settings → Shortcuts 自定义）</strong></summary>

| 默认快捷键 | 作用 |
| :--- | :--- |
| `⌘K` | 全局命令面板（仓库、工作树、分支、命令、主题） |
| `⌘1` / `⌘2` / `⌘0` | Local Changes / All Commits / 定位 HEAD |
| `⌘P` / `⌘B` / `⌘F` / `⌥⌘F` | 搜仓库 / 过滤分支与标签 / 搜提交或 SHA / Diff 内查找 |
| `⌘D` / `⌘A` / `⌘C` / `Esc` | 并排差异 / 全选 / 复制 / 关闭浮层 |
| `⌘R` / `⇧⌘R` | 刷新当前仓 / 刷新全部仓 |
| `⇧⌘F` / `⇧⌘L` / `⇧⌘P` / `⇧⌘H` | Fetch / Pull / Push / Stash |
| `⌥⇧⌘F` / `⌥⇧⌘L` | Fetch All / Pull All（仅快进） |
| `⌘S` / `⌥⇧⌘S` / `⇧⌘U` / `⇧⌘D` | 暂存·取消暂存 / 全部暂存 / 全部取消暂存 / 确认丢弃 |
| `⇧⌘C` / `⌘↩` / `⇧⌘↩` | 聚焦提交说明 / Commit 或 Amend / Commit &amp; Push |
| `⇧⌘B` / `⇧⌘G` / `⌫ / Del` | 新建分支 / 创建标签 / 确认删除分支·标签·Stash·工作树 |
| `⇧⌘O` / `⌃⌘T` / `⌃⌘O` / `⇧⌘M` / `⇧⌘E` | 外部编辑器 / 终端 / 访达·资源管理器 / 创建 MR·PR / 健康体检 |
| `⌘=` / `⌘-` / `⌥⌘0` / `⌘,` / `⌘/` / `⌥⌘G` | 缩放字号 / 设置 / 快捷键 / 全局显隐窗口 |

</details>

<details>
<summary><strong>VS Code 扩展快捷键与文档</strong></summary>

| 入口 | 作用 |
| :--- | :--- |
| `⌥⇧G`（`Alt+Shift+G`） | 打开或聚焦单例 **Grove Workbench** |
| `⌘K G`（`Ctrl+K G`） | QuickPick 秒切仓库、分支、工作树、Git Flow 与命令 |
| 编辑器标题栏 `Grove Semantic Diff` | 将原生 `vscode.diff` 切入 AST / 移动块 / Minimap 透镜 |

配置项：`grove.binaryPath` · `grove.followActiveEditor`。完整扩展说明见 [extensions/vscode/README.md](extensions/vscode/README.md)。

</details>

<details>
<summary><strong>桌面 / TUI / CLI 共享配置（<code>~/.config/grove/config.toml</code>）</strong></summary>

由桌面 GUI、TUI、CLI 与 VS Code Sidecar 共享（Grove Mobile 使用独立的应用私有沙盒配置）：

```toml
roots = ["~/Documents/work"]
max_scan_depth = 4
worktree_template = "{repo}-{branch}"

[git]
source = "auto"                 # auto, bundled, system, custom
git_path = ""
ssh_key_path = ""

[ui]
appearance = "system"           # system, light, dark
diff_mode = "side_by_side"      # side_by_side, unified
pull_strategy = "rebase"        # rebase, ff_only, merge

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
```

</details>

<details>
<summary><strong>从源码编译、测试与设计文档</strong></summary>

需要 Go `1.27.4+`（编译 VS Code 扩展另需 Node.js `20+`，构建移动端需 Android SDK/NDK 或 Xcode）。

```sh
# 桌面 GUI + 终端 TUI/CLI
make build
make app
GIT_EDITOR=true make test

# VS Code 扩展（.vsix）
make vscode-test
make vscode-vsix

# 移动端 App（通过 go.mod 锁定的 MyGo CLI 构建 Android APK / iOS 模拟器）
make bin/mygo
./bin/mygo build -platform android/arm64 -o "$PWD/dist/mobile" ./cmd/grove-mobile
./bin/mygo build -platform ios/simulator -o "$PWD/dist/mobile" ./cmd/grove-mobile
```

- [核心架构与需求总文档（`DESIGN.md`）](DESIGN.md)
- [Grove Mobile 移动端设计规范（`docs/DESIGN_MOBILE.md`）](docs/DESIGN_MOBILE.md)
- [多主机远程架构规范（`docs/DESIGN_REMOTE_HOSTS.md`）](docs/DESIGN_REMOTE_HOSTS.md)
- [多主机远程 UI/UX 规范（`docs/DESIGN_REMOTE_UI.md`）](docs/DESIGN_REMOTE_UI.md)
- [VS Code 系扩展设计规范（`DESIGN_VSCODE.md`）](DESIGN_VSCODE.md)
- [桌面 GUI 视觉规范（`DESIGN_VISUAL.md`）](DESIGN_VISUAL.md)
- [终端 TUI 规范（`DESIGN_TUI.md`）](DESIGN_TUI.md)
- [领域术语表（`GLOSSARY.md`）](GLOSSARY.md)

</details>

## 开源协议

基于 [MIT License](LICENSE) 发布。
