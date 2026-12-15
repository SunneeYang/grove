import { fireEvent, render, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { ROW_KEY_SENTINEL, TableLens } from '../lenses/TableLens';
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

  it('preserves state on same-file refresh and resets state when filePath changes', () => {
    const { rerender } = render(<TableLens table={sampleTable} filePath="config/a.xlsx" />);
    fireEvent.click(screen.getByRole('button', { name: 'Changed Only' }));
    expect(screen.queryByText('Unchanged hero')).toBeNull();

    // Same-file Phase 2 update keeps Changed Only active
    rerender(<TableLens table={{ ...sampleTable }} filePath="config/a.xlsx" />);
    expect(screen.queryByText('Unchanged hero')).toBeNull();

    // Switching to another file resets Changed Only
    rerender(<TableLens table={sampleTable} filePath="config/b.xlsx" />);
    expect(screen.getByText('Unchanged hero')).toBeTruthy();
  });

  it('normalizes Go single-letter statuses (A/D/M/=) and renders cleared cells without old-value fallback (F-08)', () => {
    const goTable: TableDiff = {
      Sheets: [
        {
          Name: 'Items',
          KeyColumn: 'id',
          Columns: [
            { Name: 'id', Status: '=' },
            { Name: 'note', Status: '' },
            { Name: 'added_col', Status: 'A' },
            { Name: 'removed_col', Status: 'D' },
          ],
          Rows: [
            {
              Key: '1',
              OldRow: 1,
              NewRow: 1,
              Status: '=',
              Cells: [
                { Old: '1', New: '1', Changed: false },
                { Old: 'same-row', New: 'same-row', Changed: false },
                { Old: '', New: '', Changed: false },
                { Old: '', New: '', Changed: false },
              ],
            },
            {
              Key: '2',
              OldRow: 2,
              NewRow: 2,
              Status: 'M',
              Cells: [
                { Old: '2', New: '2', Changed: false },
                { Old: 'legacy-note', New: '', Changed: true },
                { Old: '', New: 'x', Changed: true },
                { Old: 'y', New: 'y', Changed: false },
              ],
            },
            {
              Key: '3',
              OldRow: 0,
              NewRow: 3,
              Status: 'A',
              Cells: [
                { Old: '', New: '3', Changed: true },
                { Old: '', New: 'fresh-row', Changed: true },
                { Old: '', New: '', Changed: false },
                { Old: '', New: '', Changed: false },
              ],
            },
            {
              Key: '4',
              OldRow: 4,
              NewRow: 0,
              Status: 'D',
              Cells: [
                { Old: '4', New: '', Changed: true },
                { Old: 'gone-row', New: '', Changed: true },
                { Old: '', New: '', Changed: false },
                { Old: '', New: '', Changed: false },
              ],
            },
          ],
          Added: 1,
          Removed: 1,
          Modified: 1,
          Moved: 0,
        },
      ],
    };

    const { container } = render(<TableLens table={goTable} filePath="items.csv" />);
    expect(container.querySelector('[data-row-status="unchanged"]')).toBeTruthy();
    expect(container.querySelector('[data-row-status="added"]')).toBeTruthy();
    expect(container.querySelector('[data-row-status="removed"]')).toBeTruthy();
    expect(container.querySelector('[data-row-status="modified"]')).toBeTruthy();

    // Cleared cell displays old value struck-through and (empty) instead of showing old value as current
    const modRow = container.querySelector('[data-row-status="modified"]') as HTMLElement;
    expect(modRow.querySelector('.g-cell-old')?.textContent).toBe('legacy-note');
    expect(within(modRow).getByText('(empty)')).toBeTruthy();

    // Changed Only excludes '=' rows while keeping A/D/M rows
    fireEvent.click(screen.getByRole('button', { name: 'Changed Only' }));
    expect(screen.queryByText('same-row')).toBeNull();
    expect(screen.getByText('fresh-row')).toBeTruthy();
    expect(screen.getByText('gone-row')).toBeTruthy();
  });

  it('distinguishes Auto, Row #, and explicit key columns without snapping Row # back (F-18)', () => {
    const onReload = vi.fn();
    const { rerender } = render(
      <TableLens table={sampleTable} filePath="config/hero.csv" onReloadOptions={onReload} />,
    );
    const keySelect = screen.getByLabelText('Key column') as HTMLSelectElement;
    expect(keySelect.value).toBe('auto');
    expect(within(keySelect).getByRole('option', { name: 'Auto (id)' })).toBeTruthy();
    expect(within(keySelect).getByRole('option', { name: 'Row #' })).toBeTruthy();

    fireEvent.change(keySelect, { target: { value: ROW_KEY_SENTINEL } });
    expect(onReload).toHaveBeenLastCalledWith({
      tableFormat: undefined,
      tableKeyColumn: undefined,
      alignByRow: true,
    });
    expect(keySelect.value).toBe(ROW_KEY_SENTINEL);

    // Rerender with KeyColumn still 'id' must keep Row # selected
    rerender(<TableLens table={{ ...sampleTable }} filePath="config/hero.csv" onReloadOptions={onReload} />);
    expect((screen.getByLabelText('Key column') as HTMLSelectElement).value).toBe(ROW_KEY_SENTINEL);

    // Explicit column selection
    fireEvent.change(keySelect, { target: { value: 'col:attack' } });
    expect(onReload).toHaveBeenLastCalledWith({
      tableFormat: undefined,
      tableKeyColumn: 'attack',
      alignByRow: false,
    });

    // Back to Auto
    fireEvent.change(keySelect, { target: { value: 'auto' } });
    expect(onReload).toHaveBeenLastCalledWith({
      tableFormat: undefined,
      tableKeyColumn: undefined,
      alignByRow: false,
    });
  });

  it('does not collide when real columns are named __row__, auto, row, or col:x (R-07)', () => {
    const onReload = vi.fn();
    const trickyTable: TableDiff = {
      Sheets: [
        {
          Name: 'Sheet1',
          KeyColumn: '__row__',
          Columns: [{ Name: '__row__' }, { Name: 'auto' }, { Name: 'row' }, { Name: 'col:x' }],
          Rows: [],
          Added: 0,
          Removed: 0,
          Modified: 0,
          Moved: 0,
        },
      ],
    };

    const { rerender } = render(
      <TableLens table={trickyTable} filePath="tricky.csv" onReloadOptions={onReload} />,
    );
    const keySelect = screen.getByLabelText('Key column') as HTMLSelectElement;
    const values = Array.from(keySelect.options).map((o) => o.value);
    expect(new Set(values).size).toBe(values.length);
    expect(values).toEqual(['auto', 'row', 'col:__row__', 'col:auto', 'col:row', 'col:col:x']);

    for (const colName of ['__row__', 'auto', 'row', 'col:x']) {
      fireEvent.change(keySelect, { target: { value: `col:${colName}` } });
      expect(onReload).toHaveBeenLastCalledWith({
        tableFormat: undefined,
        tableKeyColumn: colName,
        alignByRow: false,
      });
      rerender(
        <TableLens
          table={trickyTable}
          filePath="tricky.csv"
          tableOptions={{ tableKeyColumn: colName, alignByRow: false }}
          onReloadOptions={onReload}
        />,
      );
      expect(keySelect.value).toBe(`col:${colName}`);
    }

    fireEvent.change(keySelect, { target: { value: 'row' } });
    expect(onReload).toHaveBeenLastCalledWith({
      tableFormat: undefined,
      tableKeyColumn: undefined,
      alignByRow: true,
    });
  });

  it('requests raw text on demand for CSV/TSV and skips reload for binary workbooks (F-19)', () => {
    const onReload = vi.fn();
    const { rerender } = render(
      <TableLens table={sampleTable} filePath="config/hero.csv" onReloadOptions={onReload} />,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Raw' }));
    expect(onReload).toHaveBeenCalledTimes(1);
    expect(onReload).toHaveBeenCalledWith(expect.objectContaining({ requestRaw: true }));

    rerender(
      <TableLens table={sampleTable} filePath="config/hero.csv" rawLoading onReloadOptions={onReload} />,
    );
    expect(screen.getByText('Loading raw text...')).toBeTruthy();

    rerender(
      <TableLens table={sampleTable} filePath="config/hero.csv" rawText="" rawLoading={false} onReloadOptions={onReload} />,
    );
    expect(screen.getByText('No raw text diff available.')).toBeTruthy();

    rerender(
      <TableLens table={sampleTable} filePath="config/hero.csv" rawText="id,attack\n102,95" rawLoading={false} onReloadOptions={onReload} />,
    );
    expect(screen.getByText(/102,95/)).toBeTruthy();

    // Binary workbook (.xlsx) does not trigger reload and shows binary message
    onReload.mockClear();
    rerender(
      <TableLens table={sampleTable} filePath="config/hero.XLSX" onReloadOptions={onReload} />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Raw' }));
    expect(onReload).not.toHaveBeenCalled();
    expect(screen.getByText('Raw text preview is not available for binary workbooks.')).toBeTruthy();

    // isBinary flag on non-.xlsx also skips reload
    rerender(
      <TableLens table={sampleTable} filePath="config/data.csv" isBinary onReloadOptions={onReload} />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Raw' }));
    expect(onReload).not.toHaveBeenCalled();
    expect(screen.getByText('Raw text preview is not available for binary workbooks.')).toBeTruthy();
  });
});
