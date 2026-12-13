# Grove Mobile — 移动端交互、视觉与自适应架构设计规范

> **设计定稿 · 2026-12-13（v0.7.0）**　[原生应用](../cmd/grove-mobile) 与 [远程控制器](../internal/mobile) 已完成「工作区抽屉 + 历史优先 3-Tab」工作台重构、弱网 Deflate/Slim 协议优化与提交图统一列距修复，进入 v0.7.0 发布。
> **适用范围**：`cmd/grove-mobile`（iOS / iPadOS / Android 常规直板机与折叠屏，含 **vivo X Fold3 Pro** 外屏 `21:9` 与展开内屏 `2480×2200`）、`internal/remote/runtime`（`RemoteOnly` 移动生命周期扩展）、`internal/remote/rpc` & `server`（帧级 Deflate 压缩、Slim Wire 裁剪与弱网心跳宽限）、桌面端配对二维码增量（`cmd/grove-gui`）\
> **技术栈基线**：全栈 Go + MyGo Native UI（`github.com/egoist/mygo` Metal / OpenGL ES 原生渲染 + `ui/mobile` + 官方插件），零 `gomobile` / FFI 胶水、零新增跨端语言。\
> **视觉来源**：严格继承 [DESIGN_VISUAL.md](../DESIGN_VISUAL.md)、[DESIGN_REMOTE_UI.md](DESIGN_REMOTE_UI.md) 与 [theme.go](../cmd/grove-gui/theme/theme.go) 的 *Quiet Precision* + *Uplink Blue* 精密仪器视觉体系。

---

## 设计定稿与双版取舍

[手机端实绘三屏](images/mobile-phone.png)　·　[折叠屏展开（深色并排）](images/mobile-fold-dark.png)　·　[折叠屏展开（浅色分栏）](images/mobile-fold-light.png)　·　[早期离线原型](mobile-prototype.html)

**对齐桌面端「历史优先 + 抽屉选仓」心智，手机上单手完成一次审阅，展开后连续检查多个仓库。** 通过左上角工作区抽屉（对应桌面 Col 1）选择任意主机和工作树后，直接落到单仓 3-Tab 工作台（默认**历史**，同屏切**改动**与**分支**）。展开时保留选中项与侧轨，左侧直接切提交/文件/分支，右侧实时联动 Diff 与可折叠提交栏。所有写操作都指向远端电脑上的工作树，只有明确开启推送才会更新上游。

| 同一任务 | 早期 v2 | 中文交互初稿 | 最终选择 |
| --- | --- | --- | --- |
| 检查多个仓库 | 列表紧凑，切页后可能仍显示旧 Diff | 有主机分组、工作树和筛选，点仓库会离开仓树 | 内屏点仓库只更新右侧，点文件才进入审阅。外屏保留单栈 |
| 读代码 | 有函数上下文与词级强调，触点偏小 | 有双行号、部分暂存和并排视图，长行折断 | 恢复函数和词级强调，并排两侧同步横滚。触控目标至少 44dp |
| 审核配置与美术 | 有表格与图片，但类型标签实际在切换文件 | 表格能看源码，样例按固定行数展示，缺少图片 | 按文件类型切换工具。表格按主键对齐，图片叠层或并排 |
| 提交和推送 | 主操作是 Commit & Push，目标与范围不够清楚 | 主机、分支、部分暂存和待推送数可核对，内屏有重复输入框 | 统一提交抽屉，默认仅提交，推送单独开启，展示全部待推送记录数 |
| 分配内屏空间 | 画布集中，文件统计可扫读，细分隔条难拖 | 触控更好，但上下工具栏重复、文件统计被隐藏 | 52dp 导轨通顶，分栏移除重复底栏，统计移到路径行。分隔条可拖动、复位和收起 |

### 原型验证范围

在桌面浏览器中直接打开 HTML。顶部切换手机、21:9 外屏或展开内屏，内屏标题右侧可切换逻辑尺寸。三个手机画面共享同一份模拟数据，刷新即还原。小窗口直接显示应用。

- **可操作**　主机配对和断线模拟、多仓巡检、逐段暂存、仅丢弃未暂存内容、仅提交与可选推送、快进拉取、只读历史、表格与图片对比、分栏和全幅。示例 CSV 使用唯一首列及无引号字段，图片与体积为演示素材。
- **验证边界**　浏览器里的配对、连接和仓库写入都使用模拟数据。原生端的协议、设备权限与 Git 操作需要单独验证。

