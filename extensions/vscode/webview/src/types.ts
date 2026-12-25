// Exact Host <-> Webview message contract (matches extensions/vscode/shared/protocol.ts verbatim)

export type WebviewKind =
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

export type WorkbenchMode = 'changes' | 'graph' | 'compare';

export type QuickPickKind = 'repo' | 'branch' | 'worktree' | 'gitflow' | 'command';

export type LensKind = 'table' | 'image' | 'semantic';

export type WebviewToHostMessage =
  | { type: 'ready' }
  | { type: 'rpc'; id: string; method: string; params?: Record<string, unknown> }
  | { type: 'cancelRpc'; id: string }
  | {
      type: 'openNativeDiff';
      repoPath: string;
      filePath: string;
      status?: string;
      oldPath?: string;
      staged?: boolean;
      commitHash?: string;
      refA?: string;
      refB?: string;
    }
  | { type: 'openWorkingFile'; repoPath: string; filePath: string; line?: number }
  | { type: 'openMergeEditor'; repoPath: string; filePath?: string }
  | { type: 'openQuickPick'; kind: QuickPickKind }
  | {
      type: 'confirmAction';
      id: string;
      title: string;
      detail?: string;
      confirmLabel: string;
    }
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
  view: WebviewKind;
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

export type ContextChangedMessage = {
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
};

export type BatchProgressMessage = {
  type: 'batchProgress';
  done: number;
  total: number;
  repo: string;
  status: string;
};

export type HostToWebviewMessage =
  | InitMessage
  | ContextChangedMessage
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
  | { type: 'hostsChanged'; hosts: HostSnapshot[] }
  | { type: 'peerServerChanged'; status: PeerHostStatus }
  | { type: 'fileTreeModeChanged'; enabled: boolean }
  | BatchProgressMessage;

export type HostMeta = {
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
};

export type HostConfig = {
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
};

export type HostSnapshot = {
  meta: HostMeta;
  config?: HostConfig;
  status: HostStatus;
  lastError?: string;
  retryInSec?: number;
  versionBehind: boolean;
  repos: Array<{ Path: string; Name: string; Branch?: string }>;
  isLocal: boolean;
};

export type LocalInterface = {
  ip: string;
  interfaceName: string;
  kind: 'tailscale' | 'lan' | 'loopback' | 'other';
  label: string;
  isIPv6: boolean;
};

export type BindStatus = {
  address: string;
  active: boolean;
  error?: string;
};

export type TrustedClient = {
  clientId: string;
  name: string;
  fingerprint: string;
  pairedAt: string;
  lastSeenAt: string;
  lastRemoteIp?: string;
};

export type ActiveClient = {
  fingerprint: string;
  name: string;
  remoteIp: string;
  connectedAt: string;
  connCount: number;
};

export type PairingWindowState = {
  active: boolean;
  inviteUri?: string;
  expiresAt?: string;
};

export type PeerHostStatus = {
  running: boolean;
  serverFp?: string;
  bindStatuses: BindStatus[];
  activeClients: ActiveClient[];
  trustedClients: TrustedClient[];
  pairing: PairingWindowState;
};

export type RemoteServerConfig = {
  enabled: boolean;
  port: number;
  listenAddrs: string[];
};

export type SSHProbeResult = {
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
};

export type SSHBootstrapPlan = {
  action: string;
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
};

// Go model/app RPC payloads (mirrors internal/core/model/model.go & internal/app/loader.go)

export type HealthStatus = 'ok' | 'warn' | 'error';

export type FileChange = {
  Path: string;
  OldPath?: string;
  Status: string;
  ConflictCode?: string;
  Staged: boolean;
  Additions?: number;
  Deletions?: number;
  IsBinary?: boolean;
};

export type BranchInfo = {
  Name: string;
  FullRef: string;
  Upstream?: string;
  UpstreamRef?: string;
  IsCurrent: boolean;
  IsRemote: boolean;
  Ahead: number;
  Behind: number;
  HeadSHA: string;
  LastCommit?: string;
};

export type TagInfo = {
  Name: string;
  HeadSHA: string;
  Date?: string;
  Subject?: string;
};

