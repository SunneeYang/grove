# Grove — 多主机远程控制面 UI / UX 设计规范

> **文档状态**：已实现（Shipped · GUI / TUI / VS Code 三端均已支持侧栏减噪与多目录远端根编辑）  
> **适用范围**：`cmd/grove-gui`（MyGo Native UI，Quiet Precision 视觉体系）、`cmd/grove`（Bubble Tea TUI，`80×24`–`160×48`）与 `extensions/vscode`（VS Code 扩展远端树与 Remote Settings）。  
> **设计语言**：严格沿用 [theme.go](../cmd/grove-gui/theme/theme.go) 的 *Quiet Precision* 色板、字号梯度、`1.25px` 线性矢量图标语法（[icons.go](../cmd/grove-gui/views/icons.go)）与无阴影细边层次；绝不引入与主工作台割裂的新色系或厚重卡片堆叠。

---

## 1. 设计意图与核心层次

- **用户与任务**：开发者在同一窗口中管理本机（macOS / Windows）与多台远端电脑（Windows / macOS Peer、Linux SSH）。高频操作是「一眼扫清哪台机器在线、哪台有脏仓、零延迟切入目标仓」；低频操作是「勾选本机可信网卡开启服务、复制单条邀请串配对、在 Linux SSH 探测后显式同意上传/升级与启动」。
- **视觉克制（60/30/10）**：中性冷灰构建结构，Teal（Light `#0D9488` / Dark `#14B8A6`）仅用于选中态与主动作；状态色只用于遥测圆点与告警徽章（Online `HealthOK`、Connecting/Older `HealthWarn`、Error `HealthErr`、Offline `TextMuted`）。
- **单机零退化**：当未配置任何远端主机（`len(cfg.Hosts) == 0`）时，**完全不渲染 `Host` 顶层行**，侧边栏像素级保持现状。

---

## 2. 新增 `1.25px` 线性矢量图标（`cmd/grove-gui/views/icons.go`）

所有新图标严格遵循 `stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round"`：

| 图标名 | 尺寸 | 语义 | SVG Path（`viewBox` 同尺寸） |
| :--- | :--- | :--- | :--- |
| `icHostMac` | `13×13` | macOS / 本机笔记本 | `M2 3 H11 V9 H2 Z M1 10.5 H12` |
| `icHostWindows` | `13×13` | Windows 桌面工作站 | `M2 2.5 H6 V6 H2 Z M7 2.5 H11 V6 H7 Z M2 7 H6 V10.5 H2 Z M7 7 H11 V10.5 H7 Z` |
| `icHostLinux` | `13×13` | Linux 服务器（终端机箱） | `M1.8 2.5 H11.2 V10.5 H1.8 Z M4 5.2 L5.8 6.7 L4 8.2 M6.8 8.2 H9` |
| `icRemoteGlobe` | `13×13` | Settings `Remote` 导航图标 | `M6.5 1.5 A5 5 0 1 0 6.5 11.5 A5 5 0 1 0 6.5 1.5 M1.8 6.5 H11.2 M6.5 1.5 C8.2 3.2 8.2 9.8 6.5 11.5 C4.8 9.8 4.8 3.2 6.5 1.5` |
| `icCopy` | `12×12` | 复制邀请串 / 远端路径 | `M4.2 4.2 H10 V10 H4.2 Z M2 7.8 V2 H7.8` |
| `icShieldCheck` | `12×12` | mTLS 已认证 / Ed25519 验签 | `M6 1.5 L10 3 V6.3 C10 8.6 8.2 10.1 6 10.8 C3.8 10.1 2 8.6 2 6.3 V3 Z M4.3 6.2 L5.6 7.5 L8 4.8` |
| `icLink` | `12×12` | 配对邀请 / 连接 | `M5 7.5 L7 5.5 M4.8 8.8 L3.6 10 A2 2 0 1 1 0.8 7.2 L2 6 M7.2 3.2 L8.4 2 A2 2 0 1 1 11.2 4.8 L10 6` |

---

