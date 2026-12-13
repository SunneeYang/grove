# Grove — 多主机远程控制面架构与实现方案

> **文档状态**：已实现（Shipped · 已合并至 `main`）  
> **适用范围**：`cmd/grove-gui`（macOS/Windows 原生 GUI）、`cmd/grove-mobile`（Android/iOS 原生移动端）、`cmd/grove`（TUI + CLI + `serve` / `remote-serve`）、`extensions/vscode`（VS Code 系扩展）、`internal/app`、`internal/mobile`、`internal/remote`、`internal/core`\
> **设计原则**：沿用 Grove「纯 Go · 零 cgo · 零额外重依赖 · 逻辑与 UI 彻底分离」基线，**不修改 `internal/core` 的 Git/Diff 业务语义**，用一套统一 RPC 协议与共享 `internal/remote/runtime` 控制层同时承载桌面端直连与 Linux SSH 接入。

---

## 1. 背景、目标与范围边界

### 1.1 问题与动机
开发者日常常同时在多台机器上并行维护仓库（例如主力 macOS 笔记本 + Windows 游戏/编译工作站 + Linux 开发/构建机）。此前 Grove 仅能管理本机 `roots` 下的仓库；用户希望在**同一个侧边栏树**中把本机和多台远端电脑的仓库统一纳管，直接在本地完成浏览、富媒体 Diff、分支/Worktree 操作、提交与同步。

### 1.2 核心范围决策

| 维度 | 决策 | 原因 |
| :--- | :--- | :--- |
| **macOS / Windows 远端** | **仅支持本机安装 Grove 后，在设置中开启「远程访问服务」直连（Peer 模式）** | 零上传、无需折腾 Windows OpenSSH；直接复用远端已安装的 bundled Git/LFS、OS Keychain/GCM 以及现成的 `kqueue` / `ReadDirectoryChangesW` 实时监听 |
| **Linux 远端** | **支持 SSH 接入并自动上传/启动 `grove serve --stdio`（SSH 模式）** | Linux 研发机普遍无 GUI 且天然具备 SSH；免开额外端口，直接复用 `~/.ssh/config`、`ProxyJump` 与 `ssh-agent` |
| **树状视图形态** | **本机与多台远端统一展示在同一个 4 层树中：`Host → Group → Repo → Worktree`** | 跨机全局总览、统一 `Cmd+K` / `Ctrl+K` 检索与跨机状态一目了然；未配置远端时自动隐藏 `Host` 层，保持现有零缩进视觉 |
| **传输与协议** | **Peer 模式与 SSH 模式 100% 共享同一套双向多路复用 RPC 协议** | 消除双套维护成本；支持流式 Diff 预览（`PublishPreview`）、`context` 取消透传、事件推送与 `AskPass` 反向弹窗 |

### 1.3 明确非目标（v1 边界）
1. **不支持对 Windows / macOS 远端走 SSH 自动上传二进制**（明确引导使用 Peer 模式）。
2. **不支持跨主机 Git 操作**（例如把主机 A 的提交直接拖拽合并到主机 B）。
3. **不支持远端桌面端 GUI 代理转发到本地浏览器**（仅操作仓库与 Git 控制面）。
4. **不将明文配对 Token 写入 `config.toml`**（避免用户同步 dotfiles 泄露凭据）。

---

## 2. 总体架构

### 2.1 分层拓扑

```mermaid
flowchart LR
    subgraph Local["本地控制端 (GUI / TUI / CLI)"]
        UI["4 层侧边栏 & 主舞台<br/>Host -> Group -> Repo -> Worktree"]
        HM["HostManager<br/>map[HostID]*HostSession"]
        LS["Local HostSession<br/>直接调用 internal/core"]
        RS1["Remote HostSession (Peer)<br/>TLS 1.3 + Token Client"]
        RS2["Remote HostSession (SSH)<br/>SSH stdio Client"]
        UI --> HM
        HM --> LS
        HM --> RS1
        HM --> RS2
    end

    subgraph PeerHost["远端 macOS / Windows (已装 Grove)"]
        GS1["Grove 内置 Remote Server<br/>Settings 开关控制"]
        CORE1["internal/core + Watcher<br/>(kqueue / ReadDirectoryChangesW)"]
        GS1 --> CORE1
    end

    subgraph LinuxHost["远端 Linux 服务器"]
        GS2["~/.grove/bin/grove-vX serve --stdio<br/>(SSH 自动引导/上传)"]
        CORE2["internal/core + inotify Watcher"]
        GS2 --> CORE2
    end

    RS1 <-->|"TLS 1.3 + Framed RPC"| GS1
    RS2 <-->|"SSH stdin/stdout + Framed RPC"| GS2
```

### 2.2 为什么必须由远端执行 `internal/core`（而非本地代理 `gitexec`）
现有 `internal/core` 深度依赖本地文件系统性能与安全机制，无法通过仅代理 `git` 命令实现：
- `internal/core/workspace/service.go`：`filepath.WalkDir`、`os.Stat(.git)`、`EvalSymlinks` 与 OS 原生监听；
- `internal/core/diff/source.go` / `operations.go` / `patch.go`：`os.OpenRoot` 安全读取工作区文件、统计 untracked、本地计算图片/表格/AST/语义 Diff；
- `internal/core/gitexec/catfile.go` / `exec.go` & `branch/service.go`：常驻 `git cat-file --batch` 池及零子进程 `.git/` 状态探测；
- `internal/core/health/service.go` & `lfs/service.go`：直接 `os.Lstat` / `os.Open` 统计对象体积与 LFS 指针。