## 1. 产品定位、核心场景与范围边界

### 1.1 定位：纯远端多主机 Git & Worktree 控制面
移动端不承担本地写代码或本机托管 Git 仓库的职责，定位为开发者随身携带的**多机巡检、富媒体 Diff 审阅与轻量控制终端**，用于访问本机电脑（macOS / Windows）与开发服务器（Linux）上的仓库。

### 1.2 核心场景
1. **多机巡检与 Agent / Worktree 监工**：随时查看多台电脑和服务器上的脏仓、领先/落后状态及并发 AI Agent 产出的 Worktree 改动。
2. **富媒体 Diff 审阅**：在手机外屏单手或折叠屏展开大屏上直接审阅远端算好的 Code/AST 语义 Diff、Mova/CSV/XLSX 配置表 Diff、图片洋葱皮对比与 8 色提交图。
3. **轻量 Git 控制**：按文件或按 Hunk 暂存/撤销、Commit、Fetch / Pull / Push、切换/创建/安全删除分支与 Worktree、响应远端反向 `AskPass` 凭据请求。

### 1.3 明确非目标（v1 边界）
1. **不支持手机本地 Git 仓库**：移动端零本地 `internal/core` Git 执行，不引入 `libgit2` 或本机文件监听。
2. **不支持折叠屏半折悬停（Tabletop / Flex）姿态**：仅处理外屏（`Compact`）与展开内屏（`Unfolded`）两种形态，避免引入折痕角度传感器与厂商私有适配复杂度。
3. **不支持通用代码编辑器与复杂三方冲突手改**：冲突态仅展示横幅与 `Continue` / `Abort`（或按文件选择 ours/theirs）。
4. **v1 不在移动端内置 SSH 子进程或 SSH 自动上传**：Linux 服务器统一通过现成 `grove remote-serve --listen`（Peer mTLS）接入，一套协议覆盖 macOS / Windows / Linux；免守护进程纯 Go SSH（基于 `golang.org/x/crypto/ssh` 实现 `ssh.CommandRunner`）留待 v2 按需扩展。
5. **v1 不自建公网中继服务器**：跨网访问默认依托局域网或 Tailscale / WireGuard 等私网通道。

---

## 2. 技术架构与代码边界

### 2.1 分层拓扑

```mermaid
flowchart LR
    subgraph Mobile["cmd/grove-mobile (iOS / Android · MyGo Native UI)"]
        SHELL["Adaptive Shell<br/>Compact (&lt;600dp) | Unfolded (&ge;600dp)"]
        VIEWS["Mobile Views &amp; Lenses<br/>Workspace Drawer / History / Changes / Refs / Diff"]
        CTRL["internal/mobile.Controller<br/>App Sandbox Store + 系统密钥存储"]
        PLUGINS["MyGo Plugins<br/>camera(QR) · biometrics · Haptics · Power"]
        SHELL --> VIEWS --> CTRL
        PLUGINS --> CTRL
    end

    subgraph Shared["现有纯 Go 共享层 (零 UI 依赖)"]
        RTM["internal/remote/runtime.Manager<br/>RemoteOnly + Pause()/ResumeNow()"]
        APP["internal/app<br/>RepoKey · Cache · DiffLayout · TableView"]
        CTRL --> RTM
        CTRL --> APP
    end

    subgraph Hosts["远端主机 · Peer 服务与改动摘要"]
        MAC["macOS / Windows Grove<br/>内置 Peer mTLS Server"]
        LNX["Linux Server<br/>grove remote-serve --listen"]
    end

    RTM <-->|"TLS 1.3 + Ed25519 mTLS + Framed RPC (Deflate + Slim Wire)"| MAC
    RTM <-->|"TLS 1.3 + Ed25519 mTLS + Framed RPC (Deflate + Slim Wire)"| LNX
```

