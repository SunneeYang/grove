import * as path from 'node:path';
import * as vscode from 'vscode';
import type { LensKind } from '../shared/protocol.js';
import { GROVE_GIT_SCHEME, parseGroveGitUri, type GroveGitUriQuery } from './contentProvider.js';
import {
  findOwningRepoForPath,
  isRemoteHostId,
  remoteBasename,
  type FleetTreeProvider,
} from './fleetTree.js';
import {
  lensKindToViewKind,
  type LensPanelTarget,
  type WorkbenchManager,
} from './workbenchPanel.js';

interface GroveCustomDocument extends vscode.CustomDocument {
  readonly uri: vscode.Uri;
}

class GroveDiffCustomEditorProvider
  implements vscode.CustomReadonlyEditorProvider<GroveCustomDocument>
{
  constructor(
    private readonly kind: LensKind,
    private readonly workbench: WorkbenchManager,
    private readonly fleet: FleetTreeProvider,
  ) {}

  openCustomDocument(uri: vscode.Uri): GroveCustomDocument {
    return {
      uri,
      dispose: () => {},
    };
  }

  resolveCustomEditor(
    document: GroveCustomDocument,
    webviewPanel: vscode.WebviewPanel,
  ): void {
    const target = resolveTargetFromUri(document.uri, this.kind, this.fleet);
    const viewKind = lensKindToViewKind(this.kind);
    const localExtraDirs = isRemoteHostId(target.hostId)
      ? []
      : [target.repoPath, target.worktreePath ?? target.repoPath];
    webviewPanel.webview.options = {
      enableScripts: true,
      localResourceRoots: this.workbench.localResourceRoots(localExtraDirs),
    };

    const fileName = remoteBasename(target.filePath) || target.filePath;
    const managed = this.workbench.bindWebview(
      webviewPanel.webview,
      () => ({
        type: 'init',
        view: viewKind,
        repoPath: target.repoPath,
        worktreePath: target.worktreePath ?? target.repoPath,
        repoName: target.repoName,
        ...(isRemoteHostId(target.hostId)
          ? {
              hostId: target.hostId,
              ...(target.hostName ? { hostName: target.hostName } : {}),
            }
          : {}),
        filePath: target.filePath,
        staged: target.staged,
        commitHash: target.commitHash,
        refA: target.refA,
        refB: target.refB,
      }),
      `${fileName} — Grove`,
      viewKind,
      () => target.hostId,
    );

    webviewPanel.onDidDispose(() => {
      managed.dispose();
    });
  }
}

export function registerCustomEditors(
  context: vscode.ExtensionContext,
  workbench: WorkbenchManager,
  fleet: FleetTreeProvider,
): void {
  const editorOptions = {
    webviewOptions: { retainContextWhenHidden: true },
    supportsMultipleEditorsPerDocument: true,
  };

  context.subscriptions.push(
    vscode.window.registerCustomEditorProvider(
      'grove.tableDiff',
      new GroveDiffCustomEditorProvider('table', workbench, fleet),
      editorOptions,
    ),
    vscode.window.registerCustomEditorProvider(
      'grove.imageDiff',
      new GroveDiffCustomEditorProvider('image', workbench, fleet),
      editorOptions,
    ),
    vscode.window.registerCustomEditorProvider(
      'grove.semanticDiff',
      new GroveDiffCustomEditorProvider('semantic', workbench, fleet),
      editorOptions,
    ),
    vscode.commands.registerCommand('grove.openTableDiff', (arg?: vscode.Uri | LensPanelTarget) => {
      openLensFromCommand('table', arg, workbench, fleet);
    }),
    vscode.commands.registerCommand('grove.openImageDiff', (arg?: vscode.Uri | LensPanelTarget) => {
      openLensFromCommand('image', arg, workbench, fleet);
    }),
    vscode.commands.registerCommand(
      'grove.openSemanticDiff',
      (arg?: vscode.Uri | LensPanelTarget) => {
        openLensFromCommand('semantic', arg, workbench, fleet);
      },
    ),
  );
}