将整个纯 Go（`CGO_ENABLED=0`）核心以 `grove serve` 运行在远端，**大文件读取、语法树解析与图片/表格 Diff 全部就地完成**，网络只传输最终 `internal/core/model` 结果。

### 2.3 架构守卫（`internal/arch_test.go`）
保持现有分层约束不变，并新增约束：
- `internal/core/*` 严禁感知 `HostID` 或导入 `internal/remote`；
- `internal/remote` 仅依赖 `internal/core/*`、`internal/config` 与 Go 标准库（零 UI 依赖、零新增第三方库）；
- `cmd/grove-gui` 与 `cmd/grove` 严禁对仓库路径直接执行 `os.Stat` / `os.Open` / 本地 `filepath.Join`。

---

## 3. 核心数据模型与多机隔离

### 3.1 `HostID` 与复合仓库标识 `RepoKey`
两台电脑极可能拥有相同路径（例如两台 Mac 都有 `/Users/dev/work/app`，两台 Windows 都有 `D:\work\app`）。因此必须引入不可变主键：

```go
// internal/app/host_key.go
const LocalHostID = "local"

type HostKind string

const (
    HostKindLocal HostKind = "local"
    HostKindPeer  HostKind = "peer" // macOS / Windows 安装 Grove 后开启远程访问
    HostKindSSH   HostKind = "ssh"  // Linux 服务器 SSH 自动引导
)

type HostStatus string

const (
    HostOnline        HostStatus = "online"
    HostConnecting    HostStatus = "connecting"
    HostBootstrapping HostStatus = "bootstrapping" // SSH 上传/校验二进制中
    HostReconnecting  HostStatus = "reconnecting"
    HostOffline       HostStatus = "offline"
    HostError         HostStatus = "error"
)

// RepoKey 是跨主机全局唯一的仓库或 Worktree 键。
type RepoKey struct {
    HostID string
    Path   string // 始终保存目标主机的原生绝对路径，不做跨 OS 改写
}

// String 生成内部 map/缓存键（"\x00" 不会出现在合法文件路径中）。
func (k RepoKey) String() string { return k.HostID + "\x00" + k.Path }
```

### 3.2 跨主机冲突改造清单
仅升级 `internal/app` 与 `cmd/` 的键空间，`internal/core` 保持零改动：

| 模块 | 文件位置 | 现状 Key | 改造后 Key |
| :--- | :--- | :--- | :--- |
| 缓存层 | `internal/app/cache.go` | `target string`（`WorktreeCache` / `CommitFilesCache` / `DiffCache`） | `RepoKey`（或独立归属到各 `HostSession`） |
| 监听防抖 | `internal/app/watcher_coord.go` | `suppressed map[string]time.Time` | 每 `HostSession` 独立持有 `WatcherCoordinator` |
| GUI 状态 | `cmd/grove-gui/views/viewmodel.go` | `SelectedRepoPath`、`SelectedWorktreePath`、`ExpandedRepos`、`CollapsedGroups`、`RepoOperations` | 增加 `SelectedHostID`；map 键升级为 `RepoKey.String()` / `hostID+"\x00"+groupName` |
| GUI 侧边栏 | `cmd/grove-gui/views/sidebar.go` | `"g:"+g.Name` / `"r:"+repo.Path` / `"w:"+repo.Path+":"+wt.Path` | 加前缀 `"h:"+hostID`、`"g:"+hostID+":"+g.Name` 等 |
| TUI 状态 | `cmd/grove/app.go` & `views.go` | 单一 `repos []model.RepoSummary` | `hosts []hostSection`，当前选中携带 `hostID` |

### 3.3 `HostSession` 单机隔离模型
将 `cmd/grove-gui/state.go` 中单一的 `services atomic.Pointer[app.Services]` 替换为 `HostManager`：
- 每个 Host 独立拥有一个 `HostSession`：`Meta`（`ID`、`Name`、`Kind`、`OS`、`Arch`、`PathSep`）、`Status`、`LastError`、`Services`（接口集）、`Repos []model.RepoSummary`、`Watcher *app.WatcherCoordinator`、专属 `eventbus` 转发与连接取消 `ctx`。
- **故障域隔离**：某台远端超时、断网、慢扫描或鉴权失败，只更新该 `HostSession` 的状态与节点徽章，**绝不阻塞本机或其他主机的任何读写操作**。
- **路由规则**：所有仓库/分支/Diff/Worktree/LFS/Health 操作通过 `c.hostSession(hostID)` 取对应 `Services` 执行；`RepoSummary` 在 `HostSession` 聚合到视图层时打上 `HostID`（或包裹在 `HostSection` 中）。

---

## 4. 服务接口抽象与统一 RPC 协议

### 4.1 `internal/app/services.go` 接口化
当前 `internal/app/runtime.go` 的 `Services` 持有 10 个具体结构体指针（共计 98 个导出方法），且全部参数与返回值（除 `DiffOptions.PublishPreview` 外）均为纯数据结构体。

