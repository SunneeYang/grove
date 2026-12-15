import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { EventEmitter } from 'node:events';
import * as fs from 'node:fs';
import * as path from 'node:path';
import type { Readable, Writable } from 'node:stream';
import type {
  AskPassPromptParams,
  AskPassResponse,
  FileDiff,
  HostSnapshot,
  InitializeResult,
  JsonRpcError,
  JsonRpcMessage,
  JsonRpcNotification,
  JsonRpcRequest,
  JsonRpcResponse,
  PeerHostStatus,
  RepoSummary,
  SSHConsentPromptParams,
  SSHConsentPromptResponse,
} from '../shared/protocol.js';

const MAX_FRAME_BYTES = 64 * 1024 * 1024; // 64 MiB guard against corrupt headers
const BASE_BACKOFF_MS = 1_000;
const MAX_BACKOFF_MS = 30_000;

export type SidecarState = 'stopped' | 'starting' | 'ready' | 'reconnecting' | 'error';

export class JsonRpcClientError extends Error {
  readonly code: number;
  readonly data?: unknown;

  constructor(code: number, message: string, data?: unknown) {
    super(message);
    this.name = 'JsonRpcClientError';
    this.code = code;
    this.data = data;
  }
}

export function encodeContentLengthFrame(message: object): Buffer {
  const body = Buffer.from(JSON.stringify(message), 'utf8');
  const header = Buffer.from(`Content-Length: ${body.byteLength}\r\n\r\n`, 'ascii');
  return Buffer.concat([header, body]);
}

/**
 * Incremental LSP-style Content-Length JSON-RPC 2.0 stream framer.
 * Uses an O(1) chunk queue so multi-MB frames copy at most once on completion,
 * operating strictly on UTF-8 byte lengths across arbitrary chunk boundaries.
 */
export class ContentLengthFramer {
  private chunks: Buffer[] = [];
  private headIdx = 0;
  private headOffset = 0;
  private bufferedBytes = 0;
  private expectedLength: number | null = null;

  push(chunk: Buffer): JsonRpcMessage[] {
    if (chunk.byteLength === 0) {
      return [];
    }
    this.chunks.push(chunk);
    this.bufferedBytes += chunk.byteLength;
    const messages: JsonRpcMessage[] = [];

    while (true) {
      if (this.expectedLength === null) {
        const sep = this.findHeaderEnd();
        if (!sep) {
          break;
        }
        const headerText = this.consumeBytes(sep.index).toString('ascii');
        this.advance(sep.length);
        const contentLength = parseContentLength(headerText);
        if (contentLength === null || contentLength < 0 || contentLength > MAX_FRAME_BYTES) {
          this.reset();
          throw new Error(`Invalid Content-Length header: ${headerText}`);
        }
        this.expectedLength = contentLength;
      }

      if (this.bufferedBytes < this.expectedLength) {
        break;
      }

      const bodySlice = this.consumeBytes(this.expectedLength);
      this.expectedLength = null;

      const parsed = JSON.parse(bodySlice.toString('utf8')) as JsonRpcMessage;
      messages.push(parsed);
    }

    return messages;
  }

  reset(): void {
    this.chunks = [];
    this.headIdx = 0;
    this.headOffset = 0;
    this.bufferedBytes = 0;
    this.expectedLength = null;
  }

  private findHeaderEnd(): { index: number; length: number } | null {
    let pos = 0;
    let b0 = -1;
    let b1 = -1;
    let b2 = -1;
    for (let ci = this.headIdx; ci < this.chunks.length; ci++) {
      const chunk = this.chunks[ci];
      let i = ci === this.headIdx ? this.headOffset : 0;
      const len = chunk.byteLength;
      for (; i < len; i++) {
        const b = chunk[i];
        if (b === 0x0a) {
          if (b2 === 0x0a) {
            return { index: pos - 1, length: 2 };
          }
          if (b2 === 0x0d && b1 === 0x0a && b0 === 0x0d) {
            return { index: pos - 3, length: 4 };
          }
        }
        b0 = b1;
        b1 = b2;
        b2 = b;
        pos += 1;
      }
    }
    return null;
  }