function openLensFromCommand(
  kind: LensKind,
  arg: vscode.Uri | LensPanelTarget | undefined,
  workbench: WorkbenchManager,
  fleet: FleetTreeProvider,
): void {
  if (arg && !(arg instanceof vscode.Uri) && typeof arg.repoPath === 'string') {
    workbench.openLensPanel({ ...arg, kind });
    return;
  }

  const target = resolveActiveDiffOrFileTarget(
    kind,
    arg instanceof vscode.Uri ? arg : undefined,
    fleet,
  );
  if (!target) {
    void vscode.window.showInformationMessage(
      'Open a file or diff inside a Git repository to launch a Grove Diff Lens.',
    );
    return;
  }
  workbench.openLensPanel(target);
}

function isPseudoRef(ref: string): boolean {
  return ref === 'HEAD' || ref === 'INDEX' || ref === 'EMPTY' || ref === 'WORKTREE';
}

function stripParentSuffix(ref: string): string {
  return ref.endsWith('^') && ref.length > 1 ? ref.slice(0, -1) : ref;
}

function buildGroveBase(
  kind: LensKind,
  fleet: FleetTreeProvider,
  repoPath: string,
  filePath: string,
  hostId?: string,
): LensPanelTarget {
  const host = hostId ? fleet.getHost(hostId) : undefined;
  return {
    kind,
    ...(hostId && isRemoteHostId(hostId)
      ? { hostId, ...(host?.meta.name ? { hostName: host.meta.name } : {}) }
      : {}),
    repoPath,
    worktreePath: repoPath,
    repoName: remoteBasename(repoPath),
    filePath,
  };
}

function resolveMetadataTarget(
  base: LensPanelTarget,
  meta: GroveGitUriQuery,
): LensPanelTarget | undefined {
  if (meta.diffMode === 'staged') {
    return { ...base, staged: true };
  }
  if (meta.diffMode === 'working') {
    return { ...base, staged: false };
  }
  if (meta.diffMode === 'commit' && meta.commitHash && !isPseudoRef(meta.commitHash)) {
    return { ...base, commitHash: meta.commitHash };
  }
  if (
    meta.diffMode === 'range' &&
    meta.refA &&
    meta.refB &&
    meta.refA !== 'EMPTY' &&
    meta.refB !== 'EMPTY'
  ) {
    return { ...base, refA: meta.refA, refB: meta.refB };
  }
  return undefined;
}

function resolveTargetFromGrovePair(
  left: GroveGitUriQuery,
  right: GroveGitUriQuery,
  kind: LensKind,
  fleet: FleetTreeProvider,
): LensPanelTarget | undefined {
  const repoPath = left.repoPath || right.repoPath;
  if (!repoPath) {
    return undefined;
  }
  const base = buildGroveBase(
    kind,
    fleet,
    repoPath,
    right.filePath || left.filePath,
    left.hostId ?? right.hostId,
  );
  const fromMeta = resolveMetadataTarget(base, right) ?? resolveMetadataTarget(base, left);
  if (fromMeta) {
    return fromMeta;
  }
  if (
    (left.ref === 'HEAD' && (right.ref === 'INDEX' || right.ref === 'EMPTY')) ||
    (left.ref === 'EMPTY' && right.ref === 'INDEX')
  ) {
    return { ...base, staged: true };
  }
  if (
    (left.ref === 'INDEX' && (right.ref === 'WORKTREE' || right.ref === 'EMPTY')) ||
    (left.ref === 'EMPTY' && right.ref === 'WORKTREE')
  ) {
    return { ...base, staged: false };
  }
  if (left.ref === `${right.ref}^` && !isPseudoRef(right.ref)) {
    return { ...base, commitHash: right.ref };
  }
  if (left.ref === 'EMPTY' && right.ref !== 'EMPTY') {
    if (right.otherRef && right.otherRef !== 'EMPTY') {
      return { ...base, refA: right.otherRef, refB: right.ref };
    }
    return isPseudoRef(right.ref) ? { ...base, staged: false } : { ...base, commitHash: right.ref };
  }
  if (right.ref === 'EMPTY' && left.ref !== 'EMPTY') {
    if (left.otherRef && left.otherRef !== 'EMPTY') {
      return { ...base, refA: left.ref, refB: left.otherRef };
    }
    const commitHash = stripParentSuffix(left.ref);
    return isPseudoRef(commitHash) ? { ...base, staged: false } : { ...base, commitHash };
  }
  if (left.ref === 'EMPTY' && right.ref === 'EMPTY') {
    return { ...base, staged: false };
  }
  return { ...base, refA: left.ref, refB: right.ref };
}