改造步骤：
1. 在 `internal/app` 中为 10 个核心服务定义最小接口（仅包含 GUI/TUI/CLI 实际调用的方法），本地 `*core.Service` 零包装直接满足接口。
2. 清理 3 处遗留在 UI/App 层的本地 FS 直调：
   - `internal/app/lfs.go` 的 `CheckLFSDiffLocalPresence` 迁入 `internal/core/lfs.Service`，远端即可原生检测 LFS 指针状态；
   - 移除 `cmd/grove-gui/state.go`（L2334, L2370）和 `cmd/grove/app.go`（L1013）的 `os.Stat` 前置检查，改由服务调用结果或 `Workspace.RefreshRepo` 判定存在性。
3. `Workspace` 新增一个轻量方法 `CheckPathExists(ctx, path) (bool, error)`（仅用于早期面板重载判断，避免在 UI 层 `os.Stat`）。

### 4.2 零新增依赖的双向多路复用帧协议（`internal/remote/rpc`）
底层仅使用 Go 标准库，单条连接（`tls.Conn` 或 SSH `stdin/stdout` 管道）承载全部并发请求、流式预览、取消与事件推送：

- **帧格式**：`[4 字节大端 uint32 payload 长度][JSON 帧体]`（按类型限幅：普通控制请求上限 `1 MiB`，仅 Diff / 图片响应上限 `32 MiB`，防畸形包内存打爆）。
- **5 种帧类型**：

| `type` | 方向 | 字段 | 用途 |
| :--- | :--- | :--- | :--- |
| `req` | 双向 | `id`, `method`, `params` | 客户端调用服务（如 `diff.FileDiff`）；服务端反向回调（`askpass.Prompt`） |
| `res` | 双向 | `id`, `result`, `error` | 正常响应或结构化错误 |
| `stream` | 服务端 → 客户端 | `id`, `kind`, `payload` | 绑定到活跃 `id` 的中间结果（专门承接 `DiffOptions.PublishPreview` 两阶段渐进 Diff） |
| `cancel` | 双向 | `id` | 透传 `ctx.Done()`，快速切文件/切仓时立即中止远端 Git/Diff goroutine |
| `event` | 服务端 → 客户端 | `topic`, `payload` | 推送 `eventbus` 事件（`repo_updated` / `batch_progress`）、远端 Watcher 变更路径与心跳 |

### 4.3 握手与版本协商（`session.Hello`）
连接建立后的第一条 `req` 固定为 `session.Hello`：
- **请求**：`{ protocol_version: 1, client_version: "0.5.0", client_name: "MacBook-Pro" }`
- **响应**：`{ protocol_version: 1, server_version: "0.5.0", host_os: "windows", host_arch: "amd64", path_sep: "\\", hostname: "WIN-DEV", daemon_managed: "self", capabilities: ["watcher", "lfs", "askpass", "health"], roots: ["D:\\work"] }`
- 若主协议版本不兼容，立即断开并将主机状态置为 `HostError`（Linux SSH 模式提供弹窗引导上传新版本并重启；macOS/Windows Peer 模式提示在远端更新 Grove）；若协议兼容但 `server_version < client_version`，Peer 模式给出非阻塞更新提示，SSH 模式按第 5.2 节询问是否上传新版本并重启服务。

### 4.4 结构化错误映射（保留全部 UI 交互弹窗）
GUI/TUI 仅依赖 5 种错误判定（已全仓审计确认），RPC 错误体必须显式编码还原：

```go
type WireError struct {
    Code     string           `json:"code"` // "BRANCH_NOT_MERGED" | "DIRTY_WORKING_TREE" | "WORKTREE_DIRTY" | "CANCELED" | "GIT_ERROR" | "PERMISSION_DENIED" | "INTERNAL"
    Message  string           `json:"message"`
    GitError *WireGitError    `json:"git_error,omitempty"` // Cmd, Dir, ExitCode, Stderr
}
```

客户端解码层将其还原为原始 `branch.ErrBranchNotMerged`、`branch.ErrDirtyWorkingTree`、`worktree.ErrWorktreeDirty`、`context.Canceled` 与 `*gitexec.GitError`，确保删除未合并分支、脏工作树强制确认、Stash & Switch 等所有交互流在远端仓 100% 行为一致。

### 4.5 `AskPass` 反向回调与心跳保活
- **双方凭据隔离原则**：在本地操作远端仓库时，`git fetch / pull / push` 完全使用**远端电脑上该用户自己的 Git 凭据 / OS Keychain / SSH 密钥**；客户端永远读不到服务端的私钥与钥匙串，服务端也永远拿不到客户端的 Git 凭据与密钥。
- **因果绑定的 `AskPass`**：仅当远端自身的 Git 操作遇到未缓存密码或首次确认 Host Key 时，远端 `gitexec.AskPassServer` 才发起反向 RPC `askpass.Prompt(ctx, parent_request_id, req)`。本地客户端严格校验 `parent_request_id` 必须对应当前活跃的、用户主动触发的远端网络 Git 请求（`Fetch` / `Pull` / `Push` / `LFS`），拒绝一切无因果关系的非预期弹窗；弹窗醒目标注 `[主机名 · 触发操作]`，提交内容经加密连接直达远端且不落盘、不打日志。
- **心跳与重连**：每 15s 发送轻量 `ping`（超时 5s 判定断线），触发指数退避重连（`1s → 2s → 4s → ... → 30s` 上限），重连后自动执行一次增量 `ScanAll` 同步状态。

---

## 5. 两种远端接入模式详解

### 5.1 模式 A：macOS / Windows 内置远程访问服务（Peer 模式）