export type StashItem = {
  Ref: string;
  Index: number;
  Branch: string;
  Message: string;
  Hash: string;
  Date?: string;
};

export type GitFlowKind = 'feature' | 'release' | 'hotfix';

export type GitFlowConfig = {
  Initialized: boolean;
  ProductionBranch: string;
  DevelopBranch: string;
  FeaturePrefix: string;
  ReleasePrefix: string;
  HotfixPrefix: string;
  TagPrefix: string;
};

export type ActiveGitFlow = {
  kind: GitFlowKind;
  name: string;
  branch: string;
};

export type LFSStatus = {
  Installed: boolean;
  Enabled: boolean;
  TrackedPatterns?: string[];
  TotalFiles: number;
  PointerCount: number;
};

export type LFSFile = {
  Path: string;
  OID: string;
  SizeBytes: number;
  Downloaded: boolean;
};

export type LFSLock = {
  ID: string;
  Path: string;
  Owner: string;
};

export type LFSPointer = {
  OID: string;
  SizeBytes: number;
  Downloaded?: boolean;
  Locked?: boolean;
  LockOwner?: string;
  LockID?: string;
};

export type RepoOperationKind = '' | 'merge' | 'rebase' | 'cherry-pick' | 'revert' | 'conflict';

export type ConflictResolution = 'ours' | 'theirs' | 'resolved';

export type RepoOperationState = {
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
};

export type RebaseProgress = {
  Step?: number;
  Current?: number;
  Total?: number;
};

export type RepoSnapshot = {
  Branches: BranchInfo[];
  Tags?: TagInfo[];
  Commits?: CommitItem[];
  HasMore?: boolean;
  Stashes: StashItem[];
  Changes: FileChange[];
  Operation: RepoOperationState;
  Progress?: RebaseProgress;
  Flow: GitFlowConfig;
  LFS: LFSStatus;
  HasFlowBranch?: boolean;
  FlowKind?: GitFlowKind;
  FlowName?: string;
};

export type DiffLineKind = 'context' | 'addition' | 'deletion' | 'meta';

export type HighlightToken = {
  Text: string;
  Type: string;
  ColorHex?: string;
  Changed?: boolean;
};

export type DiffLine = {
  Kind: DiffLineKind;
  Text: string;
  OldLine: number;
  NewLine: number;
  Tokens?: HighlightToken[];
  IndexContext?: string;
};

export type DiffHunk = {
  IgnoreWhitespace?: boolean;
  Header: string;
  Scope?: string;
  OldStart: number;
  OldCount: number;
  NewStart: number;
  NewCount: number;
  Lines: DiffLine[];
};

export type DiffKind = 'text' | 'image' | 'table';

export type ImageSide = {
  Format: string;
  Width: number;
  Height: number;
  ByteSize: number;
};

export type ImageDiff = {
  Old?: ImageSide | null;
  New?: ImageSide | null;
  OldUri?: string;
  NewUri?: string;
  DiffPNGUri?: string;
  ChangedPixels?: number;
  TotalPixels?: number;
  ChangedPercent?: number;
  TooLarge?: boolean;
  Error?: string;
};

export type TableCell = {
  Old: string;
  New: string;
  Changed: boolean;
};

export type CheckoutOutcomeKind = 'succeeded' | 'held_by_worktree' | 'needs_stash';

export type CheckoutOutcome = {
  Kind: CheckoutOutcomeKind;
  Detached?: boolean;
  Label?: string;
  WorktreePath?: string;
  SaveStash?: boolean;
  Reapplied?: boolean;
  HasConflicts?: boolean;
  ConflictFiles?: string[];
  ReapplyError?: string;
};

export type CommitCheckoutPlan = {
  currentBranch: string;
  candidates: BranchInfo[];
};

export function extractCheckoutOutcome(raw: unknown): CheckoutOutcome | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const rec = raw as { outcome?: CheckoutOutcome; Kind?: CheckoutOutcome['Kind'] };
  return rec.outcome ?? (rec.Kind ? (rec as CheckoutOutcome) : undefined);
}

