# Grove — 多主机远程控制面 UI / UX 设计规范

> **文档状态**：已实现（Shipped · GUI / TUI / VS Code 三端均已落地压缩多主机工作台、Uplink Blue 远端上下文护栏、统一渐进式设置架构与多目录远端根编辑）  
> **适用范围**：`cmd/grove-gui`（MyGo Native UI，Quiet Precision 视觉体系）、`cmd/grove`（Bubble Tea TUI，`80×24`–`160×48`）与 `extensions/vscode`（VS Code 扩展远端树、工作台护栏与 `ControlSettingsPanel`）。  
> **设计语言**：严格沿用 [theme.go](../cmd/grove-gui/theme/theme.go) 的 *Quiet Precision* 色板、字号梯度、`1.25px` 线性矢量图标语法（[icons.go](../cmd/grove-gui/views/icons.go)）与无阴影齐平细线层次；引入 **Uplink Blue** 专用远端语义色（`HostRemote`：Light `#1D4ED8` / Dark `#60A5FA`；`HostRemoteSubtle`：Light `rgba(29,78,216,0.10)` / Dark `rgba(96,165,250,0.13)`），与本机松青焦点色（`Accent`）清晰分离，绝不堆叠卡片套卡片。

---

## 1. 设计意图与核心层次

- **用户与任务**：开发者在同一窗口中管理本机（macOS / Windows）与多台远端电脑（Windows / macOS Peer、Linux SSH）。高频操作是「一眼扫清哪台机器在线、哪台有脏仓、零延迟切入目标仓、且在操作远端仓库时绝不误判为本机」；低频操作是「在统一 `Hosts & Roots` 页管理本机目录、开启 Peer 共享并复制邀请串、或在面板内 Master-Detail 视图中添加/编辑远端电脑与处理 Linux SSH 显式同意」。
- **视觉克制（60/30/10）与双语义锚点**：中性冷灰构建结构，Teal（Light `#0D9488` / Dark `#14B8A6`）用于主选中态与主动作；**Uplink Blue（Light `#1D4ED8` / Dark `#60A5FA`）专用于远端主机上下文护栏**（顶部 `2px` 护栏条、远端主机胶囊/前缀与远端作用域高亮）；状态色仅用于遥测圆点与告警徽章（Online `HealthOK`、Connecting/Older `HealthWarn`、Error `HealthErr`、Offline `TextMuted`）。
- **单机零退化**：当未配置任何远端主机（`len(cfg.Hosts) == 0`）时，**完全不渲染 `Host` 顶层行、Host Scope 切换器或 Uplink Blue 护栏**，侧边栏与工具栏像素级保持单机静默态。

---

## 2. 新增 `1.25px` 线性矢量图标（`cmd/grove-gui/views/icons.go`）

所有新图标严格遵循 `stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round"`：

| 图标名 | 尺寸 | 语义 | SVG Path（`viewBox` 同尺寸） |
| :--- | :--- | :--- | :--- |
| `icHostMac` | `13×13` | macOS / 本机笔记本 | `M2 3 H11 V9 H2 Z M1 10.5 H12` |
| `icHostWindows` | `13×13` | Windows 桌面工作站 | `M2 2.5 H6 V6 H2 Z M7 2.5 H11 V6 H7 Z M2 7 H6 V10.5 H2 Z M7 7 H11 V10.5 H7 Z` |
| `icHostLinux` | `13×13` | Linux 服务器（终端机箱） | `M1.8 2.5 H11.2 V10.5 H1.8 Z M4 5.2 L5.8 6.7 L4 8.2 M6.8 8.2 H9` |
| `icRemoteGlobe` | `13×13` | Settings `Hosts & Roots` / 远端状态图标 | `M6.5 1.5 A5 5 0 1 0 6.5 11.5 A5 5 0 1 0 6.5 1.5 M1.8 6.5 H11.2 M6.5 1.5 C8.2 3.2 8.2 9.8 6.5 11.5 C4.8 9.8 4.8 3.2 6.5 1.5` |
| `icCopy` | `12×12` | 复制邀请串 / 远端路径 | `M4.2 4.2 H10 V10 H4.2 Z M2 7.8 V2 H7.8` |
| `icShieldCheck` | `12×12` | mTLS 已认证 / Ed25519 验签 | `M6 1.5 L10 3 V6.3 C10 8.6 8.2 10.1 6 10.8 C3.8 10.1 2 8.6 2 6.3 V3 Z M4.3 6.2 L5.6 7.5 L8 4.8` |
| `icLink` | `12×12` | 配对邀请 / 连接 | `M5 7.5 L7 5.5 M4.8 8.8 L3.6 10 A2 2 0 1 1 0.8 7.2 L2 6 M7.2 3.2 L8.4 2 A2 2 0 1 1 11.2 4.8 L10 6` |

