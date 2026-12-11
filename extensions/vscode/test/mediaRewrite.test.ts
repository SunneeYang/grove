import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import { describe, expect, it } from 'vitest';
import { matchGitFlowBranch, validateGitFlowInit } from '../src/gitFlowCommands.js';
import { buildWebviewHtml, rewriteMediaPathsInResult } from '../src/workbenchPanel.js';

describe('rewriteMediaPathsInResult', () => {
  const toWebviewUri = (p: string): string => `https://file+.vscode-resource.vscode-cdn.net${p}`;

  it('rewrites diff.getFile Image OldPath/NewPath/DiffPNGPath to webview URIs without mutating input', () => {
    const original = {
      diff: {
        Kind: 'image',
        Image: {
          OldPath: '/tmp/grove-media/old.png',
          NewPath: '/work/grove/assets/hero.png',
          DiffPNGPath: '/tmp/grove-media/pixel-diff.png',
          ChangedPixels: 42,
        },
      },
    };

    const rewritten = rewriteMediaPathsInResult('diff.getFile', original, toWebviewUri) as {
      diff: { Image: Record<string, unknown> };
    };

    expect(rewritten.diff.Image.OldUri).toBe(
      'https://file+.vscode-resource.vscode-cdn.net/tmp/grove-media/old.png',
    );
    expect(rewritten.diff.Image.NewUri).toBe(
      'https://file+.vscode-resource.vscode-cdn.net/work/grove/assets/hero.png',
    );
    expect(rewritten.diff.Image.DiffPNGUri).toBe(
      'https://file+.vscode-resource.vscode-cdn.net/tmp/grove-media/pixel-diff.png',
    );
    expect(rewritten.diff.Image.ChangedPixels).toBe(42);
    // Input must remain unmodified
    expect((original.diff.Image as Record<string, unknown>).OldUri).toBeUndefined();
  });

  it('rewrites diff.computePixel diffPngPath to diffPngUri', () => {
    const raw = {
      diffPngPath: '/tmp/grove-media/diff-123.png',
      changedPixels: 120,
      totalPixels: 1000,
      changedPercent: 12.0,
    };

    const rewritten = rewriteMediaPathsInResult('diff.computePixel', raw, toWebviewUri) as Record<
      string,
      unknown
    >;

    expect(rewritten.diffPngUri).toBe(
      'https://file+.vscode-resource.vscode-cdn.net/tmp/grove-media/diff-123.png',
    );
    expect(rewritten.changedPercent).toBe(12.0);
  });

  it('passes unrelated RPC methods through unchanged', () => {
    const payload = { commits: [{ Hash: 'abc123' }] };
    expect(rewriteMediaPathsInResult('history.listCommits', payload, toWebviewUri)).toBe(payload);
  });
});

describe('buildWebviewHtml CSP and asset rewriting', () => {
  it('renders graceful themed fallback with strict CSP when dist/webview does not exist', () => {
    const html = buildWebviewHtml({
      cspSource: 'https://vscode-cdn.test',
      distWebviewDir: '/nonexistent/dist/webview',
      toResourceUri: (p) => `https://vscode-cdn.test${p}`,
      title: 'Grove Workbench',
      viewKind: 'workbench',
      nonce: 'test-nonce-123',
    });

    expect(html).toContain("default-src 'none'");
    expect(html).toContain("script-src 'nonce-test-nonce-123' https://vscode-cdn.test");
    expect(html).toContain('img-src https://vscode-cdn.test data: blob:');
    expect(html).toContain('<script nonce="test-nonce-123">');
    expect(html).toContain('Grove Workbench');
  });

  it('rewrites relative asset URLs and injects strict CSP + nonce into built index.html', () => {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'grove-wv-test-'));
    try {
      fs.writeFileSync(
        path.join(tmpDir, 'index.html'),
        '<!doctype html><html><head><link rel="stylesheet" href="./assets/app.css"></head><body><div id="root"></div><script type="module" src="./assets/app.js"></script></body></html>',
      );
      const html = buildWebviewHtml({
        cspSource: 'https://vscode-cdn.test',
        distWebviewDir: tmpDir,
        toResourceUri: (p) => `https://vscode-cdn.test${p}`,
        title: 'Grove Workbench',
        viewKind: 'workbench',
        nonce: 'abc999',
      });

      expect(html).toContain(`href="https://vscode-cdn.test${path.join(tmpDir, 'assets/app.css')}"`);
      expect(html).toContain(
        `<script nonce="abc999" type="module" src="https://vscode-cdn.test${path.join(tmpDir, 'assets/app.js')}"`,
      );
      expect(html).toContain('Content-Security-Policy');
      expect(html).toContain("script-src 'nonce-abc999' https://vscode-cdn.test");
    } finally {
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  });
});

describe('Git Flow pure helpers', () => {
  const cfg = {
    Initialized: true,
    ProductionBranch: 'main',
    DevelopBranch: 'develop',
    FeaturePrefix: 'feature/',
    ReleasePrefix: 'release/',
    HotfixPrefix: 'hotfix/',
    TagPrefix: 'v',
  };

  it('matches feature, release, and hotfix branches and rejects non-flow branches', () => {
    expect(matchGitFlowBranch(cfg, 'feature/mooneye')).toEqual({
      kind: 'feature',
      shortName: 'mooneye',
    });
    expect(matchGitFlowBranch(cfg, 'release/0.5.0')).toEqual({
      kind: 'release',
      shortName: '0.5.0',
    });
    expect(matchGitFlowBranch(cfg, 'hotfix/auth-fix')).toEqual({
      kind: 'hotfix',
      shortName: 'auth-fix',
    });
    expect(matchGitFlowBranch(cfg, 'main')).toBeNull();
    expect(matchGitFlowBranch(cfg, 'feature/')).toBeNull();
  });

  it('validates Git Flow production/develop branch names', () => {
    expect(validateGitFlowInit('main', 'develop')).toBeUndefined();
    expect(validateGitFlowInit('', 'develop')).toMatch(/required/i);
    expect(validateGitFlowInit('main', 'main')).toMatch(/different/i);
  });
});