  private consumeBytes(count: number): Buffer {
    if (count === 0) {
      return Buffer.alloc(0);
    }
    const first = this.chunks[this.headIdx];
    const firstAvail = first.byteLength - this.headOffset;
    if (firstAvail >= count) {
      const slice = first.subarray(this.headOffset, this.headOffset + count);
      this.advance(count);
      return slice;
    }
    const out = Buffer.allocUnsafe(count);
    let written = 0;
    while (written < count) {
      const cur = this.chunks[this.headIdx];
      const avail = cur.byteLength - this.headOffset;
      const take = Math.min(avail, count - written);
      cur.copy(out, written, this.headOffset, this.headOffset + take);
      written += take;
      this.advance(take);
    }
    return out;
  }

  private advance(count: number): void {
    let remaining = count;
    this.bufferedBytes -= count;
    while (remaining > 0) {
      const cur = this.chunks[this.headIdx];
      const avail = cur.byteLength - this.headOffset;
      if (remaining < avail) {
        this.headOffset += remaining;
        remaining = 0;
      } else {
        remaining -= avail;
        this.headIdx += 1;
        this.headOffset = 0;
      }
    }
    if (this.headIdx >= this.chunks.length) {
      this.chunks = [];
      this.headIdx = 0;
      this.headOffset = 0;
    } else if (this.headIdx >= 64 && this.headIdx * 2 >= this.chunks.length) {
      this.chunks = this.chunks.slice(this.headIdx);
      this.headIdx = 0;
    }
  }
}

function parseContentLength(headerText: string): number | null {
  const lines = headerText.split(/\r?\n/);
  for (const line of lines) {
    const colon = line.indexOf(':');
    if (colon === -1) {
      continue;
    }
    const name = line.slice(0, colon).trim().toLowerCase();
    if (name === 'content-length') {
      const value = Number.parseInt(line.slice(colon + 1).trim(), 10);
      return Number.isFinite(value) ? value : null;
    }
  }
  return null;
}

export interface BinaryResolutionOptions {
  configuredPath?: string;
  extensionPath?: string;
  workspacePaths?: string[];
  platform?: NodeJS.Platform;
  arch?: string;
  fileExists?: (candidate: string) => boolean;
}

/**
 * Resolves the grove sidecar executable in priority order:
 * 1. Explicit `grove.binaryPath` setting
 * 2. Extension-bundled `bin/<platform>-<arch>/grove[.exe]` or `bin/<platform>/grove[.exe]`
 * 3. Workspace `bin/grove[.exe]`
 * 4. `grove` on `PATH`
 */
export function resolveGroveBinary(opts: BinaryResolutionOptions): string {
  const platform = opts.platform ?? process.platform;
  const arch = opts.arch ?? process.arch;
  const exeName = platform === 'win32' ? 'grove.exe' : 'grove';
  const exists = opts.fileExists ?? isReadableFile;

  const configured = opts.configuredPath?.trim();
  if (configured) {
    return configured;
  }

  const candidates: string[] = [];
  if (opts.extensionPath) {
    candidates.push(
      path.join(opts.extensionPath, 'bin', `${platform}-${arch}`, exeName),
      path.join(opts.extensionPath, 'bin', platform, exeName),
      path.join(opts.extensionPath, 'bin', exeName),
    );
  }
  for (const root of opts.workspacePaths ?? []) {
    candidates.push(path.join(root, 'bin', exeName));
  }

  for (const candidate of candidates) {
    if (exists(candidate)) {
      return candidate;
    }
  }

  return exeName;
}

function isReadableFile(candidate: string): boolean {
  try {
    return fs.statSync(candidate).isFile();
  } catch {
    return false;
  }
}

export interface SidecarProcessLike {
  stdin: Writable;
  stdout: Readable;
  stderr?: Readable;
  kill(signal?: NodeJS.Signals | number): boolean;
  on(event: 'exit', listener: (code: number | null, signal: NodeJS.Signals | null) => void): this;
  on(event: 'error', listener: (err: Error) => void): this;
}