### 2.2 架构守卫与现有代码协同
1. **独立应用入口 `cmd/grove-mobile`**：维护独立 `mygo.json`（iOS/Android Bundle ID、相机/本地网络权限、签名与图标），不向桌面 `cmd/grove-gui` 注入移动端构建配置，也不携带桌面本机 `gitexec` / 菜单栏 / 系统托盘代码。
2. **严格遵守 [internal/arch_test.go](../internal/arch_test.go)**：
   - `cmd/grove-mobile` 纳入 `TestFrontendsUseRemoteRuntime` 守卫范围，**严禁**直接导入 `internal/remote/client`、`internal/remote/rpc` 或直接调用 `peer.OpenStore/Dial`；所有远程会话管理必须经由 `internal/remote/runtime.Manager`。
   - `internal/remote/runtime` 新增最小纯 Go 能力：`Options.RemoteOnly`（跳过 `LocalHostID` 初始化）、`Pause()`（切后台暂停心跳与重连退避）与 `ResumeNow()`（回前台立即探测并在断线时零退避重连）。
   - 电脑端通过 [diff.ReviewChanges](../internal/core/diff/review.go) 返回改动摘要。单文件操作复核目标路径与检出状态，批量操作核对完整目标集合，提交核对整个暂存区。无法完整核验的文件会阻止涉及它的写入，不影响单独暂存其他文件。
3. **沙盒存储与安全**　配置和客户端公钥证书保存在应用私有目录。客户端 Ed25519 私钥由 `mygo.Secrets` 接入 iOS Keychain 或 Android Keystore 保护的存储。密钥服务出错时停止相关操作，禁止回退到明文私钥文件。
4. **跨端构建与包体积**：
   - 移动端构建默认**不启用** `grammar_subset` tag，自动命中 [treesitter_disabled.go](../internal/core/highlight/treesitter_disabled.go)（因为 AST/语法高亮全部在远端计算完成，手机只需渲染传回的 `model.HighlightToken` 与 `model.StructuralDiff`），保持包体轻盈。
   - 桌面端保持 `CGO_ENABLED=0`；移动端由 `mygo build -platform ios|android` 接管各自工具链（iOS 经 Xcode clang，Android 经 NDK 按 16 KB 页对齐打包 `.aab` 与 ARM64 `.apk`）。
   - 共享主题与无窗口依赖的状态/视图工具逐步沉淀至内部共享包，避免与 `cmd/grove-gui` 漂移。
5. **弱网与移动端流量优化（`v0.7.0`）**：
   - `session.Hello` 协商帧级 `deflate` 压缩与 `slim` 精简协议：剥离冗余高亮 Token、已由预览流下发的图片/表格原始字节与服务端预构 `CommitItem.Graph`，客户端按需本地水合提交图并保留旧版兼容。
   - 移动端拉取 Diff 默认开启紧凑表格、缩放图片预览与已知状态裁剪选项；RPC 写超时随分片进度重置，弱网下若存在入站读取活跃，心跳允许最多连续 3 次 ping 超时宽限而不误断连。

---

## 3. 视觉设计系统（Quiet Precision · Mobile）

### 3.1 设计意图与核心纪律（Operate 模式）
- **核心焦点**：**Diff 画布是绝对主角**。所有导航、列表与提交栏均为低噪结构，视觉层次依靠表面亮度微阶 + 字重对比 + `1px` 低透明细线构建，严禁嵌套圆角大卡片、装饰性渐变、大面积重阴影和 emoji 图标。
- **60 / 30 / 10 克制配比**：约 90% 面积为单一冷中性灰/暖石白阶梯；**Pine Teal** 用于当前选中态与主操作按钮；**Uplink Blue** 专用于远端主机身份护栏；Git 语义色仅服务增删改与健康告警。
- **零无意义动画**：高频切文件、切 Tab、切 Diff 模式保持 `0ms` 即时响应；仅底部 `Sheet`、分栏吸附与按压缩放使用 `140–220ms` `ease-out` GPU 合成动画，并遵守系统减弱动态效果设置。

### 3.2 表面层级与双语义锚点（100% 对齐 `theme.go`）

| 令牌 | 角色 | Dark（`darkPalette`） | Light（`lightPalette`） |
| :--- | :--- | :--- | :--- |
| `BgInput` | 内凹搜索框、Commit 输入框 | `#0D0E11` | `#EEEFF2` |
| `BgCanvas` | Diff 主画布（最高对比度） | `#111215` | `#FFFFFF` |
| `BgPane` | 主列表（Repos / Changes / Graph） | `#15171B` | `#F8F9FA` |
| `BgSidebar` / Rail | 底部 Tab 栏 / 内屏 `52dp` 导航轨 | `#181A1F` | `#F2F3F5` |
| `BgElevated` | 底部 `Sheet`、弹窗、AskPass 浮层 | `#1D1F25` | `#FFFFFF` |
| `BorderHairline` | `1px` 分栏线与齐平行分隔线 | `rgba(255,255,255,0.065)` | `rgba(15,23,42,0.075)` |
| `Accent` / `AccentFill` | Pine Teal 选中导轨与主按钮 | `#14B8A6` / `#0F9688` | `#0D9488` |
| `HostRemote` / `Subtle` | Uplink Blue `2px` 顶护栏与主机胶囊 | `#60A5FA` / `rgba(96,165,250,0.13)` | `#1D4ED8` / `rgba(29,78,216,0.10)` |
| `Added` / `Removed` / `Modified` | Git 语义色与词级底色 | `#34D399` / `#F87171` / `#E5A93B` | `#1A7F37` / `#CF222E` / `#B45309` |