面向已安装 Grove 的 macOS 与 Windows 电脑，**开箱即用、零上传**。

#### 服务端运行方式与监听地址选择
- **GUI 内置模式**：在 `Settings → Remote` 打开「Allow remote connections to this computer」开关后，Grove 进程内直接启动 TLS 监听，**共享现有 `Services`、热缓存、`WatcherCoordinator`、本机 OS Keychain 与 bundled Git**；状态栏常驻显示活跃连接数，关闭开关立即优雅断开所有连接并释放端口。
- **多选网卡 + 手动输入监听地址**：
  - 使用 Go 标准库 `net.Interfaces()` 扫描本机可用网络地址，按类型分组展示（`Tailscale / WireGuard`、`局域网 Wi-Fi / 以太网`、`Loopback`）；
  - 用户可在设置中**单选或多选**扫描到的本机 IP，也可以**手动输入**任意本地绑定地址（统一端口默认 `29418`，也支持单条 `ip:port` 覆盖）；
  - 服务端为每个已选地址各启一个共享同一 TLS/RPC 处理器的 `tls.Listener`；若休眠唤醒或 DHCP 切换导致某个地址暂时绑定失败，仅对该条目显示非阻塞警告并保留其余正常监听，不整机崩溃；
  - 默认不自动勾选 `0.0.0.0`（若用户主动手输 `0.0.0.0`，界面给予明确提示）。
- **无界面驻留模式（可选）**：同样支持运行 `grove serve --listen 100.64.0.12:29418`（可重复传多个 `--listen`，供用户自行配置 launchd / Windows 任务计划开机后台运行）。

#### 首次配对与双向 mTLS 认证流程

```mermaid
sequenceDiagram
    participant Remote as 远端 Grove (macOS / Windows)
    participant User as 用户
    participant Local as 本地 Grove

    User->>Remote: 在 Settings -> Remote 选择本地监听地址并开启服务
    Remote->>Remote: 首次自动生成 Ed25519 服务端证书 (0600)<br/>启动 TLS 1.3 监听 (默认仅放行已配对客户端证书)
    User->>Remote: 点击 "Generate Pairing Invite" (开启 120s 配对窗口)
    Remote-->>User: 生成单条邀请串:<br/>grove-pair://addr?fp=sha256&s=128bit (支持复制/多地址可选)
    User->>Local: Add Computer (Grove Peer) 粘贴邀请串
    Local->>Remote: TLS 1.3 握手 (附带本地 Ed25519 客户端证书)<br/>客户端先硬校验服务端证书指纹 == fp，不符立即断开
    Local->>Remote: pair.Exchange(s, client_name)
    Remote->>Remote: 校验 128-bit 一次性密钥 s (单次消费 / 3次失败销毁)<br/>固定记录客户端证书指纹 client_fp -> 关闭配对窗口
    Remote-->>Local: 配对成功
    Local->>Remote: 后续重连: 双向 mTLS (服务端验 client_fp，客户端验 fp) -> session.Hello
```

#### 信任模型与轻量安全护栏（零新增依赖）
- **信任模型前提**：Peer 与 SSH 均面向**用户自己的可信机器**；远端 Git 操作直接使用远端用户的本机 Git/SSH/Keychain 权限，因此 v1 **不做**复杂的 Read-Only/RBAC 角色体系或 CIDR 防火墙规则引擎，只守住以下高性价比红线：
1. **默认关闭 + 非配对期零应用层暴露面**：`remote_server.enabled` 默认 `false`；非配对窗口期间，服务端在 **TLS 1.3 握手层**直接用 `VerifyPeerCertificate` 拒绝一切未配对证书，不读取一个 RPC 字节，并限制最大并发连接数（默认 8）与单 IP 握手速率。
2. **防 MITM 邀请串 + 凭据脱离 `config.toml`**：邀请串内嵌服务端证书 SHA-256 指纹与 128-bit 随机一次性密钥，彻底消除人工比对指纹和 6 位弱码风险；双方私钥、证书与已配对客户端指纹存放在独立 `0600` 目录 `~/.config/grove/remote_auth/`，**不写入 `config.toml`**。
3. **双向密钥隔离 & 剔除危险 RPC**：远端 RPC 路由表**彻底不注册** `OpenExternal*` / `RevealInFileManager` / `OpenURL`，且禁用 `auth.Service` 全部写接口、钥匙串凭据读写与 SSH 密钥生成/覆盖操作（仅保留只读 `GetGlobalIdentity` 与工具链版本查询），确保两端密钥与凭据互不跨越边界。
4. **防误操作/越界路径校验**：远端对所有仓库路径以及 `worktree.Create` 的 `TargetPath`（校验其最近已存在祖先目录）执行 `Clean + EvalSymlinks + Rel` 边界检查，确保落在远端 `roots` 内（或是已发现仓库的合法 linked worktree）；Windows 额外拦截 UNC 路径（`\\server\share`，防 NTLM 哈希外泄）、设备前缀、盘符相对路径与 NTFS 备用流（`:`），并采用忽略大小写比较。
5. **设备管理与即时吊销**：服务端 Settings 展示已配对设备列表（设备名、证书指纹短码、最近活跃时间/IP），支持一键吊销并立即踢掉对应长连接。

---

### 5.2 模式 B：Linux 服务器 SSH 接入与自动上传（SSH 模式）