## 3. 侧边栏四层树（`Host → Group → Repo → Worktree`）

### 3.1 300px 侧边栏空间节奏与防挤压规则
默认宽度 `300px`（最小 `180px`），严禁 4 层深缩进挤压仓库名与分支：

| 层级 | 节点类型 | 行高 | 左内边距 | 视觉样式 |
| :--- | :--- | :--- | :--- | :--- |
| **L1** | `sidebarHost` | `30px` | `8px`（零缩进） | 非首台主机顶部 `MarginTop(10)` + `1px BorderHairline` 顶分割；内部水平排布：`Chevron(10)` + `OS Icon(13)` + `Host Name(FontBodySm Semibold TextPrimary, Grow 1, Ellipsis)` + `Status Dot(6px)` + `Repo/Dirty Count(FontCaption Tabular TextMuted)`；悬停显式浮现 `↻` 刷新 / `⟳` 重连小按钮 |
| **L2** | `sidebarGroup` | `24px` | `14px` | 沿用现有 `SectionHeader` 样式（大写 `FontCaption`、`TextMuted`、悬停 `Fetch`）；若某 Host 下仅存在 `other` 单一组且未自定义组序，**自动省略组标题行**节省垂直与缩进空间 |
| **L3** | `sidebarRepo` | `28px` | `14px` | 保持现有行宽与右侧 Branch/Ahead/Dirty 计数；选中态使用 `BgSelected` + 左侧 `2px Accent` 选区导轨 |
| **L4** | `sidebarWorktree` | `24px` | `26px` | 保持现有 Graft 竖线与 Worktree 徽章 |

### 3.2 主机状态行（非 Online 时的内联微反馈）
当某台远端处于非在线状态且该 Host 节点未折叠时，在 `sidebarHost` 下方渲染单行紧凑内联状态条（`Padding(6, 12)`，不弹窗打断用户）：
- `HostConnecting` / `HostBootstrapping`：`12px` Spinner + `Connecting…` / `Probing Linux server…`（`TextSecondary`）
- `HostReconnecting`：琥珀点 + `Reconnecting in 4s…` + 右侧 `Retry` 轻量按钮
- `HostOffline` / `HostError`：红点 + 单行截断错误原因（悬停 Tooltip 看全文）+ 右侧 `Reconnect` / `Fix` 按钮
- **远端版本偏低提示（Peer / SSH 兼容旧版）**：在 `sidebarHost` 名称旁显示 `11px` 轻量琥珀胶囊 `v0.4`（Tooltip 提示新版可用；Linux SSH 点击直接打开升级重启确认弹窗）

### 3.3 右键菜单与全局操作
- **Host 行右键菜单**：`Refresh Host` · `Fetch All on Host` · `Reconnect` / `Disconnect` · `Upgrade Remote Grove…`（仅 SSH 旧版）· `Edit Host…`
- **顶部工具栏状态胶囊**：当存在已连接的远程客户端接入本机 Peer 服务时，在设置图标旁显示极简绿点徽章 `Remote · N`（点击直达 `Settings → Remote`）。
- **命令面板（`⌘K` / `Ctrl+K`）**：仓库/Worktree/分支条目右侧追加单行 muted 徽章 `[Win Workstation]` / `[build-01]`，模糊搜索同时匹配主机名。

---

## 4. `Settings → Remote` 标签页（索引 `SettingsRemote = 6`）

沿用 [settings_modal.go](../cmd/grove-gui/views/settings_modal.go) 现有 `980×700` 双栏布局与 `settingsGroup` / `settingsRow` 控件规范，新增第 7 项 `Remote`（位于 `Git & Auth` 之后，不破坏既有 `SettingsTab` 索引 `0..5`）：

