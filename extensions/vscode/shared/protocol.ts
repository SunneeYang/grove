// Shared Host <-> Webview message contract and Go Sidecar JSON-RPC 2.0 DTOs.
// Keep WebviewToHostMessage and HostToWebviewMessage discriminants stable;
// extensions/vscode/webview/ depends directly on this contract.

export type ViewKind =
  | 'workbench'
  | 'tableLens'
  | 'imageLens'
  | 'semanticLens'
  | 'settings'
  | 'auth'
  | 'remote';
export type SettingsTab = 'hosts' | 'git' | 'workflow' | 'health';
export type SettingsViewMode = 'settings' | 'setup';
export type VSCodeHostAction =
  | 'extensionSettings'
  | 'keybindings'
  | 'openConfig'
  | 'openSettings'
  | 'openSetup'
  | 'addRemote'
  | 'finishSetup';
export type WorkbenchMode = 'changes' | 'graph' | 'compare';
export type LensKind = 'table' | 'image' | 'semantic';
export type QuickPickKind = 'repo' | 'branch' | 'worktree' | 'gitflow' | 'command';
export type FleetFilter = 'all' | 'dirty' | 'worktree' | 'health';
export type RepoSortMode = 'group' | 'active';

export interface HiddenEntry {
  hostId: string;
  value: string;
  label: string;
  isDir: boolean;
}

export type GitErrorActionKind =
  | 'pull'
  | 'pull_rebase'
  | 'pull_merge'
  | 'fetch'
  | 'stash'
  | 'open_git_auth'
  | 'view_conflicts'
  | 'open_lfs'
  | 'new_branch'
  | 'push';

export interface GitErrorAction {
  kind: GitErrorActionKind;
  label: string;
  description?: string;
  commandHint?: string;
  secondary?: boolean;
}

export interface GitErrorDiagnosis {
  kind?: string;
  presentation?: 'toast' | 'banner' | 'dialog';
  severity?: 'warn' | 'danger';
  expandDetail?: boolean;
  summary: string;
  hint?: string;
  detail?: string;
  targetBranch?: string;
  targetRemote?: string;
  targetRemoteRef?: string;
  actions?: GitErrorAction[];
}

export type HostKind = 'local' | 'peer' | 'ssh';
export type HostStatus =
  | 'online'
  | 'connecting'
  | 'bootstrapping'
  | 'reconnecting'
  | 'offline'
  | 'error';

// ---------------------------------------------------------------------------
// Host <-> Webview Messages (Exact Contract)
// ---------------------------------------------------------------------------

export type WebviewToHostMessage =
  | { type: 'ready' }
  | { type: 'rpc'; id: string; method: string; params?: Record<string, unknown> }
  | { type: 'cancelRpc'; id: string }
  | {
      type: 'openNativeDiff';
      hostId?: string;
      repoPath: string;
      filePath: string;
      status?: string;
      oldPath?: string;
      staged?: boolean;
      commitHash?: string;
      refA?: string;
      refB?: string;
    }
  | { type: 'openWorkingFile'; hostId?: string; repoPath: string; filePath: string; line?: number }
  | { type: 'openMergeEditor'; hostId?: string; repoPath: string; filePath?: string }
  | { type: 'openQuickPick'; kind: QuickPickKind }
  | { type: 'confirmAction'; id: string; title: string; detail?: string; confirmLabel: string }
  | {
      type: 'popOutLens';
      hostId?: string;
      repoPath: string;
      filePath: string;
      kind: LensKind;
      staged?: boolean;
      commitHash?: string;
      refA?: string;
      refB?: string;
    }
  | { type: 'copyText'; text: string; label?: string }
  | { type: 'setFileTreeMode'; enabled: boolean }
  | {
      type: 'notify';
      level: 'info' | 'warn' | 'error';
      message: string;
      detail?: string;
      diagnosis?: GitErrorDiagnosis;
      repoPath?: string;
      hostId?: string;
      currentBranch?: string;
    }
  | { type: 'pickWorkspaceFolders'; id: string }
  | { type: 'openVSCodeAction'; action: VSCodeHostAction; tab?: SettingsTab; id?: string };