仅面向 **Linux (`amd64` / `arm64`)** 服务器，复用系统 `ssh` 客户端。

#### 引导状态机（先只读探测，变更操作必经用户同意）
> **交互红线**：严禁在未经用户明确同意的情况下静默向远端写入文件或拉起远端服务进程。

1. **只读探测（零写入、零启进程）**：
   - `ssh_target` 禁止以 `-` 开头或含控制字符，所有 `ssh` 调用在选项后加 `--` 分隔符，且**始终保留 OpenSSH 默认 Host Key 校验**（严禁 `StrictHostKeyChecking=no`）。
   - 执行只读探测：检查 `uname -sm`（非 `Linux` 立即停止并提示改用 Peer 模式；映射 `x86_64 → amd64`、`aarch64/arm64 → arm64`）、探测已有二进制与已有常驻服务 `~/.grove/run/grove.sock`。
2. **版本比较与复用策略（优先高版本，旧版主动提示升级）**：
   - 探测目标机器的**硬盘已有二进制**与**正在运行的常驻服务**（`~/.grove/run/grove.sock`），按以下顺序解析可用二进制并读取 `serve --protocol-info`（返回 `version`、`protocol_version`、`daemon_managed`）：
     1. 用户显式固定的 `remote_bin`；
     2. 匹配当前客户端版本的缓存 `~/.grove/bin/grove-v<CLIENT_VER>`；
     3. 远端 `PATH` 中的 `grove`（`command -v grove`）或历史缓存 `~/.grove/bin/grove-v*` 中的最高版本。
   - 按 `remote_ver`（取运行中服务与磁盘版本的实际生效值）与 `client_ver` 对比决策：
     - **`remote_ver >= client_ver` 且协议兼容**：直接复用，免上传、免重启；
     - **`remote_ver < client_ver` 且协议兼容**：弹窗提示检测到旧版本，给出两个显式选项——**「上传 `v<CLIENT_VER>` 并重启服务」**（走步骤 3–4）或**「暂不升级，继续使用当前旧版本」**；
     - **`remote_ver < client_ver` 且协议不兼容**（或未安装）：弹窗提示必须上传 `v<CLIENT_VER>` 才能连接，用户同意后走步骤 3–4，拒绝则中止并展示手动安装命令。
3. **上传前显式征得用户同意 + 验签原子上传**：
   - 弹窗清晰展示：**目标主机、目标架构、当前旧版本 → 目标新版本、二进制来源**（本地缓存 / GitHub Release HTTPS / 自定义 `upload_source`）及**将写入的精确远端路径**（`~/.grove/bin/grove-v<CLIENT_VER>`；绝不覆盖系统 `/usr/local/bin/grove`）。
   - **每次上传或升级远端二进制均须用户显式点击确认**（绝不静默上传/替换）。
   - 用户确认后，使用本地内置的官方 **Ed25519 发布公钥**（`crypto/ed25519`）验签 `SHA256SUMS.txt.sig` 并核对文件哈希，复用 `ssh` stdin 原子写入（不依赖 `scp`/`sftp`）：
   ```sh
   mkdir -p ~/.grove/bin && \
   cat > ~/.grove/bin/.grove-v<VER>.tmp.$$ && \
   chmod 700 ~/.grove/bin/.grove-v<VER>.tmp.$$ && \
   mv -f ~/.grove/bin/.grove-v<VER>.tmp.$$ ~/.grove/bin/grove-v<VER>
   ```
   上传完成并自检新二进制 `--version` 通过后，才进入下一步重启，**确保上传失败时绝不破坏原有运行中的服务**。
4. **启动、复用或平滑重启服务（必经用户同意）**：
   - **复用已运行的同版/新版常驻服务（Unix Socket 桥接）**：若远端已有 `grove serve --daemon` 监听 `~/.grove/run/grove.sock`（目录 `0700`、socket `0600`）且版本满足要求、`roots` 覆盖本次请求（或客户端未覆盖 `roots`），首次连接向用户确认后通过 `serve --stdio` 透传 `stdin/stdout ↔ grove.sock`，**无缝复用热缓存、`cat-file` 池与 `inotify` 监听**；
   - **升级并平滑重启旧版常驻服务**：用户同意「上传新版本并重启服务」且远端正运行旧版 Daemon 时：
     - 若为自托管 Daemon（`daemon_managed = "self"`）：先向旧 `~/.grove/run/grove.sock` 发送优雅停机 `daemon.Shutdown`（停止接收新连、最多等待 5s 排空在途请求后退出），再用新二进制 `~/.grove/bin/grove-v<CLIENT_VER> serve --daemon` 拉起新版并校验新版本握手通过（保留旧版二进制缓存，启动失败不丢退路）；
     - 若为外部托管服务（`daemon_managed = "systemd"` 等，重启会被旧 unit 拉回旧路径）：明确提示用户由 `systemd` 托管，并提供「用新版独立 `serve --stdio` 连接（绕过旧 Daemon）」或「继续使用旧 Daemon」两个选项；
   - **启动独立 `serve --stdio` 会话**：若远端未运行常驻服务（或本次请求了 Daemon 之外的自定义 `roots`），弹窗明确告知即将通过 SSH 启动 `<resolved_grove_bin> serve --stdio`（随 SSH 断开自动退出，不留后台进程），征得用户同意后执行：
   ```sh
   ssh -T -o ServerAliveInterval=15 -o ServerAliveCountMax=3 [opts] -- <target> \
     <resolved_grove_bin> serve --stdio
   ```
   - 确认弹窗提供可选勾选「以后连接该主机自动允许启动服务」（按主机记录 `allow_auto_start = true`，默认 `false` 每次询问；但**上传/升级新二进制及重启常驻服务始终单独确认**）。
   - **Peer 模式直连**：若 Linux 服务器本身已开启 TLS 监听（`grove serve --listen ...`），也可直接按模式 A 配对直连，无需经 SSH。
   - `roots` 列表不在命令行中拼接，而是在建连后的首条 `session.Hello` RPC 帧内传递；本地接管子进程 `stdin`/`stdout` 作为 RPC 管道，`stderr` 收集用于故障诊断日志。

