import * as os from 'node:os';
import * as path from 'node:path';
import * as vscode from 'vscode';
import type {
  ActiveRepoContext,
  AskPassPromptParams,
  AskPassResponse,
  BatchResult,
  BranchInfo,
  FleetFilter,
  GroveConfig,
  QuickPickKind,
  RepoOperationKind,
  RepoSnapshot,
  RepoSummary,
  ToolchainInfo,
  WorktreeInfo,
} from '../shared/protocol.js';
import { GROVE_GIT_SCHEME, GroveContentProvider } from './contentProvider.js';
import { registerCustomEditors } from './customEditors.js';
import {
  findOwningRepoForPath,
  FleetTreeProvider,
  linkedWorktrees,
  type FleetTreeNode,
} from './fleetTree.js';
import { registerGitFlowCommands } from './gitFlowCommands.js';
import {
  GroveSidecar,
  resolveGroveBinary,
  type BatchProgressNotification,
  type SidecarState,
} from './sidecar.js';
import { WorkbenchManager } from './workbenchPanel.js';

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

  const statusBar = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 90);
  statusBar.command = 'grove.openQuickPick';
  statusBar.tooltip = 'Grove — Click to switch repo, branch, worktree, or run command (Cmd/Ctrl+K G)';
  statusBar.show();
  context.subscriptions.push(statusBar);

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
    const repo = activeContext ? fleet.getRepoByPath(activeContext.repoPath) : fleet.allRepos[0];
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
    statusBar.text = `$(git-branch) ${repo.Name} (${branchName}) ↓${repo.Behind} ↑${repo.Ahead} · ${followTag} · ${toolchainLabel}`;
  };

  const setActiveContext = (ctx: ActiveRepoContext, syncWorkbench = true): void => {
    const sameContext =
      activeContext?.repoPath === ctx.repoPath &&
      activeContext?.worktreePath === ctx.worktreePath;
    activeContext = ctx;
    fleet.setActiveWorktree(ctx.worktreePath);
    updateStatusBar();
    if (syncWorkbench && !sameContext) {
      workbench.syncContext(ctx);
    }
    if (treeView.visible && !sameContext) {
      const node = fleet.findNodeForWorktree(ctx.worktreePath);
      if (node) {
        void treeView.reveal(node, { select: true, focus: false, expand: false }).then(
          () => {},
          () => {},
        );
      }
    }
  };

  const resolveTargetRepo = async (): Promise<ActiveRepoContext | undefined> => {
    if (activeContext) {
      return activeContext;
    }
    const repos = fleet.allRepos;
    if (repos.length === 1) {
      return { repoPath: repos[0].Path, worktreePath: repos[0].Path, repoName: repos[0].Name };
    }
    if (repos.length > 1) {
      const picked = await vscode.window.showQuickPick(
        repos.map((r) => ({
          label: r.Name,
          description: r.Branch,
          detail: r.Path,
          repo: r,
        })),
        { placeHolder: 'Select a Grove repository' },
      );
      if (picked) {
        const ctx: ActiveRepoContext = {
          repoPath: picked.repo.Path,
          worktreePath: picked.repo.Path,
          repoName: picked.repo.Name,
        };
        setActiveContext(ctx);
        return ctx;
      }
      return undefined;
    }
    void vscode.window.showInformationMessage('No Grove repositories scanned yet.');
    return undefined;
  };

  const openMergeEditor = async (repoPath: string, filePath?: string): Promise<void> => {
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

  const refreshSingleRepo = async (repoPath: string): Promise<void> => {
    try {
      const res = await sidecar.request<RepoSummary | { repo?: RepoSummary }>(
        'workspace.refreshRepo',
        { repoPath },
      );
      const updated = res && 'repo' in res && res.repo ? res.repo : (res as RepoSummary);
      if (updated?.Path) {
        fleet.updateRepo(updated);
      }
      updateStatusBar();
    } catch (err) {
      output.appendLine(`refreshRepo(${repoPath}) failed: ${String(err)}`);
    }
  };

  const scanFleet = async (): Promise<void> => {
    try {
      const [cfgRes, scanRes] = await Promise.all([
        sidecar
          .request<GroveConfig | { config?: GroveConfig }>('config.get')
          .catch(() => undefined),
        sidecar.request<RepoSummary[] | { repos?: RepoSummary[] }>('workspace.scan'),
      ]);
      const cfg = unwrapField<GroveConfig>(cfgRes, 'config');
      const repos = Array.isArray(scanRes) ? scanRes : (scanRes?.repos ?? []);
      const hasRoots = (cfg?.Roots?.length ?? 0) > 0 || repos.length > 0;
      fleet.setRepos(repos, hasRoots, cfg?.Groups?.Order);

      if (repos.length > 0) {
        void sidecar
          .request<
            | Record<string, RepoOperationKind | { Kind?: RepoOperationKind; InProgress?: boolean }>
            | {
                operations?: Record<
                  string,
                  RepoOperationKind | { Kind?: RepoOperationKind; InProgress?: boolean }
                >;
              }
          >('repo.scanOperations', { paths: repos.map((r) => r.Path) })
          .then((opsRes) => {
            const rawOps = unwrapField<
              Record<string, RepoOperationKind | { Kind?: RepoOperationKind; InProgress?: boolean }>
            >(opsRes, 'operations');
            if (rawOps) {
              const normalized: Record<string, RepoOperationKind> = {};
              for (const [p, v] of Object.entries(rawOps)) {
                if (typeof v === 'string') {
                  normalized[p] = v;
                } else if (v && v.InProgress && v.Kind) {
                  normalized[p] = v.Kind;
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
      updateStatusBar();
    } catch (err) {
      output.appendLine(`workspace.scan failed: ${String(err)}`);
      updateStatusBar();
    }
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
    const repos = fleet.allRepos;
    if (repos.length === 0) {
      void vscode.window.showInformationMessage('No Grove repositories available.');
      return;
    }
    const picked = await vscode.window.showQuickPick(
      repos.map((r) => ({
        label: r.Name,
        description: `${r.Branch || 'HEAD'} · ↓${r.Behind} ↑${r.Ahead}`,
        detail: r.Path,
        repo: r,
      })),
      { title: 'Switch Grove Repository', placeHolder: 'Filter repositories…' },
    );
    if (picked) {
      const ctx: ActiveRepoContext = {
        repoPath: picked.repo.Path,
        worktreePath: picked.repo.Path,
        repoName: picked.repo.Name,
      };
      setActiveContext(ctx);
      workbench.openWorkbench(ctx);
    }
  };

  const pickBranch = async (): Promise<void> => {
    const target = await resolveTargetRepo();
    if (!target) {
      return;
    }
    try {
      const snap = await sidecar.request<RepoSnapshot>('repo.loadSnapshot', {
        repoPath: target.worktreePath,
      });
      const branches: BranchInfo[] = snap.Branches ?? [];
      const picked = await vscode.window.showQuickPick(
        branches.map((b) => ({
          label: `${b.IsCurrent ? '$(check) ' : ''}${b.Name}`,
          description: b.IsRemote ? 'remote' : b.Upstream || 'local',
          detail: b.LastCommit,
          branch: b,
        })),
        { title: `Switch Branch (${target.repoName})`, placeHolder: 'Select branch to checkout…' },
      );
      if (!picked || picked.branch.IsCurrent) {
        return;
      }
      try {
        await sidecar.request('branch.checkout', {
          repoPath: target.worktreePath,
          target: picked.branch.Name,
        });
        await refreshSingleRepo(target.repoPath);
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        if (/working tree|dirty|local changes|overwrite/i.test(msg)) {
          const action = await vscode.window.showWarningMessage(
            `Cannot switch to ${picked.branch.Name}: working tree has local changes.`,
            { modal: true },
            'Stash & Switch',
          );
          if (action === 'Stash & Switch') {
            await sidecar.request('branch.stashAndSwitch', {
              repoPath: target.worktreePath,
              target: picked.branch.Name,
            });
            await refreshSingleRepo(target.repoPath);
          }
          return;
        }
        void vscode.window.showErrorMessage(`Checkout failed: ${msg}`);
      }
    } catch (err) {
      void vscode.window.showErrorMessage(
        `Failed to load branches: ${err instanceof Error ? err.message : String(err)}`,
      );
    }
  };

  const pickWorktree = async (): Promise<void> => {
    const items: Array<vscode.QuickPickItem & { repo: RepoSummary; wt: WorktreeInfo }> = [];
    for (const repo of fleet.allRepos) {
      for (const wt of linkedWorktrees(repo)) {
        items.push({
          label: `${repo.Name} / ${wt.Branch || `@${wt.HeadSHA.slice(0, 7)}`}`,
          description: [wt.IsDirty ? 'dirty' : 'clean', wt.IsMerged ? 'merged' : '']
            .filter(Boolean)
            .join(' · '),
          detail: wt.Path,
          repo,
          wt,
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
    const ctx: ActiveRepoContext = {
      repoPath: picked.repo.Path,
      worktreePath: picked.wt.Path,
      repoName: picked.repo.Name,
    };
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
    const picked = await vscode.window.showQuickPick(
      [
        { label: '$(layout) Open Grove Workbench', command: 'grove.openWorkbench' },
        { label: '$(cloud-download) Fetch All Repositories', command: 'grove.batchFetch' },
        { label: '$(repo-pull) Pull All Fast-Forward', command: 'grove.batchPullFF' },
        { label: '$(key) Git & Auth Settings', command: 'grove.openGitAuth' },
        { label: '$(refresh) Refresh Workspaces', command: 'grove.refreshFleet' },
        { label: '$(debug-restart) Restart Grove Sidecar', command: 'grove.restartSidecar' },
      ],
      { title: 'Grove Commands' },
    );
    if (picked) {
      await vscode.commands.executeCommand(picked.command);
    }
  };

  const workbench = new WorkbenchManager(context.extensionUri, sidecar, {
    onOpenQuickPick: openQuickPick,
    onOpenMergeEditor: openMergeEditor,
    getActiveContext: () => activeContext,
    onRepoMutated: async (repoPath) => {
      if (!repoPath) {
        await scanFleet();
        workbench.broadcastRepoChanged('');
        return;
      }
      const ownerPath = findOwningRepoForPath([...fleet.allRepos], repoPath)?.repoPath ?? repoPath;
      await refreshSingleRepo(ownerPath);
      workbench.notifyRepoChanged(repoPath);
    },
  });
  context.subscriptions.push(workbench);

  const syncFromEditor = (editor: vscode.TextEditor | undefined): void => {
    if (!followActiveEditor || !editor || editor.document.uri.scheme !== 'file') {
      return;
    }
    const owner = findOwningRepoForPath([...fleet.allRepos], editor.document.uri.fsPath);
    if (
      owner &&
      (owner.repoPath !== activeContext?.repoPath ||
        owner.worktreePath !== activeContext?.worktreePath)
    ) {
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
    void scanFleet();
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
  sidecar.on('repoChanged', (repoPath: string) => {
    workbench.broadcastRepoChanged(repoPath);
    void refreshSingleRepo(repoPath);
  });
  sidecar.on('batchProgress', (progress: BatchProgressNotification) => {
    workbench.broadcastBatchProgress(progress);
  });

  // Register custom editors and Git Flow command suite
  registerCustomEditors(context, workbench, fleet);
  registerGitFlowCommands(context, sidecar, {
    resolveTargetRepo,
    onOpenMergeEditor: openMergeEditor,
    onRepoMutated: async (repoPath) => {
      await refreshSingleRepo(repoPath);
      workbench.broadcastRepoChanged(repoPath);
    },
  });

  // Core commands
  const runBatchOperation = async (
    method: 'workspace.batchFetch' | 'workspace.batchPullFF',
    title: string,
  ): Promise<void> => {
    await vscode.window.withProgress(
      {
        location: vscode.ProgressLocation.Notification,
        title,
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
          const res = await sidecar.request<BatchResult>(method, {});
          await scanFleet();
          const failedItems = (res?.Items ?? []).filter((item) => Boolean(item.Error));
          if (failedItems.length > 0) {
            const action = await vscode.window.showWarningMessage(
              `${title}: ${res.Succeeded} succeeded, ${failedItems.length} failed.`,
              'Inspect Failures',
            );
            if (action === 'Inspect Failures') {
              const picked = await vscode.window.showQuickPick(
                failedItems.map((item) => ({
                  label: item.RepoName || path.basename(item.RepoPath),
                  description: item.Error,
                  detail: item.RepoPath,
                  item,
                })),
                { title: `${title} — Failed Repositories` },
              );
              if (picked) {
                const ctx: ActiveRepoContext = {
                  repoPath: picked.item.RepoPath,
                  worktreePath: picked.item.RepoPath,
                  repoName: picked.item.RepoName || path.basename(picked.item.RepoPath),
                };
                setActiveContext(ctx);
                workbench.openWorkbench(ctx);
              }
            }
          } else {
            void vscode.window.showInformationMessage(
              `${title} complete (${res?.Succeeded ?? 0} succeeded, ${res?.Skipped ?? 0} skipped).`,
            );
          }
        } catch (err) {
          if (!token.isCancellationRequested) {
            void vscode.window.showErrorMessage(
              `${title} failed: ${err instanceof Error ? err.message : String(err)}`,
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
        const ctx = extractContextArg(arg) ?? activeContext;
        if (ctx) {
          setActiveContext(ctx, false);
        }
        workbench.openWorkbench(ctx);
      },
    ),
    vscode.commands.registerCommand('grove.refreshFleet', () => scanFleet()),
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
    vscode.commands.registerCommand('grove.openGitAuth', () => workbench.openAuthPanel()),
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
      const folder = vscode.workspace.workspaceFolders?.[0];
      if (!folder) {
        void vscode.window.showWarningMessage('No workspace folder is currently open in VS Code.');
        return;
      }
      try {
        const res = await sidecar.request<GroveConfig | { config?: GroveConfig }>('config.get');
        const cfg: GroveConfig = { ...(unwrapField<GroveConfig>(res, 'config') ?? {}) };
        const roots = Array.isArray(cfg.Roots) ? [...cfg.Roots] : [];
        if (!roots.includes(folder.uri.fsPath)) {
          roots.push(folder.uri.fsPath);
        }
        cfg.Roots = roots;
        await sidecar.request('config.save', { config: cfg });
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
        void vscode.window.showInformationMessage(
          `Config file not found at ${configPath}. Add a workspace folder first to initialize it.`,
        );
      }
    }),
    vscode.commands.registerCommand('grove.openWorktreeNewWindow', async (node?: FleetTreeNode) => {
      const targetPath =
        node?.kind === 'worktree'
          ? node.worktree.Path
          : node?.kind === 'repo'
            ? node.repo.Path
            : activeContext?.worktreePath;
      if (!targetPath) {
        return;
      }
      await vscode.commands.executeCommand('vscode.openFolder', vscode.Uri.file(targetPath), {
        forceNewWindow: true,
      });
    }),
    vscode.commands.registerCommand('grove.createWorktree', async (node?: FleetTreeNode) => {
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
        title: `Create Worktree (${path.basename(repoPath)})`,
        prompt: 'Branch name for the new worktree',
        placeHolder: 'feature/my-worktree',
        validateInput: (v) => (v.trim() ? undefined : 'Branch name is required'),
        ignoreFocusOut: true,
      });
      if (!branch) {
        return;
      }
      try {
        await sidecar.request('worktree.create', { repoPath, branch: branch.trim() });
        await refreshSingleRepo(repoPath);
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
          `Worktree "${node.worktree.Branch || path.basename(node.worktree.Path)}" has uncommitted changes.`,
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
          `Remove worktree "${node.worktree.Branch || path.basename(node.worktree.Path)}"?`,
          { modal: true, detail: node.worktree.Path },
          'Remove Worktree',
        );
        if (picked !== 'Remove Worktree') {
          return;
        }
      }
      try {
        await sidecar.request('worktree.safeRemove', {
          repoPath: node.repo.Path,
          worktreePath: node.worktree.Path,
          force,
        });
        await refreshSingleRepo(node.repo.Path);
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
        await openMergeEditor(targetRepo, filePath);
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

async function handleAskPassPrompt(params: AskPassPromptParams): Promise<AskPassResponse> {
  const value = await vscode.window.showInputBox({
    title: params.title || 'Grove Git Credentials',
    prompt: params.prompt || 'Enter password, token, or passphrase',
    password: params.secret !== false,
    ignoreFocusOut: true,
  });
  if (value === undefined) {
    return { value: '', cancelled: true };
  }
  return { value, cancelled: false };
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

function extractContextArg(
  arg: ActiveRepoContext | FleetTreeNode | undefined,
): ActiveRepoContext | undefined {
  if (!arg) {
    return undefined;
  }
  if ('kind' in arg) {
    if (arg.kind === 'repo') {
      return { repoPath: arg.repo.Path, worktreePath: arg.repo.Path, repoName: arg.repo.Name };
    }
    if (arg.kind === 'worktree') {
      return {
        repoPath: arg.repo.Path,
        worktreePath: arg.worktree.Path,
        repoName: arg.repo.Name,
      };
    }
    return undefined;
  }
  return arg;
}
