import * as vscode from 'vscode';
import type {
  ActiveRepoContext,
  BranchOpResult,
  GitFlowConfig,
  GitFlowFinishOptions,
  GitFlowKind,
  RepoSnapshot,
} from '../shared/protocol.js';
import type { GroveSidecar } from './sidecar.js';

export interface GitFlowMatch {
  kind: GitFlowKind;
  shortName: string;
}

/**
 * Mirrors internal/core/gitflow/service.go MatchBranch (longest prefix wins).
 */
export function matchGitFlowBranch(cfg: GitFlowConfig, branchName: string): GitFlowMatch | null {
  const candidates: Array<{ kind: GitFlowKind; prefix: string }> = [
    { kind: 'feature', prefix: cfg.FeaturePrefix || 'feature/' },
    { kind: 'release', prefix: cfg.ReleasePrefix || 'release/' },
    { kind: 'hotfix', prefix: cfg.HotfixPrefix || 'hotfix/' },
  ];

  let best: GitFlowMatch | null = null;
  let bestLen = 0;
  for (const cand of candidates) {
    if (
      cand.prefix &&
      branchName.startsWith(cand.prefix) &&
      branchName.length > cand.prefix.length &&
      cand.prefix.length > bestLen
    ) {
      bestLen = cand.prefix.length;
      best = { kind: cand.kind, shortName: branchName.slice(cand.prefix.length) };
    }
  }
  return best;
}

export function validateGitFlowInit(prod: string, dev: string): string | undefined {
  const p = prod.trim();
  const d = dev.trim();
  if (!p) {
    return 'Production branch name is required';
  }
  if (!d) {
    return 'Develop branch name is required';
  }
  if (p === d) {
    return 'Production and develop branches must be different';
  }
  return undefined;
}

export function validateFlowTopicName(name: string): string | undefined {
  const trimmed = name.trim();
  if (!trimmed) {
    return 'Branch name is required';
  }
  if (trimmed.startsWith('-')) {
    return 'Branch name must not start with "-"';
  }
  if (/\s/.test(trimmed)) {
    return 'Branch name must not contain whitespace';
  }
  return undefined;
}

function isDirtyTreeError(err: unknown): boolean {
  const msg = err instanceof Error ? err.message : String(err);
  return /working tree|dirty|uncommitted|local changes|overwrite/i.test(msg);
}

function flowBaseAndPrefix(cfg: GitFlowConfig, kind: GitFlowKind): { base: string; prefix: string } {
  switch (kind) {
    case 'feature':
      return { base: cfg.DevelopBranch || 'develop', prefix: cfg.FeaturePrefix || 'feature/' };
    case 'release':
      return { base: cfg.DevelopBranch || 'develop', prefix: cfg.ReleasePrefix || 'release/' };
    case 'hotfix':
      return { base: cfg.ProductionBranch || 'main', prefix: cfg.HotfixPrefix || 'hotfix/' };
  }
}

function capitalize(s: string): string {
  return s.length > 0 ? s[0].toUpperCase() + s.slice(1) : s;
}

export interface GitFlowHostHooks {
  resolveTargetRepo: () => Promise<ActiveRepoContext | undefined>;
  onOpenMergeEditor: (repoPath: string, filePath?: string, hostId?: string) => Promise<void>;
  onRepoMutated: (repoPath: string, hostId?: string) => Promise<void>;
}

function hostParam(hostId?: string): Record<string, unknown> {
  return hostId && hostId !== 'local' ? { hostId } : {};
}