#### Linux 侧补齐项
- **构建产物**：在 `Makefile` 与 `scripts/package-release.sh` 新增 `GOOS=linux GOARCH=amd64/arm64 CGO_ENABLED=0` 的纯 CLI/Agent 构建包 `grove-cli-v<VER>-linux-<arch>.tar.gz`（含 `SHA256SUMS.txt`）。
- **Linux 原生监听**：新增 `internal/core/workspace/watcher_linux.go`（`//go:build linux`），使用 `golang.org/x/sys/unix`（已在 `go.mod` 中，零新增依赖）调用原生 `inotify` 监听 `.git` 目录，替代当前的空壳 `watcher_other.go`；当触发 `fs.inotify.max_user_watches` 上限时自动优雅降级为按焦点/手动刷新并回报 warning。

---

## 6. 跨平台路径与远端行为适配

### 6.1 `internal/app/remotepath` 路径辅助包
经全仓审计，`cmd/` 与 `internal/app/` 共 38 处 `filepath.*` 调用，按职责分 4 类处理：

| 类别 | 典型位置 | 处理策略 |
| :--- | :--- | :--- |
| 本机配置 / App 路径 | `cmd/grove-gui/main.go:52`、`cmd/grove/main.go:145`、`onboarding_modal.go:177` | 保持使用 `filepath.*`（只涉本机） |
| 展示名提取（~15 处） | `sidebar.go:806`、`command_palette.go:97,123,136`、`action_modals.go:304,414`、`dialogs.go:1366,1501`、`palette.go:191` | 改为 `remotepath.Base(p)`（同时以 `/` 和 `\` 分割，保证 macOS 正确显示 `C:\code\app` 的 `app`） |
| 远端路径拼接（~4 处） | `cmd/grove/dialogs.go:1446`（新建 Worktree 路径预览） | 使用 `remotepath.Join(host.PathSep, dir, rel)` 或由远端服务预览返回 |
| 本地 FS 直调（4 处） | `state.go:2334,2370`、`cmd/grove/app.go:1013`、`internal/app/lfs.go:27` | 全部移除，迁入核心服务走 RPC |

> Git 仓内相对路径（`FileChange.Path`、`FileDiff.Path`）由 Git 保证永远使用 POSIX `/`，跨 OS 无需转换。

### 6.2 外部工具（Open In）与本地能力降级策略

| 操作 | Local 主机 | Peer 主机（macOS / Windows） | SSH 主机（Linux） |
| :--- | :--- | :--- | :--- |
| Open in Finder / Explorer | 正常打开 | 隐藏；替换为「Copy Remote Path」 | 隐藏；替换为「Copy Remote Path」 |
| Open in Git GUI (Fork 等) | 正常打开 | 隐藏 | 隐藏 |
| Open in Terminal | 本机终端进入目录 | 若配置了可选 SSH 别名则打开 SSH，否则隐藏 | 本机终端执行 `ssh -t <target> "cd <quoted> && exec \${SHELL:-sh} -l"` |
| Open in Editor (VS Code / Cursor) | 正常打开本地目录 | 隐藏（或若配置 SSH 别名走 Remote URI） | 若选中编辑器支持 Remote SSH，调用 `vscode-remote://ssh-remote+<target><path>` |
| Git & Auth 设置面板 | 管理本机身份/Keychain/SSH | 只读查看远端 Toolchain/全局身份（不暴露钥匙串与 SSH 密钥） | 只读查看远端 Toolchain/全局身份（不暴露 SSH 密钥） |

---

## 7. 配置契约（`~/.config/grove/config.toml`）

完全向后兼容：未配置 `[remote_server]` 和 `[[hosts]]` 时行为与现版本 100% 一致。

```toml
# ── 1. 允许其他 Grove 连接到本机（macOS / Windows 桌面开启）──
[remote_server]
enabled = false
port = 29418                        # 默认端口（条目未带端口时自动补齐）
listen_addrs = [                    # 设置页扫描多选或手输的本地监听地址
  "100.64.0.12",                    # 例如 Tailscale 网卡 IP
  "192.168.1.5:29418",              # 或指定局域网 IP[:port]
]
# 服务端/客户端证书私钥与已配对指纹存放在 ~/.config/grove/remote_auth/ (0600)，不写入本文件

# ── 2. 本机要管理的远端电脑列表（自动与内置 Local 主机同树展示）──
[[hosts]]
id = "win-workstation"              # 全局唯一短 ID（不可与 "local" 冲突）
name = "Windows Workstation"
kind = "peer"                       # "peer" (macOS/Windows) | "ssh" (Linux)
enabled = true
address = "100.64.0.12:29418"       # LAN IP / 域名 / Tailscale IP
cert_fingerprint = "sha256:9a3f..." # 配对邀请串固定的服务端证书指纹（mTLS 双向校验）

[[hosts]]
id = "linux-build-01"
name = "Linux Build Server"
kind = "ssh"
enabled = true
ssh_target = "dev@build-01"         # 支持 ~/.ssh/config 别名与 ProxyJump（禁止 '-' 开头）
roots = ["/home/dev/work"]          # 经 RPC Hello 传递（留空则沿用远端 config.toml / Daemon 的 roots）
allow_auto_start = false            # 默认每次启动远端服务均询问；用户勾选“记住”后置 true（上传新二进制始终单独确认）
# remote_bin = ""                   # 可选：手动指定远端已安装的 grove 路径
# upload_source = ""                # 可选：内网 HTTPS 镜像地址或本地 tar.gz 路径
```