### 4.1 上半区：`THIS COMPUTER (REMOTE ACCESS)`（macOS / Windows 显示）
1. **主开关行**：左侧标题 `Allow remote connections` + 说明「Other Grove instances on your trusted network can manage repositories under your configured roots using this computer's Git credentials.」；右侧 Toggle Switch + 实时运行状态胶囊（`Off` / `Listening · N connected`）。
2. **端口与监听地址选择器（扫描多选 + 手动输入）**：
   - **Port 行**：`92px` 等宽数字输入框（默认 `29418`），带校验提示；
   - **Local Network Interfaces（扫描列表 + `Rescan` 按钮）**：按 `Tailscale / WireGuard` → `LAN (Wi-Fi / Ethernet)` → `Loopback` 排序，每行为紧凑勾选行（Checkbox + 等宽 IP `100.64.0.12` + 网卡标签如 `utun4 · Tailscale` / `en0 · LAN` + 绑定健康状态点；部分网卡绑定失败时同行右侧显示琥珀警告文案）；
   - **Manual Bind Address 行**：等宽输入框（Placeholder `192.168.1.5 or 192.168.1.5:29418`）+ `Add` 按钮；若输入 `0.0.0.0` 在下方显示一行琥珀提示条（`Binding 0.0.0.0 exposes the TLS port on all interfaces, including public Wi-Fi.`）。
3. **配对邀请胶囊（Pairing Invite）**：
   - 服务开启后展示 `mTLS Fingerprint`（等宽截断 `sha256:9a3f…c81e` + `icShieldCheck`）；
   - 点击 **`Generate Pairing Invite`**（Primary 按钮）开启 120 秒一次性配对窗口：展开只读等宽邀请串框（`grove-pair://<selected-ip>:<port>?fp=...&s=...`，若勾选多地址提供下拉选要填入邀请串的优选地址）+ **`Copy Invite`** 按钮 + `tabular-nums` 倒计时徽章 `01:58` + `Cancel`。
4. **已配对设备列表（Paired Devices）**：
   - 每行显示：`Device Name`（`TextPrimary Medium`）· `cert_fp` 短码 & 最近连接时间/IP（`FontCaption TextMuted`）· 活跃绿点（在线时）· 右侧危险文字按钮 `Revoke`（即时踢下线并删指纹）。

### 4.2 下半区：`REMOTE COMPUTERS`
- 列表展示 `cfg.Hosts` 中所有远端电脑：每行含 `OS 图标` + `名称` + `模式徽章 (Peer / SSH)` + `地址/ssh_target` + 实时状态点 + 启用开关 + `Edit` / `Remove`；
- 右上角提供 **`+ Add Computer`**（Primary 按钮），打开专用 `Add Computer` 弹窗。

---

## 5. `Add Computer` 与 SSH 显式同意/升级弹窗

### 5.1 `Add Computer` 弹窗（宽 `540px`）
顶部使用现有 `segmentedControl` 切换两种模式：
1. **Tab 1：`Grove Peer (macOS / Windows)`**
   - 主焦点为单框输入 **`Pairing Invite`**（等宽多行/单行框，Placeholder `Paste grove-pair://… invite string from the other computer`）；
   - 粘贴后自动解析并实时展示预览条（`Address` + `Server Fingerprint` + 可编辑 `Display Name`）；
   - 底部按钮：`Cancel` · **`Pair & Connect`**（展示进度：`Verifying TLS fingerprint…` → `Exchanging mTLS identity…` → `Connected`）。
2. **Tab 2：`Linux Server (SSH)`**
   - 表单字段：`Display Name`、`SSH Target`（Placeholder `dev@build-01 or ~/.ssh/config alias`，实时拦截 `-` 开头）、`Remote Roots`（逗号/多行路径，提示“留空则沿用远端 config / Daemon 配置”）；
   - 折叠高级区（默认收起）：`Remote Binary Path (optional)`、`Upload Source Mirror / Local Archive (optional)`；
   - 底部按钮：`Cancel` · **`Probe Server`**（严格只读探测，绝不静默写文件或启服务）。