### 3.3 移动端触控排版与尺寸标尺（比例 `1.2`，`4dp` 网格）

| 角色 | 字号 / 字重 / 行高 | 字体与特性 | 触控尺寸规范 |
| :--- | :--- | :--- | :--- |
| 导航标题 / 仓库名 | `17sp` / `600` / `22dp`（`-0.01em`） | 系统无衬线（SF Pro / Roboto） | 顶栏高 `44dp`（+ 安全区） |
| 列表主行（文件名 / 仓名） | `14sp` / `500` / `20dp` | 系统无衬线，单行省略 | 手机主行约 `58–62dp`，内屏主行 `48–52dp`，工作树子行 `≥ 44dp` |
| 辅助路径 / 分支名 | `11.5sp` / `400` / `16dp` | 等宽字体，`TextMuted` / `TextSecondary` | 与主行垂直间距 `2dp` |
| Diff 代码正文 | `12.5sp` / `400` / `20dp`（双指缩放 `10–18sp`） | `SF Mono` / `JetBrains Mono` | 行号列 `tnum` 右对齐，代码横向惯性滚 |
| 遥测计数与徽章 | `11sp` / `600` / `14dp` | 等宽字体 + `FontFeatures("tnum")` | 胶囊圆角 `4–6dp`，按钮最小触控热区 `44×44dp` |

### 3.4 图标规范
沿用 [icons.go](../cmd/grove-gui/views/icons.go) 的 `1.25px` 线性矢量语法（`stroke-linecap="round" stroke-linejoin="round"`）：
- 复用：`icHostMac`、`icHostWindows`、`icHostLinux`、`icRemoteGlobe`、`icShieldCheck`、`icRepoFolder`、`icRefresh`、`icFetch`、`icPull`、`icPush`、`vecLocalChanges`、`vecAllCommits`。
- 移动端新增图标（同 `1.25px` 线宽）：`icQRScan`（扫码配对）、`icExpandCanvas` / `icCollapseCanvas`（内屏全幅 Diff 切换）、`icBackChevron`（栈式返回）。

---

## 4. 双态自适应布局规范（外屏 / 直板机 vs 折叠屏展开内屏）

所有布局切换**严格由 `Window.Bounds.Width` 驱动，绝不硬编码机型名**，天然适配 iPhone、常规 Android 直板机、**vivo X Fold3 Pro（外屏 + 展开内屏）**与平板。

### 4.1 参考设备逻辑尺寸映射

| 设备形态 | 物理分辨率与比例 | 典型逻辑尺寸（dp） | 命中布局模式 |
| :--- | :--- | :--- | :--- |
| iPhone / 常规 Android 直板机 | `19.5:9` ~ `20:9` | `390×844dp` ~ `412×915dp` | **`Compact`（`< 600dp`）** |
| **vivo X Fold3 Pro 外屏（合盖）** | `6.53"` `2748×1172`（`21:9`，`457 ppi`） | 约 `390×916dp` ~ `412×968dp` | **`Compact`（`< 600dp`）** |
| **vivo X Fold3 Pro 内屏（展开竖握）** | `8.03"` `2480×2200`（`10:8.9`，`412 ppi`） | 约 `733×827dp`（`3.0x`）或 `838×945dp`（`2.625x`） | **`Unfolded`（`≥ 600dp`）** |
| **vivo X Fold3 Pro 内屏（展开横握）** | `8.03"` `2200×2480` 转置 | 约 `827×733dp` 或 `945×838dp` | **`Unfolded`（`≥ 600dp`）** |