export function checkoutLocalName(branch: BranchInfo): string {
  if (branch.IsRemote) {
    const trimmed = branch.FullRef
      ? branch.FullRef.replace(/^refs\/remotes\//, '')
      : branch.Name;
    const slash = trimmed.indexOf('/');
    return slash >= 0 ? trimmed.slice(slash + 1) : '';
  }
  return branch.FullRef ? branch.FullRef.replace(/^refs\/heads\//, '') : branch.Name;
}

function commitHashMatches(commitHash: string, branchHead?: string): boolean {
  if (!commitHash || !branchHead) return true;
  return commitHash.startsWith(branchHead) || branchHead.startsWith(commitHash);
}

function isSymbolicRemoteHeadRef(ref: string): boolean {
  return ref.endsWith('/HEAD') || ref.includes('/HEAD -> ');
}

export function planCommitCheckout(
  branches: BranchInfo[],
  currentBranch: string,
  commit: CommitItem,
): CommitCheckoutPlan {
  const localByName = new Map<string, BranchInfo>();
  const remoteByName = new Map<string, BranchInfo>();
  const localByCheckoutName = new Set<string>();

  for (const b of branches) {
    if (b.IsRemote) {
      if (!isSymbolicRemoteHeadRef(b.FullRef || '') && !isSymbolicRemoteHeadRef(b.Name)) {
        remoteByName.set(b.Name, b);
      }
      continue;
    }
    localByName.set(b.Name, b);
    const local = checkoutLocalName(b);
    if (local) localByCheckoutName.add(local);
  }

  let resolvedCurrent = '';
  const locals: BranchInfo[] = [];
  const remotes: BranchInfo[] = [];
  const seenLocal = new Set<string>();
  const seenRemote = new Set<string>();

  for (const raw of commit.Refs ?? []) {
    const ref = raw.trim();
    if (!ref || ref === 'HEAD' || ref.startsWith('tag: ') || isSymbolicRemoteHeadRef(ref)) {
      continue;
    }
    if (ref.startsWith('HEAD -> ')) {
      const headName = ref.slice('HEAD -> '.length);
      const local = localByName.get(headName);
      if (local) {
        if (commitHashMatches(commit.Hash, local.HeadSHA)) {
          resolvedCurrent = checkoutLocalName(local) || headName;
        }
      } else if (!currentBranch || currentBranch === headName) {
        resolvedCurrent = headName;
      }
      continue;
    }
    const local = localByName.get(ref);
    if (local) {
      if (!commitHashMatches(commit.Hash, local.HeadSHA)) continue;
      const localName = checkoutLocalName(local) || local.Name;
      if (local.IsCurrent || (currentBranch && localName === currentBranch)) {
        resolvedCurrent = localName;
        continue;
      }
      const key = local.FullRef || local.Name;
      if (!seenLocal.has(key)) {
        seenLocal.add(key);
        locals.push(local);
      }
      continue;
    }
    const remote = remoteByName.get(ref);
    if (remote) {
      if (!commitHashMatches(commit.Hash, remote.HeadSHA)) continue;
      const key = remote.FullRef || remote.Name;
      if (!seenRemote.has(key)) {
        seenRemote.add(key);
        remotes.push(remote);
      }
    }
  }

  locals.sort((a, b) => a.Name.localeCompare(b.Name));
  const trackable = remotes.filter((b) => {
    const localName = checkoutLocalName(b);
    if (!localName || localName === resolvedCurrent || (currentBranch && localName === currentBranch)) {
      return false;
    }
    return !localByCheckoutName.has(localName);
  });
  trackable.sort((a, b) => a.Name.localeCompare(b.Name));

  return { currentBranch: resolvedCurrent, candidates: [...locals, ...trackable] };
}

export type NormalizedDiffStatus = 'added' | 'removed' | 'modified' | 'unchanged';

export function normalizeDiffStatus(status?: string): NormalizedDiffStatus {
  switch ((status ?? '').trim().toLowerCase()) {
    case 'a':
    case 'added':
      return 'added';
    case 'd':
    case 'removed':
      return 'removed';
    case 'm':
    case 'modified':
      return 'modified';
    default:
      return 'unchanged';
  }
}

export type TableRow = {
  Key: string;
  OldRow: number;
  NewRow: number;
  Status: string; // "A" | "D" | "M" | "=" | "" (or legacy "added" | "removed" | "modified")
  Moved?: boolean;
  Cells: TableCell[];
};

export type TableColumn = {
  Name: string;
  ColumnDesc?: string;
  HeaderRows?: string[];
  OldHeaderRows?: string[];
  Status?: string; // "A" | "D" | "M" | "=" | "" (or legacy "added" | "removed" | "modified")
};

export type TableSheetDiff = {
  Name: string;
  HeaderMode?: string;
  KeyColumn?: string;
  Status?: string;
  HeaderNameRow?: number;
  Columns: TableColumn[];
  AddedColumns?: string[];
  RemovedColumns?: string[];
  Rows: TableRow[];
  Added: number;
  Removed: number;
  Modified: number;
  Moved: number;
  SkippedBlankRows?: number;
};

export type TableDiff = {
  Sheets: TableSheetDiff[];
  OldBytes?: number;
  NewBytes?: number;
  TooLarge?: boolean;
  Error?: string;
};

export type StructuralScope = {
  Kind: string;
  Name: string;
  OldStart: number;
  OldEnd: number;
  NewStart: number;
  NewEnd: number;
};

export type MovedBlock = {
  Kind: string;
  Name: string;
  OldStart: number;
  OldEnd: number;
  NewStart: number;
  NewEnd: number;
  Modified?: boolean;
  HunkLines?: DiffLine[];
};

export type StructuralDiff = {
  Mode?: string;
  Language?: string;
  Reason?: string;
  FormattingOnly?: boolean;
  CommentOnly?: boolean;
  FormattingHunks?: number[];
  CommentHunks?: number[];
  Scopes?: StructuralScope[];
  Moves?: MovedBlock[];
};

export type SemanticDataEntry = {
  Path: string;
  Status: string; // "A" | "D" | "M" | "=" | "" (or legacy "added" | "removed" | "modified")
  OldValue: string;
  NewValue: string;
  OldLine?: number;
  NewLine?: number;
};

export type SemanticDataDiff = {
  Format: string;
  FormattingOnly?: boolean;
  Added: number;
  Removed: number;
  Modified: number;
  Entries: SemanticDataEntry[];
  Error?: string;
};

export type WordSpan = {
  Start: number;
  End: number;
};

export type ConflictCell = {
  LineNum: number;
  Text: string;
  Tokens?: HighlightToken[] | null;
  WordSpans?: WordSpan[] | null;
  Spacer?: boolean;
};

export type ConflictAlignedRow = {
  Kind: 'context' | 'conflict' | string;
  RegionIndex?: number;
  Ours?: ConflictCell | null;
  Theirs?: ConflictCell | null;
};

export type ConflictRegion = {
  Index: number;
  StartRow: number;
  EndRow: number;
  OursLines: number;
  TheirsLines: number;
};

export type ConflictSide = {
  Label?: string;
  ShortSHA?: string;
  BlobOID?: string;
  ByteSize?: number;
  Absent?: boolean;
  IsBinary?: boolean;
  NoTrailingNewline?: boolean;
};

export type ConflictDiff = {
  Code?: string;
  Ours?: ConflictSide;
  Theirs?: ConflictSide;
  Regions?: ConflictRegion[] | null;
  Rows?: ConflictAlignedRow[] | null;
  WorkingMarkers?: number;
  TooLarge?: boolean;
  SummaryOnly?: boolean;
};

export type FileDiff = {
  Kind: DiffKind;
  Image?: ImageDiff | null;
  Table?: TableDiff | null;
  LFS?: LFSPointer | null;
  Conflict?: ConflictDiff | null;
  Path: string;
  OldPath?: string;
  Status?: string;
  IsBinary?: boolean;
  Truncated?: boolean;
  TooLarge?: boolean;
  FileBytes?: number;
  TotalLines?: number;
  Hunks?: DiffHunk[];
  Raw?: string;
  Structure?: StructuralDiff | null;
  SemanticData?: SemanticDataDiff | null;
  OldLines?: string[];
  NewLines?: string[];
  OldTokens?: HighlightToken[][];
  NewTokens?: HighlightToken[][];
};

export type GraphEdge = {
  FromLane: number;
  ToLane: number;
  Color: number;
  IsMerge?: boolean;
};

export type CommitGraphRow = {
  Lane: number;
  Color: number;
  Passing?: GraphEdge[];
  Incoming?: GraphEdge[];
  Outgoing?: GraphEdge[];
  ActiveLanes: number;
  IsHead?: boolean;
  IsMerge?: boolean;
  Disconnected?: boolean;
};

export type CommitItem = {
  Hash: string;
  ShortHash: string;
  Author: string;
  Email?: string;
  Date: string;
  Subject: string;
  Refs?: string[];
  Parents?: string[];
  Body?: string;
  HasBody?: boolean;
  Graph?: CommitGraphRow | null;
};

export type HealthReport = {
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
};

export type ToolchainInfo = {
  Source: string;
  GitPath: string;
  GitVersion: string;
  LFSPath?: string;
  LFSVersion?: string;
  BundledAvailable?: boolean;
  BundledPath?: string;
  SystemPath?: string;
  CredentialHelper?: string;
  GCMVersion?: string;
  Error?: string;
};

export type GitIdentity = {
  Name: string;
  Email: string;
};

export type CredentialHelperInfo = {
  Helper: string;
  DefaultHelper: string;
  OSStoreDetected: boolean;
};

export type CredentialCheckResult = {
  Found: boolean;
  Host: string;
  Username: string;
  Helper: string;
};

export type SSHKeyInfo = {
  Name: string;
  PrivateKeyPath?: string;
  PublicKeyPath: string;
  KeyType: string;
  Comment?: string;
  PublicKey: string;
};

export type SSHTestResult = {
  Authenticated: boolean;
  Host: string;
  Output: string;
};

export type DiffViewOptions = {
  ignoreWhitespace: boolean;
  showInvisibles: boolean;
  wordWrap: boolean;
  contextLines: number;
  fullFile: boolean;
  sideBySide: boolean;
  hideFormatting: boolean;
  hideComments: boolean;
};

export type DiffTarget = {
  filePath: string;
  staged?: boolean;
  commitHash?: string;
  refA?: string;
  refB?: string;
  stashRef?: string;
};

export type TableReloadOptions = {
  tableFormat?: string;
  tableKeyColumn?: string;
  alignByRow?: boolean;
  requestRaw?: boolean;
};

export type ConflictCheckKind = 'merge' | 'rebase' | 'cherry-pick' | 'revert';
export type ConflictCheckStatus = 'clean' | 'conflict' | 'up_to_date' | 'unavailable';
export type MergeStrategy = 'default' | 'no-ff' | 'ff-only';

export type ConflictCheckResult = {
  status: ConflictCheckStatus;
  can_fast_forward?: boolean;
  commit_count?: number;
  conflict_commit?: string;
  conflict_files?: string[];
  reason?: string;
};

export function matchGitFlowBranch(
  cfg: GitFlowConfig | null | undefined,
  branchName: string,
): ActiveGitFlow | null {
  if (!cfg || !cfg.Initialized || !branchName) return null;
  const checks: Array<[GitFlowKind, string]> = [
    ['feature', cfg.FeaturePrefix || 'feature/'],
    ['release', cfg.ReleasePrefix || 'release/'],
    ['hotfix', cfg.HotfixPrefix || 'hotfix/'],
  ];
  for (const [kind, prefix] of checks) {
    if (prefix && branchName.startsWith(prefix) && branchName.length > prefix.length) {
      return { kind, name: branchName.slice(prefix.length), branch: branchName };
    }
  }
  return null;
}

export function formatBytes(bytes: number | undefined): string {
  if (!bytes || bytes <= 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB'];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${i === 0 ? v : v.toFixed(1)} ${units[i]}`;
}

export function isMacPlatform(): boolean {
  if (typeof navigator === 'undefined') return false;
  return /mac/i.test(`${navigator.platform ?? ''} ${navigator.userAgent ?? ''}`);
}
