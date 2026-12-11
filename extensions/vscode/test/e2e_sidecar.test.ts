import { execFileSync, spawn } from 'node:child_process';
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import * as zlib from 'node:zlib';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { GroveSidecar } from '../src/sidecar.js';
import { rewriteMediaPathsInResult } from '../src/workbenchPanel.js';

const REPO_ROOT = path.resolve(__dirname, '../../..');
const GROVE_BIN = path.join(REPO_ROOT, 'bin', process.platform === 'win32' ? 'grove.exe' : 'grove');

function crc32(buf: Buffer): number {
  let c = 0xffffffff;
  for (let i = 0; i < buf.length; i++) {
    c ^= buf[i];
    for (let k = 0; k < 8; k++) {
      c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
  }
  return (c ^ 0xffffffff) >>> 0;
}

function pngChunk(type: string, data: Buffer): Buffer {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length, 0);
  const tag = Buffer.from(type, 'ascii');
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(Buffer.concat([tag, data])), 0);
  return Buffer.concat([len, tag, data, crc]);
}

function makeSolidPNG(r: number, g: number, b: number): Buffer {
  const sig = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(2, 0);
  ihdr.writeUInt32BE(2, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 6; // RGBA
  const raw = Buffer.from([
    0, r, g, b, 255, r, g, b, 255,
    0, r, g, b, 255, r, g, b, 255,
  ]);
  const idat = zlib.deflateSync(raw);
  return Buffer.concat([sig, pngChunk('IHDR', ihdr), pngChunk('IDAT', idat), pngChunk('IEND', Buffer.alloc(0))]);
}

function git(cwd: string, ...args: string[]): string {
  return execFileSync('git', args, {
    cwd,
    env: {
      ...process.env,
      GIT_AUTHOR_NAME: 'Grove E2E',
      GIT_AUTHOR_EMAIL: 'e2e@grove.local',
      GIT_COMMITTER_NAME: 'Grove E2E',
      GIT_COMMITTER_EMAIL: 'e2e@grove.local',
      GIT_EDITOR: 'true',
    },
    encoding: 'utf8',
  }).trim();
}

describe.skipIf(!fs.existsSync(GROVE_BIN))('E2E: Node Extension Host <-> real grove serve --stdio', () => {
  let tmpRoot = '';
  let repoDir = '';
  let configPath = '';
  let sidecar: GroveSidecar;

  beforeAll(async () => {
    tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'grove-vscode-e2e-'));
    const wsDir = path.join(tmpRoot, 'ws');
    repoDir = path.join(wsDir, 'sample-repo');
    fs.mkdirSync(repoDir, { recursive: true });

    git(repoDir, 'init', '-b', 'main');
    git(repoDir, 'config', 'user.name', 'Grove E2E');
    git(repoDir, 'config', 'user.email', 'e2e@grove.local');

    fs.writeFileSync(path.join(repoDir, 'main.go'), 'package main\n\nfunc main() {\n\tprintln("v1")\n}\n');
    fs.writeFileSync(path.join(repoDir, 'hero_stats.csv'), 'hero_id,name,base_hp\n10042,Mooneye,1200\n10045,Valkyrie,1680\n');
    fs.writeFileSync(path.join(repoDir, 'icon.png'), makeSolidPNG(16, 184, 166));
    git(repoDir, 'add', '.');
    git(repoDir, 'commit', '-m', 'chore: initial baseline');

    // Modify all 3 file types in working tree.
    fs.writeFileSync(path.join(repoDir, 'main.go'), 'package main\n\nfunc main() {\n\tprintln("v2")\n}\n');
    fs.writeFileSync(path.join(repoDir, 'hero_stats.csv'), 'hero_id,name,base_hp\n10042,Mooneye,1350\n10045,Valkyrie,1680\n');
    fs.writeFileSync(path.join(repoDir, 'icon.png'), makeSolidPNG(244, 63, 94));

    configPath = path.join(tmpRoot, 'config.toml');
    fs.writeFileSync(configPath, `roots = [${JSON.stringify(wsDir)}]\n`);

    sidecar = new GroveSidecar({
      resolveBinary: () => GROVE_BIN,
      spawnProcess: (binary, args, cwd) =>
        spawn(binary, ['--config', configPath, ...args], {
          cwd,
          stdio: ['pipe', 'pipe', 'pipe'],
          env: {
            ...process.env,
            GIT_EDITOR: 'true',
          },
        }),
      autoRestart: false,
      requestTimeoutMs: 20_000,
    });
    await sidecar.start();
  }, 30_000);

  afterAll(async () => {
    await sidecar?.dispose();
    if (tmpRoot) {
      fs.rmSync(tmpRoot, { recursive: true, force: true });
    }
  });

  it('initializes sidecar, scans workspace, and loads repo snapshot', async () => {
    expect(sidecar.tempMediaDir).toBeTruthy();
    expect(fs.existsSync(sidecar.tempMediaDir!)).toBe(true);

    const scan = await sidecar.request<{ repos: Array<{ Name: string; Path: string; UnstagedCount: number }> }>(
      'workspace.scan',
      {},
    );
    expect(scan.repos.length).toBe(1);
    expect(scan.repos[0].Name).toBe('sample-repo');
    expect(scan.repos[0].UnstagedCount).toBe(3);

    const snap = await sidecar.request<{
      Branches: Array<{ Name: string; IsCurrent: boolean }>;
      Changes: Array<{ Path: string }>;
      Commits: Array<{ Subject: string }>;
    }>('repo.loadSnapshot', { repoPath: repoDir });
    expect(snap.Branches.some((b) => b.Name === 'main' && b.IsCurrent)).toBe(true);
    expect(snap.Changes.length).toBe(3);
    expect(snap.Commits[0].Subject).toBe('chore: initial baseline');
  });

  it('serves text, table, and zero-base64 image diffs + lazy computePixel + blob content', async () => {
    const content = await sidecar.request<{ content: string; isBinary: boolean }>('diff.getContent', {
      repoPath: repoDir,
      ref: 'HEAD',
      path: 'main.go',
    });
    expect(content.isBinary).toBe(false);
    expect(content.content).toContain('println("v1")');

    const textRes = await sidecar.request<{ diff: { Kind: string; Hunks: unknown[] } }>('diff.getFile', {
      repoPath: repoDir,
      path: 'main.go',
      kind: 'working',
      highlight: true,
    });
    expect(textRes.diff.Kind).toBe('text');
    expect(textRes.diff.Hunks.length).toBeGreaterThan(0);

    const tableRes = await sidecar.request<{ diff: { Kind: string; Table?: { Sheets: Array<{ Modified: number }> } } }>(
      'diff.getFile',
      {
        repoPath: repoDir,
        path: 'hero_stats.csv',
        kind: 'working',
      },
    );
    expect(tableRes.diff.Kind).toBe('table');
    expect(tableRes.diff.Table?.Sheets[0].Modified).toBe(1);

    const rawImg = await sidecar.request<{
      diff: {
        Kind: string;
        Image?: { OldPath?: string; NewPath?: string; DiffPNGPath?: string; Old?: unknown; New?: unknown };
      };
    }>('diff.getFile', {
      repoPath: repoDir,
      path: 'icon.png',
      kind: 'working',
    });
    expect(rawImg.diff.Kind).toBe('image');
    expect(rawImg.diff.Image?.OldPath).toBeTruthy();
    expect(rawImg.diff.Image?.NewPath).toBeTruthy();
    expect(fs.existsSync(rawImg.diff.Image!.OldPath!)).toBe(true);
    expect(fs.existsSync(rawImg.diff.Image!.NewPath!)).toBe(true);

    const rewrittenImg = rewriteMediaPathsInResult('diff.getFile', rawImg, (p) => `webview://${p}`) as {
      diff: { Image: { OldUri?: string; NewUri?: string } };
    };
    expect(rewrittenImg.diff.Image.OldUri).toMatch(/^webview:\/\//);
    expect(rewrittenImg.diff.Image.NewUri).toMatch(/^webview:\/\//);

    const rawPixel = await sidecar.request<{
      diffPngPath: string;
      changedPixels: number;
      totalPixels: number;
      changedPercent: number;
    }>('diff.computePixel', {
      repoPath: repoDir,
      path: 'icon.png',
      kind: 'working',
    });
    expect(rawPixel.diffPngPath).toBeTruthy();
    expect(fs.existsSync(rawPixel.diffPngPath)).toBe(true);
    expect(rawPixel.changedPixels).toBe(4);
    expect(rawPixel.changedPercent).toBe(100);

    const rewrittenPixel = rewriteMediaPathsInResult('diff.computePixel', rawPixel, (p) => `webview://${p}`) as {
      diffPngUri?: string;
    };
    expect(rewrittenPixel.diffPngUri).toBe(`webview://${rawPixel.diffPngPath}`);
  });

  it('completes stage, commit, Git Flow init/start/finish, worktree lifecycle, and toolchain checks', async () => {
    await sidecar.request('diff.stage', { repoPath: repoDir, paths: ['main.go', 'hero_stats.csv', 'icon.png'] });
    const commitRes = await sidecar.request<{ hash: string }>('diff.commit', {
      repoPath: repoDir,
      message: 'feat: update text, table, and image',
    });
    expect(commitRes.hash).toBeTruthy();

    const commitsRes = await sidecar.request<{ commits: Array<{ Subject: string }> }>('history.listCommits', {
      repoPath: repoDir,
      limit: 10,
      skip: 0,
    });
    expect(commitsRes.commits[0].Subject).toBe('feat: update text, table, and image');

    // Git Flow full lifecycle
    await sidecar.request('gitflow.init', {
      repoPath: repoDir,
      config: {
        ProductionBranch: 'main',
        DevelopBranch: 'develop',
        FeaturePrefix: 'feature/',
        ReleasePrefix: 'release/',
        HotfixPrefix: 'hotfix/',
        TagPrefix: 'v',
      },
    });
    const flowCfg = await sidecar.request<{ config: { Initialized: boolean; DevelopBranch: string } }>('gitflow.detect', {
      repoPath: repoDir,
    });
    expect(flowCfg.config.Initialized).toBe(true);
    expect(flowCfg.config.DevelopBranch).toBe('develop');

    await sidecar.request('gitflow.start', { repoPath: repoDir, kind: 'feature', name: 'e2e-flow' });
    fs.writeFileSync(path.join(repoDir, 'flow.txt'), 'flow work\n');
    await sidecar.request('diff.stage', { repoPath: repoDir, paths: ['flow.txt'] });
    await sidecar.request('diff.commit', { repoPath: repoDir, message: 'feat(flow): work on feature' });
    await sidecar.request('gitflow.finish', {
      repoPath: repoDir,
      kind: 'feature',
      name: 'e2e-flow',
      deleteBranch: true,
    });

    // Worktree lifecycle
    const wtCreate = await sidecar.request<{ worktree: { Path: string } }>('worktree.create', {
      repoPath: repoDir,
      branch: 'wt-e2e',
      newBranch: true,
      startPoint: 'HEAD',
    });
    expect(wtCreate.worktree.Path).toBeTruthy();
    const wtList = await sidecar.request<{ worktrees: Array<{ Path: string }> }>('worktree.list', {
      repoPath: repoDir,
    });
    expect(wtList.worktrees.length).toBe(2);
    await sidecar.request('worktree.safeRemove', {
      repoPath: repoDir,
      worktreePath: wtCreate.worktree.Path,
      force: false,
    });

    // Auth toolchain & operations
    const tc = await sidecar.request<{ toolchain: { GitVersion: string } }>('auth.toolchainStatus', {});
    expect(tc.toolchain.GitVersion).toBeTruthy();
    const ops = await sidecar.request<{ operations: Record<string, { InProgress: boolean }> }>('repo.scanOperations', {
      paths: [repoDir],
    });
    expect(Boolean(ops.operations[repoDir]?.InProgress)).toBe(false);
  }, 30_000);
});
