import * as os from 'node:os';
import * as path from 'node:path';
import * as vscode from 'vscode';
import type {
  ActiveRepoContext,
  AskPassPromptParams,
  AskPassResponse,
  BatchItemResult,
  BatchResult,
  BranchInfo,
  CheckoutOutcome,
  FleetFilter,
  GroveConfig,
  HiddenEntry,
  HostSnapshot,
  PeerHostStatus,
  QuickPickKind,
  RepoOperationKind,
  RepoSnapshot,
  RepoSortMode,
  RepoSummary,
  SettingsTab,
  SSHConsentPromptParams,
  SSHConsentPromptResponse,
  ToolchainInfo,
  VSCodeHostAction,
  WorktreeInfo,
} from '../shared/protocol.js';
import { GROVE_GIT_SCHEME, GroveContentProvider } from './contentProvider.js';
import { registerCustomEditors } from './customEditors.js';
import {
  buildActiveRepoContext,
  findOwningRepoForPath,
  FleetTreeProvider,
  isRemoteHostId,
  linkedWorktrees,
  LOCAL_HOST_ID,
  normalizeHostId,
  remoteBasename,
  type FleetTreeNode,
} from './fleetTree.js';
import { registerGitFlowCommands } from './gitFlowCommands.js';
import { RepoRefreshScheduler } from './refreshScheduler.js';
import {
  GroveSidecar,
  resolveGroveBinary,
  type BatchProgressNotification,
  type SidecarState,
} from './sidecar.js';
import { openRemoteSSHTerminal, WorkbenchManager } from './workbenchPanel.js';

export function extractCheckoutOutcome(raw: unknown): CheckoutOutcome | undefined {
  if (!raw || typeof raw !== 'object') {
    return undefined;
  }
  const rec = raw as { outcome?: CheckoutOutcome; Kind?: CheckoutOutcome['Kind'] };
  return rec.outcome ?? (rec.Kind ? (rec as CheckoutOutcome) : undefined);
}

export async function checkoutBranchWithPrompt(
  request: (method: string, params?: Record<string, unknown>) => Promise<unknown>,
  branchName: string,
  params: Record<string, unknown>,
): Promise<boolean> {
  const stashAndSwitch = async (): Promise<boolean> => {
    const action = await vscode.window.showWarningMessage(
      `Cannot switch to ${branchName}: working tree has local changes.`,
      {
        modal: true,
        detail:
          'Stash & Reapply stashes your changes, switches branches, and reapplies them automatically (preserving the stash if conflicts occur).',
      },
      'Stash & Reapply',
      'Stash & Switch',
    );
    if (action !== 'Stash & Reapply' && action !== 'Stash & Switch') {
      return false;
    }
    const reapplyStash = action === 'Stash & Reapply';
    try {
      const retryRaw = await request('branch.stashAndSwitch', { ...params, reapplyStash });
      const retryOutcome = extractCheckoutOutcome(retryRaw);
      if (retryOutcome?.Kind === 'held_by_worktree') {
        const where = retryOutcome.WorktreePath ? ` in ${retryOutcome.WorktreePath}` : '';
        void vscode.window.showWarningMessage(
          `Cannot switch to ${branchName}: branch is already checked out${where}.`,
        );
        return false;
      }
      if (retryOutcome?.Kind === 'needs_stash') {
        void vscode.window.showWarningMessage(
          `Cannot switch to ${branchName}: working tree still has local changes.`,
        );
        return false;
      }
      if (retryOutcome?.HasConflicts) {
        void vscode.window.showWarningMessage(
          retryOutcome.ReapplyError ||
            `Switched to ${branchName}, but reapplying stashed changes caused conflicts. Your changes remain saved in stash.`,
        );
        return true;
      }
      if (retryOutcome?.ReapplyError) {
        void vscode.window.showWarningMessage(retryOutcome.ReapplyError);
        return true;
      }
      return true;
    } catch (retryErr) {
      void vscode.window.showErrorMessage(
        `Checkout failed: ${retryErr instanceof Error ? retryErr.message : String(retryErr)}`,
      );
      return false;
    }
  };

  try {
    const raw = await request('branch.checkout', params);
    const outcome = extractCheckoutOutcome(raw);
    if (outcome?.Kind === 'needs_stash') {
      return await stashAndSwitch();
    }
    if (outcome?.Kind === 'held_by_worktree') {
      const where = outcome.WorktreePath ? ` in ${outcome.WorktreePath}` : '';
      void vscode.window.showWarningMessage(
        `Cannot switch to ${branchName}: branch is already checked out${where}.`,
      );
      return false;
    }
    return true;
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    if (/working tree|dirty|local changes|overwrite/i.test(msg)) {
      return await stashAndSwitch();
    }
    void vscode.window.showErrorMessage(`Checkout failed: ${msg}`);
    return false;
  }
}

export function resolveBatchFailureContext(
  item: BatchItemResult,
  scope: string,
  getHost: (hostId: string) => HostSnapshot | undefined,
): { context: ActiveRepoContext } | { message: string } {
  const repoName = item.RepoName || remoteBasename(item.RepoPath);
  const itemHostId = item.hostId || item.HostID || scope;
  if (scope === '' && !itemHostId) {
    return {
      message: `Cannot open ${repoName}: batch result did not identify its host. Upgrade the Grove sidecar or select a single host scope.`,
    };
  }
  if (itemHostId && isRemoteHostId(itemHostId)) {
    const host = getHost(itemHostId);
    if (!host) {
      return {
        message: `Cannot open ${repoName}: remote host '${itemHostId}' is not available in the fleet.`,
      };
    }
    return {
      context: {
        repoPath: item.RepoPath,
        worktreePath: item.RepoPath,
        repoName,
        hostId: host.meta.id,
        hostName: host.meta.name || host.meta.id,
        hostKind: host.meta.kind,
        hostOs: host.meta.os,
        pathSep: host.meta.pathSep || '/',
      },
    };
  }
  return {
    context: {
      repoPath: item.RepoPath,
      worktreePath: item.RepoPath,
      repoName,
    },
  };
}

export function shouldSyncActiveContextFromEditor(
  owner: ActiveRepoContext | undefined,
  activeContext: ActiveRepoContext | undefined,
): owner is ActiveRepoContext {
  return Boolean(
    owner &&
      (normalizeHostId(activeContext?.hostId) !== LOCAL_HOST_ID ||
        owner.repoPath !== activeContext?.repoPath ||
        owner.worktreePath !== activeContext?.worktreePath),
  );
}

export const SETUP_PROMPTED_KEY = 'grove.setupPromptedOnce';

export function shouldAutoOpenSetup(needsOnboarding: boolean, promptedBefore: boolean): boolean {
  return needsOnboarding && !promptedBefore;
}

let activeSidecar: GroveSidecar | undefined;

