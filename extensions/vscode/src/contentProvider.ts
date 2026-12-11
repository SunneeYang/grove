import * as path from 'node:path';
import * as vscode from 'vscode';
import type { GroveSidecar } from './sidecar.js';

export const GROVE_GIT_SCHEME = 'grove-git';

export interface GroveGitUriQuery {
  repoPath: string;
  filePath: string;
  ref: string;
}

export interface NativeDiffRequest {
  repoPath: string;
  filePath: string;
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
  const query = new URLSearchParams({
    repo: params.repoPath,
    file: normalizedFile,
    ref: params.ref,
  }).toString();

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
  return { repoPath, filePath, ref };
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
    const { repoPath, filePath, ref } = parseGroveGitUri(uri);
    if (!repoPath || !filePath || ref === 'EMPTY') {
      return '';
    }

    const controller = new AbortController();
    const cancelSub = token?.onCancellationRequested(() => controller.abort());
    try {
      const result = await this.sidecar.request<string | { content?: string; Content?: string }>(
        'diff.getContent',
        { repoPath, filePath, ref },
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
  const fileName = path.basename(normalizedFile) || normalizedFile;

  let leftUri: vscode.Uri;
  let rightUri: vscode.Uri;
  let title: string;

  if (req.refA && req.refB) {
    leftUri = buildGroveGitUri({ repoPath: req.repoPath, filePath: normalizedFile, ref: req.refA });
    rightUri = buildGroveGitUri({ repoPath: req.repoPath, filePath: normalizedFile, ref: req.refB });
    title = `${fileName} (${shortRef(req.refA)} ↔ ${shortRef(req.refB)})`;
  } else if (req.commitHash) {
    leftUri = buildGroveGitUri({
      repoPath: req.repoPath,
      filePath: normalizedFile,
      ref: `${req.commitHash}^`,
    });
    rightUri = buildGroveGitUri({
      repoPath: req.repoPath,
      filePath: normalizedFile,
      ref: req.commitHash,
    });
    title = `${fileName} (${shortRef(req.commitHash)})`;
  } else if (req.staged) {
    leftUri = buildGroveGitUri({ repoPath: req.repoPath, filePath: normalizedFile, ref: 'HEAD' });
    rightUri = buildGroveGitUri({ repoPath: req.repoPath, filePath: normalizedFile, ref: 'INDEX' });
    title = `${fileName} (HEAD ↔ Staged)`;
  } else {
    leftUri = buildGroveGitUri({ repoPath: req.repoPath, filePath: normalizedFile, ref: 'INDEX' });
    rightUri = vscode.Uri.file(path.join(req.repoPath, normalizedFile));
    title = `${fileName} (Working Tree)`;
  }

  await vscode.commands.executeCommand('vscode.diff', leftUri, rightUri, title);
}

function shortRef(ref: string): string {
  return /^[0-9a-f]{12,40}$/i.test(ref) ? ref.slice(0, 7) : ref;
}