export type AskPassHandler = (params: AskPassPromptParams) => Promise<AskPassResponse>;
export type SSHConsentHandler = (
  params: SSHConsentPromptParams,
) => Promise<SSHConsentPromptResponse>;

export interface SidecarOptions {
  resolveBinary: () => string;
  cwd?: string;
  onAskPassPrompt?: AskPassHandler;
  onSSHConsentPrompt?: SSHConsentHandler;
  logger?: (line: string) => void;
  spawnProcess?: (binary: string, args: string[], cwd?: string) => SidecarProcessLike;
  autoRestart?: boolean;
  requestTimeoutMs?: number;
}

interface PendingRequest {
  method: string;
  resolve: (value: unknown) => void;
  reject: (err: Error) => void;
  timer?: NodeJS.Timeout;
}

export interface BatchProgressNotification {
  done: number;
  total: number;
  repo: string;
  status: string;
}

export interface DiffPreviewNotification {
  requestId: string;
  hostId?: string;
  repoPath: string;
  path: string;
  diff: FileDiff;
}

export class GroveSidecar extends EventEmitter {
  private readonly opts: SidecarOptions;
  private proc: SidecarProcessLike | null = null;
  private readonly framer = new ContentLengthFramer();
  private nextId = 1;
  private readonly pending = new Map<number | string, PendingRequest>();
  private state: SidecarState = 'stopped';
  private disposed = false;
  private intentionalStop = false;
  private restartAttempt = 0;
  private restartTimer: NodeJS.Timeout | null = null;
  private startPromise: Promise<InitializeResult> | null = null;
  private restartPromise: Promise<InitializeResult> | null = null;
  private startGen = 0;
  private initInfo: InitializeResult = {};

  constructor(opts: SidecarOptions) {
    super();
    this.opts = opts;
  }

  get currentState(): SidecarState {
    return this.state;
  }

  get tempMediaDir(): string | undefined {
    return this.initInfo.tempMediaDir;
  }

  get serverVersion(): string | undefined {
    return this.initInfo.groveVersion ?? this.initInfo.version;
  }

  setAskPassHandler(handler: AskPassHandler): void {
    this.opts.onAskPassPrompt = handler;
  }

  setSSHConsentHandler(handler: SSHConsentHandler): void {
    this.opts.onSSHConsentPrompt = handler;
  }

  async start(): Promise<InitializeResult> {
    if (this.disposed) {
      throw new Error('Grove sidecar has been disposed');
    }
    if (this.restartPromise) {
      return this.restartPromise;
    }
    return this.startNow();
  }

  private async startNow(): Promise<InitializeResult> {
    if (this.disposed) {
      throw new Error('Grove sidecar has been disposed');
    }
    if (this.state === 'ready' && this.proc) {
      return this.initInfo;
    }
    if (this.startPromise) {
      return this.startPromise;
    }

    this.clearRestartTimer();
    this.intentionalStop = false;
    this.setState(this.restartAttempt > 0 ? 'reconnecting' : 'starting');

    const gen = ++this.startGen;
    const startRun = this.spawnAndInitialize(gen);
    this.startPromise = startRun;
    try {
      return await startRun;
    } finally {
      if (this.startPromise === startRun) {
        this.startPromise = null;
      }
    }
  }

  restart(): Promise<InitializeResult> {
    if (this.disposed) {
      return Promise.reject(new Error('Grove sidecar has been disposed'));
    }
    this.clearRestartTimer();
    this.restartAttempt = 0;
    const prev = this.startPromise;
    if (prev || this.proc) {
      this.startGen += 1;
      this.startPromise = null;
      this.stopChild(true);
      this.restartPromise = null;
    }
    if (this.restartPromise) {
      return this.restartPromise;
    }
    let run!: Promise<InitializeResult>;
    run = (async (): Promise<InitializeResult> => {
      try {
        if (prev) {
          await prev.catch(() => undefined);
        }
        // Yield one microtask so synchronous restart() bursts coalesce into a single spawn.
        await Promise.resolve();
        while (true) {
          if (this.disposed) {
            throw new Error('Grove sidecar has been disposed');
          }
          if (this.restartPromise && this.restartPromise !== run) {
            return await this.restartPromise;
          }
          try {
            const res = await this.startNow();
            if (this.disposed) {
              throw new Error('Grove sidecar has been disposed');
            }
            if ((this.restartPromise && this.restartPromise !== run) || this.state !== 'ready' || !this.proc) {
              continue;
            }
            return res;
          } catch (err) {
            if (this.disposed) {
              throw new Error('Grove sidecar has been disposed');
            }
            if (this.restartPromise && this.restartPromise !== run) {
              continue;
            }
            throw err;
          }
        }
      } finally {
        if (this.restartPromise === run) {
          this.restartPromise = null;
        }
      }
    })();
    this.restartPromise = run;
    return run;
  }

