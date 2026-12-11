import * as path from 'node:path';

export class EventEmitter<T> {
  private readonly listeners: Array<(e: T) => void> = [];
  readonly event = (listener: (e: T) => void) => {
    this.listeners.push(listener);
    return {
      dispose: () => {
        const idx = this.listeners.indexOf(listener);
        if (idx >= 0) {
          this.listeners.splice(idx, 1);
        }
      },
    };
  };

  fire(data: T): void {
    for (const listener of [...this.listeners]) {
      listener(data);
    }
  }

  dispose(): void {
    this.listeners.length = 0;
  }
}

export enum TreeItemCollapsibleState {
  None = 0,
  Collapsed = 1,
  Expanded = 2,
}

export class ThemeColor {
  constructor(public readonly id: string) {}
}

export class ThemeIcon {
  constructor(
    public readonly id: string,
    public readonly color?: ThemeColor,
  ) {}
}

export class TreeItem {
  id?: string;
  description?: string;
  tooltip?: string;
  contextValue?: string;
  iconPath?: ThemeIcon | Uri;
  command?: { command: string; title: string; arguments?: unknown[] };

  constructor(
    public label: string,
    public collapsibleState: TreeItemCollapsibleState = TreeItemCollapsibleState.None,
  ) {}
}

export class Uri {
  readonly scheme: string;
  readonly authority: string;
  readonly path: string;
  readonly query: string;
  readonly fragment: string;

  private constructor(parts: {
    scheme: string;
    authority?: string;
    path: string;
    query?: string;
    fragment?: string;
  }) {
    this.scheme = parts.scheme;
    this.authority = parts.authority ?? '';
    this.path = parts.path;
    this.query = parts.query ?? '';
    this.fragment = parts.fragment ?? '';
  }

  get fsPath(): string {
    return this.path;
  }

  static file(p: string): Uri {
    return new Uri({ scheme: 'file', path: path.resolve(p) });
  }

  static from(parts: {
    scheme: string;
    authority?: string;
    path?: string;
    query?: string;
    fragment?: string;
  }): Uri {
    return new Uri({
      scheme: parts.scheme,
      authority: parts.authority ?? '',
      path: parts.path ?? '',
      query: parts.query ?? '',
      fragment: parts.fragment ?? '',
    });
  }

  static joinPath(base: Uri, ...segments: string[]): Uri {
    return new Uri({
      scheme: base.scheme,
      authority: base.authority,
      path: path.join(base.path, ...segments),
    });
  }

  toString(): string {
    const queryPart = this.query ? `?${this.query}` : '';
    const fragPart = this.fragment ? `#${this.fragment}` : '';
    return `${this.scheme}://${this.authority}${this.path}${queryPart}${fragPart}`;
  }
}

export const commands = {
  executeCommand: async (..._args: unknown[]): Promise<unknown> => undefined,
  registerCommand: (_id: string, _cb: (...args: unknown[]) => unknown) => ({ dispose: () => {} }),
};

export const window = {
  showInformationMessage: async (..._args: unknown[]): Promise<string | undefined> => undefined,
  showWarningMessage: async (..._args: unknown[]): Promise<string | undefined> => undefined,
  showErrorMessage: async (..._args: unknown[]): Promise<string | undefined> => undefined,
  showInputBox: async (..._args: unknown[]): Promise<string | undefined> => undefined,
  showQuickPick: async (..._args: unknown[]): Promise<unknown> => undefined,
  setStatusBarMessage: (_text: string, _hideAfterTimeout?: number) => ({ dispose: () => {} }),
};

export const env = {
  clipboard: {
    writeText: async (_text: string): Promise<void> => {},
  },
};

export const workspace = {
  openTextDocument: async (uri: Uri) => ({ uri }),
};

export enum ViewColumn {
  Active = -1,
}

export enum TextEditorRevealType {
  InCenter = 2,
}

export class Position {
  constructor(
    public readonly line: number,
    public readonly character: number,
  ) {}
}

export class Range {
  constructor(
    public readonly start: Position,
    public readonly end: Position,
  ) {}
}

export class Selection {
  constructor(
    public readonly anchor: Position,
    public readonly active: Position,
  ) {}
}