---

## 3. 多主机侧边栏、单行 Host Switcher 与 Uplink Blue 护栏

### 3.1 压缩单行 `SubHeaderHeight` 侧栏顶栏（`cmd/grove-gui/views/sidebar.go`）
为避免多主机切换器侵占垂直高度，Col 1 顶部仅保留单行 `SubHeaderHeight`（默认 `32px`）控制条：
- **左侧 — 持久化 `Host Scope` 切换器（`sidebarHostSwitcher`）**：
  - 单机态显示静默 `REPOS` 标签；多主机态切换为可点击触发器（默认 `All Hosts ▾`；聚焦远端主机时以 `HostRemoteSubtle` 底色 + `HostRemote` 图标/文字高亮，并紧随 `Clear host scope` 一键清除按钮 `×`）。
  - 弹层使用**跨后台刷新持久挂载的 `ui.PopoverBase`**，后台扫描更新不会重置已打开的弹层或输入焦点。
  - 当主机数 `>= 6` 时，弹层顶部自动展示 `AutoFocus` 的 `Filter hosts…` 搜索框（支持按名称/ID 模糊匹配）；底部固定提供 `+ Add Computer…` 与 `Remote Settings…` 快捷入口。
- **右侧 — 合并双按钮（`Sync` + `View`）**：
  - **`Sync`**（`icFetch` Popover）：按当前 `HostScope` 动态生成 `Fetch All / Fetch <Host> (N)`、`Pull All FF-Only / Pull <Host> FF-Only (N)` 与 `Refresh All Repositories`。
  - **`View`**（`icSliders` Popover）：单选切换 `Sort by Group` / `Sort by Activity`（激活态附松青圆点与 `AccentSubtle` 底色）+ `Collapse All / Expand All`。

### 3.2 300px 侧边栏四层树（`Host → Group → Repo → Worktree`）
默认宽度 `300px`（最小 `180px`），严禁 4 层深缩进挤压仓库名与分支：

| 层级 | 节点类型 | 行高 | 左内边距 | 视觉样式 |
| :--- | :--- | :--- | :--- | :--- |
| **L1** | `sidebarHost` | `30px` | `8px`（零缩进） | 非首台主机顶部 `MarginTop(10)` + `1px BorderHairline` 顶分割；内部水平排布：`Chevron(10)` + `OS Icon(13)`（远端采用 `HostRemote` 蓝色）+ `Host Name(FontBodySm Semibold TextPrimary, Grow 1, Ellipsis)` + 可选琥珀升级胶囊 `vX.Y ↑` + `Status Dot(6px)` + **分体式总数（muted 等宽）与琥珀脏仓徽章（`Modified`）**；悬停显式浮现 **`Focus`** 轻量按钮与 `↻` 刷新 / `⟳` 重连按钮 |
| **L2** | `sidebarGroup` | `24px` | `14px` | 沿用现有 `SectionHeader` 样式（大写 `FontCaption`、`TextMuted`、悬停 `Fetch`）；若某 Host 下仅存在 `other` 单一组且未自定义组序，**自动省略组标题行**节省垂直与缩进空间 |
| **L3** | `sidebarRepo` | `28px` | `14px` | 保持现有行宽与右侧 Branch/Ahead/Dirty 计数；选中态使用 `BgSelected` + 左侧 `2px Accent` 选区导轨 |
| **L4** | `sidebarWorktree` | `24px` | `26px` | 保持现有 Graft 竖线与 Worktree 徽章 |

### 3.3 主机状态行（非 Online 时的内联微反馈）
当某台远端处于非在线状态且该 Host 节点未折叠时，在 `sidebarHost` 下方渲染单行紧凑内联状态条（`Padding(6, 12)`，不弹窗打断用户）：
- `HostConnecting` / `HostBootstrapping`：`12px` Spinner + `Connecting…` / `Probing Linux server…`（`TextSecondary`）
- `HostReconnecting`：琥珀点 + `Reconnecting in 4s…` + 右侧 `Retry` 轻量按钮
- `HostOffline` / `HostError`：红点 + 单行截断错误原因（悬停 Tooltip 看全文）+ 右侧 `Reconnect` / `Fix` 按钮
- **远端版本偏低提示（Peer / SSH 兼容旧版）**：在 `sidebarHost` 名称旁显示 `11px` 轻量琥珀胶囊 `v0.4 ↑`（Tooltip 提示新版可用；Linux SSH 点击直接打开升级重启确认弹窗）