  dispose(): void {
    this.disposed = true;
    this.startGen += 1;
    this.startPromise = null;
    this.restartPromise = null;
    this.clearRestartTimer();
    this.stopChild(true);
    this.removeAllListeners();
  }

  async request<T = unknown>(
    method: string,
    params?: Record<string, unknown>,
    options?: { id?: string | number; signal?: AbortSignal; timeoutMs?: number },
  ): Promise<T> {
    if (!this.proc && method !== 'initialize') {
      await this.start();
    }
    const proc = this.proc;
    if (!proc) {
      throw new Error('Grove sidecar process is not running');
    }

    const id = options?.id ?? this.nextId++;
    if (options?.signal?.aborted) {
      throw new Error(`Request ${method} aborted`);
    }

    const req: JsonRpcRequest = {
      jsonrpc: '2.0',
      id,
      method,
      ...(params ? { params } : {}),
    };

    return new Promise<T>((resolve, reject) => {
      const timeoutMs = options?.timeoutMs ?? this.opts.requestTimeoutMs ?? 0;
      let timer: NodeJS.Timeout | undefined;
      if (timeoutMs > 0) {
        timer = setTimeout(() => {
          if (this.pending.delete(id)) {
            this.sendNotification('$/cancelRequest', { id });
            reject(new Error(`RPC ${method} timed out after ${timeoutMs}ms`));
          }
        }, timeoutMs);
      }

      const onAbort = (): void => {
        this.cancelRequest(id);
      };

      if (options?.signal) {
        options.signal.addEventListener('abort', onAbort, { once: true });
      }

      this.pending.set(id, {
        method,
        timer,
        resolve: (value) => {
          options?.signal?.removeEventListener('abort', onAbort);
          resolve(value as T);
        },
        reject: (err) => {
          options?.signal?.removeEventListener('abort', onAbort);
          reject(err);
        },
      });

      try {
        this.writeMessage(proc, req);
      } catch (err) {
        this.pending.delete(id);
        if (timer) {
          clearTimeout(timer);
        }
        options?.signal?.removeEventListener('abort', onAbort);
        reject(err instanceof Error ? err : new Error(String(err)));
      }
    });
  }

  cancelRequest(id: number | string): void {
    const entry = this.pending.get(id);
    if (entry) {
      this.pending.delete(id);
      if (entry.timer) {
        clearTimeout(entry.timer);
      }
      entry.reject(new JsonRpcClientError(-32800, `Request ${entry.method} cancelled`));
    }
    this.sendNotification('$/cancelRequest', { id });
  }

  sendNotification(method: string, params?: Record<string, unknown>): void {
    if (!this.proc) {
      return;
    }
    const msg: JsonRpcNotification = {
      jsonrpc: '2.0',
      method,
      ...(params ? { params } : {}),
    };
    try {
      this.writeMessage(this.proc, msg);
    } catch (err) {
      this.log(`Failed to send notification ${method}: ${String(err)}`);
    }
  }