export function activate(context: vscode.ExtensionContext): void {
  const output = vscode.window.createOutputChannel('Grove');
  context.subscriptions.push(output);

  const sidecar = new GroveSidecar({
    resolveBinary: () => {
      const configured = vscode.workspace
        .getConfiguration('grove')
        .get<string>('binaryPath', '');
      const workspacePaths = (vscode.workspace.workspaceFolders ?? []).map((f) => f.uri.fsPath);
      return resolveGroveBinary({
        configuredPath: configured,
        extensionPath: context.extensionPath,
        workspacePaths,
      });
    },
    cwd: vscode.workspace.workspaceFolders?.[0]?.uri.fsPath,
    logger: (line) => output.appendLine(line),
    onAskPassPrompt: handleAskPassPrompt,
    onSSHConsentPrompt: handleSSHConsentPrompt,
  });
  activeSidecar = sidecar;
  context.subscriptions.push(sidecar);

  const fleet = new FleetTreeProvider();
  context.subscriptions.push(fleet);

  const treeView = vscode.window.createTreeView('grove.fleet', {
    treeDataProvider: fleet,
    showCollapseAll: true,
  });
  context.subscriptions.push(treeView);

  const contentProvider = new GroveContentProvider(sidecar);
  context.subscriptions.push(
    contentProvider,
    vscode.workspace.registerTextDocumentContentProvider(GROVE_GIT_SCHEME, contentProvider),
  );

  let followActiveEditor = vscode.workspace
    .getConfiguration('grove')
    .get<boolean>('followActiveEditor', true);
  let activeContext: ActiveRepoContext | undefined;
  let toolchainLabel = 'Git';
  let peerServerStatus: PeerHostStatus | undefined;
  let needsOnboarding = false;
  let configuredRoots: string[] = [];
  let initialScanCompleted = false;
  let initialScanStarted = false;
  let pendingInitialScan = false;
  let windowFocused = vscode.window.state?.focused ?? true;
  let inFlightScan: Promise<{ ok: boolean; error?: string }> | null = null;

  const getWorkspaceFolderPaths = (): string[] =>
    (vscode.workspace.workspaceFolders ?? []).map((f) => f.uri.fsPath);

  const statusBar = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 90);
  statusBar.command = 'grove.openQuickPick';
  statusBar.tooltip = 'Grove — Click to switch repo, branch, worktree, or run command (Cmd/Ctrl+K G)';
  statusBar.show();
  context.subscriptions.push(statusBar);

  const remoteStatusBar = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 89);
  remoteStatusBar.command = 'grove.openRemoteSettings';
  remoteStatusBar.tooltip = 'Grove Remote Access — Click to manage connected clients and remote computers';
  context.subscriptions.push(remoteStatusBar);

  const updateRemoteStatusBar = (): void => {
    const activeCount = peerServerStatus?.activeClients?.length ?? 0;
    if (peerServerStatus?.running && activeCount > 0) {
      remoteStatusBar.text = `$(radio-tower) Remote · ${activeCount}`;
      remoteStatusBar.show();
    } else {
      remoteStatusBar.hide();
    }
  };

  const syncFleetViewChrome = (): void => {
    void vscode.commands.executeCommand('setContext', 'grove.multiHost', fleet.isMultiHost);
    void vscode.commands.executeCommand('setContext', 'grove.repoSort', fleet.currentRepoSort);
    void vscode.commands.executeCommand('setContext', 'grove.needsOnboarding', needsOnboarding);
    void vscode.commands.executeCommand(
      'setContext',
      'grove.hasRepos',
      fleet.allRepoEntries().length > 0,
    );
    const chips: string[] = [];
    if (fleet.isMultiHost && fleet.currentHostScope) {
      const scoped = fleet.getHost(fleet.currentHostScope);
      chips.push(scoped?.meta.name || fleet.currentHostScope);
    }
    if (fleet.currentRepoSort === 'active') {
      chips.push('Active');
    }
    if (fleet.currentFilter !== 'all') {
      chips.push(fleet.currentFilter);
    }
    treeView.description = chips.join(' · ') || undefined;
  };

  const updateStatusBar = (): void => {
    const state: SidecarState = sidecar.currentState;
    if (state === 'reconnecting') {
      statusBar.text = '$(sync~spin) Grove: Reconnecting…';
      statusBar.backgroundColor = new vscode.ThemeColor('statusBarItem.warningBackground');
      return;
    }
    if (state === 'error') {
      statusBar.text = '$(error) Grove: Offline';
      statusBar.backgroundColor = new vscode.ThemeColor('statusBarItem.errorBackground');
      return;
    }

    statusBar.backgroundColor = undefined;
    const activeHostId = normalizeHostId(activeContext?.hostId);
    const repo = activeContext
      ? fleet.getRepoByPath(activeContext.repoPath, activeHostId)
      : fleet.allRepos[0];
    const followTag = followActiveEditor ? 'Follow: Active' : 'Follow: Pinned';
    if (!repo) {
      statusBar.text = `$(git-branch) Grove · ${followTag} · ${toolchainLabel}`;
      return;
    }

    const activeWt =
      activeContext && activeContext.worktreePath !== repo.Path
        ? repo.Worktrees?.find((w) => w.Path === activeContext?.worktreePath)
        : undefined;
    const branchName = activeWt
      ? activeWt.Branch || `@${activeWt.HeadSHA.slice(0, 7)}`
      : repo.Detached
        ? `@${repo.HeadSHA.slice(0, 7)}`
        : repo.Branch || 'HEAD';
    const hostBadge =
      activeContext && isRemoteHostId(activeContext.hostId)
        ? `[${activeContext.hostName || activeContext.hostId}] · `
        : '';
    statusBar.text = `$(git-branch) ${hostBadge}${repo.Name || remoteBasename(repo.Path)} (${branchName}) ↓${repo.Behind} ↑${repo.Ahead} · ${followTag} · ${toolchainLabel}`;
  };

  const setActiveContext = (ctx: ActiveRepoContext, syncWorkbench = true): void => {
    const sameContext =
      normalizeHostId(activeContext?.hostId) === normalizeHostId(ctx.hostId) &&
      activeContext?.repoPath === ctx.repoPath &&
      activeContext?.worktreePath === ctx.worktreePath;
    activeContext = ctx;
    fleet.setActiveWorktree(ctx.worktreePath, ctx.hostId);
    updateStatusBar();
    if (syncWorkbench && !sameContext) {
      workbench.syncContext(ctx);
    }
    if (treeView.visible && !sameContext) {
      const node = fleet.findNodeForWorktree(ctx.worktreePath, ctx.hostId);
      if (node) {
        void treeView.reveal(node, { select: true, focus: false, expand: false }).then(
          () => {},
          () => {},
        );
      }
    }
    if (!sameContext) {
      refreshScheduler.flushRepoIfDeferred(ctx.repoPath, ctx.hostId);
    }
  };

  const resolveTargetRepo = async (): Promise<ActiveRepoContext | undefined> => {
    if (activeContext) {
      return activeContext;
    }
    const entries = fleet.allRepoEntries();
    if (entries.length === 1) {
      return buildActiveRepoContext(entries[0].repo, entries[0].repo.Path, entries[0].host);
    }
    if (entries.length > 1) {
      const picked = await vscode.window.showQuickPick(
        entries.map(({ repo, host, hostId }) => {
          const isRemote = isRemoteHostId(hostId);
          const hostBadge = isRemote ? `[${host?.meta.name || hostId}] ` : '';
          return {
            label: `${hostBadge}${repo.Name || remoteBasename(repo.Path)}`,
            description: repo.Branch,
            detail: repo.Path,
            repo,
            host,
          };
        }),
        { placeHolder: 'Select a Grove repository' },
      );
      if (picked) {
        const ctx = buildActiveRepoContext(picked.repo, picked.repo.Path, picked.host);
        setActiveContext(ctx);
        return ctx;
      }
      return undefined;
    }
    void vscode.window.showInformationMessage('No Grove repositories scanned yet.');
    return undefined;
  };

  const openMergeEditor = async (
    repoPath: string,
    filePath?: string,
    hostId?: string,
  ): Promise<void> => {
    if (isRemoteHostId(hostId)) {
      const host = fleet.getHost(hostId);
      const sep = host?.meta.pathSep === '\\' ? '\\' : '/';
      const remoteTarget = filePath
        ? `${repoPath.replace(/[\\/]+$/, '')}${sep}${filePath.replace(/^[\\/]+/, '')}`
        : repoPath;
      const sshTarget = host?.config?.sshTarget || (host?.meta.kind === 'ssh' ? host.meta.address : '');
      const actions = sshTarget ? ['Copy Remote Path', 'Open SSH Terminal'] : ['Copy Remote Path'];
      const picked = await vscode.window.showInformationMessage(
        `[${host?.meta.name || hostId}] VS Code Merge Editor requires a local filesystem path.`,
        ...actions,
      );
      if (picked === 'Copy Remote Path') {
        await vscode.env.clipboard.writeText(remoteTarget);
        vscode.window.setStatusBarMessage('Copied remote path', 2000);
      } else if (picked === 'Open SSH Terminal' && sshTarget) {
        openRemoteSSHTerminal(`SSH: ${host?.meta.name || sshTarget}`, sshTarget, repoPath);
      }
      return;
    }
    let targetFile = filePath;
    if (!targetFile) {
      try {
        const snap = await sidecar.request<RepoSnapshot>('repo.loadSnapshot', { repoPath });
        const conflicts = snap?.Operation?.ConflictFiles ?? [];
        if (conflicts.length === 1) {
          targetFile = conflicts[0];
        } else if (conflicts.length > 1) {
          targetFile = await vscode.window.showQuickPick(conflicts, {
            placeHolder: 'Select conflicted file to open in Merge Editor',
          });
        }
      } catch {
        // Fall through to information message below.
      }
    }
    if (!targetFile) {
      void vscode.window.showInformationMessage('No conflicted files found to open in Merge Editor.');
      return;
    }

    const fileUri = vscode.Uri.file(
      path.isAbsolute(targetFile) ? targetFile : path.join(repoPath, targetFile),
    );
    try {
      await vscode.commands.executeCommand('git.openMergeEditor', fileUri);
    } catch {
      try {
        await vscode.commands.executeCommand('merge-editor.openMergeEditor', fileUri);
      } catch {
        await vscode.commands.executeCommand('vscode.open', fileUri);
      }
    }
  };

  const performRefreshSingleRepo = async (
    repoPath: string,
    hostId: string | undefined,
    background: boolean,
  ): Promise<void> => {
    try {
      const params: Record<string, unknown> = { repoPath };
      if (isRemoteHostId(hostId)) {
        params.hostId = hostId;
      }
      if (background) {
        params.background = true;
      }
      const res = await sidecar.request<RepoSummary | { repo?: RepoSummary }>(
        'workspace.refreshRepo',
        params,
      );
      const updated = res && 'repo' in res && res.repo ? res.repo : (res as RepoSummary);
      if (updated?.Path) {
        fleet.updateRepo(updated, hostId);
      }
      updateStatusBar();
    } catch (err) {
      output.appendLine(`refreshRepo(${repoPath}) failed: ${String(err)}`);
    }
  };

  const refreshScheduler = new RepoRefreshScheduler({
    runRefresh: performRefreshSingleRepo,
    isRepoVisibleOrActive: (repoPath, hostId) => {
      const hid = normalizeHostId(hostId);
      if (
        activeContext &&
        normalizeHostId(activeContext.hostId) === hid &&
        activeContext.repoPath === repoPath
      ) {
        return true;
      }
      return workbench.isRepoInVisiblePanel(repoPath, hostId);
    },
    initialFocused: windowFocused,
    initialFleetVisible: treeView.visible ?? false,
  });
  context.subscriptions.push(refreshScheduler);

  const refreshSingleRepo = async (repoPath: string, hostId?: string): Promise<void> => {
    await refreshScheduler.refreshExplicit(repoPath, hostId);
  };

  const loadRemoteState = async (): Promise<void> => {
    try {
      const [hostsRes, srvRes] = await Promise.all([
        sidecar
          .request<{
            hosts?: HostSnapshot[];
            repoSort?: RepoSortMode;
            hiddenEntries?: HiddenEntry[];
          }>('remote.listHosts')
          .catch(() => undefined),
        sidecar
          .request<{ status?: PeerHostStatus }>('remote.serverStatus')
          .catch(() => undefined),
      ]);
      if (hostsRes?.repoSort === 'group' || hostsRes?.repoSort === 'active') {
        fleet.setRepoSort(hostsRes.repoSort);
      }
      if (hostsRes?.hosts) {
        fleet.setHosts(hostsRes.hosts);
      }
      if (Array.isArray(hostsRes?.hiddenEntries)) {
        fleet.setHiddenEntries(hostsRes.hiddenEntries);
      }
      if (srvRes?.status) {
        peerServerStatus = srvRes.status;
        updateRemoteStatusBar();
      }
      syncFleetViewChrome();
      updateStatusBar();
    } catch (err) {
      output.appendLine(`loadRemoteState failed: ${String(err)}`);
    }
  };

  const scanFleet = async (opts?: { background?: boolean }): Promise<{ ok: boolean; error?: string }> => {
    initialScanStarted = true;
    pendingInitialScan = false;
    if (inFlightScan) {
      return inFlightScan;
    }
    const background = opts?.background === true;
    const run = (async (): Promise<{ ok: boolean; error?: string }> => {
      try {
        const fileTreeModeSeq = workbench.getFileTreeModeSeq();
        const [cfgRes, scanRes] = await Promise.all([
          sidecar
            .request<
              | GroveConfig
              | {
                  config?: GroveConfig;
                  needsOnboarding?: boolean;
                  repoSort?: RepoSortMode;
                  hiddenEntries?: HiddenEntry[];
                }
            >('config.get')
            .then((res) => {
              const loaded = unwrapField<GroveConfig>(res, 'config');
              if (typeof loaded?.UI?.FileTreeMode === 'boolean') {
                workbench.syncFileTreeMode(loaded.UI.FileTreeMode, fileTreeModeSeq);
              }
              if (typeof loaded?.UI?.StashSwitchReapply === 'boolean') {
                workbench.syncStashSwitchReapply(loaded.UI.StashSwitchReapply);
              }
              if (typeof loaded?.UI?.PushAllTags === 'boolean') {
                workbench.syncPushAllTags(loaded.UI.PushAllTags);
              }
              return res;
            })
            .catch(() => undefined),
          sidecar.request<
            | RepoSummary[]
            | {
                repos?: RepoSummary[];
                config?: GroveConfig;
                needsOnboarding?: boolean;
                repoSort?: RepoSortMode;
                pinnedRepos?: string[];
                hiddenEntries?: HiddenEntry[];
              }
          >('workspace.scan', background ? { background: true } : undefined),
        ]);
        const cfg =
          unwrapField<GroveConfig>(cfgRes, 'config') ??
          (!Array.isArray(scanRes) ? scanRes?.config : undefined);
        const repos = Array.isArray(scanRes) ? scanRes : (scanRes?.repos ?? []);
        if (Array.isArray(cfg?.Roots)) {
          configuredRoots = [...cfg.Roots];
        }
        const repoSort =
          (!Array.isArray(scanRes) ? scanRes?.repoSort : undefined) ??
          cfg?.UI?.RepoSort;
        const pinnedRepos =
          (!Array.isArray(scanRes) ? scanRes?.pinnedRepos : undefined) ??
          cfg?.Groups?.PinnedRepos;
        const hiddenEntries = !Array.isArray(scanRes) ? scanRes?.hiddenEntries : undefined;
        const hasRoots = (cfg?.Roots?.length ?? 0) > 0 || repos.length > 0;
        const hasHosts = (cfg?.Hosts?.length ?? 0) > 0;
        const reportedOnboarding =
          (cfgRes && typeof cfgRes === 'object' && 'needsOnboarding' in cfgRes
            ? cfgRes.needsOnboarding
            : undefined) ??
          (!Array.isArray(scanRes) ? scanRes?.needsOnboarding : undefined);
        needsOnboarding =
          typeof reportedOnboarding === 'boolean' ? reportedOnboarding : !hasRoots && !hasHosts;
        fleet.setRepos(repos, hasRoots, cfg?.Groups?.Order, {
          repoSort,
          pinnedRepos,
          hiddenEntries,
        });
        syncFleetViewChrome();

        if (repos.length > 0) {
          void sidecar
            .request<
              | Record<string, RepoOperationKind | { Kind?: RepoOperationKind; InProgress?: boolean; HasConflicts?: boolean }>
              | {
                  operations?: Record<
                    string,
                    RepoOperationKind | { Kind?: RepoOperationKind; InProgress?: boolean; HasConflicts?: boolean }
                  >;
                }
            >('repo.scanOperations', { paths: repos.map((r) => r.Path) })
            .then((opsRes) => {
              const rawOps = unwrapField<
                Record<string, RepoOperationKind | { Kind?: RepoOperationKind; InProgress?: boolean; HasConflicts?: boolean }>
              >(opsRes, 'operations');
              if (rawOps) {
                const normalized: Record<string, RepoOperationKind> = {};
                for (const [p, v] of Object.entries(rawOps)) {
                  if (typeof v === 'string') {
                    normalized[p] = v;
                  } else if (v && v.InProgress && v.Kind) {
                    normalized[p] = v.Kind;
                  } else if (v && v.HasConflicts) {
                    normalized[p] = 'conflict';
                  }
                }
                fleet.setOperations(normalized);
              }
            })
            .catch(() => {});
        }

        if (followActiveEditor && vscode.window.activeTextEditor) {
          syncFromEditor(vscode.window.activeTextEditor);
        } else if (!activeContext && repos.length > 0) {
          setActiveContext(
            { repoPath: repos[0].Path, worktreePath: repos[0].Path, repoName: repos[0].Name },
            false,
          );
        }
        await loadRemoteState();
        if (fleet.isMultiHost) {
          needsOnboarding = false;
        }
        syncFleetViewChrome();
        workbench.broadcastOnboardingState(
          needsOnboarding,
          configuredRoots,
          fleet.allRepoEntries().length > 0,
        );
        updateStatusBar();
        const isInitialScan = !initialScanCompleted;
        initialScanCompleted = true;
        if (
          isInitialScan &&
          shouldAutoOpenSetup(needsOnboarding, context.globalState.get<boolean>(SETUP_PROMPTED_KEY, false))
        ) {
          void context.globalState.update(SETUP_PROMPTED_KEY, true);
          workbench.openSetupPanel();
        }
        return { ok: true };
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        output.appendLine(`workspace.scan failed: ${message}`);
        updateStatusBar();
        return { ok: false, error: message };
      } finally {
        inFlightScan = null;
      }
    })();
    inFlightScan = run;
    return run;
  };

  const loadToolchainBadge = async (): Promise<void> => {
    try {
      const res = await sidecar.request<ToolchainInfo | { toolchain?: ToolchainInfo }>(
        'auth.toolchainStatus',
      );
      const tc = res && 'toolchain' in res && res.toolchain ? res.toolchain : (res as ToolchainInfo);
      if (tc?.GitVersion) {
        const ver = tc.GitVersion.replace(/^git version\s+/i, '').split(/\s+/)[0];
        const src = tc.Source ? ` ${tc.Source[0].toUpperCase()}${tc.Source.slice(1)}` : '';
        toolchainLabel = `Git ${ver}${src}`;
        updateStatusBar();
      }
    } catch {
      // Keep default label.
    }
  };

  const openQuickPick = async (kind?: QuickPickKind): Promise<void> => {
    if (pendingInitialScan && sidecar.currentState === 'ready') {
      await scanFleet({ background: true });
    }
    if (kind === 'repo') {
      await pickRepo();
      return;
    }
    if (kind === 'branch') {
      await pickBranch();
      return;
    }
    if (kind === 'worktree') {
      await pickWorktree();
      return;
    }
    if (kind === 'gitflow') {
      await pickGitFlowAction();
      return;
    }
    if (kind === 'command') {
      await pickGroveCommand();
      return;
    }

    const picked = await vscode.window.showQuickPick(
      [
        { label: '$(repo) Switch Repository…', targetKind: 'repo' as QuickPickKind },
        { label: '$(git-branch) Switch Branch…', targetKind: 'branch' as QuickPickKind },
        { label: '$(list-tree) Switch or Open Worktree…', targetKind: 'worktree' as QuickPickKind },
        { label: '$(git-merge) Git Flow…', targetKind: 'gitflow' as QuickPickKind },
        { label: '$(terminal) Grove Commands…', targetKind: 'command' as QuickPickKind },
      ],
      { title: 'Grove Quick Switcher', placeHolder: 'Choose a category' },
    );
    if (picked) {
      await openQuickPick(picked.targetKind);
    }
  };

  const pickRepo = async (): Promise<void> => {
    const entries = fleet.allRepoEntries();
    if (entries.length === 0) {
      void vscode.window.showInformationMessage('No Grove repositories available.');
      return;
    }
    const picked = await vscode.window.showQuickPick(
      entries.map(({ repo, host, hostId }) => {
        const isRemote = isRemoteHostId(hostId);
        const hostBadge = isRemote ? `[${host?.meta.name || hostId}] ` : '';
        return {
          label: `${hostBadge}${repo.Name || remoteBasename(repo.Path)}`,
          description: `${repo.Branch || 'HEAD'} · ↓${repo.Behind} ↑${repo.Ahead}`,
          detail: repo.Path,
          repo,
          host,
        };
      }),
      { title: 'Switch Grove Repository', placeHolder: 'Filter repositories…' },
    );
    if (picked) {
      const ctx = buildActiveRepoContext(picked.repo, picked.repo.Path, picked.host);
      setActiveContext(ctx);
      workbench.openWorkbench(ctx);
    }
  };

  const pickBranch = async (): Promise<void> => {
    const target = await resolveTargetRepo();
    if (!target) {
      return;
    }
    const hostExtra = isRemoteHostId(target.hostId) ? { hostId: target.hostId } : {};
    try {
      const snap = await sidecar.request<RepoSnapshot>('repo.loadSnapshot', {
        ...hostExtra,
        repoPath: target.worktreePath,
      });
      const branches: BranchInfo[] = snap.Branches ?? [];
      const hostPrefix =
        isRemoteHostId(target.hostId) && target.hostName ? `[${target.hostName}] ` : '';
      const picked = await vscode.window.showQuickPick(
        branches.map((b) => ({
          label: `${b.IsCurrent ? '$(check) ' : ''}${b.Name}`,
          description: b.IsRemote ? 'remote' : b.Upstream || 'local',
          detail: b.LastCommit,
          branch: b,
        })),
        {
          title: `Switch Branch (${hostPrefix}${target.repoName})`,
          placeHolder: 'Select branch to checkout…',
        },
      );
      if (!picked || picked.branch.IsCurrent) {
        return;
      }
      const switched = await checkoutBranchWithPrompt(
        (method, params) => sidecar.request(method, params),
        picked.branch.Name,
        {
          ...hostExtra,
          repoPath: target.worktreePath,
          target: picked.branch.Name,
        },
      );
      if (switched) {
        await refreshSingleRepo(target.repoPath, target.hostId);
      }
    } catch (err) {
      void vscode.window.showErrorMessage(
        `Failed to load branches: ${err instanceof Error ? err.message : String(err)}`,
      );
    }
  };

  const pickWorktree = async (): Promise<void> => {
    const items: Array<
      vscode.QuickPickItem & { repo: RepoSummary; wt: WorktreeInfo; host?: HostSnapshot }
    > = [];
    for (const { repo, host, hostId } of fleet.allRepoEntries()) {
      const hostBadge = isRemoteHostId(hostId) ? `[${host?.meta.name || hostId}] ` : '';
      for (const wt of linkedWorktrees(repo)) {
        items.push({
          label: `${hostBadge}${repo.Name || remoteBasename(repo.Path)} / ${wt.Branch || `@${wt.HeadSHA.slice(0, 7)}`}`,
          description: [wt.IsDirty ? 'dirty' : 'clean', wt.IsMerged ? 'merged' : '']
            .filter(Boolean)
            .join(' · '),
          detail: wt.Path,
          repo,
          wt,
          host,
        });
      }
    }
    if (items.length === 0) {
      void vscode.window.showInformationMessage('No linked worktrees found across your fleet.');
      return;
    }
    const picked = await vscode.window.showQuickPick(items, {
      title: 'Switch Worktree',
      placeHolder: 'Pick a linked worktree…',
    });
    if (!picked) {
      return;
    }
    const ctx = buildActiveRepoContext(picked.repo, picked.wt.Path, picked.host);
    setActiveContext(ctx);
    workbench.openWorkbench(ctx);
  };

  const pickGitFlowAction = async (): Promise<void> => {
    const picked = await vscode.window.showQuickPick(
      [
        { label: 'Start Feature…', command: 'grove.gitflow.startFeature' },
        { label: 'Start Release…', command: 'grove.gitflow.startRelease' },
        { label: 'Start Hotfix…', command: 'grove.gitflow.startHotfix' },
        { label: 'Finish Current Git Flow Branch…', command: 'grove.gitflow.finish' },
        { label: 'Initialize / Configure Git Flow…', command: 'grove.gitflow.init' },
      ],
      { title: 'Grove Git Flow' },
    );
    if (picked) {
      await vscode.commands.executeCommand(picked.command);
    }
  };

  const pickGroveCommand = async (): Promise<void> => {
    const items = [
      { label: '$(gear) Grove Settings', command: 'grove.openSettings' },
      { label: '$(layout) Open Grove Workbench', command: 'grove.openWorkbench' },
      { label: '$(folder-opened) Choose Workspace Folders…', command: 'grove.chooseWorkspaceFolders' },
      { label: '$(add) Add Remote Computer', command: 'grove.addRemoteComputer' },
      { label: '$(rocket) Welcome / First-Time Setup', command: 'grove.openSetup' },
      ...(fleet.isMultiHost
        ? [{ label: '$(server-environment) Switch Host Scope', command: 'grove.selectHostScope' }]
        : []),
      { label: '$(sort-precedence) Toggle Sort (Group / Activity)', command: 'grove.toggleRepoSort' },
      { label: '$(cloud-download) Fetch All Repositories', command: 'grove.batchFetch' },
      { label: '$(repo-pull) Pull All Fast-Forward', command: 'grove.batchPullFF' },
      { label: '$(key) Git & Auth Settings', command: 'grove.openGitAuth' },
      { label: '$(refresh) Refresh Workspaces', command: 'grove.refreshFleet' },
      { label: '$(debug-restart) Restart Grove Sidecar', command: 'grove.restartSidecar' },
    ];
    const picked = await vscode.window.showQuickPick(items, { title: 'Grove Commands' });
    if (picked) {
      await vscode.commands.executeCommand(picked.command);
    }
  };

  const handleHostAction = async (
    action: VSCodeHostAction,
    tab?: SettingsTab,
  ): Promise<void> => {
    switch (action) {
      case 'extensionSettings':
        await vscode.commands.executeCommand(
          'workbench.action.openSettings',
          '@ext:sunneeyang.grove-git',
        );
        break;
      case 'keybindings':
        await vscode.commands.executeCommand('workbench.action.openGlobalKeybindings', 'Grove');
        break;
      case 'openConfig':
        await vscode.commands.executeCommand('grove.openConfig');
        break;
      case 'openSettings':
        workbench.openSettingsPanel({ tab: tab ?? 'hosts', mode: 'settings' });
        break;
      case 'openSetup':
        workbench.openSetupPanel();
        break;
      case 'addRemote':
        workbench.openRemotePanel(true);
        break;
      case 'finishSetup': {
        const res = await scanFleet();
        if (!res.ok) {
          throw new Error(res.error || 'Failed to scan workspaces');
        }
        workbench.closeSettingsPanel();
        try {
          await vscode.commands.executeCommand('grove.fleet.focus');
        } catch {
          // Ignore when view focus command is unavailable.
        }
        break;
      }
    }
  };

  const workbench = new WorkbenchManager(context.extensionUri, sidecar, {
    onOpenQuickPick: openQuickPick,
    onOpenMergeEditor: openMergeEditor,
    getActiveContext: () => activeContext,
    getHost: (hostId) => fleet.getHost(hostId),
    getNeedsOnboarding: () => needsOnboarding,
    getHasRepos: () => fleet.allRepoEntries().length > 0,
    getConfiguredRoots: () => [...configuredRoots],
    getWorkspaceFolders: getWorkspaceFolderPaths,
    onConfigMutated: async () => {
      await scanFleet();
    },
    onHostAction: handleHostAction,
    onRepoMutated: async (repoPath, hostId) => {
      if (!repoPath) {
        await scanFleet();
        workbench.broadcastRepoChanged('', hostId);
        return;
      }
      const ownerPath = fleet.resolveOwningRepoPath(repoPath, hostId);
      if (isRemoteHostId(hostId)) {
        await refreshSingleRepo(ownerPath, hostId);
        workbench.notifyRepoChanged(repoPath, undefined, hostId);
        return;
      }
      await refreshSingleRepo(ownerPath);
      workbench.notifyRepoChanged(repoPath);
    },
  });
  context.subscriptions.push(workbench);
  workbench.setWindowFocused(windowFocused);

  const ensureInitialScan = (): void => {
    if (pendingInitialScan && sidecar.currentState === 'ready') {
      void scanFleet({ background: true });
    }
  };

  if (typeof vscode.window.onDidChangeWindowState === 'function') {
    context.subscriptions.push(
      vscode.window.onDidChangeWindowState((state) => {
        windowFocused = state.focused;
        refreshScheduler.setWindowFocused(windowFocused);
        workbench.setWindowFocused(windowFocused);
        if (windowFocused) {
          ensureInitialScan();
        }
      }),
    );
  }

  if (typeof treeView.onDidChangeVisibility === 'function') {
    context.subscriptions.push(
      treeView.onDidChangeVisibility((e) => {
        refreshScheduler.setFleetVisible(e.visible);
        if (e.visible) {
          ensureInitialScan();
        }
      }),
    );
  }

  const syncFromEditor = (editor: vscode.TextEditor | undefined): void => {
    if (!followActiveEditor || !editor || editor.document.uri.scheme !== 'file') {
      return;
    }
    const owner = findOwningRepoForPath([...fleet.allRepos], editor.document.uri.fsPath);
    if (shouldSyncActiveContextFromEditor(owner, activeContext)) {
      setActiveContext(owner);
    }
  };

  let activeEditorTimer: ReturnType<typeof setTimeout> | undefined;
  context.subscriptions.push(
    vscode.window.onDidChangeActiveTextEditor((editor) => {
      if (activeEditorTimer) {
        clearTimeout(activeEditorTimer);
      }
      activeEditorTimer = setTimeout(() => {
        activeEditorTimer = undefined;
        syncFromEditor(editor);
      }, 80);
    }),
    {
      dispose: () => {
        if (activeEditorTimer) {
          clearTimeout(activeEditorTimer);
          activeEditorTimer = undefined;
        }
      },
    },
  );

  // Sidecar event wiring
  sidecar.on('stateChanged', () => updateStatusBar());
  sidecar.on('ready', () => {
    workbench.refreshResourceRoots();
    void loadToolchainBadge();
    if (windowFocused || treeView.visible || initialScanStarted) {
      void scanFleet({ background: true });
    } else {
      // Defer initial workspace.scan for background IDE windows until focused or shown.
      pendingInitialScan = true;
    }
  });
  sidecar.on('workspaceDiscovered', (repos: RepoSummary[]) => {
    if (fleet.allRepos.length === 0) {
      fleet.setRepos(repos, repos.length > 0);
      if (followActiveEditor && vscode.window.activeTextEditor) {
        syncFromEditor(vscode.window.activeTextEditor);
      } else if (!activeContext && repos.length > 0) {
        setActiveContext(
          { repoPath: repos[0].Path, worktreePath: repos[0].Path, repoName: repos[0].Name },
          false,
        );
      }
      updateStatusBar();
    }
  });
  sidecar.on('workspaceRepoUpdated', (repo: RepoSummary) => {
    fleet.updateRepo(repo);
    updateStatusBar();
  });
  sidecar.on('repoChanged', (repoPath: string, hostId?: string) => {
    workbench.broadcastRepoChanged(repoPath, hostId);
    const ownerPath = fleet.resolveOwningRepoPath(repoPath, hostId);
    refreshScheduler.scheduleWatcher(ownerPath, hostId);
  });
  sidecar.on('hostsChanged', (hosts: HostSnapshot[]) => {
    fleet.setHosts(hosts);
    if (fleet.isMultiHost && needsOnboarding) {
      needsOnboarding = false;
    }
    workbench.broadcastOnboardingState(
      needsOnboarding,
      configuredRoots,
      fleet.allRepoEntries().length > 0,
    );
    syncFleetViewChrome();
    updateStatusBar();
  });
  sidecar.on('peerServerChanged', (status: PeerHostStatus) => {
    peerServerStatus = status;
    updateRemoteStatusBar();
  });
  sidecar.on('batchProgress', (progress: BatchProgressNotification) => {
    workbench.broadcastBatchProgress(progress);
  });

  // Register custom editors and Git Flow command suite
  registerCustomEditors(context, workbench, fleet);
  registerGitFlowCommands(context, sidecar, {
    resolveTargetRepo,
    onOpenMergeEditor: openMergeEditor,
    onRepoMutated: async (repoPath, hostId) => {
      const ownerPath = fleet.resolveOwningRepoPath(repoPath, hostId);
      await refreshSingleRepo(ownerPath, hostId);
      workbench.broadcastRepoChanged(repoPath, hostId);
    },
  });

  // Core commands
  const runBatchOperation = async (
    method: 'workspace.batchFetch' | 'workspace.batchPullFF',
    title: string,
  ): Promise<void> => {
    const scope = fleet.isMultiHost ? fleet.currentHostScope : '';
    const scopedHost = scope ? fleet.getHost(scope) : undefined;
    const effectiveTitle = scopedHost ? `${title} (${scopedHost.meta.name || scope})` : title;

    await vscode.window.withProgress(
      {
        location: vscode.ProgressLocation.Notification,
        title: effectiveTitle,
        cancellable: true,
      },
      async (progress, token) => {
        let lastDone = 0;
        const onProgress = (evt: BatchProgressNotification): void => {
          const total = Math.max(1, evt.total);
          const delta = Math.max(0, evt.done - lastDone);
          lastDone = evt.done;
          progress.report({
            message: `${evt.done}/${evt.total} ${evt.repo}`,
            increment: (delta / total) * 100,
          });
        };
        sidecar.on('batchProgress', onProgress);
        const cancelSub = token.onCancellationRequested(() => {
          void sidecar.request('workspace.cancelBatch').catch(() => {});
        });
        try {
          const rawRes = await sidecar.request<BatchResult | { result?: BatchResult }>(
            method,
            scope ? { hostScope: scope } : {},
          );
          const res = unwrapField<BatchResult>(rawRes, 'result') ?? (rawRes as BatchResult);
          await scanFleet();
          const failedItems = (res?.Items ?? []).filter((item) => Boolean(item.Error));
          if (failedItems.length > 0) {
            const action = await vscode.window.showWarningMessage(
              `${effectiveTitle}: ${res.Succeeded} succeeded, ${failedItems.length} failed.`,
              'Inspect Failures',
            );
            if (action === 'Inspect Failures') {
              const picked = await vscode.window.showQuickPick(
                failedItems.map((item) => ({
                  label: item.RepoName || remoteBasename(item.RepoPath),
                  description: item.Error,
                  detail: item.RepoPath,
                  item,
                })),
                { title: `${effectiveTitle} — Failed Repositories` },
              );
              if (picked) {
                const resolved = resolveBatchFailureContext(picked.item, scope, (id) =>
                  fleet.getHost(id),
                );
                if ('message' in resolved) {
                  void vscode.window.showInformationMessage(resolved.message);
                } else {
                  setActiveContext(resolved.context);
                  workbench.openWorkbench(resolved.context);
                }
              }
            }
          } else {
            void vscode.window.showInformationMessage(
              `${effectiveTitle} complete (${res?.Succeeded ?? 0} succeeded, ${res?.Skipped ?? 0} skipped).`,
            );
          }
        } catch (err) {
          if (!token.isCancellationRequested) {
            void vscode.window.showErrorMessage(
              `${effectiveTitle} failed: ${err instanceof Error ? err.message : String(err)}`,
            );
          }
        } finally {
          sidecar.off('batchProgress', onProgress);
          cancelSub.dispose();
        }
      },
    );
  };

  context.subscriptions.push(
    vscode.commands.registerCommand(
      'grove.openWorkbench',
      (arg?: ActiveRepoContext | FleetTreeNode) => {
        ensureInitialScan();
        const ctx = extractContextArg(arg) ?? activeContext;
        if (ctx) {
          setActiveContext(ctx, false);
        }
        workbench.openWorkbench(ctx);
      },
    ),
    vscode.commands.registerCommand('grove.refreshFleet', () => scanFleet()),
    vscode.commands.registerCommand('grove.selectHostScope', async () => {
      if (!fleet.isMultiHost) {
        return;
      }
      const totalRepos = fleet.allHosts.reduce(
        (sum, h) => sum + (h.isLocal && h.repos.length === 0 ? fleet.allRepos.length : h.repos.length),
        0,
      );
      const choices: Array<vscode.QuickPickItem & { hostId: string }> = [
        {
          label: `${fleet.currentHostScope === '' ? '$(check) ' : ''}All Hosts`,
          description: `${totalRepos} repos · ${fleet.allHosts.length} hosts`,
          hostId: '',
        },
        ...fleet.allHosts.map((h) => {
          const count = h.isLocal && h.repos.length === 0 ? fleet.allRepos.length : h.repos.length;
          return {
            label: `${fleet.currentHostScope === h.meta.id ? '$(check) ' : ''}${h.meta.name || h.meta.id}`,
            description: `${h.status} · ${count} repos`,
            detail: h.meta.address || h.config?.sshTarget || h.meta.os,
            hostId: h.meta.id,
          };
        }),
      ];
      const picked = await vscode.window.showQuickPick(choices, {
        title: 'Switch Host Scope',
        placeHolder: 'Filter sidebar and batch actions to a host…',
      });
      if (picked) {
        fleet.setHostScope(picked.hostId);
        syncFleetViewChrome();
      }
    }),
    vscode.commands.registerCommand('grove.toggleRepoSort', async () => {
      const next: RepoSortMode = fleet.currentRepoSort === 'active' ? 'group' : 'active';
      try {
        await sidecar.request('workspace.setRepoSort', { mode: next });
        fleet.setRepoSort(next);
        syncFleetViewChrome();
        vscode.window.setStatusBarMessage(
          next === 'active' ? 'Grove: Sorted by activity' : 'Grove: Sorted by group',
          2500,
        );
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Failed to change sort mode: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.togglePinRepo', async (node?: FleetTreeNode) => {
      const repoPath =
        node?.kind === 'repo'
          ? node.repo.Path
          : node?.kind === 'worktree'
            ? node.repo.Path
            : activeContext?.repoPath;
      const hostId = extractHostIdArg(node) ?? activeContext?.hostId;
      if (!repoPath) {
        return;
      }
      try {
        const res = await sidecar.request<{
          pinned?: boolean;
          pinnedRepos?: string[];
          hosts?: HostSnapshot[];
        }>('workspace.togglePinRepo', {
          ...(isRemoteHostId(hostId) ? { hostId } : {}),
          repoPath,
        });
        if (Array.isArray(res?.hosts) && res.hosts.length > 0) {
          fleet.setHosts(res.hosts);
        } else if (Array.isArray(res?.pinnedRepos)) {
          fleet.setPinnedRepos(res.pinnedRepos, hostId);
        }
        syncFleetViewChrome();
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Pin repository failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.hideRepo', async (node?: FleetTreeNode) => {
      if (!node || node.kind !== 'repo') {
        return;
      }
      const hostId = normalizeHostId(node.hostId);
      try {
        const res = await sidecar.request<{
          hiddenEntries?: HiddenEntry[];
          hosts?: HostSnapshot[];
        }>('workspace.hideRepo', {
          ...(isRemoteHostId(hostId) ? { hostId } : {}),
          repoPath: node.repo.Path,
        });
        if (Array.isArray(res?.hosts) && res.hosts.length > 0) {
          fleet.setHosts(res.hosts);
        }
        if (Array.isArray(res?.hiddenEntries)) {
          fleet.setHiddenEntries(res.hiddenEntries);
        }
        if (!isRemoteHostId(hostId)) {
          await scanFleet();
        }
        syncFleetViewChrome();
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Hide repository failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.hideDir', async (node?: FleetTreeNode) => {
      if (!node || node.kind !== 'group') {
        return;
      }
      const hostId = normalizeHostId(node.hostId);
      try {
        const res = await sidecar.request<{
          hiddenEntries?: HiddenEntry[];
          hosts?: HostSnapshot[];
        }>('workspace.hideDir', {
          ...(isRemoteHostId(hostId) ? { hostId } : {}),
          dirOrGroup: node.name,
        });
        if (Array.isArray(res?.hosts) && res.hosts.length > 0) {
          fleet.setHosts(res.hosts);
        }
        if (Array.isArray(res?.hiddenEntries)) {
          fleet.setHiddenEntries(res.hiddenEntries);
        }
        if (!isRemoteHostId(hostId)) {
          await scanFleet();
        }
        syncFleetViewChrome();
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Hide group failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.unhideEntry', async (node?: FleetTreeNode) => {
      let entry: HiddenEntry | undefined = node?.kind === 'hiddenEntry' ? node.entry : undefined;
      if (!entry) {
        const entries = fleet.scopedHiddenEntries();
        if (entries.length === 0) {
          return;
        }
        const picked = await vscode.window.showQuickPick(
          entries.map((e) => ({
            label: e.label || e.value,
            description: `${e.isDir ? 'group/dir' : 'repo'} · ${e.hostId}`,
            detail: e.value,
            entry: e,
          })),
          { title: 'Unhide Repository or Group' },
        );
        entry = picked?.entry;
      }
      if (!entry) {
        return;
      }
      try {
        const res = await sidecar.request<{
          hiddenEntries?: HiddenEntry[];
          hosts?: HostSnapshot[];
        }>('workspace.unhideEntry', {
          hostId: entry.hostId,
          value: entry.value,
          isDir: entry.isDir,
        });
        if (Array.isArray(res?.hosts) && res.hosts.length > 0) {
          fleet.setHosts(res.hosts);
        }
        if (Array.isArray(res?.hiddenEntries)) {
          fleet.setHiddenEntries(res.hiddenEntries);
        }
        if (!isRemoteHostId(entry.hostId)) {
          await scanFleet();
        } else {
          await loadRemoteState();
        }
        syncFleetViewChrome();
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Unhide failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.filterFleet', async () => {
      const choices: Array<vscode.QuickPickItem & { filter: FleetFilter }> = [
        { label: 'All Repositories', description: 'Show full fleet', filter: 'all' },
        { label: 'Dirty', description: 'Uncommitted changes in repo or worktree', filter: 'dirty' },
        { label: 'Worktrees (WT)', description: 'Repositories with linked worktrees', filter: 'worktree' },
        { label: 'Health Warnings', description: 'Repositories with health warnings or errors', filter: 'health' },
      ];
      const picked = await vscode.window.showQuickPick(choices, {
        title: `Filter Grove Fleet (current: ${fleet.currentFilter})`,
      });
      if (picked) {
        fleet.setFilter(picked.filter);
        syncFleetViewChrome();
      }
    }),
    vscode.commands.registerCommand('grove.toggleFollowEditor', () => {
      followActiveEditor = !followActiveEditor;
      updateStatusBar();
      vscode.window.setStatusBarMessage(
        followActiveEditor
          ? 'Grove: Following active editor'
          : 'Grove: Pinned to current repository',
        2500,
      );
      if (followActiveEditor && vscode.window.activeTextEditor) {
        syncFromEditor(vscode.window.activeTextEditor);
      }
    }),
    vscode.commands.registerCommand('grove.batchFetch', () =>
      runBatchOperation('workspace.batchFetch', 'Grove: Fetch All'),
    ),
    vscode.commands.registerCommand('grove.batchPullFF', () =>
      runBatchOperation('workspace.batchPullFF', 'Grove: Pull All Fast-Forward'),
    ),
    vscode.commands.registerCommand('grove.openQuickPick', (kind?: QuickPickKind) =>
      openQuickPick(kind),
    ),
    vscode.commands.registerCommand('grove.openSettings', () =>
      workbench.openSettingsPanel({ tab: 'hosts', mode: 'settings' }),
    ),
    vscode.commands.registerCommand('grove.openSetup', () => workbench.openSetupPanel()),
    vscode.commands.registerCommand('grove.chooseWorkspaceFolders', async () => {
      const picked = await vscode.window.showOpenDialog({
        canSelectFiles: false,
        canSelectFolders: true,
        canSelectMany: true,
        openLabel: 'Add Workspace Folders',
        title: 'Choose Grove Workspace Folders',
      });
      if (!picked || picked.length === 0) {
        return;
      }
      try {
        await sidecar.request('workspace.setRoots', { add: picked.map((u) => u.fsPath) });
        await scanFleet();
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Failed to add workspace folders: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.openGitAuth', () => workbench.openAuthPanel()),
    vscode.commands.registerCommand('grove.openRemoteSettings', () => workbench.openRemotePanel()),
    vscode.commands.registerCommand('grove.addRemoteComputer', () => workbench.openRemotePanel(true)),
    vscode.commands.registerCommand('grove.refreshHost', async (node?: FleetTreeNode) => {
      const hostId = extractHostIdArg(node);
      if (!hostId) {
        return;
      }
      try {
        await sidecar.request('remote.refreshHost', { hostId });
        await loadRemoteState();
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Refresh host failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.fetchHost', async (node?: FleetTreeNode) => {
      const hostId = extractHostIdArg(node);
      if (!hostId) {
        return;
      }
      const hostName = fleet.getHost(hostId)?.meta.name || hostId;
      try {
        const res = await sidecar.request<{ result?: BatchResult }>('remote.fetchHost', { hostId });
        await loadRemoteState();
        const batch = res?.result;
        void vscode.window.showInformationMessage(
          `Fetch ${hostName}: ${batch?.Succeeded ?? 0} succeeded, ${batch?.Failed ?? 0} failed.`,
        );
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Fetch host failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.reconnectHost', async (node?: FleetTreeNode) => {
      const hostId = extractHostIdArg(node);
      if (!hostId || !isRemoteHostId(hostId)) {
        return;
      }
      try {
        await sidecar.request('remote.reconnectHost', { hostId });
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Reconnect host failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.disconnectHost', async (node?: FleetTreeNode) => {
      const hostId = extractHostIdArg(node);
      if (!hostId || !isRemoteHostId(hostId)) {
        return;
      }
      try {
        await sidecar.request('remote.disconnectHost', { hostId });
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Disconnect host failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.upgradeHost', async (node?: FleetTreeNode) => {
      const hostId = extractHostIdArg(node);
      if (!hostId || !isRemoteHostId(hostId)) {
        return;
      }
      try {
        await sidecar.request('remote.upgradeHost', { hostId });
        void vscode.window.showInformationMessage(`Upgraded remote Grove on ${fleet.getHost(hostId)?.meta.name || hostId}.`);
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Upgrade remote Grove failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.removeHost', async (node?: FleetTreeNode) => {
      const hostId = extractHostIdArg(node);
      if (!hostId || !isRemoteHostId(hostId)) {
        return;
      }
      const hostName = fleet.getHost(hostId)?.meta.name || hostId;
      const picked = await vscode.window.showWarningMessage(
        `Remove remote computer "${hostName}"?`,
        { modal: true, detail: 'This disconnects the host and removes it from config.toml.' },
        'Remove Host',
      );
      if (picked !== 'Remove Host') {
        return;
      }
      try {
        await sidecar.request('remote.removeHost', { hostId });
        await loadRemoteState();
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Remove host failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.copyRemotePath', async (node?: FleetTreeNode) => {
      const targetPath =
        node?.kind === 'worktree'
          ? node.worktree.Path
          : node?.kind === 'repo'
            ? node.repo.Path
            : activeContext?.worktreePath;
      if (!targetPath) {
        return;
      }
      await vscode.env.clipboard.writeText(targetPath);
      vscode.window.setStatusBarMessage(`Copied remote path: ${targetPath}`, 2500);
    }),
    vscode.commands.registerCommand('grove.restartSidecar', async () => {
      try {
        await sidecar.restart();
        void vscode.window.showInformationMessage('Grove sidecar restarted.');
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Failed to restart Grove sidecar: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.addCurrentWorkspaceRoot', async () => {
      const folders = getWorkspaceFolderPaths();
      if (folders.length === 0) {
        const picked = await vscode.window.showWarningMessage(
          'No workspace folder is currently open in VS Code.',
          'Choose Folders…',
          'Open Grove Setup',
        );
        if (picked === 'Choose Folders…') {
          await vscode.commands.executeCommand('grove.chooseWorkspaceFolders');
        } else if (picked === 'Open Grove Setup') {
          workbench.openSetupPanel();
        }
        return;
      }
      try {
        await sidecar.request('workspace.setRoots', { add: folders });
        await scanFleet();
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Failed to add workspace root: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.openConfig', async () => {
      const configPath = path.join(os.homedir(), '.config', 'grove', 'config.toml');
      const uri = vscode.Uri.file(configPath);
      try {
        const doc = await vscode.workspace.openTextDocument(uri);
        await vscode.window.showTextDocument(doc);
      } catch {
        const picked = await vscode.window.showInformationMessage(
          `Config file not found at ${configPath}. Configure a workspace folder or remote computer to create it.`,
          'Open Grove Setup',
        );
        if (picked === 'Open Grove Setup') {
          workbench.openSetupPanel();
        }
      }
    }),
    vscode.commands.registerCommand('grove.rateExtension', async () => {
      await vscode.env.openExternal(
        vscode.Uri.parse('https://marketplace.visualstudio.com/items?itemName=sunneeyang.grove-git&ssr=false#review-details'),
      );
    }),
    vscode.commands.registerCommand('grove.starOnGitHub', async () => {
      await vscode.env.openExternal(vscode.Uri.parse('https://github.com/SunneeYang/grove'));
    }),
    vscode.commands.registerCommand('grove.openWorktreeNewWindow', async (node?: FleetTreeNode) => {
      const hostId = extractHostIdArg(node) ?? activeContext?.hostId;
      const targetPath =
        node?.kind === 'worktree'
          ? node.worktree.Path
          : node?.kind === 'repo'
            ? node.repo.Path
            : activeContext?.worktreePath;
      if (!targetPath) {
        return;
      }
      if (isRemoteHostId(hostId)) {
        await vscode.env.clipboard.writeText(targetPath);
        vscode.window.setStatusBarMessage(`Copied remote path: ${targetPath}`, 2500);
        return;
      }
      await vscode.commands.executeCommand('vscode.openFolder', vscode.Uri.file(targetPath), {
        forceNewWindow: true,
      });
    }),
    vscode.commands.registerCommand('grove.createWorktree', async (node?: FleetTreeNode) => {
      const hostId = extractHostIdArg(node) ?? activeContext?.hostId;
      const repoPath =
        node?.kind === 'repo'
          ? node.repo.Path
          : node?.kind === 'worktree'
            ? node.repo.Path
            : activeContext?.repoPath;
      if (!repoPath) {
        return;
      }
      const branch = await vscode.window.showInputBox({
        title: `Create Worktree (${remoteBasename(repoPath)})`,
        prompt: 'Branch name for the new worktree',
        placeHolder: 'feature/my-worktree',
        validateInput: (v) => (v.trim() ? undefined : 'Branch name is required'),
        ignoreFocusOut: true,
      });
      if (!branch) {
        return;
      }
      try {
        await sidecar.request('worktree.create', {
          ...(isRemoteHostId(hostId) ? { hostId } : {}),
          repoPath,
          branch: branch.trim(),
        });
        await refreshSingleRepo(repoPath, hostId);
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Create worktree failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.safeRemoveWorktree', async (node?: FleetTreeNode) => {
      if (!node || node.kind !== 'worktree') {
        return;
      }
      if (node.worktree.IsMain) {
        void vscode.window.showErrorMessage('Removing the main worktree is forbidden.');
        return;
      }
      let force = false;
      if (node.worktree.IsDirty) {
        const picked = await vscode.window.showWarningMessage(
          `Worktree "${node.worktree.Branch || remoteBasename(node.worktree.Path)}" has uncommitted changes.`,
          {
            modal: true,
            detail: `Removing ${node.worktree.Path} will permanently discard uncommitted changes.`,
          },
          'Force Remove Worktree',
        );
        if (picked !== 'Force Remove Worktree') {
          return;
        }
        force = true;
      } else {
        const picked = await vscode.window.showWarningMessage(
          `Remove worktree "${node.worktree.Branch || remoteBasename(node.worktree.Path)}"?`,
          { modal: true, detail: node.worktree.Path },
          'Remove Worktree',
        );
        if (picked !== 'Remove Worktree') {
          return;
        }
      }
      try {
        await sidecar.request('worktree.safeRemove', {
          ...(isRemoteHostId(node.hostId) ? { hostId: node.hostId } : {}),
          repoPath: node.repo.Path,
          worktreePath: node.worktree.Path,
          force,
        });
        await refreshSingleRepo(node.repo.Path, node.hostId);
      } catch (err) {
        void vscode.window.showErrorMessage(
          `Remove worktree failed: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }),
    vscode.commands.registerCommand(
      'grove.openMergeEditor',
      async (repoPath?: string, filePath?: string) => {
        const targetRepo = repoPath ?? activeContext?.worktreePath;
        if (!targetRepo) {
          return;
        }
        await openMergeEditor(targetRepo, filePath, activeContext?.hostId);
      },
    ),
  );

  // Boot sidecar asynchronously so activation never blocks VS Code startup.
  updateStatusBar();
  void sidecar.start().catch((err) => {
    output.appendLine(`Initial sidecar start failed: ${String(err)}`);
    updateStatusBar();
  });
}

export function deactivate(): void {
  activeSidecar?.dispose();
  activeSidecar = undefined;
}

export async function handleAskPassPrompt(
  params: AskPassPromptParams,
): Promise<AskPassResponse> {
  const isRemote = Boolean(params.hostId && params.hostId !== LOCAL_HOST_ID);
  const hostTag = isRemote
    ? `[${params.hostName || params.hostId}${params.hostAction ? ` · ${params.hostAction}` : ''}] `
    : '';
  const basePrompt = params.prompt || 'Enter password, token, or passphrase';
  const prompt = isRemote
    ? `${hostTag}${basePrompt} (Sent encrypted to remote host only — never stored locally.)`
    : basePrompt;
  const value = await vscode.window.showInputBox({
    title: `${hostTag}${params.title || 'Grove Git Credentials'}`,
    prompt,
    password: params.secret !== false,
    ignoreFocusOut: true,
  });
  if (value === undefined) {
    return { value: '', cancelled: true };
  }
  return { value, cancelled: false };
}

export async function handleSSHConsentPrompt(
  params: SSHConsentPromptParams,
): Promise<SSHConsentPromptResponse> {
  const hostLabel = params.hostName || params.sshTarget || params.hostId;

  if (params.kind === 'upload') {
    const dest = params.destination || `~/.grove/bin/grove-v${params.newVersion || ''}`;
    const detailLines = [
      `Target: ${params.sshTarget} (Linux/${params.arch || 'amd64'})`,
      `Version: ${params.oldVersion ? `v${params.oldVersion} → ` : ''}v${params.newVersion || 'latest'}`,
      `Source: ${params.source || 'GitHub Release (SHA-256 verified)'}`,
      `Destination: ${dest}`,
    ];
    const picked = await vscode.window.showWarningMessage(
      `Upload Grove to ${hostLabel}?`,
      { modal: true, detail: detailLines.join('\n') },
      'Upload & Start Service',
      'Copy Manual Command',
    );
    if (picked === 'Upload & Start Service') {
      return { allowed: true };
    }
    if (picked === 'Copy Manual Command' && params.manualCommand) {
      await vscode.env.clipboard.writeText(params.manualCommand);
      vscode.window.setStatusBarMessage('Copied manual Linux install command', 3000);
    }
    return { allowed: false };
  }

  if (params.kind === 'start') {
    const lifecycle =
      params.lifecycle ||
      (params.useDaemonBridge
        ? `Bridge to running daemon socket (${params.socketPath || '~/.grove/run/grove.sock'})`
        : 'Runs over SSH stdio and exits automatically when disconnected');
    const detailLines = [
      `Target: ${params.sshTarget}${params.version ? ` (v${params.version})` : ''}`,
      `Command: ${params.command || 'grove remote-serve --stdio'}`,
      `Lifecycle: ${lifecycle}`,
    ];
    const picked = await vscode.window.showInformationMessage(
      `Start Grove remote service on ${hostLabel}?`,
      { modal: true, detail: detailLines.join('\n') },
      'Allow Once',
      'Allow & Remember for Host',
    );
    if (picked === 'Allow Once') {
      return { allowed: true, remember: false };
    }
    if (picked === 'Allow & Remember for Host') {
      return { allowed: true, remember: true };
    }
    return { allowed: false, remember: false };
  }

  if (params.kind === 'upgrade') {
    const oldVer = params.oldVersion || 'unknown';
    const newVer = params.newVersion || 'latest';
    const managedLabel = params.daemonManaged
      ? `${params.daemonManaged}-managed daemon`
      : params.daemonRunning
        ? 'running daemon'
        : 'disk binary';
    const primaryLabel = params.bypassSystemdDaemon
      ? 'Upload & Bypass systemd'
      : 'Upload & Restart Service';
    const continueLabel = `Continue with v${oldVer}`;
    const detailLines = [
      `Target: ${params.sshTarget} (Linux/${params.arch || 'amd64'})`,
      `Upgrade: v${oldVer} (${managedLabel}) → v${newVer}`,
      `Source: ${params.source || 'GitHub Release (SHA-256 verified)'}`,
      `Destination: ${params.destination || `~/.grove/bin/grove-v${newVer}`}`,
    ];
    if (params.bypassSystemdDaemon) {
      detailLines.push(
        'Daemon is managed by systemd; bypassing will start a dedicated serve --stdio session with the new binary.',
      );
    }
    const picked = await vscode.window.showWarningMessage(
      `Upgrade Grove on ${hostLabel} (v${oldVer} → v${newVer})?`,
      { modal: true, detail: detailLines.join('\n') },
      primaryLabel,
      continueLabel,
    );
    if (picked === primaryLabel) {
      return {
        decision: params.bypassSystemdDaemon ? 'bypass_systemd' : 'upgrade_restart',
      };
    }
    if (picked === continueLabel) {
      return { decision: 'continue_old' };
    }
    return { decision: 'cancel' };
  }

  return { allowed: false, decision: 'cancel' };
}

function unwrapField<T extends object>(value: unknown, key: string): T | undefined {
  if (!value || typeof value !== 'object') {
    return undefined;
  }
  const rec = value as Record<string, unknown>;
  const nested = rec[key];
  if (nested && typeof nested === 'object') {
    return nested as T;
  }
  return value as T;
}

function extractHostIdArg(arg: FleetTreeNode | undefined): string | undefined {
  if (!arg) {
    return undefined;
  }
  if (arg.kind === 'host' || arg.kind === 'hostStatus') {
    return arg.host.meta.id;
  }
  if (arg.kind === 'group' || arg.kind === 'repo' || arg.kind === 'worktree') {
    return arg.hostId;
  }
  return undefined;
}

function extractContextArg(
  arg: ActiveRepoContext | FleetTreeNode | undefined,
): ActiveRepoContext | undefined {
  if (!arg) {
    return undefined;
  }
  if ('kind' in arg) {
    if (arg.kind === 'repo') {
      return buildActiveRepoContext(
        arg.repo,
        arg.repo.Path,
        isRemoteHostId(arg.hostId) ? arg.host : undefined,
      );
    }
    if (arg.kind === 'worktree') {
      return buildActiveRepoContext(
        arg.repo,
        arg.worktree.Path,
        isRemoteHostId(arg.hostId) ? arg.host : undefined,
      );
    }
    return undefined;
  }
  return arg;
}