### 3.4 Uplink Blue 远端上下文护栏、动态动作与全局入口
- **顶部工具栏 Uplink Blue 护栏（`cmd/grove-gui/views/toolbar.go`）**：
  - 选中任意远端主机仓库时，顶栏最上方绘制全宽 **`2px` `HostRemote` 蓝条**（不拦截窗口拖拽/点击）。
  - 中央状态胶囊边框切换为 `HostRemote.Alpha(0.35)`（悬停 `0.55`），分支图标切为 `HostRemote`，并在仓库名前嵌入 **`HostRemoteSubtle` 蓝色远端主机胶囊**（OS 图标 + 截断主机名）。
- **Col 2 Repo Navigator 远端主机前缀（`cmd/grove-gui/views/repo_explorer.go`）**：
  - 选中远端仓库时，Col 2 子顶栏在仓库名前置紧凑 **`HostRemoteSubtle` 蓝色主机前缀胶囊**（窄宽 `<210px` 自动压缩上限为 `54px`），确保折叠 Col 1 后仍明确知道所处主机。
- **按主机类型自适应的 `Open In` 按钮（`toolbarOpenIn`）**：
  - **Local**：`Open In ▾` 菜单（默认编辑器、额外编辑器、`lazygit`、Git GUI、终端、文件管理器、`Configure Apps…`）。
  - **Linux SSH**：`Remote SSH ▾`（Uplink Blue 图标；列出支持 Remote-SSH 的编辑器、`Terminal (SSH)` `ssh -t` 与 `Copy Remote Path`）。
  - **LAN Peer**：直接呈现单步 **`Copy Path`** 动作按钮（Uplink Blue 图标，一键复制远端路径，免去二次展开菜单）。
- **持久化 Remote Quick Popover（`toolbarRemoteQuickPopover`）**：
  - 只要配置了远端主机或开启了本机 Peer 共享，顶栏右侧设置按钮旁即常驻圆角状态胶囊（显示 `Remote · N`、`online/total` 或 `Sharing`，带健康/告警态着色）。
  - 点击弹出快速操作菜单：逐台远端主机显示在线仓数/状态并一键 **`Focus`** 或 **`Reconnect`**，直接切换 **`Start / Stop Remote Sharing`**，以及 **`+ Add Computer…`** 与 **`Remote Settings…`**。
- **Host 行右键菜单**：`Focus Host` · `Refresh Host` · `Fetch All on Host` · `Reconnect` / `Disconnect` · `Upgrade Remote Grove…`（仅 SSH 旧版）· `Edit Host…`。
- **命令面板（`⌘K` / `Ctrl+K`）**：仓库/Worktree/分支条目右侧追加单行 muted 徽章 `[Win Workstation]` / `[build-01]`，模糊搜索同时匹配主机名。

---

## 4. `Settings → Hosts & Roots` 统一标签页（`SettingsHosts = 0`）

[settings_modal.go](../cmd/grove-gui/views/settings_modal.go) 已重构为 **3 组 6 页设置架构**（`Workspace` [`Hosts & Roots`, `Git & Auth`]、`Workflow` [`Workflow & Diff`, `Health & Scanning`]、`App` [`Appearance`, `Shortcuts`]），将原 `Workspace` 与 `Remote` 合并为首标签 **`Hosts & Roots`**（兼容别名 `SettingsWorkspace` / `SettingsRemote`），所有分组标题统一采用句首大写（Sentence Case），列表采用**零卡片套卡片的齐平细线行（Flush Hairline Rows）**与**渐进式披露（Progressive Disclosure）**：

