import { EventEmitter } from 'node:events';
import { PassThrough } from 'node:stream';
import { describe, expect, it, vi } from 'vitest';
import type { JsonRpcMessage } from '../shared/protocol.js';
import {
  ContentLengthFramer,
  encodeContentLengthFrame,
  GroveSidecar,
  resolveGroveBinary,
  type SidecarProcessLike,
} from '../src/sidecar.js';

class MockSidecarProcess extends EventEmitter implements SidecarProcessLike {
  readonly stdin = new PassThrough();
  readonly stdout = new PassThrough();
  readonly stderr = new PassThrough();
  readonly received: JsonRpcMessage[] = [];
  private readonly inFramer = new ContentLengthFramer();
  killed = false;

  constructor(private readonly onClientMessage?: (msg: JsonRpcMessage, proc: MockSidecarProcess) => void) {
    super();
    this.stdin.on('data', (chunk: Buffer) => {
      const msgs = this.inFramer.push(chunk);
      for (const msg of msgs) {
        this.received.push(msg);
        this.onClientMessage?.(msg, this);
      }
    });
  }

  sendToClient(msg: object): void {
    this.stdout.write(encodeContentLengthFrame(msg));
  }

  kill(): boolean {
    this.killed = true;
    this.emit('exit', 0, null);
    return true;
  }
}

describe('ContentLengthFramer', () => {
  it('parses frames split across arbitrary 1-byte chunks', () => {
    const framer = new ContentLengthFramer();
    const payload = { jsonrpc: '2.0', id: 1, result: { ok: true } };
    const encoded = encodeContentLengthFrame(payload);

    const parsed: JsonRpcMessage[] = [];
    for (let i = 0; i < encoded.byteLength; i++) {
      parsed.push(...framer.push(encoded.subarray(i, i + 1)));
    }
    expect(parsed).toEqual([payload]);
  });

  it('uses UTF-8 byte length rather than UTF-16 character length for multi-byte payloads', () => {
    const framer = new ContentLengthFramer();
    const payload = {
      jsonrpc: '2.0',
      id: 'utf8',
      result: { message: '松青工作台 🌲 表格差异' },
    };
    const body = Buffer.from(JSON.stringify(payload), 'utf8');
    expect(body.byteLength).toBeGreaterThan(JSON.stringify(payload).length);

    const frame = encodeContentLengthFrame(payload);
    expect(frame.toString('ascii')).toContain(`Content-Length: ${body.byteLength}\r\n\r\n`);

    const half = Math.floor(frame.byteLength / 2);
    expect(framer.push(frame.subarray(0, half))).toEqual([]);
    expect(framer.push(frame.subarray(half))).toEqual([payload]);
  });

  it('decodes multiple back-to-back frames in a single chunk', () => {
    const framer = new ContentLengthFramer();
    const m1 = { jsonrpc: '2.0', id: 1, result: 'first' };
    const m2 = { jsonrpc: '2.0', method: 'watcher.repoChanged', params: { path: '/repo/a' } };
    const combined = Buffer.concat([encodeContentLengthFrame(m1), encodeContentLengthFrame(m2)]);
    expect(framer.push(combined)).toEqual([m1, m2]);
  });

  it('throws on invalid Content-Length headers', () => {
    const framer = new ContentLengthFramer();
    expect(() => framer.push(Buffer.from('Content-Length: -5\r\n\r\n{}', 'ascii'))).toThrow(
      /Invalid Content-Length/,
    );
  });

  it('parses a 1 MB+ frame delivered in 4 KB chunks accurately and quickly', () => {
    const framer = new ContentLengthFramer();
    const bigText = 'x'.repeat(1_200_000);
    const payload = { jsonrpc: '2.0', id: 'big-frame', result: { data: bigText } };
    const encoded = encodeContentLengthFrame(payload);
    const chunkSize = 4 * 1024;
    expect(Math.ceil(encoded.byteLength / chunkSize)).toBeGreaterThanOrEqual(256);

    const start = performance.now();
    const parsed: JsonRpcMessage[] = [];
    for (let offset = 0; offset < encoded.byteLength; offset += chunkSize) {
      parsed.push(...framer.push(encoded.subarray(offset, offset + chunkSize)));
    }
    const elapsedMs = performance.now() - start;

    expect(parsed).toEqual([payload]);
    expect(elapsedMs).toBeLessThan(1_000);
  });

  it('handles LF-only header separators and reset()', () => {
    const framer = new ContentLengthFramer();
    const partial = encodeContentLengthFrame({ jsonrpc: '2.0', id: 1, result: 'stale' });
    expect(framer.push(partial.subarray(0, 10))).toEqual([]);
    framer.reset();

    const body = Buffer.from(JSON.stringify({ jsonrpc: '2.0', id: 2, result: 'fresh' }), 'utf8');
    const lfFrame = Buffer.concat([
      Buffer.from(`Content-Length: ${body.byteLength}\n\n`, 'ascii'),
      body,
    ]);
    expect(framer.push(lfFrame)).toEqual([{ jsonrpc: '2.0', id: 2, result: 'fresh' }]);
  });
});