### 4.2 模式 A：`Compact`（`width < 600dp` — 外屏与直板机）
- **顶栏 + 工作区抽屉**　顶栏常驻 Uplink Blue 仓库/分支触发胶囊（`≡ · repo / branch ▾`）与领先/落后计数、刷新按钮；点击胶囊唤出覆盖式**工作区抽屉**（对应桌面 Col 1），内含主机筛选、搜索、`全部 / 有改动 / 工作树` 过滤、置顶区、`Host → Repo → Worktree` 树及底部「主机管理与配对」「设置」入口。抽屉独立挂载在快照驱动的 `ui.Dynamic` 之外以保持输入焦点与系统返回键一致响应。
- **底部 3-Tab 导航**　[自适应外壳](../cmd/grove-mobile/views/shell.go) 绘制 56dp 高的底栏并避让安全区，聚焦当前选中仓库的三个工作面：**「历史」**（默认首页）、**「改动」**（带文件数角标）与**「分支」**（含分支、标签、工作树与 Stash）。
- **单栈钻取与 Diff 全高阅读**　用页签和选中项决定显示的页面，返回按钮与系统返回键逐层退出抽屉、文件、提交详情或弹窗。进入代码/表格/图片 Diff 时收起底栏：工作区差异底部提供前后文件、整文件暂存与提交入口；历史差异保持只读浏览和返回。
- **单手控制重心**　主机配对、提交、分支操作与 AskPass 凭据统一使用[底部抽屉](../cmd/grove-mobile/views/sheets.go)。软键盘改变安全区时只调整可视区域，保留正在输入的内容和焦点。

### 4.3 模式 B：`Unfolded`（`width ≥ 600dp` — 折叠屏展开内屏与平板）
**核心原则：不在折痕处强行对半分栏，最大化利用展开大屏宽度服务 Diff 与宽表阅读。**

1. **三段空间分配（工作台默认态）**：
   - **导航轨**固定宽 `52dp`，在蓝色主机标识线下通顶：顶部为工作区抽屉触发按钮（`≡`）与单仓 3-Tab（**历史 / 改动 / 分支**），底部放置「主机管理」「设置」与「深浅色切换」。
   - **主列表**默认宽 `260dp`，顶部保留当前仓库/分支胶囊与同步计数，随左侧 3-Tab 切换显示提交图、改动文件列表或分支/标签/工作树/Stash 列表。
   - **右侧内容区**随选中项实时联动（提交详情 + 文件、代码/表格/图片 Diff + 可折叠底部提交栏，或分支/工作树操作详情）。按 `屏宽 − 52 − 主列表 − 1` 计算画布宽度，在 `733 / 838 / 945dp` 下分别留出 `420 / 525 / 632dp`。
2. **可拖拽触屏分隔条（Master ↔ Diff）**：
   - **视觉**：`1px` `BorderHairline` 竖线，中段绘制低饱和度 `3×32dp` 竖向胶囊抓手；手指按住时竖线与抓手高亮 `Accent` 松青。
   - **触控与手势隔离**：显式绑定 `DragAxis(style.Horizontal)` 与 **`20–24dp`** 居中透明触控热区（规避 `mygo/ui.Split` 默认 `6dp` 抓手无轴锁、易与列表上下滚动冲突的问题）。
   - **边界、复位与吸附折叠**：
     - 当屏宽 ≥ 683dp 时，主栏宽度限制为 `210dp` 至 `min(360, 屏宽 − 473)dp`，右栏至少 420dp。600–682dp 保留 210dp 主栏并允许画布横滚。临时缩窄窗口不覆盖用户上次拖动的宽度。
     - **双击抓手**立即复位默认 `260dp`，拖拽结果持久化保存；
     - 向左拖过 **`< 160dp`** 阈值时触发 `mygo.Haptics` 轻震，松手吸附收起主列表，无缝切换至「全幅 Diff 模式」。
3. **一键全幅 Diff 模式（Unfolded · Focus Diff）**：
   - 点击文件头的全幅按钮或向左拖过阈值，收起主列表。主机标识随文件头保留，工作区差异恢复底部切文件和暂存操作。只读历史保留提交返回入口。
   - 代码画布实际宽度达到 `560dp` 才提供并排切换。宽表冻结首列，按内容横向滚动。
   - 点击左侧 `52dp` 导轨任意图标或顶栏「恢复列表」立即回到主从双栏。