export type InitMessage = {
  type: 'init';
  view: ViewKind;
  repoPath: string;
  worktreePath: string;
  repoName: string;
  hostId?: string;
  hostName?: string;
  hostKind?: HostKind;
  hostOs?: string;
  pathSep?: string;
  filePath?: string;
  staged?: boolean;
  commitHash?: string;
  refA?: string;
  refB?: string;
  initialMode?: WorkbenchMode;
  fileTreeMode?: boolean;
  stashSwitchReapply?: boolean;
  pushAllTags?: boolean;
  initialSnapshot?: RepoSnapshot;
  settingsTab?: SettingsTab;
  settingsMode?: SettingsViewMode;
  settingsAction?: 'addRemote';
  needsOnboarding?: boolean;
  hasRepos?: boolean;
  roots?: string[];
  workspaceFolders?: string[];
};

export type HostToWebviewMessage =
  | InitMessage
  | {
      type: 'contextChanged';
      repoPath: string;
      worktreePath: string;
      repoName: string;
      hostId?: string;
      hostName?: string;
      hostKind?: HostKind;
      hostOs?: string;
      pathSep?: string;
      preferredMode?: WorkbenchMode;
    }
  | {
      type: 'snapshotPrefetched';
      repoPath: string;
      worktreePath: string;
      hostId?: string;
      snapshot: RepoSnapshot;
    }
  | {
      type: 'diffPreview';
      requestId: string;
      hostId?: string;
      repoPath: string;
      path: string;
      diff: FileDiff;
    }
  | {
      type: 'rpcResult';
      id: string;
      result?: unknown;
      error?: { code: number; message: string; data?: unknown };
    }
  | { type: 'confirmResult'; id: string; confirmed: boolean }
  | { type: 'pickedFolders'; id: string; paths: string[] }
  | { type: 'hostActionResult'; id: string; ok: boolean; error?: string }
  | {
      type: 'settingsNavigate';
      tab?: SettingsTab;
      mode?: SettingsViewMode;
      action?: 'addRemote';
      roots?: string[];
      workspaceFolders?: string[];
    }
  | {
      type: 'onboardingStateChanged';
      needsOnboarding: boolean;
      hasRepos?: boolean;
      roots?: string[];
      workspaceFolders?: string[];
    }
  | { type: 'repoChanged'; hostId?: string; path: string }
  | { type: 'hostsChanged'; hosts: HostSnapshot[] }
  | { type: 'peerServerChanged'; status: PeerHostStatus }
  | { type: 'fileTreeModeChanged'; enabled: boolean }
  | { type: 'batchProgress'; done: number; total: number; repo: string; status: string };

// ---------------------------------------------------------------------------
// JSON-RPC 2.0 Wire Types
// ---------------------------------------------------------------------------

export interface JsonRpcError {
  code: number;
  message: string;
  data?: unknown;
}

export interface JsonRpcRequest {
  jsonrpc: '2.0';
  id: number | string;
  method: string;
  params?: Record<string, unknown>;
}

export interface JsonRpcNotification {
  jsonrpc: '2.0';
  method: string;
  params?: Record<string, unknown>;
}

export interface JsonRpcResponse {
  jsonrpc: '2.0';
  id: number | string | null;
  result?: unknown;
  error?: JsonRpcError;
}

export type JsonRpcMessage = JsonRpcRequest | JsonRpcNotification | JsonRpcResponse;

export interface InitializeResult {
  protocolVersion?: string;
  groveVersion?: string;
  version?: string;
  configPath?: string;
  configExists?: boolean;
  needsOnboarding?: boolean;
  tempMediaDir?: string;
  capabilities?: Record<string, unknown>;
}

export interface AskPassPromptParams {
  id?: string;
  promptId?: string;
  prompt?: string;
  title?: string;
  secret?: boolean;
  kind?: string;
  repoPath?: string;
  hostId?: string;
  hostName?: string;
  hostAction?: string;
}

export interface AskPassResponse {
  value: string;
  cancelled?: boolean;
}

export interface SSHConsentPromptParams {
  kind: 'upload' | 'start' | 'upgrade';
  hostId: string;
  hostName: string;
  sshTarget: string;
  arch?: string;
  oldVersion?: string;
  newVersion?: string;
  source?: string;
  destination?: string;
  manualCommand?: string;
  version?: string;
  command?: string;
  lifecycle?: string;
  useDaemonBridge?: boolean;
  socketPath?: string;
  daemonRunning?: boolean;
  daemonManaged?: string;
  canRestartDaemon?: boolean;
  bypassSystemdDaemon?: boolean;
}