### 4.1 上半区：`This computer`（单一表面卡片内以细线分隔三段）
1. **`Workspace folders`**：齐平细线列表展示本机扫描根目录 + `Choose Folder…`（原生目录选择器）与内联路径输入框；移除最后一个目录时展示内联校验条。
2. **`Share this computer`（Peer mTLS — 关闭态自动收起为单行）**：
   - 主开关行：标题 + 简明说明 + 状态徽章（`Off` / `Starting…` / `Listening` + `N active`）+ Toggle Switch。**关闭时完全折叠下方网络、邀请与已配对设备控件，保持零视觉负担。**
   - 开启后原地展开：
     - **活动摘要与邀请条**（`BgInset`）：显示活跃监听地址/端口、`mTLS` 短指纹（`icShieldCheck`）与 **`Generate Pairing Invite`**（若多地址活跃可切换邀请串所用 IP）；激活 120 秒配对窗口后内联展示 `grove-pair://…` 邀请串、`tabular-nums` 倒计时徽章、`Copy Invite` 与 `Cancel`；存在 `0.0.0.0` / `::` 通配绑定时常驻琥珀安全警示条。
     - **折叠区 `Network & port`**（默认收起，搜索命中时自动展开；右侧摘要 `Port 29418 · N interfaces`）：包含监听端口输入 + `Apply Port`、按 `Tailscale / LAN / Loopback` 排序的齐平细线网卡勾选列表 + `Rescan`、以及 `Manual Bind Address` 输入与自定义地址胶囊。
     - **折叠区 `Paired devices`**（默认收起，搜索命中时自动展开；右侧摘要 `None` / `N paired`）：齐平细线列表展示设备名、短指纹/最近 IP 与时间、在线绿点及一键 **`Revoke`**。
3. **折叠区 `Hidden items & group order`**（默认收起，有未保存草稿或搜索命中时自动展开；右侧摘要 `N hidden`）：展示本机隐藏仓/目录并支持一键 **`Unhide`**，下方内联编辑 `Group Order`、`Hidden Repositories` 与 `Hidden Directories`。

### 4.2 下半区：`Remote computers`
- 标题行右侧提供 **`+ Add Computer`**（Primary 按钮），点击直接进入面板内 Master-Detail 详情视图（不再弹窗套弹窗）。
- 单一卡片内以齐平细线行展示 `cfg.Hosts` 全部远端主机：每行含 Uplink Blue OS 图标 + 状态点 + 名称 + `Peer`/`SSH` Uplink Blue 徽章（兼容旧版附琥珀 `vX.Y ↑` 徽章）+ 单行等宽地址/目标与目录计数摘要 + 可选 SSH `Upgrade` + 启用开关 + 右侧详情箭头 `›`。点击行或箭头即钻入该主机的面板内详情页。

---

## 5. 面板内 Master-Detail 主机详情与 SSH 显式同意弹窗

### 5.1 面板内 Master-Detail 详情视图（`settingsHostDetailPane`，[remote_modals.go](../cmd/grove-gui/views/remote_modals.go)）
新增或编辑远端电脑时，直接在 Settings 右侧内容画布内切换为详情视图（按 `Esc` 或点击面包屑 **`← Hosts & Roots`** 返回列表，彻底消除模态叠模态）：
- **面包屑顶栏**：`← Hosts & Roots / Add computer`（新增态）或 `← Hosts & Roots / <Host Name> [Peer|SSH]`（编辑态）+ 关闭按钮。
- **编辑态实时状态卡片**：显示 OS 图标、在线状态点与文字、错误原因（若有）、启用开关、**`Reconnect`** 与 SSH 旧版 **`Upgrade`**。
- **连接与多目录配置卡片（`Connection` / `Configuration`）**：
  1. **`Grove Peer (macOS / Windows)`**：粘贴 `grove-pair://…` 邀请串实时解析预览 `Address` + `Fingerprint`，编辑 `Display Name` 与多目录 `Remote Directories`（留空表示包含全部共享根目录）；点击 **`Pair & Connect`** 或 **`Save Changes`**。
  2. **`Linux Server (SSH)`**：填写 `Display Name`、`SSH Target`（拦截 `-` 开头）、多目录 `Remote Directories`（原样保留 POSIX/`~/` 路径，留空沿用远端配置），以及默认折叠的 `Advanced Options`（`Remote Binary Path`、`Upload Source Mirror`）；支持只读 **`Probe Server`** 后 **`Save & Connect`**。
- **编辑态 `Hidden on this host` 区块**：列出该远端主机上隐藏的仓库与目录，支持在详情页内直接点击 **`Unhide`** 恢复。
- **底部操作栏**：编辑态左侧提供红色 **`Remove`**，右侧提供 `Cancel` 与主提交按钮。

