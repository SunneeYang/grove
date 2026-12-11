import { useState } from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { SemanticAstLens } from '../lenses/SemanticAstLens';
import type { DiffViewOptions, FileDiff } from '../types';

const sampleDiff: FileDiff = {
  Kind: 'text',
  Path: 'src/engine.ts',
  Hunks: [
    {
      Header: '@@ -1,2 +1,2 @@',
      Scope: 'formatOnly',
      OldStart: 1,
      OldCount: 2,
      NewStart: 1,
      NewCount: 2,
      Lines: [
        { Kind: 'deletion', Text: 'const a=1;', OldLine: 1, NewLine: 0 },
        { Kind: 'addition', Text: 'const a = 1;', OldLine: 0, NewLine: 1 },
      ],
    },
    {
      Header: '@@ -10,1 +10,1 @@',
      Scope: 'commentOnly',
      OldStart: 10,
      OldCount: 1,
      NewStart: 10,
      NewCount: 1,
      Lines: [
        { Kind: 'addition', Text: '// updated comment', OldLine: 0, NewLine: 10 },
      ],
    },
    {
      Header: '@@ -20,1 +20,1 @@',
      Scope: 'logicChange',
      OldStart: 20,
      OldCount: 1,
      NewStart: 20,
      NewCount: 1,
      Lines: [
        { Kind: 'addition', Text: 'return computeScore() * 2;', OldLine: 0, NewLine: 20 },
      ],
    },
  ],
  Structure: {
    Language: 'typescript',
    FormattingHunks: [0],
    CommentHunks: [1],
    Moves: [
      {
        Kind: 'function',
        Name: 'computeScore',
        OldStart: 30,
        OldEnd: 42,
        NewStart: 80,
        NewEnd: 92,
        Modified: true,
        HunkLines: [
          { Kind: 'deletion', Text: 'return base;', OldLine: 35, NewLine: 0 },
          { Kind: 'addition', Text: 'return base + bonus;', OldLine: 0, NewLine: 85 },
        ],
      },
    ],
  },
};

function Harness({ diff }: { diff: FileDiff }) {
  const [opts, setOpts] = useState<DiffViewOptions>({
    ignoreWhitespace: false,
    showInvisibles: false,
    wordWrap: false,
    contextLines: 3,
    fullFile: false,
    sideBySide: false,
    hideFormatting: false,
    hideComments: false,
  });
  return (
    <SemanticAstLens
      repoPath="/repos/grove"
      target={{ filePath: diff.Path, staged: false }}
      diff={diff}
      options={opts}
      onUpdateOptions={(p) => setOpts((prev) => ({ ...prev, ...p }))}
    />
  );
}

describe('SemanticAstLens', () => {
  it('filters formatting and comment hunks via Hide Fmt / Hide Cmt and expands Moved Block cards', () => {
    render(<Harness diff={sampleDiff} />);

    // All three hunks initially visible
    expect(screen.getByText('const a = 1;')).toBeTruthy();
    expect(screen.getByText('// updated comment')).toBeTruthy();
    expect(screen.getByText('return computeScore() * 2;')).toBeTruthy();

    // Hide Fmt hides hunk 0
    fireEvent.click(screen.getByRole('button', { name: 'Hide Fmt' }));
    expect(screen.queryByText('const a = 1;')).toBeNull();
    expect(screen.getByText('// updated comment')).toBeTruthy();
    expect(screen.getByText('1 hunk(s) hidden')).toBeTruthy();

    // Hide Cmt hides hunk 1 too
    fireEvent.click(screen.getByRole('button', { name: 'Hide Cmt' }));
    expect(screen.queryByText('// updated comment')).toBeNull();
    expect(screen.getByText('2 hunk(s) hidden')).toBeTruthy();
    expect(screen.getByText('return computeScore() * 2;')).toBeTruthy();

    // Moved Block Compare with original expands inline card
    expect(screen.queryByTestId('moved-block-card-0')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Compare with original' }));
    expect(screen.getByTestId('moved-block-card-0')).toBeTruthy();
    expect(screen.getByText('return base + bonus;')).toBeTruthy();
  });

  it('supports Semantic key-path delta mode for structured JSON/YAML/TOML diffs', () => {
    const jsonDiff: FileDiff = {
      Kind: 'text',
      Path: 'config.json',
      Hunks: [],
      SemanticData: {
        Format: 'json',
        Added: 0,
        Removed: 0,
        Modified: 1,
        Entries: [
          {
            Path: 'ui.font_size',
            Status: 'modified',
            OldValue: '12',
            NewValue: '15',
          },
        ],
      },
    };
    render(<Harness diff={jsonDiff} />);
    expect(screen.getByText('ui.font_size')).toBeTruthy();
    expect(screen.getByText('12')).toBeTruthy();
    expect(screen.getByText('15')).toBeTruthy();
  });
});