export interface SSHConsentPromptResponse {
  allowed?: boolean;
  remember?: boolean;
  decision?: 'upgrade_restart' | 'continue_old' | 'bypass_systemd' | 'cancel';
}

// ---------------------------------------------------------------------------
// Multi-Host Remote DTOs (mirroring cmd/grove/serve_handlers.go)
// ---------------------------------------------------------------------------

export interface HostMeta {
  id: string;
  name: string;
  kind: HostKind;
  os: string;
  arch: string;
  pathSep: string;
  version: string;
  protocolVersion: number;
  daemonManaged?: string;
  address?: string;
}

export interface HostConfig {
  id: string;
  name: string;
  kind: 'peer' | 'ssh';
  enabled: boolean;
  address?: string;
  certFingerprint?: string;
  sshTarget?: string;
  roots?: string[];
  allowAutoStart?: boolean;
  remoteBin?: string;
  uploadSource?: string;
  hiddenRepos?: string[];
  hiddenDirs?: string[];
  pinnedRepos?: string[];
  collapsedGroups?: string[];
}

export interface HostSnapshot {
  meta: HostMeta;
  config?: HostConfig;
  status: HostStatus;
  lastError?: string;
  retryInSec?: number;
  versionBehind: boolean;
  repos: RepoSummary[];
  pinnedRepos?: string[];
  hiddenEntries?: HiddenEntry[];
  healthStatus?: Record<string, HealthStatus>;
  repoOperations?: Record<string, RepoOperationKind>;
  isLocal: boolean;
}

export interface LocalInterface {
  ip: string;
  interfaceName: string;
  kind: 'tailscale' | 'lan' | 'loopback' | 'other';
  label: string;
  isIPv6: boolean;
}

export interface BindStatus {
  address: string;
  active: boolean;
  error?: string;
}

export interface TrustedClient {
  clientId: string;
  name: string;
  fingerprint: string;
  pairedAt: string;
  lastSeenAt: string;
  lastRemoteIp?: string;
}

export interface ActiveClient {
  fingerprint: string;
  name: string;
  remoteIp: string;
  connectedAt: string;
  connCount: number;
}

export interface PairingWindowState {
  active: boolean;
  inviteUri?: string;
  expiresAt?: string;
}

export interface PeerHostStatus {
  running: boolean;
  serverFp?: string;
  bindStatuses: BindStatus[];
  activeClients: ActiveClient[];
  trustedClients: TrustedClient[];
  pairing: PairingWindowState;
}

export interface RemoteServerConfig {
  enabled: boolean;
  port: number;
  listenAddrs: string[];
}

export interface SSHProbeResult {
  os: string;
  arch: string;
  resolvedBin?: string;
  diskVersion?: string;
  diskProtocol?: number;
  daemonRunning: boolean;
  daemonVersion?: string;
  daemonProtocol?: number;
  daemonManaged?: string;
  daemonRoots?: string[];
  socketPath?: string;
}

export interface SSHBootstrapPlan {
  action: 'reuse_running' | 'start_stdio' | 'offer_upgrade' | 'require_upload' | string;
  reason: string;
  resolvedBin?: string;
  effectiveVersion?: string;
  effectiveProtocol?: number;
  clientVersion: string;
  clientProtocol: number;
  needsUploadConsent: boolean;
  needsStartConsent: boolean;
  needsUpgradeConsent: boolean;
  canRestartDaemon: boolean;
  bypassSystemdDaemon: boolean;
  useDaemonBridge: boolean;
  daemonManaged?: string;
  socketPath?: string;
  targetUploadPath?: string;
  manualInstallCommand?: string;
}

// ---------------------------------------------------------------------------
// Go Model DTOs (mirroring internal/core/model/model.go & internal/core/*)
// ---------------------------------------------------------------------------

export type HealthStatus = 'ok' | 'warn' | 'error' | '';

export interface WorktreeInfo {
  Path: string;
  Branch: string;
  HeadSHA: string;
  IsMain: boolean;
  IsDetached: boolean;
  IsDirty: boolean;
  IsMerged: boolean;
  IsPrunable: boolean;
  Locked: boolean;
}