### 5.2 SSH 显式同意与版本升级确认弹窗（宽 `520px`）
只读探测返回后，按结果呈现精准的单屏确认（使用 `BannerWarnBg` 提示风险信息，无多余套娃步骤）：
- **场景 A：远端未安装兼容 `grove`（需上传）**
  - 展示探测结果：`Linux (amd64)` · 未发现兼容版本；
  - 清晰列出写入动作卡片：`Source`（GitHub Release HTTPS + Ed25519 验签 / 本地缓存）→ `Destination`（`~/.grove/bin/grove-v0.5.0`）；
  - 按钮：`Cancel (Show Manual Command)` · **`Upload & Start Service`**。
- **场景 B：检测到旧版本（磁盘或运行中 Daemon，协议兼容）**
  - 对比条：`Remote: v0.4.0 (running via self-managed daemon)` → `Local: v0.5.0`；
  - 说明：`Uploading verifies Ed25519 signature first; old daemon shuts down gracefully only after the new binary passes self-check.`（若 `systemd` 托管则提供「以新版独立 `serve --stdio` 连接」替代重启 Daemon）；
  - 按钮：`Continue with v0.4.0` · **`Upload v0.5.0 & Restart Service`**。
- **场景 C：已有兼容同版/新版二进制，仅需启动 `serve --stdio` 或首次桥接 `grove.sock`**
  - 明确列出即将执行的命令（`<bin> serve --stdio`）及生命周期说明（“随连接断开自动退出”或“复用已运行 `grove.sock`”）；
  - 复选框：`Remember and allow starting service automatically for this host`（写入 `allow_auto_start`，上传新版本仍始终单独询问）；
  - 按钮：`Cancel` · **`Allow & Connect`**。

### 5.3 反向 `AskPass` 弹窗标识增强
在现有 `askpass_modal.go` 标题栏增加来源胶囊：
- 本机触发：保持原样；
- 远端触发：标题旁展示 `[Linux Build Server · git fetch]` 琥珀胶囊，副标题明确提示 `Sent encrypted to remote host only — never stored locally.`。

---

## 6. TUI 适配规范（`cmd/grove`，`80×24` 窄屏友好）

1. **Pane 1 压缩标题与防截断作用域徽章（`views.go`、`remote_tui.go`）**：
   - 多主机态下 Pane 1 标题压缩为 **`[1] Repos`**（宽足时附分体式 `总数 ●脏数` 计数），右侧嵌入自适应宽度防截断作用域徽章：`[@All · Nh]` → 窄屏自动退化为 `[@Nh]` / `[@All]`，聚焦单主机时显示 `[@Host…]`（远端主机采用 **`HostRemoteBadge`** Uplink Blue 着色）。
   - `Host` 行占 1 行：`▾ ● MacBook` / `▾ ● win-dev`（远端主机名采用 **`HostRemoteAccent`** Uplink Blue 着色，右侧分体展示 `总数 ●脏数` 或 `⟳` / `vX.Y↑`）；`Group` / `Repo` 缩进 1 列（单 `other` 组自动省略），`Worktree` 缩进 2 列；单机无远端时完全隐藏 `Host` 行。
2. **可滚动 Host Switcher 弹窗（`@`）**：
   - 在 Pane 1 按 **`@`** 打开居中可滚动 **`Host Scope`** 选择弹窗（取代逐个循环切换），列出 `◆ All Hosts (N hosts)` 与全部主机（实时状态点、类型标签 `local/peer/ssh`、分体 `总·脏` 计数与 `✓` 选中勾）；支持 `j/k` 移动、`Enter`/`Space` 选中、`0` 一键切回 `All Hosts`、`Esc`/`q` 关闭。
3. **Uplink Blue 远端上下文提示（Dark / Light / `NO_COLOR`）**：
   - 顶栏与 Pane 2（`Refs`）标题在选中远端仓库时显示 `[Host]` 徽章（`HostRemoteBadge`：Light `#1D4ED8` on `#EFF6FF` / Dark `#60A5FA` on `#162033`；`NO_COLOR=1` 下退化为清晰括号文本，零颜色转义）。
   - 当本机 Peer 服务存在活跃客户端时，顶栏右侧显示 `● Remote · N`。