  private async spawnAndInitialize(gen: number): Promise<InitializeResult> {
    const binary = this.opts.resolveBinary();
    this.log(`Spawning sidecar: ${binary} serve --stdio`);
    this.framer.reset();

    const spawner =
      this.opts.spawnProcess ??
      ((bin: string, args: string[], cwd?: string): ChildProcessWithoutNullStreams =>
        spawn(bin, args, {
          cwd,
          stdio: ['pipe', 'pipe', 'pipe'],
          env: process.env,
        }));

    const child = spawner(binary, ['serve', '--stdio'], this.opts.cwd);
    if (this.disposed || gen !== this.startGen) {
      this.killChild(child);
      throw new Error('Grove sidecar start superseded');
    }
    this.proc = child;

    child.stdin.on('error', (err) => {
      if (this.proc !== child || this.intentionalStop || this.disposed) {
        return;
      }
      this.log(`Sidecar stdin error: ${err.message}`);
      this.proc = null;
      this.framer.reset();
      this.killChild(child);
      this.handleUnexpectedDisconnect(err);
    });

    child.stdout.on('data', (chunk: Buffer) => {
      if (this.proc !== child) {
        return;
      }
      try {
        const messages = this.framer.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk));
        for (const msg of messages) {
          this.handleIncomingMessage(child, msg);
        }
      } catch (err) {
        if (this.proc !== child) {
          return;
        }
        const frameErr = err instanceof Error ? err : new Error(String(err));
        this.log(`Sidecar frame error: ${frameErr.message}`);
        this.proc = null;
        this.framer.reset();
        this.killChild(child);
        this.emit('protocolError', err);
        if (!this.disposed && !this.intentionalStop && this.proc === null) {
          this.handleUnexpectedDisconnect(frameErr);
        }
      }
    });

    child.stderr?.on('data', (chunk: Buffer) => {
      const text = chunk.toString('utf8').trim();
      if (text) {
        this.log(`[sidecar stderr] ${text}`);
      }
    });

    child.on('error', (err) => {
      if (this.proc !== child) {
        return;
      }
      this.log(`Sidecar process error: ${err.message}`);
      this.handleUnexpectedDisconnect(err);
    });

    child.on('exit', (code, signal) => {
      if (this.proc !== child) {
        return;
      }
      this.log(`Sidecar exited (code=${String(code)}, signal=${String(signal)})`);
      this.proc = null;
      if (this.intentionalStop || this.disposed) {
        this.rejectAllPending(new Error('Grove sidecar stopped'));
        this.setState('stopped');
        return;
      }
      this.handleUnexpectedDisconnect(
        new Error(`Grove sidecar exited unexpectedly (code=${String(code)}, signal=${String(signal)})`),
      );
    });

    const isStale = (): boolean =>
      this.disposed || this.intentionalStop || gen !== this.startGen || this.proc !== child;

    try {
      const result = await this.request<InitializeResult>('initialize', {
        clientName: 'grove-vscode',
        clientVersion: '0.1.0',
      });
      if (isStale()) {
        if (this.proc === child) {
          this.proc = null;
        }
        this.killChild(child);
        throw new Error('Grove sidecar start superseded');
      }
      this.initInfo = result ?? {};
      this.restartAttempt = 0;
      this.setState('ready');
      this.emit('ready', this.initInfo);
      return this.initInfo;
    } catch (err) {
      if (isStale()) {
        if (this.proc === child) {
          this.proc = null;
        }
        this.killChild(child);
        throw err;
      }
      // Allow sidecars that have not implemented `initialize` (-32601 Method not found) to still work.
      if (err instanceof JsonRpcClientError && err.code === -32601) {
        this.initInfo = {};
        this.restartAttempt = 0;
        this.setState('ready');
        this.emit('ready', this.initInfo);
        return this.initInfo;
      }
      this.setState('error');
      throw err;
    }
  }

  private handleIncomingMessage(child: SidecarProcessLike, msg: JsonRpcMessage): void {
    // 1. Response to an outbound client request
    if ('id' in msg && !('method' in msg)) {
      const response = msg as JsonRpcResponse;
      if (response.id === null || response.id === undefined) {
        return;
      }
      const entry = this.pending.get(response.id);
      if (!entry) {
        return;
      }
      this.pending.delete(response.id);
      if (entry.timer) {
        clearTimeout(entry.timer);
      }
      if (response.error) {
        const rpcErr: JsonRpcError = response.error;
        entry.reject(new JsonRpcClientError(rpcErr.code, rpcErr.message, rpcErr.data));
      } else {
        entry.resolve(response.result);
      }
      return;
    }

    // 2. Bidirectional request from server (has both id and method)
    if ('id' in msg && 'method' in msg) {
      const req = msg as JsonRpcRequest;
      void this.handleServerRequest(child, req);
      return;
    }

    // 3. Server notification (method without id)
    if ('method' in msg) {
      this.handleServerNotification(msg as JsonRpcNotification);
    }
  }

  private async handleServerRequest(child: SidecarProcessLike, req: JsonRpcRequest): Promise<void> {
    if (req.method === 'askpass.prompt') {
      const params = (req.params ?? {}) as unknown as AskPassPromptParams;
      try {
        const answer = this.opts.onAskPassPrompt
          ? await this.opts.onAskPassPrompt(params)
          : { value: '', cancelled: true };
        this.writeMessage(child, {
          jsonrpc: '2.0',
          id: req.id,
          result: answer,
        });
      } catch (err) {
        this.writeMessage(child, {
          jsonrpc: '2.0',
          id: req.id,
          error: {
            code: -32000,
            message: err instanceof Error ? err.message : String(err),
          },
        });
      }
      return;
    }

    if (req.method === 'ssh.consentPrompt') {
      const params = (req.params ?? {}) as unknown as SSHConsentPromptParams;
      try {
        const answer: SSHConsentPromptResponse = this.opts.onSSHConsentPrompt
          ? await this.opts.onSSHConsentPrompt(params)
          : { allowed: false, decision: 'cancel' };
        this.writeMessage(child, {
          jsonrpc: '2.0',
          id: req.id,
          result: answer,
        });
      } catch (err) {
        this.writeMessage(child, {
          jsonrpc: '2.0',
          id: req.id,
          error: {
            code: -32000,
            message: err instanceof Error ? err.message : String(err),
          },
        });
      }
      return;
    }

    this.writeMessage(child, {
      jsonrpc: '2.0',
      id: req.id,
      error: {
        code: -32601,
        message: `Unsupported client method: ${req.method}`,
      },
    });
  }

  private handleServerNotification(note: JsonRpcNotification): void {
    const params = note.params ?? {};
    switch (note.method) {
      case 'watcher.repoChanged':
      case 'repo/changed': {
        const repoPath =
          typeof params.path === 'string'
            ? params.path
            : typeof params.repoPath === 'string'
              ? params.repoPath
              : '';
        const hostId = typeof params.hostId === 'string' && params.hostId ? params.hostId : undefined;
        if (repoPath) {
          if (hostId && hostId !== 'local') {
            this.emit('repoChanged', repoPath, hostId);
          } else {
            this.emit('repoChanged', repoPath);
          }
        }
        break;
      }
      case 'remote/hostsChanged': {
        const hosts = Array.isArray(params.hosts) ? (params.hosts as HostSnapshot[]) : [];
        this.emit('hostsChanged', hosts);
        break;
      }
      case 'remote/peerServerChanged': {
        if (params.status && typeof params.status === 'object') {
          this.emit('peerServerChanged', params.status as PeerHostStatus);
        }
        break;
      }
      case 'batch.progress': {
        const progress = normalizeBatchProgress(params);
        this.emit('batchProgress', progress);
        break;
      }
      case 'diff.preview': {
        const diff = params.diff;
        if (diff && typeof diff === 'object' && !Array.isArray(diff)) {
          const hostId =
            typeof params.hostId === 'string' && params.hostId ? params.hostId : undefined;
          const preview: DiffPreviewNotification = {
            requestId: params.requestId != null ? String(params.requestId) : '',
            ...(hostId ? { hostId } : {}),
            repoPath: typeof params.repoPath === 'string' ? params.repoPath : '',
            path: typeof params.path === 'string' ? params.path : '',
            diff: diff as FileDiff,
          };
          this.emit('diffPreview', preview);
        }
        break;
      }
      case 'workspace.discovered': {
        const repos = Array.isArray(params)
          ? (params as RepoSummary[])
          : Array.isArray(params.repos)
            ? (params.repos as RepoSummary[])
            : [];
        this.emit('workspaceDiscovered', repos);
        break;
      }
      case 'workspace.repoUpdated': {
        const candidate =
          params.repo && typeof params.repo === 'object'
            ? (params.repo as RepoSummary)
            : (params as unknown as RepoSummary);
        if (candidate && typeof candidate.Path === 'string' && candidate.Path) {
          this.emit('workspaceRepoUpdated', candidate);
        }
        break;
      }
      case 'askpass.prompt': {
        // Notification variant: prompt user and send answer back via `askpass.respond`.
        const askParams = params as AskPassPromptParams;
        const promptId = askParams.id ?? askParams.promptId ?? '';
        void (async () => {
          const answer = this.opts.onAskPassPrompt
            ? await this.opts.onAskPassPrompt(askParams)
            : { value: '', cancelled: true };
          try {
            await this.request('askpass.respond', {
              id: promptId,
              value: answer.value,
              cancelled: Boolean(answer.cancelled),
            });
          } catch (err) {
            this.log(`askpass.respond failed: ${String(err)}`);
          }
        })();
        break;
      }
      default:
        this.emit('notification', note.method, params);
        break;
    }
  }

  private handleUnexpectedDisconnect(err: Error): void {
    this.rejectAllPending(err);
    if (this.disposed || this.opts.autoRestart === false) {
      this.setState('error');
      return;
    }

    this.restartAttempt += 1;
    const delayMs = Math.min(BASE_BACKOFF_MS * 2 ** (this.restartAttempt - 1), MAX_BACKOFF_MS);
    this.setState('reconnecting');
    this.log(`Scheduling sidecar restart #${this.restartAttempt} in ${delayMs}ms`);
    this.clearRestartTimer();
    this.restartTimer = setTimeout(() => {
      this.restartTimer = null;
      if (this.disposed) {
        return;
      }
      void this.start().catch((restartErr) => {
        this.log(`Sidecar restart failed: ${String(restartErr)}`);
      });
    }, delayMs);
  }

  private stopChild(intentional: boolean): void {
    this.intentionalStop = intentional;
    const child = this.proc;
    this.proc = null;
    this.framer.reset();
    if (child) {
      this.killChild(child);
    }
    this.rejectAllPending(new Error('Grove sidecar stopped'));
    if (intentional) {
      this.setState('stopped');
    }
  }

  private killChild(child: SidecarProcessLike): void {
    try {
      child.kill('SIGTERM');
    } catch {
      // Process already exited.
    }
  }

  private rejectAllPending(err: Error): void {
    for (const [, entry] of this.pending) {
      if (entry.timer) {
        clearTimeout(entry.timer);
      }
      entry.reject(err);
    }
    this.pending.clear();
  }

  private clearRestartTimer(): void {
    if (this.restartTimer) {
      clearTimeout(this.restartTimer);
      this.restartTimer = null;
    }
  }

  private writeMessage(child: SidecarProcessLike, payload: object): void {
    child.stdin.write(encodeContentLengthFrame(payload));
  }

  private setState(next: SidecarState): void {
    if (this.state === next) {
      return;
    }
    this.state = next;
    this.emit('stateChanged', next);
  }

  private log(line: string): void {
    this.opts.logger?.(line);
  }
}

function normalizeBatchProgress(params: Record<string, unknown>): BatchProgressNotification {
  if (typeof params.done === 'number' && typeof params.total === 'number') {
    return {
      done: params.done,
      total: params.total,
      repo: typeof params.repo === 'string' ? params.repo : '',
      status: typeof params.status === 'string' ? params.status : '',
    };
  }
  // Support Go model.BatchProgress serialization shape as well.
  const item = (params.Item ?? {}) as Record<string, unknown>;
  const repo =
    typeof item.RepoName === 'string' && item.RepoName
      ? item.RepoName
      : typeof item.RepoPath === 'string'
        ? item.RepoPath
        : '';
  const status =
    typeof item.Error === 'string' && item.Error
      ? `error: ${item.Error}`
      : item.Skipped
        ? 'skipped'
        : 'ok';
  return {
    done: typeof params.Completed === 'number' ? params.Completed : 0,
    total: typeof params.Total === 'number' ? params.Total : 0,
    repo,
    status,
  };
}