export interface RepoSummary {
  ID: string;
  Name: string;
  Group: string;
  Path: string;
  Branch: string;
  Detached: boolean;
  HeadSHA: string;
  StagedCount: number;
  UnstagedCount: number;
  UntrackedCount: number;
  Ahead: number;
  Behind: number;
  WorktreeCount: number;
  HealthStatus: HealthStatus;
  LastError: string;
  ScannedAt: string;
  Worktrees?: WorktreeInfo[];
}

export interface FileChange {
  Path: string;
  OldPath: string;
  Status: string;
  ConflictCode?: string;
  Staged: boolean;
  Additions: number;
  Deletions: number;
  IsBinary: boolean;
}

export type DiffLineKind = 'context' | 'addition' | 'deletion' | 'meta';

export interface HighlightToken {
  Text: string;
  Type: string;
  ColorHex: string;
  Changed: boolean;
}

export interface DiffLine {
  Kind: DiffLineKind;
  Text: string;
  OldLine: number;
  NewLine: number;
  Tokens?: HighlightToken[];
  IndexContext?: string | null;
}

export interface DiffHunk {
  IgnoreWhitespace: boolean;
  Header: string;
  Scope: string;
  OldStart: number;
  OldCount: number;
  NewStart: number;
  NewCount: number;
  Lines: DiffLine[];
}

export type DiffKind = 'text' | 'image' | 'table';

export interface ImageSide {
  Format: string;
  Width: number;
  Height: number;
  ByteSize: number;
}

export interface ImageDiff {
  Old?: ImageSide | null;
  New?: ImageSide | null;
  OldPath?: string;
  NewPath?: string;
  DiffPNGPath?: string;
  /** Rewritten by Extension Host via webview.asWebviewUri(...) */
  OldUri?: string;
  /** Rewritten by Extension Host via webview.asWebviewUri(...) */
  NewUri?: string;
  /** Rewritten by Extension Host via webview.asWebviewUri(...) */
  DiffPNGUri?: string;
  ChangedPixels: number;
  TotalPixels: number;
  ChangedPercent: number;
  TooLarge: boolean;
  Error: string;
}

export interface TableCell {
  Old: string;
  New: string;
  Changed: boolean;
}

export interface TableRow {
  Key: string;
  OldRow: number;
  NewRow: number;
  Status: string;
  Moved: boolean;
  Cells: TableCell[];
}

export interface TableColumn {
  Name: string;
  ColumnDesc: string;
  HeaderRows?: string[];
  OldHeaderRows?: string[];
  Status: string;
}

export interface TableSheetDiff {
  Name: string;
  HeaderMode: string;
  KeyColumn: string;
  Status: string;
  HeaderNameRow: number;
  Columns?: TableColumn[];
  AddedColumns?: string[];
  RemovedColumns?: string[];
  Rows?: TableRow[];
  Added: number;
  Removed: number;
  Modified: number;
  Moved: number;
  SkippedBlankRows: number;
}

export interface TableDiff {
  Sheets?: TableSheetDiff[];
  OldBytes: number;
  NewBytes: number;
  TooLarge: boolean;
  Error: string;
}

export interface StructuralScope {
  Kind: string;
  Name: string;
  OldStart: number;
  OldEnd: number;
  NewStart: number;
  NewEnd: number;
}

export interface MovedBlock {
  Kind: string;
  Name: string;
  OldStart: number;
  OldEnd: number;
  NewStart: number;
  NewEnd: number;
  Modified: boolean;
  HunkLines?: DiffLine[];
}

export interface StructuralDiff {
  Mode: string;
  Language: string;
  Reason: string;
  FormattingOnly: boolean;
  CommentOnly: boolean;
  FormattingHunks?: number[];
  CommentHunks?: number[];
  Scopes?: StructuralScope[];
  Moves?: MovedBlock[];
}

export interface SemanticDataEntry {
  Path: string;
  Status: string;
  OldValue: string;
  NewValue: string;
  OldLine: number;
  NewLine: number;
}

export interface SemanticDataDiff {
  Format: string;
  FormattingOnly: boolean;
  Added: number;
  Removed: number;
  Modified: number;
  Entries?: SemanticDataEntry[];
  Error: string;
}

export interface WordSpan {
  Start: number;
  End: number;
}

export interface ConflictCell {
  LineNum: number;
  Text: string;
  Tokens?: HighlightToken[] | null;
  WordSpans?: WordSpan[] | null;
  Spacer?: boolean;
}

