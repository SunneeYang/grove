import * as path from 'node:path';
import * as vscode from 'vscode';
import type { LensKind } from '../shared/protocol.js';
import { GROVE_GIT_SCHEME, parseGroveGitUri } from './contentProvider.js';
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

function resolveActiveDiffOrFileTarget(
  kind: LensKind,
  explicitUri: vscode.Uri | undefined,
  fleet: FleetTreeProvider,
): LensPanelTarget | undefined {
  if (explicitUri) {
    return resolveTargetFromUri(explicitUri, kind, fleet);
  }

  // When invoked from the editor title bar of a standard diff editor (⚡ Grove Semantic Diff),
  // inspect TabInputTextDiff to preserve staged/commit/range metadata.
  const activeTab = vscode.window.tabGroups.activeTabGroup.activeTab;
  if (activeTab?.input instanceof vscode.TabInputTextDiff) {
    const { original, modified } = activeTab.input;
    if (original.scheme === GROVE_GIT_SCHEME && modified.scheme === GROVE_GIT_SCHEME) {
      const left = parseGroveGitUri(original);
      const right = parseGroveGitUri(modified);
      if (left.repoPath) {
        const repoName = remoteBasename(left.repoPath);
        const hostId = left.hostId ?? right.hostId;
        const host = hostId ? fleet.getHost(hostId) : undefined;
        const hostFields =
          hostId && isRemoteHostId(hostId)
            ? { hostId, ...(host?.meta.name ? { hostName: host.meta.name } : {}) }
            : {};
        if (left.ref === 'HEAD' && right.ref === 'INDEX') {
          return {
            kind,
            ...hostFields,
            repoPath: left.repoPath,
            worktreePath: left.repoPath,
            repoName,
            filePath: right.filePath || left.filePath,
            staged: true,
          };
        }
        if (left.ref === `${right.ref}^`) {
          return {
            kind,
            ...hostFields,
            repoPath: left.repoPath,
            worktreePath: left.repoPath,
            repoName,
            filePath: right.filePath || left.filePath,
            commitHash: right.ref,
          };
        }
        return {
          kind,
          ...hostFields,
          repoPath: left.repoPath,
          worktreePath: left.repoPath,
          repoName,
          filePath: right.filePath || left.filePath,
          refA: left.ref,
          refB: right.ref,
        };
      }
    }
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
    const host = parsed.hostId ? fleet.getHost(parsed.hostId) : undefined;
    return {
      kind,
      ...(parsed.hostId && isRemoteHostId(parsed.hostId)
        ? { hostId: parsed.hostId, ...(host?.meta.name ? { hostName: host.meta.name } : {}) }
        : {}),
      repoPath: parsed.repoPath,
      worktreePath: parsed.repoPath,
      repoName: remoteBasename(parsed.repoPath),
      filePath: parsed.filePath,
      staged: parsed.ref === 'INDEX',
      commitHash:
        parsed.ref !== 'HEAD' && parsed.ref !== 'INDEX' && parsed.ref !== 'EMPTY' && parsed.ref !== 'WORKTREE'
          ? parsed.ref
          : undefined,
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
