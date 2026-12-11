import { fireEvent, render, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { TableLens } from '../lenses/TableLens';
import type { TableDiff, WebviewToHostMessage } from '../types';

const sampleTable: TableDiff = {
  Sheets: [
    {
      Name: 'HeroConfig',
      HeaderMode: 'mova',
      KeyColumn: 'id',
      Columns: [
        { Name: 'id', HeaderRows: ['id', 'int', 'client+server', 'Hero primary key'] },
        { Name: 'attack', HeaderRows: ['attack', 'int', 'server', 'Base attack damage'] },
        { Name: 'notes', HeaderRows: ['notes', 'string', 'editor', 'Designer note'] },
      ],
      Rows: [
        {
          Key: '101',
          OldRow: 5,
          NewRow: 5,
          Status: '',
          Cells: [
            { Old: '101', New: '101', Changed: false },
            { Old: '50', New: '50', Changed: false },
            { Old: 'Unchanged hero', New: 'Unchanged hero', Changed: false },
          ],
        },
        {
          Key: '102',
          OldRow: 6,
          NewRow: 8,
          Status: 'modified',
          Moved: true,
          Cells: [
            { Old: '102', New: '102', Changed: false },
            { Old: '75', New: '95', Changed: true },
            { Old: 'Balanced', New: 'Balanced', Changed: false },
          ],
        },
      ],
      Added: 0,
      Removed: 0,
      Modified: 1,
      Moved: 1,
    },
  ],
};

describe('TableLens', () => {
  it('filters unchanged rows with Changed Only and opens Cell Inspector with Mova metadata & copy actions', () => {
    const posted: WebviewToHostMessage[] = [];
    window.acquireVsCodeApi = () => ({
      postMessage: vi.fn((m: WebviewToHostMessage) => posted.push(m)),
      getState: () => undefined,
      setState: () => {},
    });

    render(<TableLens table={sampleTable} filePath="config/hero.xlsx" />);

    // Both rows initially visible
    expect(screen.getByText('Unchanged hero')).toBeTruthy();
    expect(screen.getByText('95')).toBeTruthy();
    expect(screen.getByText('↕ #6→#8')).toBeTruthy();

    // Toggle Changed Only -> unchanged row disappears
    fireEvent.click(screen.getByRole('button', { name: 'Changed Only' }));
    expect(screen.queryByText('Unchanged hero')).toBeNull();
    expect(screen.getByText('95')).toBeTruthy();

    // Click modified cell -> Cell Inspector slides up with Mova meta and copy buttons
    fireEvent.click(screen.getByText('95'));
    const inspector = screen.getByRole('region', { name: 'Cell Inspector' });
    expect(inspector).toBeTruthy();
    expect(within(inspector).getByText('Base attack damage')).toBeTruthy();
    expect(within(inspector).getByText('server')).toBeTruthy();

    fireEvent.click(within(inspector).getByRole('button', { name: 'Copy New' }));
    fireEvent.click(within(inspector).getByRole('button', { name: 'Copy Old' }));

    expect(posted).toContainEqual({
      type: 'copyText',
      text: '95',
      label: 'new cell value',
    });
    expect(posted).toContainEqual({
      type: 'copyText',
      text: '75',
      label: 'old cell value',
    });
  });
});