export interface ConflictAlignedRow {
  Kind: 'context' | 'conflict' | string;
  RegionIndex?: number;
  Ours?: ConflictCell | null;
  Theirs?: ConflictCell | null;
}

export interface ConflictRegion {
  Index: number;
  StartRow: number;
  EndRow: number;
  OursLines: number;
  TheirsLines: number;
}

export interface ConflictSide {
  Label?: string;
  ShortSHA?: string;
  BlobOID?: string;
  ByteSize?: number;
  Absent?: boolean;
  IsBinary?: boolean;
  NoTrailingNewline?: boolean;
}

export interface ConflictDiff {
  Code?: string;
  Ours?: ConflictSide;
  Theirs?: ConflictSide;
  Regions?: ConflictRegion[] | null;
  Rows?: ConflictAlignedRow[] | null;
  WorkingMarkers?: number;
  TooLarge?: boolean;
  SummaryOnly?: boolean;
}

export interface FileDiff {
  Kind: DiffKind;
  Image?: ImageDiff | null;
  Table?: TableDiff | null;
  Conflict?: ConflictDiff | null;
  Path: string;
  OldPath: string;
  Status: string;
  IsBinary: boolean;
  Truncated: boolean;
  TooLarge: boolean;
  FileBytes: number;
  TotalLines: number;
  Hunks?: DiffHunk[];
  Raw: string;
  Structure?: StructuralDiff | null;
  SemanticData?: SemanticDataDiff | null;
  OldLines?: string[];
  NewLines?: string[];
  OldTokens?: HighlightToken[][];
  NewTokens?: HighlightToken[][];
}

export interface ComputePixelResult {
  diffPngPath?: string;
  DiffPNGPath?: string;
  /** Rewritten by Extension Host via webview.asWebviewUri(...) */
  diffPngUri?: string;
  DiffPNGUri?: string;
  changedPixels?: number;
  ChangedPixels?: number;
  totalPixels?: number;
  TotalPixels?: number;
  changedPercent?: number;
  ChangedPercent?: number;
}

export interface GraphEdge {
  FromLane: number;
  ToLane: number;
  Color: number;
  IsMerge: boolean;
}

export interface CommitGraphRow {
  Lane: number;
  Color: number;
  Passing?: GraphEdge[];
  Incoming?: GraphEdge[];
  Outgoing?: GraphEdge[];
  ActiveLanes: number;
  IsHead: boolean;
  IsMerge: boolean;
  Disconnected?: boolean;
}

export interface CommitItem {
  Hash: string;
  ShortHash: string;
  Author: string;
  Email: string;
  Date: string;
  Subject: string;
  Refs?: string[];
  Parents?: string[];
  Body: string;
  HasBody: boolean;
  Graph?: CommitGraphRow | null;
}

export interface BranchInfo {
  Name: string;
  FullRef: string;
  Upstream: string;
  UpstreamRef: string;
  IsCurrent: boolean;
  IsRemote: boolean;
  Ahead: number;
  Behind: number;
  HeadSHA: string;
  LastCommit: string;
}

export interface TagInfo {
  Name: string;
  HeadSHA: string;
  Date: string;
  Subject: string;
}

export type GitFlowKind = 'feature' | 'release' | 'hotfix';

export interface GitFlowConfig {
  Initialized: boolean;
  ProductionBranch: string;
  DevelopBranch: string;
  FeaturePrefix: string;
  ReleasePrefix: string;
  HotfixPrefix: string;
  TagPrefix: string;
}

export interface GitFlowFinishOptions {
  DeleteBranch: boolean;
  NoTag: boolean;
  TagMessage: string;
}

export interface LFSStatus {
  Installed: boolean;
  Enabled: boolean;
  TrackedPatterns?: string[];
  TotalFiles: number;
  PointerCount: number;
}

export type RepoOperationKind = '' | 'merge' | 'rebase' | 'cherry-pick' | 'revert' | 'conflict';

export type ConflictResolution = 'ours' | 'theirs' | 'resolved';

export interface RepoOperationState {
  Kind: RepoOperationKind;
  InProgress: boolean;
  HasConflicts: boolean;
  ConflictFiles?: string[] | null;
  CurrentSHA?: string;
  CurrentSubject?: string;
  HeadName?: string;
  OntoSHA?: string;
  OursLabel?: string;
  TheirsLabel?: string;
}