### 4.4 外屏 ↔ 内屏切换连续性
当 vivo X Fold3 Pro 展开或合盖触发窗口尺寸变化时：
- 同一进程中复用控制器和视图状态。尺寸变化时保留当前页签、文件与草稿，按可用宽度重排。主机页和仓库页不会因其他页签缓存了文件而进入差异视图。
- 进程恢复由 `mygo.KeepState` 仅保存 [RestorableState](../cmd/grove-mobile/views/model.go) 中的偏好、筛选和按仓库区分的提交草稿；冷启动时通过应用私有 `0600` 文件（[last_repo.go](../cmd/grove-mobile/last_repo.go)，仅记录 `HostID + Path`，不含任何凭据）配合有界启动宽限窗口恢复上次显式选中的仓库。配对邀请、AskPass 内容、认证回调与写操作目标均不得进入恢复数据。重启后重新读取远端状态。

---

## 5. 核心交互流与 MyGo 控件映射

### 5.1 Uplink Blue 多机防误操护栏
移动端所有仓库均为远端主机，为防止把发往 `MacBook-Pro` 的操作误推到 `linux-build-01`：
1. `2px` 蓝线贯穿内容区顶部，主机选择器常驻手机顶栏或内屏主列表。全幅审阅时随文件头显示。查看全部主机时，右侧改动标明归属，避免同名仓库混淆。
2. 提交、推送、拉取、丢弃的最终确认按钮写出主机名，面板完整显示仓库、分支与影响范围。提交前核对工作树和暂存区，若电脑端已更改则保留草稿并要求重新审阅。
3. 可选为丢弃单文件未暂存改动和移除干净工作树开启系统认证。取消、切换目标或切到后台后，迟到的认证成功回调不得执行写入。不提供强制推送、强删脏工作树或整目录丢弃。

### 5.2 核心工作面交互细节
1. **工作区抽屉（`Workspace Drawer` · 对应桌面 Col 1）**：
   - 承载多主机 4 层树（`Host → Group → Repo → Worktree`，自动折叠单 `other` 组）、Grove 标志性 `1px` **Worktree Graft Rail** 与右对齐 `tnum` 遥测条（`M3 ↑1 2wt`）。
   - 支持顶部主机筛选胶囊、实时搜索框、`全部 / 有改动 / 工作树` 过滤与置顶区；点选任意仓库或工作树后关闭抽屉并直接落到该仓「历史」页，不再跨页签跳转。
   - 底部固定提供「主机管理与配对」与「设置」入口。主机管理面板支持扫码配对（识别桌面 [settings_remote.go](../cmd/grove-gui/views/settings_remote.go) 生成的 120s 二维码并按 4 位分组核对 64 位 SHA-256 指纹）、粘贴邀请、`grove-pair://` 深链、独立重连与删除主机。
2. **`History`（默认首页 · 8 色提交图）**：
   - 选仓即自动加载提交历史，顶栏内嵌搜索框（`搜索提交信息 / SHA…`）与 `全部分支 / 当前分支` 切换胶囊，支持 200 条/页增量加载。
   - 保留 8 色矿石色矢量泳道（`theme.GraphLaneColors`）与 Ref 胶囊；列表层通过 `mobileGraphMetrics` 为整个列表计算统一列距 `pitch` 并裁切到图区，确保多分支并发轨道跨行严丝合缝对齐且不挤占提交标题。
   - 点击提交展示完整 SHA（支持一键复制）、Ref、父提交、变更文件列表，以及轻量提交操作（`在此建分支` / `Checkout` / `Cherry-Pick` / `Revert`）；点击历史文件进入只读 Diff（明确标记「只读」并隐藏所有写入口）。
3. **`Changes`（改动审阅与提交）**：
   - 按未暂存、部分暂存、已暂存清晰分组，每个文件只出现一次；支持整文件暂存/取消、逐 Hunk 暂存/取消与单 Hunk 丢弃、未跟踪文件确认丢弃，以及带 `Amend` 和「提交并推送」（支持 `Push -u` 建立上游）的提交面板（手机端用底部抽屉，展开内屏在右栏底部提供可折叠提交栏）。
   - 支持 `Fetch`、`Pull` 策略选择（`rebase` / `ff_only` / `merge`）与冲突横幅（`Continue` / `Abort`）。提交和丢弃前均由远端复核工作树与暂存区指纹，若电脑端已被改动则保留草稿并要求重新审阅。
4. **`Refs`（分支、标签、工作树与 Stash）**：
   - 聚合当前仓库的本地/远端分支（完整保留 `refs/heads/` 前缀避免同名标签冲突，支持 `Switch`、`Stash & Switch`、新建、重命名、安全删除、Merge、Rebase）、标签、关联 Worktree（新建与 `worktree.RemoveChecked` 安全移除）以及 Stash（`Create` / `Apply` / `Pop` / `Drop`）。