export function resolveActiveDiffOrFileTarget(
  kind: LensKind,
  explicitUri: vscode.Uri | undefined,
  fleet: FleetTreeProvider,
): LensPanelTarget | undefined {
  // When invoked from the editor title bar of a standard diff editor (⚡ Grove Semantic Diff),
  // VS Code may pass the focused side's URI; match against TabInputTextDiff first so staged,
  // commit, and range metadata are preserved.
  const activeTab = vscode.window.tabGroups.activeTabGroup.activeTab;
  if (activeTab?.input instanceof vscode.TabInputTextDiff) {
    const { original, modified } = activeTab.input;
    const matchesExplicit =
      !explicitUri ||
      original.toString() === explicitUri.toString() ||
      modified.toString() === explicitUri.toString();
    if (matchesExplicit && original.scheme === GROVE_GIT_SCHEME && modified.scheme === GROVE_GIT_SCHEME) {
      const pairTarget = resolveTargetFromGrovePair(
        parseGroveGitUri(original),
        parseGroveGitUri(modified),
        kind,
        fleet,
      );
      if (pairTarget) {
        return pairTarget;
      }
    }
  }

  if (explicitUri) {
    return resolveTargetFromUri(explicitUri, kind, fleet);
  }

  if (activeTab?.input instanceof vscode.TabInputTextDiff) {
    const { original, modified } = activeTab.input;
    const preferred = modified.scheme === 'file' ? modified : original;
    return resolveTargetFromUri(preferred, kind, fleet);
  }

  const editorUri = vscode.window.activeTextEditor?.document.uri;
  if (editorUri) {
    return resolveTargetFromUri(editorUri, kind, fleet);
  }
  return undefined;
}

function resolveTargetFromUri(
  uri: vscode.Uri,
  kind: LensKind,
  fleet: FleetTreeProvider,
): LensPanelTarget {
  if (uri.scheme === GROVE_GIT_SCHEME) {
    const parsed = parseGroveGitUri(uri);
    const base = buildGroveBase(kind, fleet, parsed.repoPath, parsed.filePath, parsed.hostId);
    const fromMeta = resolveMetadataTarget(base, parsed);
    if (fromMeta) {
      return fromMeta;
    }
    if (parsed.ref === 'EMPTY' && parsed.otherRef && parsed.otherRef !== 'EMPTY') {
      if (parsed.otherRef === 'INDEX' || (parsed.otherRef === 'HEAD' && parsed.side === 'new')) {
        return { ...base, staged: true };
      }
      if (parsed.otherRef === 'WORKTREE' || parsed.otherRef === 'HEAD') {
        return { ...base, staged: false };
      }
      const commitHash = stripParentSuffix(parsed.otherRef);
      return isPseudoRef(commitHash) ? { ...base, staged: false } : { ...base, commitHash };
    }
    if (!isPseudoRef(parsed.ref) && parsed.otherRef && parsed.otherRef !== 'EMPTY' && parsed.side) {
      return parsed.side === 'old'
        ? { ...base, refA: parsed.ref, refB: parsed.otherRef }
        : { ...base, refA: parsed.otherRef, refB: parsed.ref };
    }
    const candidate = isPseudoRef(parsed.ref) ? undefined : stripParentSuffix(parsed.ref);
    return {
      ...base,
      staged: parsed.ref === 'INDEX',
      commitHash: candidate && !isPseudoRef(candidate) ? candidate : undefined,
    };
  }

  const fsPath = uri.fsPath;
  const owner = findOwningRepoForPath([...fleet.allRepos], fsPath);
  if (owner) {
    const rel = path.relative(owner.worktreePath, fsPath).replace(/\\/g, '/');
    return {
      kind,
      repoPath: owner.worktreePath,
      worktreePath: owner.worktreePath,
      repoName: owner.repoName,
      filePath: rel,
    };
  }

  const fallbackDir = path.dirname(fsPath);
  return {
    kind,
    repoPath: fallbackDir,
    worktreePath: fallbackDir,
    repoName: path.basename(fallbackDir),
    filePath: path.basename(fsPath),
  };
}