4. **对齐 GUI 的 6 页设置弹窗（`,`）**：
   - 与 GUI 保持一致的 3 组 6 页结构：`Workspace`（`Hosts & Roots`、`Git & Auth`）、`Workflow`（`Workflow & Diff`、`Health & Scan`）、`App`（`Appearance`、`Shortcuts`）；`80×24` 窄屏自动退化为紧凑顶部标签栏。
   - **`Hosts & Roots`** 依次呈现 `This computer`（本地根目录与隐藏/组序）、`Remote computers`（`+ Add Peer computer…`、`+ Add Linux SSH host…` 与主机操作菜单）及 `Share this computer (Peer mTLS)`（关闭态折叠为单一开关行；开启后展开端口、网卡勾选、手动绑定、配对邀请与设备撤销）。SSH 探测确认与旧版升级复用居中确认 Dialog。

---

## 7. VS Code 控制设置与三端侧栏减噪（Shipped）

### 7.1 VS Code 统一双标签控制设置与远端护栏（`extensions/vscode`）
- **统一双标签 `ControlSettingsPanel`（`Hosts & Sharing` | `Git & Auth`）**：
  - `Grove: Remote Computers & Access` 与 `Grove: Git & Auth Settings` 共用单一容器，顶部提供原生分段标签页 `Hosts & Sharing` | `Git & Auth` 自由切换。
  - **`Hosts & Sharing`**：将 **`Remote computers`** 置于顶部（含内联 Add/Edit Peer & SSH 抽屉与齐平细线主机列表），将 **`Share this computer`** 置于下方且在关闭态折叠为单行（开启后通过可折叠披露条展开 `Network & port` 与 `Paired devices`），严禁卡片套卡片。
  - **`Git & Auth`**：顶部静默说明本机作用域；`Custom Git path` 仅在选中 `Custom` 时显示；`HTTPS credentials`、`Generate Ed25519 key` 与 `Test SSH connection` 均采用按需展开抽屉与齐平细线密钥列表。
- **Uplink Blue 远端上下文护栏（`tokens.css`、`TopToolbar.tsx`、`RepoNavigator.tsx`）**：
  - `tokens.css` 同步 `--g-host-remote`（Dark `#60a5fa` / Light `#1d4ed8`）、`--g-host-remote-soft` 与 `--g-host-remote-border`（高对比度主题自动衔接 `--vscode-contrastActiveBorder`）。
  - 操作远端仓库时，`TopToolbar` 顶部绘制 `2px` Uplink Blue 护栏线（`inset 0 2px 0 var(--g-host-remote)`），状态胶囊切换蓝色边框与蓝色远端主机徽章，`RepoNavigator` 子顶栏前置蓝色远端主机徽章。

### 7.2 三端共享侧栏减噪与多目录远端根编辑
桌面 GUI（`cmd/grove-gui/views/sidebar.go`）、终端 TUI（`cmd/grove/views.go` / `app.go` / `remote_tui.go`）与 VS Code 扩展（`extensions/vscode/src/fleetTree.ts` / `RemoteSettingsView.tsx`）在保持单机零退化与多主机路径隔离的前提下，统一落地五项减噪能力与多目录编辑器，并共享 `~/.config/grove/config.toml`：

1. **Host Scope 聚焦选择器**：多主机场景下可一键切换 `All Hosts` 或聚焦单台主机；完整主机列表始终保持可切换，而仓库计数、置顶区、隐藏抽屉、全折叠/展开与批量 Fetch/Pull 严格限定在当前 `HostScope` 且排除隐藏仓/目录。
2. **置顶仓库（Pinned Repos）**：支持按主机维度置顶常用仓库（持久化至 `[groups].pinned_repos` / `[[hosts]].pinned_repos`），在侧栏顶部形成独立紧凑置顶区。
3. **排序模式切换（`[ui].repo_sort`）**：支持在按分组（`group`）与按活跃度（`active`）之间一键切换，新增 `1.25px` 线性图标（Pin、Activity Sort、Collapse/Expand All、Eye-Off）。
4. **隐藏仓库 / 隐藏目录与隐藏抽屉**：支持按单仓（`hidden_repos`）或整个目录（`hidden_dirs`，在 `workspace` 发现与监听阶段即生效）隐藏低频项，并在侧栏底部提供可折叠的隐藏抽屉随时恢复。
5. **收敛式 Worktree 行与多目录远端根编辑器**：优化 Worktree 在侧栏的视觉收敛密度；主机配置支持逐条增删多个远端扫描目录（提交时自动包含未确认草稿行），并保持客户端输入原样透传（不做本机 `filepath.Abs` 或 `~/` 展开），兼容 POSIX、`~/` 与 Windows 盘符路径。