### 5.3 四套富媒体 Diff Lens 移动化

文件类型决定可见的工具，切换查看方式不换文件。代码块显示函数上下文与词级差异，并排时按行对齐并同步横滚，保留缩进。表格按主键匹配，新增与删除整行着色，修改只高亮变化的单元格。图片用滑块调节新图透明度，可切换并排。

| Lens | 移动端专属适配 | 对应 MyGo 能力 |
| :--- | :--- | :--- |
| **Code & AST Semantic Diff** | 默认 Unified 视图，保留 `@@` Hunk 标题行内联 `Stage Hunk` / `Unstage` 胶囊与可展开 `+20` 折叠行；双指捏合调节代码字号；内屏全幅/横屏支持 `Unified \| Split`；AST 模式提供 `Hide Fmt` / `Hide Cmt` / `Semantic` 顶部筛选胶囊。 | `ui.List` 虚拟化 + `ui.RichText` + `Element.OnPinch` |
| **Table Diff（Mova / CSV / XLSX）** | 默认开启 `Changed Only`；首列主键（`Key`）左侧冻结，其余列横向惯性滚动；顶部单行紧凑工具条提供 `Sheet` / `Key` / `Table \| Raw` 切换（点击弹出 `ui/mobile.Sheet` 选择）。 | 虚拟化行 + 横向 `ScrollView` |
| **Image Diff** | 棋盘格底纹支持 **Onion-Skin 叠层滑块**（默认，单手最好用）、**Side-by-Side**（内屏宽幅下极佳）与懒计算 **Pixel Diff**；画布包裹 `ui/mobile.Zoomable` 支持双指缩放与拖动。 | `ui/mobile.Zoomable` + 滑块 |
| **LFS Pointer Card** | 展示 OID、文件体积与远端本地拉取状态，提供单按钮触发远端 `git lfs pull`（带进度反馈）。 | 齐平信息行 + `ui.PrimaryButton` |

### 5.4 移动生命周期、网络状态与反向 AskPass
1. **前后台连接礼仪**：
   - `mygo.Power.OnSuspend` → 调用 `runtime.Manager.Pause()`，停止 15s 心跳与重连定时器，避免后台耗电。
   - `mygo.App.OnActivate` / `Power.OnResume` / `mygo.Network` 恢复在线 → 调用 `runtime.Manager.ResumeNow()` 瞬时重连并执行当前仓轻量增量刷新。
2. **加载与断线反馈**：首次加载或切换仓库使用内容区**静默骨架占位**（不用居中转圈遮罩）；主机断线或重连中在顶栏下方展示单行紧凑状态条（`Reconnecting…` + `Retry`），保留已有差异与草稿，注明上次更新时间。离线时禁用写入，重连并重新取得状态后才恢复。
3. **因果绑定 `AskPass`**：远端 Git 网络操作触发反向 `askpass.Prompt` 时，弹出带 `[Host · git push]` 琥珀来源胶囊的 `ui/mobile.Sheet` 安全密码框（`Password` 键盘），提交直达远端且永不落盘。

---

## 6. 平台惯例与测试验收矩阵

### 6.1 iOS vs Android 平台惯例映射
下表列出平台体验目标。当前使用 MyGo 自绘导航与系统返回键，原生侧滑与预测性返回动画仍待设备验收。

| 交互维度 | iOS / iPadOS（Cupertino） | Android（Material · 含折叠屏） |
| :--- | :--- | :--- |
| 导航与返回 | UIKit 底部标签栏 + 左边缘跟手侧滑返回 + 点状态栏回顶 | `Compact` 底部栏 / `Unfolded` 左侧 `52dp` 导航轨 + 预测性返回手势 |
| 触感与按压 | 高亮底色 + `mygo.Haptics` | `mobile.Ink` 水波纹 + `mygo.Haptics` |
| 权限与配置（`mygo.json`） | `NSCameraUsageDescription`、`NSLocalNetworkUsageDescription`、`urlSchemes: ["grove-pair"]` | `CAMERA`、`INTERNET`、`ACCESS_NETWORK_STATE`、16 KB 页对齐 `.aab` |

### 6.2 自动化布局与回归验收矩阵
在 `cmd/grove-mobile` 中基于 `ui.NewTester` 与 `ui/golden` 建立以下逻辑尺寸的回归套件：

