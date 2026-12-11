// Shared Host <-> Webview message contract and Go Sidecar JSON-RPC 2.0 DTOs.
// Keep WebviewToHostMessage and HostToWebviewMessage discriminants stable;
// extensions/vscode/webview/ depends directly on this contract.

export type ViewKind = 'workbench' | 'tableLens' | 'imageLens' | 'semanticLens' | 'auth';
export type WorkbenchMode = 'changes' | 'graph' | 'compare';
export type LensKind = 'table' | 'image' | 'semantic';
export type QuickPickKind = 'repo' | 'branch' | 'worktree' | 'gitflow' | 'command';
export type FleetFilter = 'all' | 'dirty' | 'worktree' | 'health';

// ---------------------------------------------------------------------------
// Host <-> Webview Messages (Exact Contract)
// ---------------------------------------------------------------------------

export type WebviewToHostMessage =
  | { type: 'ready' }
  | { type: 'rpc'; id: string; method: string; params?: Record<string, unknown> }
  | { type: 'cancelRpc'; id: string }
  | {
      type: 'openNativeDiff';
      repoPath: string;
      filePath: string;
      staged?: boolean;
      commitHash?: string;
      refA?: string;
      refB?: string;
    }
  | { type: 'openWorkingFile'; repoPath: string; filePath: string; line?: number }
  | { type: 'openMergeEditor'; repoPath: string; filePath?: string }
  | { type: 'openQuickPick'; kind: QuickPickKind }
  | { type: 'confirmAction'; id: string; title: string; detail?: string; confirmLabel: string }
  | {
      type: 'popOutLens';
      repoPath: string;
      filePath: string;
      kind: LensKind;
      staged?: boolean;
      commitHash?: string;
      refA?: string;
      refB?: string;
    }
  | { type: 'copyText'; text: string; label?: string }
  | { type: 'notify'; level: 'info' | 'warn' | 'error'; message: string; detail?: string };

export type InitMessage = {
  type: 'init';
  view: ViewKind;
  repoPath: string;
  worktreePath: string;
  repoName: string;
  filePath?: string;
  staged?: boolean;
  commitHash?: string;
  refA?: string;
  refB?: string;
  initialMode?: WorkbenchMode;
  initialSnapshot?: RepoSnapshot;
};

export type HostToWebviewMessage =
  | InitMessage
  | {
      type: 'contextChanged';
      repoPath: string;
      worktreePath: string;
      repoName: string;
      preferredMode?: WorkbenchMode;
    }
  | {
      type: 'snapshotPrefetched';
      repoPath: string;
      worktreePath: string;
      snapshot: RepoSnapshot;
    }
  | {
      type: 'diffPreview';
      requestId: string;
      repoPath: string;
      path: string;
      diff: FileDiff;
    }
  | {
      type: 'rpcResult';
      id: string;
      result?: unknown;
      error?: { code: number; message: string };
    }
  | { type: 'confirmResult'; id: string; confirmed: boolean }
  | { type: 'repoChanged'; path: string }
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
  tempMediaDir?: string;
  capabilities?: Record<string, unknown>;
}

export interface AskPassPromptParams {
  id?: string;
  promptId?: string;
  prompt?: string;
  title?: string;
  secret?: boolean;
  repoPath?: string;
}

export interface AskPassResponse {
  value: string;
  cancelled?: boolean;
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

export interface FileDiff {
  Kind: DiffKind;
  Image?: ImageDiff | null;
  Table?: TableDiff | null;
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

export type RepoOperationKind = '' | 'merge' | 'rebase' | 'cherry-pick' | 'revert';

export interface RepoOperationState {
  Kind: RepoOperationKind;
  InProgress: boolean;
  HasConflicts: boolean;
  ConflictFiles?: string[];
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
  Git?: {
    Source?: string;
    GitPath?: string;
    SSHKeyPath?: string;
  };
  Groups?: {
    Order?: string[];
    HiddenRepos?: string[];
  };
  [key: string]: unknown;
}

// ---------------------------------------------------------------------------
// Active Context Helpers
// ---------------------------------------------------------------------------

export interface ActiveRepoContext {
  repoPath: string;
  worktreePath: string;
  repoName: string;
}