---

## 8. 统一四层树 UI / TUI 交互设计

### 8.1 侧边栏 4 层树结构与密度控制
在现有 `Group → Repo → Worktree` 之上新增 `sidebarHost`（顶层）：

```text
▾ 🖥 This Mac  (macOS)                         ● 12  [↻]
    PINEAPPLE                                     3
    ● grove                 feature/glassfish  ↑1
    ● server                main               ●2
▾ 🪟 Windows Workstation  (Win)                ● 5   [↻]
    GAME-CLIENT                                   2
    ● unity-client          dev                2wt
▾ 🐧 Linux Build Server   (SSH · Reconnecting) ◌ 0   [⟳]
    Connection lost · retrying in 4s…          [Retry]
```

**密度与兼容护栏**：
1. **单机零退化**：当 `len(cfg.Hosts) == 0` 时，不渲染 `sidebarHost` 行，侧边栏与现版本像素级一致。
2. **防水平挤压**：默认宽度 `300px`（GUI）与 `80×24`（TUI）下，`Host` 行采用零缩进分区头（类似顶部加粗栏 + 右侧状态点/脏数/刷新）；`Group` 仅缩进 `8px`（GUI）/ `1 cell`（TUI）；若某 Host 下仅存在 `other` 单一组，可按配置或自动折叠组标题节省层级。
3. **全局动作作用域**：
   - `All / Dirty / WT / Health` 筛选与搜索框同时作用于所有已连接主机（搜索词可命中主机名）；
   - `Cmd+K` / `Ctrl+K` 命令面板列出所有在线主机的仓库/Worktree/分支，并在副标题带 `[HostName]` 徽章；
   - 工具栏 `Fetch All` / `Pull All` / `Refresh All` 并发作用于所有在线主机；每个 Host 标题行右键/悬停提供单机 `Refresh Host`、`Fetch Host`、`Reconnect`、`Disconnect`、`Edit Host`。

### 8.2 Settings 新增 `Remote` 标签页
在 `cmd/grove-gui/views/settings_modal.go`（及 TUI `cmd/grove/settings.go`）新增第 7 个设置项 **`Remote`**，分上下两区：
1. **This Computer（本机远程访问）**：仅 macOS/Windows 显示启用开关、端口输入框、**本机网卡扫描多选列表**（自动分类标注 Tailscale/LAN/Loopback，并带「Rescan」按钮）+ **手动添加绑定地址输入框**、活跃连接数状态、「Copy Pairing Invite」按钮（含 120s 倒计时）及已配对设备吊销列表。
2. **Remote Computers（远端电脑列表）**：展示已配置主机、实时状态、`+ Add Computer` 向导弹窗（两个模式切换：`Grove Peer (macOS / Windows)` 粘贴邀请串一键配对，与 `Linux Server (SSH)` 填 SSH 目标及 `roots`），添加时提供「Test & Pair / Test & Bootstrap」实时进度反馈。

---

## 9. 分阶段实施路线与验收基线