| 视口尺寸（dp） | 代表形态 | 验收要点 |
| :--- | :--- | :--- |
| `390 × 844` | 标准直板机（iOS / Android） | 顶部工作区抽屉胶囊 + 底部 3-Tab 栏（历史/改动/分支）、单行遥测不溢出、钻入 Diff 隐藏底栏 |
| `390 × 916` | **vivo X Fold3 Pro 外屏（`21:9`）** | 单手顶部安全区 + 底栏贴底、Unified Diff 纵向高密度无留白浪费 |
| `600 × 800` | 窄分栏边界 | 主栏 210dp，右侧允许横滚，缩放后恢复用户栏宽 |
| `733 × 827` | **vivo X Fold3 Pro 内屏（3.0x）** | 默认主栏 260dp，Diff 420dp，全幅后可切并排 |
| `838 × 945` | **vivo X Fold3 Pro 内屏展开（竖握）** | `52dp` 导轨 + `260dp` 主列表 + `1dp` 分隔线 + `525dp` Diff；拖分隔条 `210–360dp`、双击复位、拖 `<160dp` 吸附全幅 |
| `945 × 838` | **vivo X Fold3 Pro 内屏展开（横握）** | 自动解锁并排 Diff（`OLD \| NEW`）与多列 Mova 表格不换行截断 |

当前截图用例覆盖 6 档尺寸和深浅主题，共 11 个场景。另有交互测试检查切换布局时的选中项、历史滚动位置和提交草稿。每档双主题全覆盖与实体折叠屏开合仍是验收目标。

---

## 7. 本地构建与验收

桌面与移动端共用 [go.mod](../go.mod) 锁定的 MyGo。当前为 `v1.0.0-beta.12`。在仓库根目录构建同版本 CLI，避免系统中的其他 MyGo 版本影响打包。

```sh
make bin/mygo
./bin/mygo doctor
./bin/mygo build -platform android/arm64 -o "$PWD/dist/mobile" ./cmd/grove-mobile
./bin/mygo build -platform ios/simulator -o "$PWD/dist/mobile" ./cmd/grove-mobile
```

Android 命令生成 ARM64 测试包。iOS 模拟器构建需要 Xcode 和对应 SDK，启动还需安装模拟器运行时。真机安装与发布需另行配置签名。

### 使用和验证

**版本兼容**　建议手机和电脑使用同一版本。旧版电脑端缺少 `diff.ReviewChanges` 时仍可查看改动与历史。暂存、丢弃、提交等需要复核内容的操作会被拒绝。移除工作树还需要 `worktree.RemoveChecked`，由电脑核对路径、分支、HEAD 和仓库归属。遇到升级提示时，请先更新提供共享的 Grove 桌面端或 `grove remote-serve`。

**写入边界**　创建工作树和移除其他干净工作树不受当前仓库无关二进制文件的影响。中止合并时，只有能核对内容且不与待恢复路径重叠的未跟踪二进制文件才可保留在原处。变基等操作的恢复目标不同，无法安全判断时会拒绝中止。请先在电脑上核对现场，保留自己的修改。

1. 在电脑的 Grove 设置中选择共享目录，开启共享并生成一次性邀请（同步展示二维码）。手机需要能访问邀请中的地址（局域网或 Tailscale / WireGuard 私网）。打开工作区抽屉底部「主机管理与配对」，扫描二维码或粘贴邀请，核对地址与证书指纹后确认。邀请包含配对密钥，不要转发或写入日志。
2. 从工作区抽屉选择仓库或工作树进入「历史」，切换「改动」打开文件并按文件或按 Hunk 暂存需要的改动，或切换「分支」管理分支、标签、工作树与 Stash。提交默认只在该电脑上执行；开启推送后按需同步远端上游。手机不提供强制推送或强制删除脏工作树。
3. [控制器测试](../internal/mobile/controller_test.go) 使用临时 Peer 和测试仓库。[界面测试](../cmd/grove-mobile/views/mobile_test.go) 使用固定数据验证交互及实际布局。设置 `GROVE_MOBILE_CAPTURE_DIR` 后运行 `go test ./cmd/grove-mobile/views -run TestViewportMatrix -count=1` 可导出原生渲染图。
4. 设备验收需覆盖相机、深链、系统密钥存储、生物识别、断网及前后台切换、手势与折叠屏开合。优先在临时仓库核对文件内容和暂存区。电脑上的其他进程仍可能在最后一次复核与执行之间改变工作树。