export interface RebaseProgress {
  Step?: number;
  Current?: number;
  Total?: number;
}

export interface StashItem {
  Ref: string;
  Index: number;
  Branch: string;
  Message: string;
  Hash: string;
  Date: string;
}

export type PullStrategy = 'ff-only' | 'rebase' | 'merge';

export type CheckoutOutcomeKind = 'succeeded' | 'held_by_worktree' | 'needs_stash';

export interface CheckoutOutcome {
  Kind: CheckoutOutcomeKind;
  Detached?: boolean;
  Label?: string;
  WorktreePath?: string;
  SaveStash?: boolean;
  Reapplied?: boolean;
  HasConflicts?: boolean;
  ConflictFiles?: string[];
  ReapplyError?: string;
}

export interface BranchOpResult {
  Operation: string;
  Target: string;
  Output: string;
  FastForward: boolean;
  HasConflicts: boolean;
  ConflictFiles?: string[];
}

export interface HealthReport {
  RepoPath: string;
  RepoName: string;
  GitObjectsBytes: number;
  LFSBytes: number;
  PrunableWorktrees: number;
  CleanableRefs?: string[];
  CleanableRefCounts?: Record<string, number>;
  FileCount: number;
  MissingPerfConfig?: string[];
  Status: HealthStatus;
  Issues?: string[];
}

export interface BatchItemResult {
  RepoPath: string;
  RepoName: string;
  Output: string;
  Error: string;
  Skipped: boolean;
  hostId?: string;
  HostID?: string;
}

export interface BatchResult {
  Operation: string;
  Items?: BatchItemResult[];
  Succeeded: number;
  Failed: number;
  Skipped: number;
}

export interface RepoSnapshot {
  Branches?: BranchInfo[];
  Stashes?: StashItem[];
  Changes?: FileChange[];
  Operation?: RepoOperationState;
  Progress?: RebaseProgress;
  Flow?: GitFlowConfig;
  LFS?: LFSStatus;
}

export interface ToolchainInfo {
  Source: string;
  GitPath: string;
  GitVersion: string;
  LFSPath: string;
  LFSVersion: string;
  BundledAvailable: boolean;
  BundledPath: string;
  SystemPath: string;
  Err?: string;
}

export interface GitIdentity {
  Name: string;
  Email: string;
}

export interface CredentialHelperInfo {
  Helper: string;
  DefaultHelper: string;
  OSStoreDetected: boolean;
}

export interface SSHKeyInfo {
  Name: string;
  PrivateKeyPath: string;
  PublicKeyPath: string;
  KeyType: string;
  Comment: string;
  PublicKey: string;
}

export interface GroveConfig {
  Roots?: string[];
  MaxScanDepth?: number;
  SkipDirs?: string[];
  ScanConcurrency?: number;
  FetchConcurrency?: number;
  WorktreeTemplate?: string;
  UI?: {
    RepoSort?: RepoSortMode;
    FileTreeMode?: boolean;
    StashSwitchReapply?: boolean;
    PushAllTags?: boolean;
    PullStrategy?: 'rebase' | 'ff_only' | 'merge' | string;
    HistorySort?: 'date' | 'topo' | string;
    DiffMode?: '' | 'auto' | 'side_by_side' | 'unified' | string;
    [key: string]: unknown;
  };
  Diff?: {
    MaxFileBytes?: number;
    MaxFileLines?: number;
  };
  Health?: {
    WarnGitMB?: number;
    WarnLFSmb?: number;
    FSMonitorMinFiles?: number;
    CleanableRefPrefixes?: string[];
    ProtectedRefPrefixes?: string[];
  };
  Git?: {
    Source?: string;
    GitPath?: string;
    SSHKeyPath?: string;
  };
  Groups?: {
    Order?: string[];
    HiddenRepos?: string[];
    HiddenDirs?: string[];
    PinnedRepos?: string[];
    CollapsedGroups?: string[];
    CollapsedHosts?: string[];
  };
  Hosts?: HostConfig[];
  [key: string]: unknown;
}

// ---------------------------------------------------------------------------
// Active Context Helpers
// ---------------------------------------------------------------------------

export interface ActiveRepoContext {
  repoPath: string;
  worktreePath: string;
  repoName: string;
  hostId?: string;
  hostName?: string;
  hostKind?: HostKind;
  hostOs?: string;
  pathSep?: string;
}
