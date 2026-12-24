import * as crypto from 'node:crypto';
import * as fs from 'node:fs';
import * as path from 'node:path';
import * as vscode from 'vscode';
import type {
  ActiveRepoContext,
  FileDiff,
  GitErrorAction,
  GitErrorDiagnosis,
  HostKind,
  HostSnapshot,
  HostToWebviewMessage,
  LensKind,
  PeerHostStatus,
  QuickPickKind,
  RepoSnapshot,
  SettingsTab,
  SettingsViewMode,
  ViewKind,
  VSCodeHostAction,
  WebviewToHostMessage,
  WorkbenchMode,
} from '../shared/protocol.js';
import { openNativeDiff } from './contentProvider.js';
import { isRemoteHostId, normalizeHostId, remoteBasename } from './fleetTree.js';
import {
  JsonRpcClientError,
  type BatchProgressNotification,
  type DiffPreviewNotification,
  type GroveSidecar,
} from './sidecar.js';

type UnknownRecord = Record<string, unknown>;

function isRecord(value: unknown): value is UnknownRecord {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

export function extractGitErrorDiagnosis(data: unknown): GitErrorDiagnosis | undefined {
  if (!isRecord(data) || !isRecord(data.diagnosis)) {
    return undefined;
  }
  const d = data.diagnosis;
  if (typeof d.summary !== 'string' || !d.summary) {
    return undefined;
  }
  const actions: GitErrorAction[] = [];
  if (Array.isArray(d.actions)) {
    for (const item of d.actions) {
      if (isRecord(item) && typeof item.kind === 'string' && typeof item.label === 'string') {
        actions.push({
          kind: item.kind as GitErrorAction['kind'],
          label: item.label,
          ...(typeof item.description === 'string' ? { description: item.description } : {}),
          ...(typeof item.commandHint === 'string' ? { commandHint: item.commandHint } : {}),
          ...(item.secondary === true ? { secondary: true } : {}),
        });
      }
    }
  }
  return {
    ...(typeof d.kind === 'string' ? { kind: d.kind } : {}),
    ...(d.presentation === 'dialog' || d.presentation === 'banner' || d.presentation === 'toast'
      ? { presentation: d.presentation }
      : {}),
    ...(d.severity === 'warn' || d.severity === 'danger' ? { severity: d.severity } : {}),
    ...(d.expandDetail === true ? { expandDetail: true } : {}),
    summary: d.summary,
    ...(typeof d.hint === 'string' ? { hint: d.hint } : {}),
    ...(typeof d.detail === 'string' ? { detail: d.detail } : {}),
    ...(typeof d.targetBranch === 'string' ? { targetBranch: d.targetBranch } : {}),
    ...(typeof d.targetRemote === 'string' ? { targetRemote: d.targetRemote } : {}),
    ...(typeof d.targetRemoteRef === 'string' ? { targetRemoteRef: d.targetRemoteRef } : {}),
    ...(actions.length > 0 ? { actions } : {}),
  };
}

export function diagnosisForCurrentBranch(
  diag: GitErrorDiagnosis,
  currentBranch?: string,
): GitErrorDiagnosis {
  if (
    diag.kind === 'push_remote_ahead' &&
    diag.targetBranch &&
    currentBranch &&
    diag.targetBranch !== currentBranch
  ) {
    return {
      ...diag,
      hint: `Fetch remotes, then switch to '${diag.targetBranch}' and pull before pushing again.`,
      actions: [
        {
          kind: 'fetch',
          label: 'Fetch Remotes',
          description: 'Download remote refs without modifying your checked-out branch.',
        },
      ],
    };
  }
  return diag;
}

/**
 * Transparently converts local image paths returned by `diff.getFile` or
 * `diff.computePixel` into Webview URIs (`OldUri`, `NewUri`, `DiffPNGUri`,
 * `diffPngUri`) so images stream from local disk instead of base64 JSON.
 */
export function rewriteMediaPathsInResult(
  method: string,
  result: unknown,
  toWebviewUri: (localPath: string) => string,
): unknown {
  if (!isRecord(result)) {
    return result;
  }

  if (method === 'diff.getFile') {
    const nestedDiff = isRecord(result.diff) ? result.diff : undefined;
    if (nestedDiff && isRecord(nestedDiff.Image)) {
      return {
        ...result,
        diff: {
          ...nestedDiff,
          Image: rewriteImageRecord(nestedDiff.Image, toWebviewUri),
        },
      };
    }
    if (isRecord(result.Image)) {
      return {
        ...result,
        Image: rewriteImageRecord(result.Image, toWebviewUri),
      };
    }
    return result;
  }

  if (method === 'diff.computePixel') {
    const next: UnknownRecord = { ...result };
    if (typeof result.diffPngPath === 'string' && result.diffPngPath) {
      next.diffPngUri = toWebviewUri(result.diffPngPath);
    }
    if (typeof result.DiffPNGPath === 'string' && result.DiffPNGPath) {
      next.DiffPNGUri = toWebviewUri(result.DiffPNGPath);
      if (!next.diffPngUri) {
        next.diffPngUri = next.DiffPNGUri;
      }
    }
    return next;
  }

  return result;
}

function rewriteImageRecord(
  image: UnknownRecord,
  toWebviewUri: (localPath: string) => string,
): UnknownRecord {
  const next: UnknownRecord = { ...image };
  if (typeof image.OldPath === 'string' && image.OldPath) {
    next.OldUri = toWebviewUri(image.OldPath);
  }
  if (typeof image.NewPath === 'string' && image.NewPath) {
    next.NewUri = toWebviewUri(image.NewPath);
  }
  if (typeof image.DiffPNGPath === 'string' && image.DiffPNGPath) {
    next.DiffPNGUri = toWebviewUri(image.DiffPNGPath);
  }
  return next;
}

export interface BuildWebviewHtmlOptions {
  cspSource: string;
  distWebviewDir: string;
  toResourceUri: (filePath: string) => string;
  title: string;
  viewKind: ViewKind;
  nonce?: string;
}

export function buildWebviewHtml(opts: BuildWebviewHtmlOptions): string {
  const nonce = opts.nonce ?? crypto.randomBytes(16).toString('base64');
  const csp = [
    `default-src 'none'`,
    `style-src ${opts.cspSource} 'unsafe-inline'`,
    `script-src 'nonce-${nonce}' ${opts.cspSource}`,
    `img-src ${opts.cspSource} data: blob:`,
    `font-src ${opts.cspSource}`,
  ].join('; ');

  const indexPath = path.join(opts.distWebviewDir, 'index.html');
  if (fs.existsSync(indexPath)) {
    const rawHtml = fs.readFileSync(indexPath, 'utf8');
    return transformBuiltIndexHtml(rawHtml, opts.distWebviewDir, opts.toResourceUri, csp, nonce);
  }

  return buildFallbackHtml(opts.title, opts.viewKind, csp, nonce);
}

function transformBuiltIndexHtml(
  rawHtml: string,
  distDir: string,
  toResourceUri: (filePath: string) => string,
  csp: string,
  nonce: string,
): string {
  let html = rawHtml.replace(
    /(src|href)="(\.?\/[^"]+)"/g,
    (_match, attr: string, rel: string) => {
      const cleanRel = rel.replace(/^\.?\//, '');
      const absPath = path.join(distDir, cleanRel);
      return `${attr}="${toResourceUri(absPath)}"`;
    },
  );

  // Attach CSP nonce to every script tag.
  html = html.replace(/<script\b(?![^>]*\bnonce=)/gi, `<script nonce="${nonce}"`);

  const cspMeta = `<meta http-equiv="Content-Security-Policy" content="${csp}">`;
  if (/<meta[^>]+http-equiv=["']Content-Security-Policy["']/i.test(html)) {
    html = html.replace(/<meta[^>]+http-equiv=["']Content-Security-Policy["'][^>]*>/i, cspMeta);
  } else if (html.includes('</head>')) {
    html = html.replace('</head>', `  ${cspMeta}\n</head>`);
  } else {
    html = `${cspMeta}\n${html}`;
  }
  return html;
}

function buildFallbackHtml(title: string, viewKind: ViewKind, csp: string, nonce: string): string {
  return `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <meta http-equiv="Content-Security-Policy" content="${csp}" />
  <title>${escapeHtml(title)}</title>
  <style>
    body {
      margin: 0;
      padding: 24px;
      font-family: var(--vscode-font-family);
      font-size: 12px;
      color: var(--vscode-editor-foreground);
      background: var(--vscode-editor-background);
    }
    .card {
      max-width: 520px;
      border: 1px solid var(--vscode-panel-border);
      border-radius: 6px;
      padding: 16px 20px;
      background: var(--vscode-sideBar-background);
    }
    h1 { margin: 0 0 8px; font-size: 14px; font-weight: 600; }
    p { margin: 6px 0; color: var(--vscode-descriptionForeground); line-height: 1.5; }
    code {
      font-family: var(--vscode-editor-font-family);
      padding: 2px 5px;
      border-radius: 4px;
      background: var(--vscode-input-background);
      color: var(--vscode-editor-foreground);
    }
  </style>
</head>
<body>
  <div class="card">
    <h1>${escapeHtml(title)}</h1>
    <p>The Grove webview bundle (<code>dist/webview/</code>) has not been built yet for view <code>${escapeHtml(viewKind)}</code>.</p>
    <p>Run <code>npm run build</code> inside <code>extensions/vscode</code>, then reload this panel.</p>
  </div>
  <script nonce="${nonce}">
    const vscode = typeof acquireVsCodeApi === 'function' ? acquireVsCodeApi() : null;
    if (vscode) { vscode.postMessage({ type: 'ready' }); }
  </script>
</body>
</html>`;
}

function escapeHtml(text: string): string {
  return text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

export interface LensPanelTarget {
  repoPath: string;
  worktreePath?: string;
  repoName: string;
  hostId?: string;
  hostName?: string;
  hostKind?: HostKind;
  hostOs?: string;
  pathSep?: string;
  filePath: string;
  kind: LensKind;
  staged?: boolean;
  commitHash?: string;
  refA?: string;
  refB?: string;
}

export const MUTATING_RPC_METHODS: ReadonlySet<string> = new Set([
  'diff.stage',
  'diff.unstage',
  'diff.stageHunk',
  'diff.discardHunk',
  'diff.discardFiles',
  'diff.commit',
  'diff.push',
  'branch.checkout',
  'branch.stashAndSwitch',
  'branch.create',
  'branch.rename',
  'branch.delete',
  'branch.merge',
  'branch.rebase',
  'branch.fastForward',
  'branch.pull',
  'branch.continueOp',
  'branch.abortOp',
  'branch.cherryPick',
  'branch.tagCreate',
  'branch.tagDelete',
  'branch.tagPush',
  'worktree.create',
  'worktree.safeRemove',
  'gitflow.init',
  'gitflow.start',
  'gitflow.finish',
  'stash.create',
  'stash.apply',
  'stash.pop',
  'stash.drop',
  'lfs.pull',
  'lfs.track',
  'lfs.untrack',
  'lfs.lock',
  'lfs.unlock',
  'lfs.prune',
  'health.apply',
  'workspace.batchFetch',
  'workspace.batchPullFF',
]);

export const CONFIG_MUTATING_RPC_METHODS: ReadonlySet<string> = new Set([
  'workspace.addRoot',
  'workspace.setRoots',
  'config.save',
  'remote.pairPeer',
  'remote.saveHost',
  'remote.removeHost',
  'remote.toggleHost',
]);

function isMutatingRpc(method: string, params?: Record<string, unknown>): boolean {
  if (MUTATING_RPC_METHODS.has(method)) {
    return true;
  }
  return method === 'workspace.refreshRepo' && params?.fetch === true;
}

export interface WorkbenchHostHooks {
  onOpenQuickPick: (kind: QuickPickKind) => Promise<void>;
  onOpenMergeEditor: (repoPath: string, filePath?: string, hostId?: string) => Promise<void>;
  getActiveContext: () => ActiveRepoContext | undefined;
  getHost?: (hostId?: string) => HostSnapshot | undefined;
  getNeedsOnboarding?: () => boolean;
  getHasRepos?: () => boolean;
  getConfiguredRoots?: () => string[];
  getWorkspaceFolders?: () => string[];
  onRepoMutated?: (repoPath: string, hostId?: string) => void | Promise<void>;
  onConfigMutated?: () => void | Promise<void>;
  onHostAction?: (action: VSCodeHostAction, tab?: SettingsTab) => void | Promise<void>;
}

function hostContextFields(ctx: Partial<ActiveRepoContext>): Partial<ActiveRepoContext> {
  if (!ctx.hostId || ctx.hostId === 'local') {
    return {};
  }
  return {
    hostId: ctx.hostId,
    ...(ctx.hostName ? { hostName: ctx.hostName } : {}),
    ...(ctx.hostKind ? { hostKind: ctx.hostKind } : {}),
    ...(ctx.hostOs ? { hostOs: ctx.hostOs } : {}),
    ...(ctx.pathSep ? { pathSep: ctx.pathSep } : {}),
  };
}

function joinRemoteFilePath(repoPath: string, filePath: string, pathSep = '/'): string {
  const sep = pathSep === '\\' ? '\\' : '/';
  const base = repoPath.replace(/[\\/]+$/, '');
  const rel = filePath.replace(/^[\\/]+/, '').replace(/[\\/]/g, sep);
  return `${base}${sep}${rel}`;
}

export function quotePOSIXShell(value: string): string {
  return `'${value.replace(/'/g, "'\\''")}'`;
}

export function openRemoteSSHTerminal(
  name: string,
  sshTarget: string,
  remoteRepoPath: string,
): vscode.Terminal {
  const terminal = vscode.window.createTerminal({
    name,
    shellPath: 'ssh',
    shellArgs: [
      '-t',
      '--',
      sshTarget,
      `cd ${quotePOSIXShell(remoteRepoPath)} && exec \${SHELL:-sh} -l`,
    ],
  });
  terminal.show();
  return terminal;
}

function shouldInjectHostId(method: string): boolean {
  return (
    !method.startsWith('auth.') &&
    !method.startsWith('remote.') &&
    !method.startsWith('config.') &&
    method !== 'initialize' &&
    method !== 'workspace.scan' &&
    method !== 'workspace.addRoot' &&
    method !== 'workspace.setRoots' &&
    method !== 'workspace.cancelBatch'
  );
}

interface PendingWebviewRpc {
  hostId: string;
  localId: string;
  managed: ManagedWebview;
  controller: AbortController;
}

interface ManagedWebview {
  webview: vscode.Webview;
  pendingByLocalId: Map<string, PendingWebviewRpc>;
  isVisible: () => boolean;
  pendingRepoChanges: Map<string, { repoPath: string; hostId?: string }>;
  dispose(): void;
}

export function lensKindToViewKind(kind: LensKind): ViewKind {
  switch (kind) {
    case 'table':
      return 'tableLens';
    case 'image':
      return 'imageLens';
    case 'semantic':
      return 'semanticLens';
  }
}

export interface OpenSettingsOptions {
  tab?: SettingsTab;
  mode?: SettingsViewMode;
  action?: 'addRemote';
}

/**
 * Owns the singleton Plan C Grove Workbench panel (Col 2 + Col 3),
 * on-demand standalone Rich Diff Lens panels, and the unified Settings/Setup panel.
 */
export class WorkbenchManager {
  private workbenchPanel: vscode.WebviewPanel | null = null;
  private settingsPanel: vscode.WebviewPanel | null = null;
  private settingsViewState: { tab: SettingsTab; mode: SettingsViewMode; action?: 'addRemote' } = {
    tab: 'hosts',
    mode: 'settings',
  };
  private readonly lensPanels = new Map<
    string,
    { panel: vscode.WebviewPanel; repoPath: string; hostId?: string }
  >();
  private readonly activeWebviews = new Set<ManagedWebview>();
  private readonly pendingRpcs = new Map<string, PendingWebviewRpc>();
  private rpcSeq = 0;
  private currentContext: ActiveRepoContext = { repoPath: '', worktreePath: '', repoName: '' };
  private windowFocused = true;
  private fileTreeMode = true;
  private persistedFileTreeMode = true;
  private stashSwitchReapply = true;
  private pushAllTags = false;
  private fileTreeModeSeq = 0;
  private fileTreeModePending = 0;
  private fileTreeModeWriteChain: Promise<void> = Promise.resolve();
  private disposed = false;

  private readonly handleDiffPreview = (evt: DiffPreviewNotification): void => {
    const entry = evt.requestId ? this.pendingRpcs.get(evt.requestId) : undefined;
    if (!entry || !this.activeWebviews.has(entry.managed)) {
      return;
    }
    const { webview } = entry.managed;
    const rewritten = rewriteMediaPathsInResult('diff.getFile', { diff: evt.diff }, (p) =>
      webview.asWebviewUri(vscode.Uri.file(p)).toString(),
    );
    const diff =
      isRecord(rewritten) && isRecord(rewritten.diff)
        ? (rewritten.diff as unknown as FileDiff)
        : evt.diff;
    this.postToWebview(webview, {
      type: 'diffPreview',
      requestId: entry.localId,
      ...(evt.hostId && evt.hostId !== 'local' ? { hostId: evt.hostId } : {}),
      repoPath: evt.repoPath,
      path: evt.path,
      diff,
    });
  };

  private readonly handleHostsChanged = (hosts: HostSnapshot[]): void => {
    this.broadcast({ type: 'hostsChanged', hosts });
  };

  private readonly handlePeerServerChanged = (status: PeerHostStatus): void => {
    this.broadcast({ type: 'peerServerChanged', status });
  };

  constructor(
    private readonly extensionUri: vscode.Uri,
    private readonly sidecar: GroveSidecar,
    private readonly hooks: WorkbenchHostHooks,
  ) {
    this.sidecar.on('diffPreview', this.handleDiffPreview);
    this.sidecar.on('hostsChanged', this.handleHostsChanged);
    this.sidecar.on('peerServerChanged', this.handlePeerServerChanged);
  }

  get distWebviewDir(): string {
    return path.join(this.extensionUri.fsPath, 'dist', 'webview');
  }

  getFileTreeModeSeq(): number {
    return this.fileTreeModeSeq;
  }

  syncFileTreeMode(enabled: boolean, expectedSeq = this.fileTreeModeSeq): void {
    if (this.disposed || this.fileTreeModePending > 0 || expectedSeq !== this.fileTreeModeSeq) {
      return;
    }
    this.persistedFileTreeMode = enabled;
    if (this.fileTreeMode === enabled) {
      return;
    }
    this.fileTreeMode = enabled;
    if (this.workbenchPanel) {
      this.postToWebview(this.workbenchPanel.webview, { type: 'fileTreeModeChanged', enabled });
    }
  }

  syncStashSwitchReapply(enabled: boolean): void {
    if (this.disposed) {
      return;
    }
    this.stashSwitchReapply = enabled;
  }

  syncPushAllTags(enabled: boolean): void {
    if (this.disposed) {
      return;
    }
    this.pushAllTags = enabled;
  }

  localResourceRoots(extraDirs: string[] = []): vscode.Uri[] {
    const roots: vscode.Uri[] = [
      vscode.Uri.joinPath(this.extensionUri, 'dist', 'webview'),
      vscode.Uri.joinPath(this.extensionUri, 'media'),
    ];
    if (this.sidecar.tempMediaDir) {
      roots.push(vscode.Uri.file(this.sidecar.tempMediaDir));
    }
    for (const dir of extraDirs) {
      if (dir) {
        roots.push(vscode.Uri.file(dir));
      }
    }
    return roots;
  }

  openWorkbench(ctx?: ActiveRepoContext, initialMode?: WorkbenchMode): void {
    const prev = this.currentContext;
    const target = ctx ?? this.hooks.getActiveContext() ?? this.currentContext;
    if (target.repoPath) {
      this.currentContext = target;
    }

    const sameHost = normalizeHostId(target.hostId) === normalizeHostId(prev.hostId);
    const localExtraDirs = isRemoteHostId(this.currentContext.hostId)
      ? []
      : [this.currentContext.repoPath, this.currentContext.worktreePath];

    if (this.workbenchPanel) {
      this.workbenchPanel.reveal(vscode.ViewColumn.Active);
      if (
        sameHost &&
        target.repoPath === prev.repoPath &&
        target.worktreePath === prev.worktreePath &&
        !initialMode
      ) {
        return;
      }
      this.updateWebviewResourceRoots(this.workbenchPanel.webview, localExtraDirs);
      if (this.currentContext.repoPath) {
        this.postToWebview(this.workbenchPanel.webview, {
          type: 'contextChanged',
          repoPath: this.currentContext.repoPath,
          worktreePath: this.currentContext.worktreePath,
          repoName: this.currentContext.repoName,
          ...hostContextFields(this.currentContext),
          ...(initialMode ? { preferredMode: initialMode } : {}),
        });
      }
      return;
    }

    const panel = vscode.window.createWebviewPanel(
      'grove.workbench',
      'Grove Workbench',
      vscode.ViewColumn.Active,
      {
        enableScripts: true,
        retainContextWhenHidden: true,
        localResourceRoots: this.localResourceRoots(localExtraDirs),
      },
    );
    panel.iconPath = vscode.Uri.joinPath(this.extensionUri, 'media', 'grove-icon.png');
    this.workbenchPanel = panel;

    // Prefetch repo snapshot in parallel with Chromium webview spinup.
    let prefetchedSnapshot: RepoSnapshot | undefined;
    let webviewReady = false;
    let disposed = false;
    const prefetchHostId = this.currentContext.hostId;
    const prefetchRepoPath = this.currentContext.repoPath;
    const prefetchWorktreePath = this.currentContext.worktreePath;
    const prefetchController = new AbortController();

    if (prefetchRepoPath) {
      const prefetchParams: Record<string, unknown> = {
        repoPath: prefetchRepoPath,
        worktreePath: prefetchWorktreePath,
      };
      if (isRemoteHostId(prefetchHostId)) {
        prefetchParams.hostId = prefetchHostId;
      }
      void this.sidecar
        .request<RepoSnapshot>('repo.loadSnapshot', prefetchParams, {
          signal: prefetchController.signal,
        })
        .then((snapshot) => {
          if (
            disposed ||
            this.workbenchPanel !== panel ||
            normalizeHostId(this.currentContext.hostId) !== normalizeHostId(prefetchHostId) ||
            this.currentContext.repoPath !== prefetchRepoPath ||
            this.currentContext.worktreePath !== prefetchWorktreePath
          ) {
            return;
          }
          if (webviewReady) {
            this.postToWebview(panel.webview, {
              type: 'snapshotPrefetched',
              repoPath: prefetchRepoPath,
              worktreePath: prefetchWorktreePath,
              ...(isRemoteHostId(prefetchHostId) ? { hostId: prefetchHostId } : {}),
              snapshot,
            });
          } else {
            prefetchedSnapshot = snapshot;
          }
        })
        .catch(() => {
          // Best-effort prefetch; webview falls back to on-demand loadSnapshot.
        });
    }

    const managed = this.bindWebview(
      panel.webview,
      () => {
        webviewReady = true;
        const initialSnapshot =
          prefetchedSnapshot !== undefined &&
          normalizeHostId(this.currentContext.hostId) === normalizeHostId(prefetchHostId) &&
          this.currentContext.repoPath === prefetchRepoPath &&
          this.currentContext.worktreePath === prefetchWorktreePath
            ? prefetchedSnapshot
            : undefined;
        prefetchedSnapshot = undefined;
        const workspaceFolders = this.hooks.getWorkspaceFolders?.();
        const needsOnboarding = this.hooks.getNeedsOnboarding?.();
        const hasRepos = this.hooks.getHasRepos?.();
        const roots = this.hooks.getConfiguredRoots?.();
        return {
          type: 'init',
          view: 'workbench',
          repoPath: this.currentContext.repoPath,
          worktreePath: this.currentContext.worktreePath,
          repoName: this.currentContext.repoName,
          fileTreeMode: this.fileTreeMode,
          stashSwitchReapply: this.stashSwitchReapply,
          pushAllTags: this.pushAllTags,
          ...hostContextFields(this.currentContext),
          ...(initialMode ? { initialMode } : {}),
          ...(initialSnapshot ? { initialSnapshot } : {}),
          ...(needsOnboarding !== undefined ? { needsOnboarding } : {}),
          ...(hasRepos !== undefined ? { hasRepos } : {}),
          ...(roots !== undefined ? { roots } : {}),
          ...(workspaceFolders && workspaceFolders.length > 0 ? { workspaceFolders } : {}),
        };
      },
      'Grove Workbench',
      'workbench',
      () => this.currentContext.hostId,
      () => panel.visible ?? true,
    );

    const viewStateSub = panel.onDidChangeViewState?.(() => {
      if ((panel.visible ?? true) && this.windowFocused) {
        this.flushPendingRepoChanges(managed);
      }
    });

    panel.onDidDispose(() => {
      disposed = true;
      prefetchController.abort();
      viewStateSub?.dispose();
      managed.dispose();
      if (this.workbenchPanel === panel) {
        this.workbenchPanel = null;
      }
    });
  }

  syncContext(ctx: ActiveRepoContext, preferredMode?: WorkbenchMode): void {
    if (
      normalizeHostId(ctx.hostId) === normalizeHostId(this.currentContext.hostId) &&
      ctx.repoPath === this.currentContext.repoPath &&
      ctx.worktreePath === this.currentContext.worktreePath &&
      !preferredMode
    ) {
      return;
    }
    this.currentContext = ctx;
    if (!this.workbenchPanel) {
      return;
    }
    const localExtraDirs = isRemoteHostId(ctx.hostId) ? [] : [ctx.repoPath, ctx.worktreePath];
    this.updateWebviewResourceRoots(this.workbenchPanel.webview, localExtraDirs);
    this.postToWebview(this.workbenchPanel.webview, {
      type: 'contextChanged',
      repoPath: ctx.repoPath,
      worktreePath: ctx.worktreePath,
      repoName: ctx.repoName,
      ...hostContextFields(ctx),
      ...(preferredMode ? { preferredMode } : {}),
    });
  }

  openLensPanel(target: LensPanelTarget): void {
    const viewKind = lensKindToViewKind(target.kind);
    const key = [
      viewKind,
      normalizeHostId(target.hostId),
      target.repoPath,
      target.filePath,
      target.staged ? 'staged' : 'wt',
      target.commitHash ?? '',
      target.refA ?? '',
      target.refB ?? '',
    ].join('|');

    const existing = this.lensPanels.get(key);
    if (existing) {
      existing.panel.reveal(vscode.ViewColumn.Active);
      return;
    }

    const fileName = remoteBasename(target.filePath) || target.filePath;
    const lensLabel =
      target.kind === 'table'
        ? 'Table Diff'
        : target.kind === 'image'
          ? 'Image Diff'
          : 'Semantic Diff';
    const hostPrefix = target.hostName && isRemoteHostId(target.hostId) ? `[${target.hostName}] ` : '';
    const title = `${hostPrefix}${fileName} — Grove ${lensLabel}`;
    const localExtraDirs = isRemoteHostId(target.hostId)
      ? []
      : [target.repoPath, target.worktreePath ?? target.repoPath];

    const panel = vscode.window.createWebviewPanel(
      `grove.${viewKind}`,
      title,
      vscode.ViewColumn.Active,
      {
        enableScripts: true,
        retainContextWhenHidden: true,
        localResourceRoots: this.localResourceRoots(localExtraDirs),
      },
    );
    panel.iconPath = vscode.Uri.joinPath(this.extensionUri, 'media', 'grove-icon.png');
    this.lensPanels.set(key, { panel, repoPath: target.repoPath, hostId: target.hostId });

    const managed = this.bindWebview(
      panel.webview,
      () => ({
        type: 'init',
        view: viewKind,
        repoPath: target.repoPath,
        worktreePath: target.worktreePath ?? target.repoPath,
        repoName: target.repoName,
        ...hostContextFields(target),
        filePath: target.filePath,
        staged: target.staged,
        commitHash: target.commitHash,
        refA: target.refA,
        refB: target.refB,
      }),
      title,
      viewKind,
      () => target.hostId,
      () => panel.visible ?? true,
    );

    const viewStateSub = panel.onDidChangeViewState?.(() => {
      if ((panel.visible ?? true) && this.windowFocused) {
        this.flushPendingRepoChanges(managed);
      }
    });

    panel.onDidDispose(() => {
      viewStateSub?.dispose();
      managed.dispose();
      this.lensPanels.delete(key);
    });
  }

  openSettingsPanel(opts: OpenSettingsOptions = {}): void {
    const tab: SettingsTab = opts.tab ?? 'hosts';
    const mode: SettingsViewMode = opts.mode ?? 'settings';
    const action = opts.action;
    const title = mode === 'setup' ? 'Grove: Setup' : 'Grove: Settings';
    this.settingsViewState = { tab, mode, action };
    const workspaceFolders = this.hooks.getWorkspaceFolders?.() ?? [];
    const configuredRoots = this.hooks.getConfiguredRoots?.();

    if (this.settingsPanel) {
      this.settingsPanel.title = title;
      this.settingsPanel.reveal(vscode.ViewColumn.Active);
      this.postToWebview(this.settingsPanel.webview, {
        type: 'settingsNavigate',
        tab,
        mode,
        ...(action ? { action } : {}),
        ...(configuredRoots !== undefined ? { roots: configuredRoots } : {}),
        workspaceFolders,
      });
      return;
    }

    const panel = vscode.window.createWebviewPanel(
      'grove.settings',
      title,
      vscode.ViewColumn.Active,
      {
        enableScripts: true,
        retainContextWhenHidden: true,
        localResourceRoots: this.localResourceRoots(),
      },
    );
    panel.iconPath = vscode.Uri.joinPath(this.extensionUri, 'media', 'grove-icon.png');
    this.settingsPanel = panel;

    const managed = this.bindWebview(
      panel.webview,
      () => ({
        type: 'init',
        view: 'settings',
        repoPath: this.currentContext.repoPath,
        worktreePath: this.currentContext.worktreePath,
        repoName: this.currentContext.repoName,
        settingsTab: this.settingsViewState.tab,
        settingsMode: this.settingsViewState.mode,
        ...(this.settingsViewState.action ? { settingsAction: this.settingsViewState.action } : {}),
        needsOnboarding: this.hooks.getNeedsOnboarding?.() ?? false,
        ...(this.hooks.getConfiguredRoots ? { roots: this.hooks.getConfiguredRoots() } : {}),
        workspaceFolders: this.hooks.getWorkspaceFolders?.() ?? [],
      }),
      title,
      'settings',
    );

    panel.onDidDispose(() => {
      managed.dispose();
      if (this.settingsPanel === panel) {
        this.settingsPanel = null;
      }
    });
  }

  closeSettingsPanel(): void {
    this.settingsPanel?.dispose();
  }

  openSetupPanel(): void {
    this.openSettingsPanel({ tab: 'hosts', mode: 'setup' });
  }

  openAuthPanel(): void {
    this.openSettingsPanel({ tab: 'git', mode: 'settings' });
  }

  openRemotePanel(openAdd = false): void {
    this.openSettingsPanel({
      tab: 'hosts',
      mode: 'settings',
      ...(openAdd ? { action: 'addRemote' } : {}),
    });
  }

  broadcastOnboardingState(
    needsOnboarding: boolean,
    roots?: string[],
    hasRepos?: boolean,
  ): void {
    const resolvedRoots = roots ?? this.hooks.getConfiguredRoots?.();
    const resolvedHasRepos = hasRepos ?? this.hooks.getHasRepos?.();
    this.broadcast({
      type: 'onboardingStateChanged',
      needsOnboarding,
      ...(resolvedRoots !== undefined ? { roots: resolvedRoots } : {}),
      ...(resolvedHasRepos !== undefined ? { hasRepos: resolvedHasRepos } : {}),
      workspaceFolders: this.hooks.getWorkspaceFolders?.() ?? [],
    });
  }

  /**
   * Wires HTML, strict CSP, RPC proxy, image URI rewriting, and native VS Code
   * actions onto any Webview (used by Workbench, standalone Lens panels, and Custom Editors).
   */
  bindWebview(
    webview: vscode.Webview,
    getInitMessage: () => Extract<HostToWebviewMessage, { type: 'init' }>,
    title: string,
    viewKind: ViewKind,
    getPanelHostId?: () => string | undefined,
    isVisible: () => boolean = () => true,
  ): ManagedWebview {
    const pendingByLocalId = new Map<string, PendingWebviewRpc>();
    const pendingRepoChanges = new Map<string, { repoPath: string; hostId?: string }>();
    let messageSub: vscode.Disposable = { dispose: () => {} };
    const managed: ManagedWebview = {
      webview,
      pendingByLocalId,
      isVisible,
      pendingRepoChanges,
      dispose: () => {
        messageSub.dispose();
        for (const entry of pendingByLocalId.values()) {
          if (this.pendingRpcs.get(entry.hostId) === entry) {
            this.pendingRpcs.delete(entry.hostId);
          }
          entry.controller.abort();
          this.sidecar.cancelRequest(entry.hostId);
        }
        pendingByLocalId.clear();
        pendingRepoChanges.clear();
        this.activeWebviews.delete(managed);
      },
    };
    messageSub = webview.onDidReceiveMessage((raw: WebviewToHostMessage) => {
      void this.handleWebviewMessage(managed, raw, getInitMessage, getPanelHostId).catch((err) => {
        const message = err instanceof Error ? err.message : String(err);
        void vscode.window.showErrorMessage(`Grove action failed: ${message}`);
      });
    });
    this.activeWebviews.add(managed);

    webview.html = buildWebviewHtml({
      cspSource: webview.cspSource,
      distWebviewDir: this.distWebviewDir,
      toResourceUri: (filePath) => webview.asWebviewUri(vscode.Uri.file(filePath)).toString(),
      title,
      viewKind,
    });
    return managed;
  }

  setWindowFocused(focused: boolean): void {
    if (this.windowFocused === focused) {
      return;
    }
    this.windowFocused = focused;
    if (focused) {
      for (const managed of this.activeWebviews) {
        if (managed.isVisible()) {
          this.flushPendingRepoChanges(managed);
        }
      }
    }
  }

  isRepoInVisiblePanel(repoPath: string, hostId?: string): boolean {
    if (!repoPath) {
      return false;
    }
    const targetHost = normalizeHostId(hostId);
    if (
      this.workbenchPanel &&
      (this.workbenchPanel.visible ?? true) &&
      normalizeHostId(this.currentContext.hostId) === targetHost &&
      (this.currentContext.repoPath === repoPath || this.currentContext.worktreePath === repoPath)
    ) {
      return true;
    }
    for (const entry of this.lensPanels.values()) {
      if (
        (entry.panel.visible ?? true) &&
        normalizeHostId(entry.hostId) === targetHost &&
        entry.repoPath === repoPath
      ) {
        return true;
      }
    }
    return false;
  }

  broadcastRepoChanged(repoPath: string, hostId?: string): void {
    for (const managed of this.activeWebviews) {
      this.deliverOrDeferRepoChanged(managed, repoPath, hostId);
    }
  }

  /**
   * Notifies other open webviews (e.g., standalone lens panels / custom editors)
   * without double-refreshing the originating Workbench panel.
   */
  notifyRepoChanged(repoPath: string, exclude?: vscode.Webview, hostId?: string): void {
    const skip = exclude ?? this.workbenchPanel?.webview;
    for (const managed of this.activeWebviews) {
      if (managed.webview === skip) {
        continue;
      }
      this.deliverOrDeferRepoChanged(managed, repoPath, hostId);
    }
  }

  private deliverOrDeferRepoChanged(
    managed: ManagedWebview,
    repoPath: string,
    hostId?: string,
  ): void {
    if (this.windowFocused && managed.isVisible()) {
      this.postToWebview(managed.webview, {
        type: 'repoChanged',
        path: repoPath,
        ...(isRemoteHostId(hostId) ? { hostId } : {}),
      });
      return;
    }
    const key = `${normalizeHostId(hostId)}\0${repoPath}`;
    managed.pendingRepoChanges.set(key, { repoPath, hostId });
  }

  private flushPendingRepoChanges(managed: ManagedWebview): void {
    if (managed.pendingRepoChanges.size === 0) {
      return;
    }
    const pending = [...managed.pendingRepoChanges.values()];
    managed.pendingRepoChanges.clear();
    for (const item of pending) {
      this.postToWebview(managed.webview, {
        type: 'repoChanged',
        path: item.repoPath,
        ...(isRemoteHostId(item.hostId) ? { hostId: item.hostId } : {}),
      });
    }
  }

  broadcastBatchProgress(progress: BatchProgressNotification): void {
    this.broadcast({
      type: 'batchProgress',
      done: progress.done,
      total: progress.total,
      repo: progress.repo,
      status: progress.status,
    });
  }

  refreshResourceRoots(): void {
    const extraDirs = isRemoteHostId(this.currentContext.hostId)
      ? []
      : [this.currentContext.repoPath, this.currentContext.worktreePath];
    for (const managed of this.activeWebviews) {
      this.updateWebviewResourceRoots(managed.webview, extraDirs);
    }
  }

  dispose(): void {
    this.disposed = true;
    this.sidecar.off('diffPreview', this.handleDiffPreview);
    this.sidecar.off('hostsChanged', this.handleHostsChanged);
    this.sidecar.off('peerServerChanged', this.handlePeerServerChanged);
    this.workbenchPanel?.dispose();
    this.settingsPanel?.dispose();
    for (const entry of this.lensPanels.values()) {
      entry.panel.dispose();
    }
    this.lensPanels.clear();
    for (const managed of [...this.activeWebviews]) {
      managed.dispose();
    }
  }

  private async handleWebviewMessage(
    managed: ManagedWebview,
    msg: WebviewToHostMessage,
    getInitMessage: () => Extract<HostToWebviewMessage, { type: 'init' }>,
    getPanelHostId?: () => string | undefined,
  ): Promise<void> {
    const { webview, pendingByLocalId } = managed;
    const resolveHostId = (explicit?: string): string | undefined => {
      if (explicit === 'local') {
        return undefined;
      }
      if (explicit) {
        return explicit;
      }
      const panelHost = getPanelHostId?.();
      if (panelHost && panelHost !== 'local') {
        return panelHost;
      }
      return undefined;
    };

    switch (msg.type) {
      case 'ready': {
        this.postToWebview(webview, getInitMessage());
        break;
      }

      case 'rpc': {
        const hostId = `wv_${++this.rpcSeq}`;
        const controller = new AbortController();
        const entry: PendingWebviewRpc = { hostId, localId: msg.id, managed, controller };
        this.pendingRpcs.set(hostId, entry);
        pendingByLocalId.set(msg.id, entry);
        const activeHostId = resolveHostId(
          typeof msg.params?.hostId === 'string' ? msg.params.hostId : undefined,
        );
        const rpcParams =
          activeHostId && shouldInjectHostId(msg.method) && !msg.params?.hostId
            ? { ...(msg.params ?? {}), hostId: activeHostId }
            : msg.params;
        if (msg.method === 'diff.push' && typeof rpcParams?.pushAllTags === 'boolean') {
          this.pushAllTags = rpcParams.pushAllTags;
        }
        try {
          const rawResult = await this.sidecar.request(msg.method, rpcParams, {
            id: hostId,
            signal: controller.signal,
          });
          if (!this.activeWebviews.has(managed)) {
            return;
          }
          // Ensure sidecar's tempMediaDir is whitelisted in localResourceRoots after initialize.
          if (this.sidecar.tempMediaDir) {
            const extraDirs = isRemoteHostId(this.currentContext.hostId)
              ? []
              : [this.currentContext.repoPath, this.currentContext.worktreePath];
            this.updateWebviewResourceRoots(webview, extraDirs);
          }
          const rewritten = rewriteMediaPathsInResult(msg.method, rawResult, (p) =>
            webview.asWebviewUri(vscode.Uri.file(p)).toString(),
          );
          this.postToWebview(webview, {
            type: 'rpcResult',
            id: entry.localId,
            result: rewritten,
          });
          if (msg.method === 'branch.stashAndSwitch' && typeof rpcParams?.reapplyStash === 'boolean') {
            this.stashSwitchReapply = rpcParams.reapplyStash;
          }
          if (CONFIG_MUTATING_RPC_METHODS.has(msg.method) && this.hooks.onConfigMutated) {
            void Promise.resolve(this.hooks.onConfigMutated()).catch(() => {});
          }
          if (isMutatingRpc(msg.method, rpcParams) && this.hooks.onRepoMutated) {
            const isFleetBatch =
              msg.method === 'workspace.batchFetch' || msg.method === 'workspace.batchPullFF';
            const paramRepo =
              typeof rpcParams?.repoPath === 'string' && rpcParams.repoPath
                ? rpcParams.repoPath
                : '';
            const targetRepo = isFleetBatch
              ? ''
              : paramRepo || this.currentContext.worktreePath || this.currentContext.repoPath;
            const res = activeHostId
              ? this.hooks.onRepoMutated(targetRepo, activeHostId)
              : this.hooks.onRepoMutated(targetRepo);
            void Promise.resolve(res).catch(() => {});
          }
        } catch (err) {
          if (!this.activeWebviews.has(managed)) {
            return;
          }
          const code = err instanceof JsonRpcClientError ? err.code : -32000;
          const message = err instanceof Error ? err.message : String(err);
          const data = err instanceof JsonRpcClientError ? err.data : undefined;
          this.postToWebview(webview, {
            type: 'rpcResult',
            id: entry.localId,
            error: { code, message, ...(data !== undefined ? { data } : {}) },
          });
        } finally {
          if (this.pendingRpcs.get(hostId) === entry) {
            this.pendingRpcs.delete(hostId);
          }
          if (pendingByLocalId.get(msg.id) === entry) {
            pendingByLocalId.delete(msg.id);
          }
        }
        break;
      }

      case 'cancelRpc': {
        const entry = pendingByLocalId.get(msg.id);
        if (!entry) {
          break;
        }
        if (pendingByLocalId.get(msg.id) === entry) {
          pendingByLocalId.delete(msg.id);
        }
        if (this.pendingRpcs.get(entry.hostId) === entry) {
          this.pendingRpcs.delete(entry.hostId);
        }
        entry.controller.abort();
        break;
      }

      case 'openNativeDiff': {
        const hostId = resolveHostId(msg.hostId);
        await openNativeDiff({
          repoPath: msg.repoPath,
          filePath: msg.filePath,
          ...(hostId ? { hostId } : {}),
          status: msg.status,
          oldPath: msg.oldPath,
          staged: msg.staged,
          commitHash: msg.commitHash,
          refA: msg.refA,
          refB: msg.refB,
        });
        break;
      }

      case 'openWorkingFile': {
        const hostId = resolveHostId(msg.hostId);
        if (hostId && isRemoteHostId(hostId)) {
          const host = this.hooks.getHost?.(hostId);
          const remoteFile = joinRemoteFilePath(msg.repoPath, msg.filePath, host?.meta.pathSep);
          await this.showRemoteLocalActionFallback(
            'Cannot open a remote working file directly in a local editor.',
            remoteFile,
            msg.repoPath,
            host,
          );
          break;
        }
        const fileUri = vscode.Uri.file(path.join(msg.repoPath, msg.filePath));
        const doc = await vscode.workspace.openTextDocument(fileUri);
        const editor = await vscode.window.showTextDocument(doc, { preview: false });
        if (typeof msg.line === 'number' && msg.line > 0) {
          const pos = new vscode.Position(Math.max(0, msg.line - 1), 0);
          editor.selection = new vscode.Selection(pos, pos);
          editor.revealRange(new vscode.Range(pos, pos), vscode.TextEditorRevealType.InCenter);
        }
        break;
      }

      case 'openMergeEditor': {
        const hostId = resolveHostId(msg.hostId);
        if (hostId && isRemoteHostId(hostId)) {
          const host = this.hooks.getHost?.(hostId);
          const remoteTarget = msg.filePath
            ? joinRemoteFilePath(msg.repoPath, msg.filePath, host?.meta.pathSep)
            : msg.repoPath;
          await this.showRemoteLocalActionFallback(
            'VS Code Merge Editor requires a local filesystem path.',
            remoteTarget,
            msg.repoPath,
            host,
          );
          break;
        }
        await this.hooks.onOpenMergeEditor(msg.repoPath, msg.filePath, hostId);
        break;
      }

      case 'openQuickPick': {
        await this.hooks.onOpenQuickPick(msg.kind);
        break;
      }

      case 'confirmAction': {
        const picked = await vscode.window.showWarningMessage(
          msg.title,
          { modal: true, detail: msg.detail },
          msg.confirmLabel,
        );
        this.postToWebview(webview, {
          type: 'confirmResult',
          id: msg.id,
          confirmed: picked === msg.confirmLabel,
        });
        break;
      }

      case 'popOutLens': {
        const hostId = resolveHostId(msg.hostId);
        const host = hostId ? this.hooks.getHost?.(hostId) : undefined;
        this.openLensPanel({
          repoPath: msg.repoPath,
          worktreePath: msg.repoPath,
          repoName: remoteBasename(msg.repoPath),
          ...(hostId
            ? {
                hostId,
                hostName: host?.meta.name ?? this.currentContext.hostName,
                hostKind: host?.meta.kind ?? this.currentContext.hostKind,
                hostOs: host?.meta.os ?? this.currentContext.hostOs,
                pathSep: host?.meta.pathSep ?? this.currentContext.pathSep,
              }
            : {}),
          filePath: msg.filePath,
          kind: msg.kind,
          staged: msg.staged,
          commitHash: msg.commitHash,
          refA: msg.refA,
          refB: msg.refB,
        });
        break;
      }

      case 'copyText': {
        await vscode.env.clipboard.writeText(msg.text);
        if (msg.label) {
          vscode.window.setStatusBarMessage(`Copied ${msg.label}`, 2000);
        }
        break;
      }

      case 'setFileTreeMode': {
        if (this.disposed || typeof msg.enabled !== 'boolean') {
          break;
        }
        const enabled = msg.enabled;
        if (
          enabled === this.fileTreeMode &&
          this.fileTreeModePending === 0 &&
          enabled === this.persistedFileTreeMode
        ) {
          break;
        }
        this.fileTreeMode = enabled;
        const seq = ++this.fileTreeModeSeq;
        this.fileTreeModePending += 1;
        // Detached from panel disposal and hostId so local config.toml still saves after tab close or on remote repos.
        this.fileTreeModeWriteChain = this.fileTreeModeWriteChain.then(async () => {
          try {
            if (this.disposed || seq !== this.fileTreeModeSeq) {
              return;
            }
            await this.sidecar.request('config.setFileTreeMode', { enabled });
            this.persistedFileTreeMode = enabled;
          } catch (err) {
            if (!this.disposed && seq === this.fileTreeModeSeq) {
              this.fileTreeMode = this.persistedFileTreeMode;
              if (this.workbenchPanel) {
                this.postToWebview(this.workbenchPanel.webview, {
                  type: 'fileTreeModeChanged',
                  enabled: this.fileTreeMode,
                });
              }
              void vscode.window.showErrorMessage(
                `Failed to save file tree view mode: ${err instanceof Error ? err.message : String(err)}`,
              );
            }
          } finally {
            this.fileTreeModePending -= 1;
          }
        });
        break;
      }

      case 'notify': {
        if (msg.level === 'error' && msg.diagnosis) {
          const repoPath =
            msg.repoPath || this.currentContext.worktreePath || this.currentContext.repoPath;
          const hostId = resolveHostId(msg.hostId);
          void this.showDiagnosedError(msg.diagnosis, {
            repoPath,
            ...(hostId ? { hostId } : {}),
            ...(msg.currentBranch ? { currentBranch: msg.currentBranch } : {}),
          });
          break;
        }
        const full = msg.detail ? `${msg.message}: ${msg.detail}` : msg.message;
        if (msg.level === 'error') {
          void vscode.window.showErrorMessage(full);
        } else if (msg.level === 'warn') {
          void vscode.window.showWarningMessage(full);
        } else {
          void vscode.window.showInformationMessage(full);
        }
        break;
      }

      case 'pickWorkspaceFolders': {
        const picked = await vscode.window.showOpenDialog({
          canSelectFiles: false,
          canSelectFolders: true,
          canSelectMany: true,
          openLabel: 'Select Workspace Folders',
          title: 'Choose Grove Workspace Folders',
        });
        this.postToWebview(webview, {
          type: 'pickedFolders',
          id: msg.id,
          paths: (picked ?? []).map((u) => u.fsPath),
        });
        break;
      }

      case 'openVSCodeAction': {
        if (!msg.id) {
          if (msg.tab) {
            await this.hooks.onHostAction?.(msg.action, msg.tab);
          } else {
            await this.hooks.onHostAction?.(msg.action);
          }
          break;
        }
        try {
          if (msg.tab) {
            await this.hooks.onHostAction?.(msg.action, msg.tab);
          } else {
            await this.hooks.onHostAction?.(msg.action);
          }
          this.postToWebview(webview, {
            type: 'hostActionResult',
            id: msg.id,
            ok: true,
          });
        } catch (err) {
          const message = err instanceof Error ? err.message : String(err);
          this.postToWebview(webview, {
            type: 'hostActionResult',
            id: msg.id,
            ok: false,
            error: message,
          });
        }
        break;
      }
    }
  }

  showRpcError(
    prefix: string,
    err: unknown,
    ctx: { repoPath?: string; hostId?: string; currentBranch?: string } = {},
  ): void {
    const diag = err instanceof JsonRpcClientError ? extractGitErrorDiagnosis(err.data) : undefined;
    if (diag) {
      void this.showDiagnosedError(diag, ctx);
      return;
    }
    const msg = err instanceof Error ? err.message : String(err);
    void vscode.window.showErrorMessage(`${prefix}: ${msg}`);
  }

  async showDiagnosedError(
    rawDiag: GitErrorDiagnosis,
    ctx: { repoPath?: string; hostId?: string; currentBranch?: string },
  ): Promise<void> {
    const diag = diagnosisForCurrentBranch(rawDiag, ctx.currentBranch);
    const repoPath = ctx.repoPath || this.currentContext.worktreePath || this.currentContext.repoPath;
    const hostId = ctx.hostId && isRemoteHostId(ctx.hostId) ? ctx.hostId : undefined;
    const actions = (diag.actions ?? []).filter(
      (a) => a.kind === 'open_git_auth' || Boolean(repoPath),
    );

    // Multi-option decision errors use native QuickPick (description + detail + keyboard flow)
    // instead of crowding buttons into a corner notification toast.
    if (diag.presentation === 'dialog' && actions.length >= 2) {
      type RecoveryPickItem = vscode.QuickPickItem & { action?: GitErrorAction; showDetails?: boolean };
      const items: RecoveryPickItem[] = actions.map((a) => ({
        label: a.label,
        description: a.commandHint || (a.secondary ? 'Read-only' : undefined),
        detail: a.description,
        action: a,
      }));
      if (diag.detail) {
        items.push({
          label: 'View Technical Details…',
          description: 'Raw Git output',
          detail: 'Inspect command, stderr/stdout, and copy diagnostics.',
          showDetails: true,
        });
      }
      const picked = (await vscode.window.showQuickPick(items, {
        title: diag.summary,
        placeHolder: diag.hint || 'Choose how to recover',
        ignoreFocusOut: true,
      })) as RecoveryPickItem | undefined;
      if (!picked) {
        return;
      }
      if (picked.showDetails && diag.detail) {
        void vscode.window.showErrorMessage(diag.summary, { modal: true, detail: diag.detail });
        return;
      }
      if (picked.action) {
        await this.runDiagnosedAction(picked.action, {
          repoPath,
          hostId,
          currentBranch: ctx.currentBranch,
        });
      }
      return;
    }

    const buttons = actions.map((a) => a.label);
    if (diag.detail) {
      buttons.push('Details');
    }
    const headline = diag.hint ? `${diag.summary} ${diag.hint}` : diag.summary;
    const picked = await vscode.window.showErrorMessage(headline, ...buttons);
    if (!picked) {
      return;
    }
    if (picked === 'Details' && diag.detail) {
      void vscode.window.showErrorMessage(diag.summary, { modal: true, detail: diag.detail });
      return;
    }
    const chosen = actions.find((a) => a.label === picked);
    if (!chosen) {
      return;
    }
    await this.runDiagnosedAction(chosen, { repoPath, hostId, currentBranch: ctx.currentBranch });
  }

  private async runDiagnosedAction(
    action: GitErrorAction,
    ctx: { repoPath?: string; hostId?: string; currentBranch?: string },
  ): Promise<void> {
    if (action.kind === 'open_git_auth') {
      this.openAuthPanel();
      return;
    }
    if (action.kind === 'view_conflicts' || action.kind === 'open_lfs') {
      this.openWorkbench(undefined, 'changes');
      return;
    }
    if (action.kind === 'new_branch') {
      await this.hooks.onOpenQuickPick('branch');
      return;
    }
    const repoPath = ctx.repoPath;
    if (!repoPath) {
      return;
    }
    const baseParams: Record<string, unknown> = {
      repoPath,
      ...(ctx.hostId ? { hostId: ctx.hostId } : {}),
    };
    try {
      let res: unknown;
      switch (action.kind) {
        case 'pull':
        case 'pull_rebase':
          res = await this.sidecar.request('branch.pull', { ...baseParams, strategy: 'rebase' });
          break;
        case 'pull_merge':
          res = await this.sidecar.request('branch.pull', { ...baseParams, strategy: 'merge' });
          break;
        case 'fetch':
          res = await this.sidecar.request('workspace.refreshRepo', { ...baseParams, fetch: true });
          break;
        case 'stash':
          res = await this.sidecar.request('stash.create', { ...baseParams, message: '' });
          break;
        case 'push':
          res = await this.sidecar.request('diff.push', baseParams);
          break;
        default:
          return;
      }
      const conflictObj = isRecord(res) ? (isRecord(res.result) ? res.result : res) : undefined;
      if (conflictObj?.HasConflicts === true) {
        void vscode.window.showWarningMessage(
          `${action.label} paused with merge conflicts. Resolve conflicts in Local Changes and continue.`,
        );
        this.openWorkbench(undefined, 'changes');
      } else if (action.kind === 'pull' || action.kind === 'pull_rebase' || action.kind === 'pull_merge') {
        const dest = ctx.currentBranch ? `origin/${ctx.currentBranch}` : 'remote';
        const pushLabel = `Push to ${dest}`;
        this.broadcastRepoChanged(repoPath, ctx.hostId);
        await this.hooks.onRepoMutated?.(repoPath, ctx.hostId);
        const next = await vscode.window.showInformationMessage(
          `${action.label} succeeded. Review changes and push when ready.`,
          pushLabel,
        );
        if (next === pushLabel) {
          await this.runDiagnosedAction({ kind: 'push', label: 'Push' }, ctx);
        }
        return;
      } else {
        void vscode.window.showInformationMessage(`${action.label} succeeded.`);
      }
      this.broadcastRepoChanged(repoPath, ctx.hostId);
      await this.hooks.onRepoMutated?.(repoPath, ctx.hostId);
    } catch (err) {
      this.showRpcError(`${action.label} failed`, err, ctx);
      this.broadcastRepoChanged(repoPath, ctx.hostId);
      await this.hooks.onRepoMutated?.(repoPath, ctx.hostId);
    }
  }

  private async showRemoteLocalActionFallback(
    reason: string,
    remoteTargetPath: string,
    remoteRepoPath: string,
    host?: HostSnapshot,
  ): Promise<void> {
    const sshTarget = host?.config?.sshTarget || (host?.meta.kind === 'ssh' ? host.meta.address : '');
    const actions = sshTarget
      ? ['Copy Remote Path', 'Open SSH Terminal']
      : ['Copy Remote Path'];
    const hostLabel = host?.meta.name ? `[${host.meta.name}] ` : '';
    const picked = await vscode.window.showInformationMessage(
      `${hostLabel}${reason}`,
      ...actions,
    );
    if (picked === 'Copy Remote Path') {
      await vscode.env.clipboard.writeText(remoteTargetPath);
      vscode.window.setStatusBarMessage('Copied remote path', 2000);
    } else if (picked === 'Open SSH Terminal' && sshTarget) {
      openRemoteSSHTerminal(
        `SSH: ${host?.meta.name || sshTarget}`,
        sshTarget,
        remoteRepoPath,
      );
    }
  }

  private updateWebviewResourceRoots(webview: vscode.Webview, extraDirs: string[]): void {
    const roots = this.localResourceRoots(extraDirs);
    webview.options = {
      ...webview.options,
      enableScripts: true,
      localResourceRoots: roots,
    };
  }

  private broadcast(msg: HostToWebviewMessage): void {
    for (const managed of this.activeWebviews) {
      this.postToWebview(managed.webview, msg);
    }
  }

  private postToWebview(webview: vscode.Webview, msg: HostToWebviewMessage): void {
    void webview.postMessage(msg);
  }
}