### 5.2 SSH 显式同意与版本升级确认弹窗（宽 `520px`）
只读探测返回后，按结果呈现精准的单屏确认（使用 `BannerWarnBg` 提示风险信息，无多余套娃步骤）：
- **场景 A：远端未安装兼容 `grove`（需上传）**
  - 展示探测结果：`Linux (amd64)` · 未发现兼容版本；
  - 清晰列出写入动作卡片：`Source`（GitHub Release HTTPS + Ed25519 验签 / 本地缓存）→ `Destination`（`~/.grove/bin/grove-v0.5.0`）；
  - 按钮：`Cancel (Show Manual Command)` · **`Upload & Start Service`**。
- **场景 B：检测到旧版本（磁盘或运行中 Daemon `v0.4.0 < v0.5.0`，协议兼容）**
  - 对比条：`Remote: v0.4.0 (running via self-managed daemon)` → `Local: v0.5.0`；
  - 说明：`Uploading verifies Ed25519 signature first; old daemon shuts down gracefully only after the new binary passes self-check.`（若 `systemd` 托管则显示提示，提供「以新版独立 `serve --stdio` 连接」替代重启 Daemon）；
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

1. **Pane 1 四层树压缩**：
   - `Host` 行占 1 行：`▾ ◉ MacBook (12)` / `▾ ◉ win-dev (5)` / `▾ ◌ build-01 ⟳`（不显示多余括注，`●` 绿 / `◌` 琥珀 / `×` 红）；
   - `Group` 缩进 1 列（单 `other` 组自动省略），`Repo` 缩进 1 列，`Worktree` 缩进 2 列；
   - 单机无远端时隐藏 `Host` 行。
2. **快捷键**：
   - `Pane 1` 中在 `Host` 行按 `Enter`/`Space` 折叠展开、`r` 刷新该主机、`R` 重连该主机；
   - `Ctrl+K` 命令面板结果带 `[host]` 后缀；
   - `,` 设置弹窗新增第 6 项 `Remote`（查看/开关本机 Peer 服务、勾选网卡、生成并复制配对邀请串、添加/删改远端主机；SSH 探测确认与旧版升级复用现有居中确认 Dialog 体系）。

---

## 7. 三端侧栏减噪与多目录远端根编辑（Shipped）

当仓库规模扩大并叠加多台远端主机时，桌面 GUI（`cmd/grove-gui/views/sidebar.go`）、终端 TUI（`cmd/grove/views.go` / `app.go` / `remote_tui.go`）与 VS Code 扩展（`extensions/vscode/src/fleetTree.ts` / `RemoteSettingsView.tsx`）在保持单机零退化与多主机路径隔离的前提下，统一落地五项减噪能力与多目录编辑器，并共享 `~/.config/grove/config.toml`：

1. **Host Scope 聚焦选择器**：多主机场景下可一键切换 `All Hosts` 或聚焦单台主机；`ViewModel.Hosts` 始终保留完整主机列表供切换，而仓库计数、置顶区、隐藏抽屉、全折叠/展开与批量 Fetch/Pull 严格限定在当前 `HostScope` 且排除隐藏仓/目录。
2. **置顶仓库（Pinned Repos）**：支持按主机维度置顶常用仓库（持久化至 `[groups].pinned_repos` / `[[hosts]].pinned_repos`），在侧栏顶部形成独立紧凑置顶区。
3. **排序模式切换（`[ui].repo_sort`）**：支持在按分组（`group`）与按活跃度（`active`）之间一键切换，新增 `1.25px` 线性图标（Pin、Activity Sort、Collapse/Expand All、Eye-Off）。
4. **隐藏仓库 / 隐藏目录与隐藏抽屉**：支持按单仓（`hidden_repos`）或整个目录（`hidden_dirs`，在 `workspace` 发现与监听阶段即生效）隐藏低频项，并在侧栏底部提供可折叠的隐藏抽屉随时恢复。
5. **收敛式 Worktree 行与多目录远端根编辑器**：优化 Worktree 在侧栏的视觉收敛密度；`Settings → Remote` 与主机编辑弹层支持逐条增删多个远端扫描目录（提交时自动包含未确认草稿行），并保持客户端输入原样透传（不做本机 `filepath.Abs` 或 `~/` 展开），兼容 POSIX、`~/` 与 Windows 盘符路径。