describe('GroveSidecar JSON-RPC runtime', () => {
  it('handles concurrent out-of-order responses and initialize tempMediaDir', async () => {
    let mockProc!: MockSidecarProcess;
    const delayed: Array<() => void> = [];

    const sidecar = new GroveSidecar({
      resolveBinary: () => '/fake/grove',
      autoRestart: false,
      spawnProcess: () => {
        mockProc = new MockSidecarProcess((msg, proc) => {
          if ('id' in msg && 'method' in msg) {
            if (msg.method === 'initialize') {
              proc.sendToClient({
                jsonrpc: '2.0',
                id: msg.id,
                result: { version: '0.2.0', tempMediaDir: '/tmp/grove-media' },
              });
            } else if (msg.method === 'slow') {
              delayed.push(() =>
                proc.sendToClient({ jsonrpc: '2.0', id: msg.id, result: { order: 'slow-done' } }),
              );
            } else if (msg.method === 'fast') {
              proc.sendToClient({ jsonrpc: '2.0', id: msg.id, result: { order: 'fast-done' } });
            }
          }
        });
        return mockProc;
      },
    });

    const init = await sidecar.start();
    expect(init.tempMediaDir).toBe('/tmp/grove-media');
    expect(sidecar.tempMediaDir).toBe('/tmp/grove-media');

    const pSlow = sidecar.request<{ order: string }>('slow');
    const pFast = sidecar.request<{ order: string }>('fast');

    expect(await pFast).toEqual({ order: 'fast-done' });
    expect(delayed).toHaveLength(1);
    delayed[0]();
    expect(await pSlow).toEqual({ order: 'slow-done' });

    sidecar.dispose();
  });

  it('sends $/cancelRequest and rejects when aborted or cancelled', async () => {
    let mockProc!: MockSidecarProcess;
    const sidecar = new GroveSidecar({
      resolveBinary: () => '/fake/grove',
      autoRestart: false,
      spawnProcess: () => {
        mockProc = new MockSidecarProcess((msg, proc) => {
          if ('id' in msg && 'method' in msg && msg.method === 'initialize') {
            proc.sendToClient({ jsonrpc: '2.0', id: msg.id, result: {} });
          }
        });
        return mockProc;
      },
    });

    await sidecar.start();

    const controller = new AbortController();
    const pending = sidecar.request('diff.getFile', { filePath: 'big.xlsx' }, { id: 'req-42', signal: controller.signal });
    controller.abort();

    await expect(pending).rejects.toThrow(/cancelled/i);
    const cancelMsg = mockProc.received.find(
      (m) => 'method' in m && m.method === '$/cancelRequest',
    );
    expect(cancelMsg).toEqual({
      jsonrpc: '2.0',
      method: '$/cancelRequest',
      params: { id: 'req-42' },
    });

    sidecar.dispose();
  });

  it('handles server->client askpass.prompt as bidirectional request and notification', async () => {
    let mockProc!: MockSidecarProcess;
    const askPassMock = vi.fn().mockResolvedValue({ value: 's3cr3t-token', cancelled: false });

    const sidecar = new GroveSidecar({
      resolveBinary: () => '/fake/grove',
      autoRestart: false,
      onAskPassPrompt: askPassMock,
      spawnProcess: () => {
        mockProc = new MockSidecarProcess((msg, proc) => {
          if ('id' in msg && 'method' in msg) {
            if (msg.method === 'initialize') {
              proc.sendToClient({ jsonrpc: '2.0', id: msg.id, result: {} });
            } else if (msg.method === 'askpass.respond') {
              proc.sendToClient({ jsonrpc: '2.0', id: msg.id, result: { ok: true } });
            }
          }
        });
        return mockProc;
      },
    });

    await sidecar.start();

    // Case 1: Bidirectional JSON-RPC request from server with id
    mockProc.sendToClient({
      jsonrpc: '2.0',
      id: 'ask-1',
      method: 'askpass.prompt',
      params: { prompt: 'Password for https://github.com:', secret: true },
    });

    await vi.waitFor(() => {
      const reply = mockProc.received.find((m) => 'id' in m && m.id === 'ask-1' && 'result' in m);
      expect(reply).toEqual({
        jsonrpc: '2.0',
        id: 'ask-1',
        result: { value: 's3cr3t-token', cancelled: false },
      });
    });

    // Case 2: Notification variant invoking askpass.respond
    mockProc.sendToClient({
      jsonrpc: '2.0',
      method: 'askpass.prompt',
      params: { id: 'prompt-9', prompt: 'Enter SSH passphrase:' },
    });

    await vi.waitFor(() => {
      const respondReq = mockProc.received.find(
        (m) => 'method' in m && m.method === 'askpass.respond',
      );
      expect(respondReq).toMatchObject({
        jsonrpc: '2.0',
        method: 'askpass.respond',
        params: { id: 'prompt-9', value: 's3cr3t-token', cancelled: false },
      });
    });

    // Notifications: watcher.repoChanged and batch.progress
    const repoChanged = vi.fn();
    const batchProgress = vi.fn();
    sidecar.on('repoChanged', repoChanged);
    sidecar.on('batchProgress', batchProgress);

    mockProc.sendToClient({
      jsonrpc: '2.0',
      method: 'watcher.repoChanged',
      params: { path: '/work/grove' },
    });
    mockProc.sendToClient({
      jsonrpc: '2.0',
      method: 'batch.progress',
      params: { done: 3, total: 10, repo: 'grove', status: 'ok' },
    });

    await vi.waitFor(() => {
      expect(repoChanged).toHaveBeenCalledWith('/work/grove');
      expect(batchProgress).toHaveBeenCalledWith({
        done: 3,
        total: 10,
        repo: 'grove',
        status: 'ok',
      });
    });

    sidecar.dispose();
  });

  it('emits diffPreview, workspaceDiscovered, and workspaceRepoUpdated notifications', async () => {
    let mockProc!: MockSidecarProcess;
    const sidecar = new GroveSidecar({
      resolveBinary: () => '/fake/grove',
      autoRestart: false,
      spawnProcess: () => {
        mockProc = new MockSidecarProcess((msg, proc) => {
          if ('id' in msg && 'method' in msg && msg.method === 'initialize') {
            proc.sendToClient({ jsonrpc: '2.0', id: msg.id, result: {} });
          }
        });
        return mockProc;
      },
    });

    await sidecar.start();

    const diffPreview = vi.fn();
    const workspaceDiscovered = vi.fn();
    const workspaceRepoUpdated = vi.fn();
    sidecar.on('diffPreview', diffPreview);
    sidecar.on('workspaceDiscovered', workspaceDiscovered);
    sidecar.on('workspaceRepoUpdated', workspaceRepoUpdated);

    const sampleDiff = {
      Kind: 'text',
      Path: 'src/app.ts',
      OldPath: '',
      Status: 'M',
      IsBinary: false,
      Truncated: false,
      TooLarge: false,
      FileBytes: 120,
      TotalLines: 10,
      Raw: '',
    };
    const sampleRepo = {
      ID: 'r1',
      Name: 'grove',
      Group: 'core',
      Path: '/work/grove',
      Branch: 'main',
      Detached: false,
      HeadSHA: 'abc1234',
      StagedCount: 0,
      UnstagedCount: 1,
      UntrackedCount: 0,
      Ahead: 2,
      Behind: 0,
      WorktreeCount: 1,
      HealthStatus: 'ok',
      LastError: '',
      ScannedAt: '2026-12-11T00:00:00Z',
    };

    mockProc.sendToClient({
      jsonrpc: '2.0',
      method: 'diff.preview',
      params: {
        requestId: 'req-9',
        repoPath: '/work/grove',
        path: 'src/app.ts',
        diff: sampleDiff,
      },
    });
    mockProc.sendToClient({
      jsonrpc: '2.0',
      method: 'workspace.discovered',
      params: { repos: [sampleRepo] },
    });
    mockProc.sendToClient({
      jsonrpc: '2.0',
      method: 'workspace.repoUpdated',
      params: { repo: sampleRepo },
    });

    await vi.waitFor(() => {
      expect(diffPreview).toHaveBeenCalledWith({
        requestId: 'req-9',
        repoPath: '/work/grove',
        path: 'src/app.ts',
        diff: sampleDiff,
      });
      expect(workspaceDiscovered).toHaveBeenCalledWith([sampleRepo]);
      expect(workspaceRepoUpdated).toHaveBeenCalledWith(sampleRepo);
    });

    sidecar.dispose();
  });

  it('handles ssh.consentPrompt bidirectional requests and remote notifications', async () => {
    let mockProc!: MockSidecarProcess;
    const onSSHConsentPrompt = vi.fn().mockResolvedValue({ allowed: true, remember: true });
    const sidecar = new GroveSidecar({
      resolveBinary: () => 'grove',
      autoRestart: false,
      onSSHConsentPrompt,
      spawnProcess: () => {
        mockProc = new MockSidecarProcess((msg, proc) => {
          if ('method' in msg && 'id' in msg && msg.method === 'initialize') {
            proc.sendToClient({ jsonrpc: '2.0', id: msg.id, result: { groveVersion: '0.5.0' } });
          }
        });
        return mockProc;
      },
    });

    const hostsChanged = vi.fn();
    const peerServerChanged = vi.fn();
    const repoChanged = vi.fn();
    sidecar.on('hostsChanged', hostsChanged);
    sidecar.on('peerServerChanged', peerServerChanged);
    sidecar.on('repoChanged', repoChanged);

    await sidecar.start();

    mockProc.sendToClient({
      jsonrpc: '2.0',
      id: 'ssh-consent-1',
      method: 'ssh.consentPrompt',
      params: {
        kind: 'start',
        hostId: 'linux-01',
        hostName: 'Linux Build',
        sshTarget: 'dev@build-01',
      },
    });

    await vi.waitFor(() => {
      expect(onSSHConsentPrompt).toHaveBeenCalledWith(
        expect.objectContaining({ kind: 'start', hostId: 'linux-01' }),
      );
      expect(mockProc.received).toContainEqual({
        jsonrpc: '2.0',
        id: 'ssh-consent-1',
        result: { allowed: true, remember: true },
      });
    });

    mockProc.sendToClient({
      jsonrpc: '2.0',
      method: 'remote/hostsChanged',
      params: { hosts: [{ meta: { id: 'local' }, status: 'online', isLocal: true, repos: [] }] },
    });
    mockProc.sendToClient({
      jsonrpc: '2.0',
      method: 'remote/peerServerChanged',
      params: { status: { running: true, bindStatuses: [], activeClients: [], trustedClients: [], pairing: { active: false } } },
    });
    mockProc.sendToClient({
      jsonrpc: '2.0',
      method: 'repo/changed',
      params: { hostId: 'linux-01', path: '/home/dev/app' },
    });

    await vi.waitFor(() => {
      expect(hostsChanged).toHaveBeenCalledTimes(1);
      expect(peerServerChanged).toHaveBeenCalledWith(expect.objectContaining({ running: true }));
      expect(repoChanged).toHaveBeenCalledWith('/home/dev/app', 'linux-01');
    });

    sidecar.dispose();
  });

  it('terminates child and rejects pending RPCs on framer error and stdin error without unhandled errors (F-23)', async () => {
    const procs: MockSidecarProcess[] = [];
    const sidecar = new GroveSidecar({
      resolveBinary: () => '/fake/grove',
      autoRestart: false,
      spawnProcess: () => {
        const proc = new MockSidecarProcess((msg, p) => {
          if ('id' in msg && 'method' in msg && msg.method === 'initialize') {
            p.sendToClient({ jsonrpc: '2.0', id: msg.id, result: {} });
          }
        });
        procs.push(proc);
        return proc;
      },
    });

    await sidecar.start();
    const protocolErr = vi.fn();
    sidecar.on('protocolError', protocolErr);

    const pendingFrame = sidecar.request('slow');
    procs[0].stdout.write(Buffer.from('Content-Length: -1\r\n\r\n{}', 'ascii'));
    await expect(pendingFrame).rejects.toThrow(/Invalid Content-Length/i);
    expect(protocolErr).toHaveBeenCalledTimes(1);
    expect(procs[0].killed).toBe(true);
    expect(sidecar.currentState).toBe('error');

    // Restart and trigger async stdin EPIPE
    await sidecar.start();
    expect(procs).toHaveLength(2);
    const pendingPipe = sidecar.request('slow');
    procs[1].stdin.emit('error', Object.assign(new Error('write EPIPE'), { code: 'EPIPE' }));
    await expect(pendingPipe).rejects.toThrow(/EPIPE/);
    expect(procs[1].killed).toBe(true);
    expect(sidecar.currentState).toBe('error');

    // Stale stdin error after dispose must not throw unhandled
    sidecar.dispose();
    expect(() => procs[1].stdin.emit('error', new Error('late EPIPE'))).not.toThrow();
  });

  it('spawns a fresh sidecar when restart() is called during an in-flight start() (F-24)', async () => {
    const procs: MockSidecarProcess[] = [];
    const pendingInits: Array<{ proc: MockSidecarProcess; id: string | number }> = [];

    const sidecar = new GroveSidecar({
      resolveBinary: () => '/fake/grove',
      autoRestart: false,
      spawnProcess: () => {
        const proc = new MockSidecarProcess((msg, p) => {
          if ('id' in msg && 'method' in msg && msg.method === 'initialize') {
            pendingInits.push({ proc: p, id: msg.id });
          }
        });
        procs.push(proc);
        return proc;
      },
    });

    const firstStart = sidecar.start();
    await vi.waitFor(() => expect(pendingInits).toHaveLength(1));

    const restarted = sidecar.restart();
    await expect(firstStart).rejects.toThrow(/stopped/i);
    expect(procs[0].killed).toBe(true);

    await vi.waitFor(() => expect(pendingInits).toHaveLength(2));
    pendingInits[1].proc.sendToClient({
      jsonrpc: '2.0',
      id: pendingInits[1].id,
      result: { groveVersion: '2.0.0' },
    });

    const info = await restarted;
    expect(info.groveVersion).toBe('2.0.0');
    expect(sidecar.currentState).toBe('ready');
    expect(sidecar.serverVersion).toBe('2.0.0');

    // Late response on the old process is ignored
    procs[0].sendToClient({ jsonrpc: '2.0', id: pendingInits[0].id, result: { groveVersion: '1.0.0' } });
    expect(sidecar.serverVersion).toBe('2.0.0');

    sidecar.dispose();
  });

  it('coalesces 3 synchronous restart() calls during in-flight start() without resolving stale initInfo while starting (R-10)', async () => {
    const procs: MockSidecarProcess[] = [];
    const pendingInits: Array<{ proc: MockSidecarProcess; id: string | number }> = [];

    const sidecar = new GroveSidecar({
      resolveBinary: () => '/fake/grove',
      autoRestart: false,
      spawnProcess: () => {
        const proc = new MockSidecarProcess((msg, p) => {
          if ('id' in msg && 'method' in msg && msg.method === 'initialize') {
            pendingInits.push({ proc: p, id: msg.id });
          }
        });
        procs.push(proc);
        return proc;
      },
    });

    // Populate initial initInfo = 1.0.0, then crash so a new start() is in flight with stale initInfo present
    const initial = sidecar.start();
    await vi.waitFor(() => expect(pendingInits).toHaveLength(1));
    pendingInits[0].proc.sendToClient({ jsonrpc: '2.0', id: pendingInits[0].id, result: { groveVersion: '1.0.0' } });
    await initial;
    procs[0].emit('exit', 1, null);

    const inflightStart = sidecar.start();
    inflightStart.catch(() => {});
    await vi.waitFor(() => expect(pendingInits).toHaveLength(2));

    // Fire 3 synchronous restart() calls while the second start() is still initializing
    const settled: Array<{ idx: number; state: string; version?: string }> = [];
    const r1 = sidecar.restart();
    const r2 = sidecar.restart();
    const r3 = sidecar.restart();
    r1.then((info) => settled.push({ idx: 1, state: sidecar.currentState, version: info.groveVersion }), () => {});
    r2.then((info) => settled.push({ idx: 2, state: sidecar.currentState, version: info.groveVersion }), () => {});
    r3.then((info) => settled.push({ idx: 3, state: sidecar.currentState, version: info.groveVersion }), () => {});

    await expect(inflightStart).rejects.toThrow(/stopped/i);
    await vi.waitFor(() => expect(pendingInits).toHaveLength(3));
    // Flush extra microtasks: none of r1/r2/r3 may resolve while starting, and only 1 new child spawned
    await Promise.resolve();
    await Promise.resolve();
    expect(procs).toHaveLength(3);
    expect(sidecar.currentState).toBe('starting');
    expect(settled).toEqual([]);

    pendingInits[2].proc.sendToClient({ jsonrpc: '2.0', id: pendingInits[2].id, result: { groveVersion: '2.0.0' } });
    const results = await Promise.all([r1, r2, r3]);
    expect(results.map((r) => r.groveVersion)).toEqual(['2.0.0', '2.0.0', '2.0.0']);
    expect(settled.every((s) => s.state === 'ready' && s.version === '2.0.0')).toBe(true);
    expect(procs).toHaveLength(3);

    // Calling restart() and disposing immediately rejects cleanly
    const disposedRestart = sidecar.restart();
    sidecar.dispose();
    await expect(disposedRestart).rejects.toThrow(/disposed/i);
  });
});

describe('resolveGroveBinary', () => {
  it('follows configured > bundled > workspace > PATH priority', () => {
    expect(
      resolveGroveBinary({
        configuredPath: '/custom/grove',
        extensionPath: '/ext',
        workspacePaths: ['/ws'],
        fileExists: () => true,
      }),
    ).toBe('/custom/grove');

    expect(
      resolveGroveBinary({
        extensionPath: '/ext',
        workspacePaths: ['/ws'],
        platform: 'darwin',
        arch: 'arm64',
        fileExists: (p) => p === '/ext/bin/darwin-arm64/grove',
      }),
    ).toBe('/ext/bin/darwin-arm64/grove');

    expect(
      resolveGroveBinary({
        extensionPath: '/ext',
        workspacePaths: ['/ws'],
        platform: 'darwin',
        arch: 'arm64',
        fileExists: (p) => p === '/ws/bin/grove',
      }),
    ).toBe('/ws/bin/grove');

    expect(
      resolveGroveBinary({
        extensionPath: '/ext',
        workspacePaths: ['/ws'],
        platform: 'win32',
        arch: 'x64',
        fileExists: () => false,
      }),
    ).toBe('grove.exe');
  });
});
