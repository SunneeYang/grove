import * as path from 'node:path';
import * as vscode from 'vscode';
import type { GroveSidecar } from './sidecar.js';

export const GROVE_GIT_SCHEME = 'grove-git';

export type GroveGitDiffMode = 'working' | 'staged' | 'commit' | 'range';

export interface GroveGitUriQuery {
  repoPath: string;
  filePath: string;
  ref: string;
  hostId?: string;
  otherRef?: string;
  side?: 'old' | 'new';
  diffMode?: GroveGitDiffMode;
  commitHash?: string;
  refA?: string;
  refB?: string;
}

export interface NativeDiffRequest {
  repoPath: string;
  filePath: string;
  hostId?: string;
  status?: string;
  oldPath?: string;
  staged?: boolean;
  commitHash?: string;
  refA?: string;
  refB?: string;
}

/**
 * Builds a `grove-git://` virtual document URI whose path preserves the file's
 * basename/extension so VS Code applies the right language mode and LSP server.
 */
export function buildGroveGitUri(params: GroveGitUriQuery): vscode.Uri {
  const normalizedFile = params.filePath.replace(/\\/g, '/').replace(/^\/+/, '');
  const entries: Record<string, string> = {
    repo: params.repoPath,
    file: normalizedFile,
    ref: params.ref,
  };
  if (params.hostId && params.hostId !== 'local') {
    entries.host = params.hostId;
  }
  if (params.otherRef) {
    entries.otherRef = params.otherRef;
  }
  if (params.side) {
    entries.side = params.side;
  }
  if (params.diffMode) {
    entries.mode = params.diffMode;
  }
  if (params.commitHash) {
    entries.commit = params.commitHash;
  }
  if (params.refA) {
    entries.refA = params.refA;
  }
  if (params.refB) {
    entries.refB = params.refB;
  }
  const query = new URLSearchParams(entries).toString();

  return vscode.Uri.from({
    scheme: GROVE_GIT_SCHEME,
    path: `/${normalizedFile}`,
    query,
  });
}

export function parseGroveGitUri(uri: vscode.Uri): GroveGitUriQuery {
  const search = new URLSearchParams(uri.query);
  const repoPath = search.get('repo') ?? '';
  const filePath = search.get('file') ?? uri.path.replace(/^\/+/, '');
  const ref = search.get('ref') ?? 'HEAD';
  const hostId = search.get('host') || undefined;
  const otherRef = search.get('otherRef') || undefined;
  const sideRaw = search.get('side');
  const side = sideRaw === 'old' || sideRaw === 'new' ? sideRaw : undefined;
  const modeRaw = search.get('mode');
  const diffMode: GroveGitDiffMode | undefined =
    modeRaw === 'working' || modeRaw === 'staged' || modeRaw === 'commit' || modeRaw === 'range'
      ? modeRaw
      : undefined;
  const commitHash = search.get('commit') || undefined;
  const refA = search.get('refA') || undefined;
  const refB = search.get('refB') || undefined;
  return {
    repoPath,
    filePath,
    ref,
    ...(hostId ? { hostId } : {}),
    ...(otherRef ? { otherRef } : {}),
    ...(side ? { side } : {}),
    ...(diffMode ? { diffMode } : {}),
    ...(commitHash ? { commitHash } : {}),
    ...(refA ? { refA } : {}),
    ...(refB ? { refB } : {}),
  };
}

/**
 * TextDocumentContentProvider for `grove-git://` blobs fetched from the Go
 * sidecar via `diff.getContent`, powering editable/LSP-enabled `vscode.diff`.
 */
export class GroveContentProvider implements vscode.TextDocumentContentProvider {
  private readonly _onDidChange = new vscode.EventEmitter<vscode.Uri>();
  readonly onDidChange = this._onDidChange.event;

  constructor(private readonly sidecar: Pick<GroveSidecar, 'request'>) {}

  invalidate(uri: vscode.Uri): void {
    this._onDidChange.fire(uri);
  }

  async provideTextDocumentContent(
    uri: vscode.Uri,
    token?: vscode.CancellationToken,
  ): Promise<string> {
    const { repoPath, filePath, ref, hostId, otherRef, side } = parseGroveGitUri(uri);
    if (!repoPath || !filePath || ref === 'EMPTY') {
      return '';
    }

    const controller = new AbortController();
    const cancelSub = token?.onCancellationRequested(() => controller.abort());
    try {
      const params: Record<string, unknown> = { repoPath, filePath, ref };
      if (hostId && hostId !== 'local') {
        params.hostId = hostId;
      }
      if (otherRef) {
        params.otherRef = otherRef;
      }
      if (side) {
        params.side = side;
      }
      const result = await this.sidecar.request<string | { content?: string; Content?: string }>(
        'diff.getContent',
        params,
        { signal: controller.signal },
      );
      if (typeof result === 'string') {
        return result;
      }
      return result?.content ?? result?.Content ?? '';
    } finally {
      cancelSub?.dispose();
    }
  }