| 阶段 | 范围 | 预计工期 | 关键交付与验收标准 |
| :--- | :--- | :--- | :--- |
| **M1：核心接口化与 RPC 骨架** | 1. `internal/app` 服务接口化 + 清理 4 处本地 FS 泄漏<br>2. `internal/remote/rpc` 双向多路复用帧协议（含流式 `PublishPreview`、`cancel`、分类型帧上限、5 类结构化错误、因果绑定 `AskPass` 回调、`event` 推送）<br>3. `internal/remote/server` 实现 `roots` + `worktree.Create` 路径校验（含 Windows UNC/ADS/大小写规则）、剔除 `OpenExternal`/`auth` 写接口与 `grove serve --stdio` | 5–6 天 | 1. 本地全量 `make test` 通过，`arch_test.go` 守卫扩展通过<br>2. 环回管道（`net.Pipe`）跑通全部核心服务集成测试（含两阶段 Diff、取消中止、4 类哨兵错误还原、越界路径与无因果 `AskPass` 拦截） |
| **M2：Peer 传输与多机同树（macOS + Windows）** | 1. `internal/remote/peer`（TLS 1.3 双向 mTLS + 单条邀请串配对 + 本地网卡扫描多选/手输多地址监听 + `0600` 凭据存储 + 客户端吊销）<br>2. `HostManager`、`HostSession`、`RepoKey{HostID, Path}` 与 `remotepath`（38 处跨 OS 路径适配）<br>3. GUI/TUI 四层树、单机隐藏逻辑、`Settings → Remote` 面板与 Open In 降级 | 7–8 天 | 1. macOS Grove 直连 Windows Grove（及反向），同树展示本地与远端仓库<br>2. 同路径仓库不冲突、远端断网不阻塞本机、远端文件变更经 `kqueue`/`ReadDirectoryChangesW` 实时推送<br>3. 非配对期陌生证书在 TLS 层直接被拒；单网卡失效不影响其余正常监听 |
| **M3：Linux SSH 引导、复用与 `inotify`** | 1. `Makefile` / `package-release.sh` 补 `linux/amd64` & `linux/arm64` 构建与 Ed25519 签名校验<br>2. `internal/core/workspace/watcher_linux.go`（纯 Go `inotify`）、`~/.grove/run/grove.sock` 复用桥接与优雅停机 `daemon.Shutdown`<br>3. `internal/remote/ssh` 引导器（只读探测 + 最高版本优先复用 + 旧版提示上传并平滑重启 + 显式用户确认弹窗 + 验签上传 + `Hello` 传 `roots`） | 5–6 天 | 1. 干净 Linux 主机在用户确认上传与启动后自动拉起并同树展示；拒绝确认时不写任何远端文件/不启进程<br>2. 已有同版/新版 `grove` 或 `grove.sock` 直接复用；已有旧版时弹窗支持「上传新版本并重启」或「继续使用旧版」；非法 `-` 开头 `ssh_target` 被拦截<br>3. 对 macOS/Windows 目标尝试 SSH 模式时正确拦截并引导至 Peer 模式 |
| **M4：打磨与极限压测** | 1. TUI `80×24` 四层树视觉压缩调优与全键盘导航<br>2. 高延迟网络（100ms RTT）下大仓（80k 文件）与大图/XLSX Diff 流畅度测试<br>3. CLI 支持 `--host <id>`（如 `grove status --host linux-build-01`） | 2–3 天 | 高延迟下切换文件可即时取消在途请求；`go test -race ./...` 零竞态 |

---

## 10. 关键风险与缓解措施

1. **Windows 首次开启 Peer 监听触发防火墙弹窗**：默认给出清晰的监听端口提示与 LAN/Tailscale IP 列表，监听失败时在设置页直接展示系统报错与端口修改入口。
2. **大图片 / 表格 Diff 单帧体积过大**：复用现有 `diff.max_file_bytes` 阈值保护，并强制限制 RPC 单帧上限（`32 MiB`）与超时；后续如遇超大资产可扩展分块流式帧。
3. **内网/无外网环境无法从 GitHub 下载 Linux 二进制**：SSH 配置支持 `upload_source` 指向内网 HTTP 镜像或本地文件路径，并允许管理员手工预置 `remote_bin`。
4. **Linux `inotify` watch 数量耗尽**：在 `watcher_linux.go` 中监控 `ENOSPC`，超限时自动停止继续注册新 watch 并通过 `event` 告知客户端该主机降级为焦点/手动刷新模式，避免静默失灵。

---

## 11. 落地演进与架构补充（Shipped）

1. **共享运行时控制层（`internal/remote/runtime`）**：抽取桌面 GUI、原生移动端、TUI、CLI 与 VS Code Sidecar 共用的多主机运行时管理器，由 `internal/arch_test.go`（`TestFrontendsUseRemoteRuntime` / `TestCoreDoesNotImportRemote` / `TestRemoteDoesNotImportUI`）强守卫，避免前端重复维护传输与会话生命周期。
2. **Peer / Daemon 多目录子集收窄（`pathguard.Guard.RestrictToSubset`）**：`LockedRoots=true` 的 Peer 与 Unix Daemon 会话支持接收客户端 `HelloRequest.Roots`，先在服务端展开 `~/` 并校验为服务端允许根目录的合法子集，同时所有仓访问、Worktree 创建与扫描仍持续校验 `Handler` 的实时共享 Guard，确保 `Handler.UpdateRoots` 撤权立即生效（并保留主仓仍在有效根目录下的关联 Worktree）。
3. **JumpServer 与上传稳定性加固**：SSH 引导链路隔离登录 banner / JumpServer stdout 噪声并加固远端 Linux Agent 上传重试与校验。
4. **每主机可见性与共享过滤**：`config.HostConfig` 支持独立的 `hidden_repos`、`hidden_dirs`、`pinned_repos` 与 `collapsed_groups`；`internal/app/workspace_filter.go` 与 `internal/remote/runtime.Manager.FetchHost` 共享跨 OS 可见性过滤逻辑，避免对已过滤为空的仓库列表回退重扫。
5. **移动端生命周期与写前复核（`v0.7.0`）**：`runtime.Options.RemoteOnly` 跳过本机 Host 初始化，配合 `Pause()` / `ResumeNow()` 适配移动端前后台切换；新增 `diff.ReviewChanges` 与 `worktree.RemoveChecked` 供移动端写操作前核对远端文件摘要、暂存区与工作树身份。
6. **弱网帧级 Deflate、Slim Wire 与心跳宽限（`v0.7.0`）**：`session.Hello` 按能力协商开启帧级 `deflate` 压缩与 `slim` 精简协议（剥离冗余高亮 Token、已由预览下发的图片/表格字节与 `CommitItem.Graph`，客户端按需本地水合，旧版客户端保持完整兼容）；RPC 写阻塞计时器随分片进度重置，心跳在持续有入站读取活跃时允许最多连续 3 次 ping 超时宽限。