export function registerGitFlowCommands(
  context: vscode.ExtensionContext,
  sidecar: GroveSidecar,
  hooks: GitFlowHostHooks,
): void {
  const runInit = async (repoCtx?: ActiveRepoContext): Promise<boolean> => {
    const target = repoCtx ?? (await hooks.resolveTargetRepo());
    if (!target) {
      return false;
    }

    const current = await detectGitFlow(sidecar, target.worktreePath, target.hostId);
    const prod = await vscode.window.showInputBox({
      title: `Git Flow (${target.repoName}) — Step 1/6: Production Branch`,
      value: current.ProductionBranch || 'main',
      prompt: 'Production branch name (written to .git/config gitflow.branch.master)',
      validateInput: (v) => (v.trim() ? undefined : 'Production branch name is required'),
      ignoreFocusOut: true,
    });
    if (prod === undefined) {
      return false;
    }

    const dev = await vscode.window.showInputBox({
      title: `Git Flow (${target.repoName}) — Step 2/6: Develop Branch`,
      value: current.DevelopBranch || 'develop',
      prompt: 'Develop branch name (created from production if missing)',
      validateInput: (v) => validateGitFlowInit(prod, v),
      ignoreFocusOut: true,
    });
    if (dev === undefined) {
      return false;
    }

    const featurePrefix = await vscode.window.showInputBox({
      title: `Git Flow (${target.repoName}) — Step 3/6: Feature Prefix`,
      value: current.FeaturePrefix || 'feature/',
      validateInput: (v) => (v.trim() ? undefined : 'Feature prefix is required'),
      ignoreFocusOut: true,
    });
    if (featurePrefix === undefined) {
      return false;
    }

    const releasePrefix = await vscode.window.showInputBox({
      title: `Git Flow (${target.repoName}) — Step 4/6: Release Prefix`,
      value: current.ReleasePrefix || 'release/',
      validateInput: (v) => (v.trim() ? undefined : 'Release prefix is required'),
      ignoreFocusOut: true,
    });
    if (releasePrefix === undefined) {
      return false;
    }

    const hotfixPrefix = await vscode.window.showInputBox({
      title: `Git Flow (${target.repoName}) — Step 5/6: Hotfix Prefix`,
      value: current.HotfixPrefix || 'hotfix/',
      validateInput: (v) => (v.trim() ? undefined : 'Hotfix prefix is required'),
      ignoreFocusOut: true,
    });
    if (hotfixPrefix === undefined) {
      return false;
    }

    const tagPrefix = await vscode.window.showInputBox({
      title: `Git Flow (${target.repoName}) — Step 6/6: Version Tag Prefix`,
      value: current.TagPrefix ?? '',
      prompt: 'Optional prefix for release/hotfix tags (e.g. "v" or leave blank)',
      ignoreFocusOut: true,
    });
    if (tagPrefix === undefined) {
      return false;
    }

    const config: GitFlowConfig = {
      Initialized: true,
      ProductionBranch: prod.trim(),
      DevelopBranch: dev.trim(),
      FeaturePrefix: featurePrefix.trim(),
      ReleasePrefix: releasePrefix.trim(),
      HotfixPrefix: hotfixPrefix.trim(),
      TagPrefix: tagPrefix.trim(),
    };

    try {
      await sidecar.request('gitflow.init', {
        ...hostParam(target.hostId),
        repoPath: target.worktreePath,
        config,
      });
      await hooks.onRepoMutated(target.worktreePath, target.hostId);
      void vscode.window.showInformationMessage(
        `Git Flow configured for ${target.repoName} (${config.ProductionBranch} / ${config.DevelopBranch}).`,
      );
      return true;
    } catch (err) {
      void vscode.window.showErrorMessage(
        `Git Flow init failed: ${err instanceof Error ? err.message : String(err)}`,
      );
      return false;
    }
  };

  const runStart = async (kind: GitFlowKind): Promise<void> => {
    const target = await hooks.resolveTargetRepo();
    if (!target) {
      return;
    }

    let cfg = await detectGitFlow(sidecar, target.worktreePath, target.hostId);
    if (!cfg.Initialized) {
      const choice = await vscode.window.showInformationMessage(
        `Git Flow is not initialized in ${target.repoName}. Initialize it now?`,
        'Initialize Git Flow',
        'Cancel',
      );
      if (choice !== 'Initialize Git Flow') {
        return;
      }
      const ok = await runInit(target);
      if (!ok) {
        return;
      }
      cfg = await detectGitFlow(sidecar, target.worktreePath, target.hostId);
    }

    const { base, prefix } = flowBaseAndPrefix(cfg, kind);
    const name = await vscode.window.showInputBox({
      title: `Git Flow: Start ${capitalize(kind)} (from ${base})`,
      prompt: `Branch preview: ${prefix}<name>`,
      placeHolder: kind === 'release' ? '1.0.0' : 'my-topic',
      validateInput: (v) => validateFlowTopicName(v),
      ignoreFocusOut: true,
    });
    if (!name) {
      return;
    }

    const shortName = name.trim();
    const startParams = {
      ...hostParam(target.hostId),
      repoPath: target.worktreePath,
      kind,
      name: shortName,
    };

    try {
      const snap = await sidecar
        .request<RepoSnapshot>('repo.loadSnapshot', {
          ...hostParam(target.hostId),
          repoPath: target.worktreePath,
        })
        .catch(() => undefined);
      if (snap?.Changes && snap.Changes.length > 0) {
        const picked = await vscode.window.showWarningMessage(
          `Working tree in ${target.repoName} has ${snap.Changes.length} uncommitted change(s).`,
          { modal: true, detail: `Starting ${prefix}${shortName} from ${base} requires a clean working tree.` },
          'Stash Changes & Start',
        );
        if (picked !== 'Stash Changes & Start') {
          return;
        }
        await sidecar.request('stash.create', {
          ...hostParam(target.hostId),
          repoPath: target.worktreePath,
          message: `grove: autostash before ${prefix}${shortName}`,
          includeUntracked: true,
        });
      }

      const rawRes = await sidecar.request<BranchOpResult | { result?: BranchOpResult }>(
        'gitflow.start',
        startParams,
      );
      const res =
        rawRes && 'result' in rawRes && rawRes.result ? rawRes.result : (rawRes as BranchOpResult);
      await hooks.onRepoMutated(target.worktreePath, target.hostId);
      void vscode.window.showInformationMessage(
        `Started ${res?.Target || `${prefix}${shortName}`} from ${base}.`,
      );
    } catch (err) {
      if (isDirtyTreeError(err)) {
        const picked = await vscode.window.showWarningMessage(
          `Working tree is dirty in ${target.repoName}.`,
          { modal: true, detail: 'Stash local changes and retry starting the Git Flow branch?' },
          'Stash Changes & Start',
        );
        if (picked === 'Stash Changes & Start') {
          try {
            await sidecar.request('stash.create', {
              ...hostParam(target.hostId),
              repoPath: target.worktreePath,
              message: `grove: autostash before ${prefix}${shortName}`,
              includeUntracked: true,
            });
            const rawRes = await sidecar.request<BranchOpResult | { result?: BranchOpResult }>(
              'gitflow.start',
              startParams,
            );
            const res =
              rawRes && 'result' in rawRes && rawRes.result
                ? rawRes.result
                : (rawRes as BranchOpResult);
            await hooks.onRepoMutated(target.worktreePath, target.hostId);
            void vscode.window.showInformationMessage(
              `Stashed changes and started ${res?.Target || `${prefix}${shortName}`}.`,
            );
          } catch (retryErr) {
            void vscode.window.showErrorMessage(
              `Git Flow start failed: ${retryErr instanceof Error ? retryErr.message : String(retryErr)}`,
            );
          }
        }
        return;
      }
      void vscode.window.showErrorMessage(
        `Git Flow start failed: ${err instanceof Error ? err.message : String(err)}`,
      );
    }
  };

  const runFinish = async (): Promise<void> => {
    const target = await hooks.resolveTargetRepo();
    if (!target) {
      return;
    }

    const [cfg, snap] = await Promise.all([
      detectGitFlow(sidecar, target.worktreePath, target.hostId),
      sidecar.request<RepoSnapshot>('repo.loadSnapshot', {
        ...hostParam(target.hostId),
        repoPath: target.worktreePath,
      }),
    ]);

    if (!cfg.Initialized) {
      void vscode.window.showWarningMessage(
        `Git Flow is not initialized in ${target.repoName}. Run "Grove: Git Flow — Initialize / Configure" first.`,
      );
      return;
    }

    const currentBranch = snap.Branches?.find((b) => !b.IsRemote && b.IsCurrent)?.Name ?? '';
    let match = matchGitFlowBranch(cfg, currentBranch);
    let fullBranchName = currentBranch;

    if (!match) {
      const flowBranches = (snap.Branches ?? [])
        .filter((b) => !b.IsRemote)
        .map((b) => ({ branch: b, match: matchGitFlowBranch(cfg, b.Name) }))
        .filter((x): x is { branch: typeof x.branch; match: GitFlowMatch } => x.match !== null);

      if (flowBranches.length === 0) {
        void vscode.window.showInformationMessage(
          `No active Git Flow branches found in ${target.repoName}.`,
        );
        return;
      }

      const selected = await vscode.window.showQuickPick(
        flowBranches.map((item) => ({
          label: item.branch.Name,
          description: capitalize(item.match.kind),
          item,
        })),
        { placeHolder: 'Select a Git Flow branch to finish' },
      );
      if (!selected) {
        return;
      }
      match = selected.item.match;
      fullBranchName = selected.item.branch.Name;
    }

    const flowSummary =
      match.kind === 'feature'
        ? `${fullBranchName} -> ${cfg.DevelopBranch}`
        : `${fullBranchName} -> ${cfg.ProductionBranch} + ${cfg.DevelopBranch} + tag ${cfg.TagPrefix}${match.shortName}`;

    type FinishModeItem = vscode.QuickPickItem & { opts: GitFlowFinishOptions; promptTagMsg?: boolean };
    const options: FinishModeItem[] = [
      {
        label: `Finish ${capitalize(match.kind)} '${match.shortName}' & Delete Branch`,
        description: flowSummary,
        opts: { DeleteBranch: true, NoTag: false, TagMessage: '' },
      },
      {
        label: `Finish ${capitalize(match.kind)} '${match.shortName}' & Keep Branch`,
        description: flowSummary,
        opts: { DeleteBranch: false, NoTag: false, TagMessage: '' },
      },
    ];
    if (match.kind !== 'feature') {
      options.push(
        {
          label: `Finish with Custom Tag Message…`,
          description: `${cfg.TagPrefix}${match.shortName}`,
          opts: { DeleteBranch: true, NoTag: false, TagMessage: '' },
          promptTagMsg: true,
        },
        {
          label: `Finish without Tag`,
          description: `${fullBranchName} -> ${cfg.ProductionBranch} + ${cfg.DevelopBranch}`,
          opts: { DeleteBranch: true, NoTag: true, TagMessage: '' },
        },
      );
    }

    const chosen = await vscode.window.showQuickPick(options, {
      title: `Git Flow: Finish ${capitalize(match.kind)} '${match.shortName}'`,
      placeHolder: flowSummary,
    });
    if (!chosen) {
      return;
    }

    const finishOpts: GitFlowFinishOptions = { ...chosen.opts };
    if (chosen.promptTagMsg) {
      const tagMsg = await vscode.window.showInputBox({
        title: `Tag Message for ${cfg.TagPrefix}${match.shortName}`,
        prompt: 'Enter annotated tag message',
        ignoreFocusOut: true,
      });
      if (tagMsg === undefined) {
        return;
      }
      finishOpts.TagMessage = tagMsg;
    }

    try {
      const rawRes = await sidecar.request<BranchOpResult | { result?: BranchOpResult }>(
        'gitflow.finish',
        {
          ...hostParam(target.hostId),
          repoPath: target.worktreePath,
          kind: match.kind,
          name: match.shortName,
          deleteBranch: finishOpts.DeleteBranch,
          noTag: finishOpts.NoTag,
          tagMessage: finishOpts.TagMessage,
        },
      );
      const res =
        rawRes && 'result' in rawRes && rawRes.result ? rawRes.result : (rawRes as BranchOpResult);
      await hooks.onRepoMutated(target.worktreePath, target.hostId);
      if (res?.HasConflicts) {
        const action = await vscode.window.showWarningMessage(
          `Git Flow finish hit merge conflicts in ${target.repoName}.`,
          'Open Merge Editor',
        );
        if (action === 'Open Merge Editor') {
          await hooks.onOpenMergeEditor(target.worktreePath, res.ConflictFiles?.[0], target.hostId);
        }
        return;
      }
      void vscode.window.showInformationMessage(
        `Finished ${match.kind} '${match.shortName}' (${flowSummary}).`,
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      if (/conflict/i.test(msg)) {
        const action = await vscode.window.showWarningMessage(
          `Git Flow finish paused due to merge conflicts: ${msg}`,
          'Open Merge Editor',
        );
        if (action === 'Open Merge Editor') {
          await hooks.onOpenMergeEditor(target.worktreePath, undefined, target.hostId);
        }
        return;
      }
      void vscode.window.showErrorMessage(`Git Flow finish failed: ${msg}`);
    }
  };

  context.subscriptions.push(
    vscode.commands.registerCommand('grove.gitflow.init', () => runInit()),
    vscode.commands.registerCommand('grove.gitflow.startFeature', () => runStart('feature')),
    vscode.commands.registerCommand('grove.gitflow.startRelease', () => runStart('release')),
    vscode.commands.registerCommand('grove.gitflow.startHotfix', () => runStart('hotfix')),
    vscode.commands.registerCommand('grove.gitflow.finish', () => runFinish()),
  );
}

async function detectGitFlow(
  sidecar: GroveSidecar,
  repoPath: string,
  hostId?: string,
): Promise<GitFlowConfig> {
  const res = await sidecar.request<GitFlowConfig | { config?: GitFlowConfig }>('gitflow.detect', {
    ...hostParam(hostId),
    repoPath,
  });
  if (res && typeof res === 'object' && 'config' in res && res.config) {
    return res.config;
  }
  return res as GitFlowConfig;
}