  dispose(): void {
    this._onDidChange.dispose();
  }
}

/**
 * Opens VS Code's native diff editor for code files so LSP, breakpoints, and
 * inline editing remain fully active.
 */
export async function openNativeDiff(req: NativeDiffRequest): Promise<void> {
  const normalizedFile = req.filePath.replace(/\\/g, '/').replace(/^\/+/, '');
  const normalizedOld = req.oldPath ? req.oldPath.replace(/\\/g, '/').replace(/^\/+/, '') : '';
  const fileName = path.basename(normalizedFile) || normalizedFile;
  const status = (req.status ?? '').trim().toUpperCase();
  const isAdded = status.startsWith('A') || status.startsWith('?');
  const isDeleted = status.startsWith('D');
  const isRenamed =
    Boolean(normalizedOld) &&
    normalizedOld !== normalizedFile &&
    (status.startsWith('R') || !isAdded);
  const leftFile = isRenamed ? normalizedOld : normalizedFile;

  let leftUri: vscode.Uri;
  let rightUri: vscode.Uri;
  let title: string;

  const isRemote = Boolean(req.hostId && req.hostId !== 'local');
  const hostOpt = isRemote ? { hostId: req.hostId } : {};

  if (req.refA && req.refB) {
    const rangeMeta = { diffMode: 'range' as const, refA: req.refA, refB: req.refB };
    leftUri = buildGroveGitUri({
      repoPath: req.repoPath,
      filePath: isAdded ? normalizedFile : leftFile,
      ref: isAdded ? 'EMPTY' : req.refA,
      ...hostOpt,
      ...rangeMeta,
      ...(!isAdded && isRemote ? { otherRef: req.refB, side: 'old' as const } : {}),
    });
    rightUri = buildGroveGitUri({
      repoPath: req.repoPath,
      filePath: normalizedFile,
      ref: isDeleted ? 'EMPTY' : req.refB,
      ...hostOpt,
      ...rangeMeta,
      ...(!isDeleted && isRemote ? { otherRef: req.refA, side: 'new' as const } : {}),
    });
    title = `${fileName} (${shortRef(req.refA)} ↔ ${shortRef(req.refB)})`;
  } else if (req.commitHash) {
    const commitMeta = { diffMode: 'commit' as const, commitHash: req.commitHash };
    leftUri = buildGroveGitUri({
      repoPath: req.repoPath,
      filePath: isAdded ? normalizedFile : leftFile,
      ref: isAdded ? 'EMPTY' : `${req.commitHash}^`,
      ...hostOpt,
      ...commitMeta,
    });
    rightUri = buildGroveGitUri({
      repoPath: req.repoPath,
      filePath: normalizedFile,
      ref: isDeleted ? 'EMPTY' : req.commitHash,
      ...hostOpt,
      ...commitMeta,
    });
    title = `${fileName} (${shortRef(req.commitHash)})`;
  } else if (req.staged) {
    const stagedMeta = { diffMode: 'staged' as const };
    leftUri = buildGroveGitUri({
      repoPath: req.repoPath,
      filePath: isAdded ? normalizedFile : leftFile,
      ref: isAdded ? 'EMPTY' : 'HEAD',
      ...hostOpt,
      ...stagedMeta,
    });
    rightUri = buildGroveGitUri({
      repoPath: req.repoPath,
      filePath: normalizedFile,
      ref: isDeleted ? 'EMPTY' : 'INDEX',
      ...hostOpt,
      ...stagedMeta,
    });
    title = `${fileName} (HEAD ↔ Staged)`;
  } else {
    const workingMeta = { diffMode: 'working' as const };
    leftUri = buildGroveGitUri({
      repoPath: req.repoPath,
      filePath: isAdded ? normalizedFile : leftFile,
      ref: isAdded ? 'EMPTY' : 'INDEX',
      ...hostOpt,
      ...workingMeta,
    });
    rightUri = isDeleted
      ? buildGroveGitUri({
          repoPath: req.repoPath,
          filePath: normalizedFile,
          ref: 'EMPTY',
          ...hostOpt,
          ...workingMeta,
        })
      : isRemote
        ? buildGroveGitUri({
            repoPath: req.repoPath,
            filePath: normalizedFile,
            ref: 'WORKTREE',
            ...hostOpt,
            ...workingMeta,
          })
        : vscode.Uri.file(path.join(req.repoPath, normalizedFile));
    title = `${fileName} (Working Tree)`;
  }

  await vscode.commands.executeCommand('vscode.diff', leftUri, rightUri, title);
}

function shortRef(ref: string): string {
  return /^[0-9a-f]{12,40}$/i.test(ref) ? ref.slice(0, 7) : ref;
}
