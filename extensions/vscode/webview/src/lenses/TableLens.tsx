import { useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import { CloseIcon } from '../icons/GroveIcons';
import {
  normalizeDiffStatus,
  type TableColumn,
  type TableDiff,
  type TableReloadOptions,
  type TableRow,
} from '../types';
import { copyText } from '../vscodeApi';

export const AUTO_KEY_VALUE = 'auto';
export const ROW_KEY_SENTINEL = 'row';
export const COL_KEY_PREFIX = 'col:';
const BINARY_WORKBOOK_RE = /\.(xlsx|xls|xlsm|xlsb|ods)$/i;

function keyValueFromOpts(opts?: TableReloadOptions): string {
  if (opts?.alignByRow) return ROW_KEY_SENTINEL;
  if (opts?.tableKeyColumn) return `${COL_KEY_PREFIX}${opts.tableKeyColumn}`;
  return AUTO_KEY_VALUE;
}

function parseKeyValue(val: string): { tableKeyColumn: string | undefined; alignByRow: boolean } {
  if (val === ROW_KEY_SENTINEL) return { tableKeyColumn: undefined, alignByRow: true };
  if (val.startsWith(COL_KEY_PREFIX)) {
    return { tableKeyColumn: val.slice(COL_KEY_PREFIX.length), alignByRow: false };
  }
  return { tableKeyColumn: undefined, alignByRow: false };
}

export interface TableLensProps {
  table: TableDiff;
  rawText?: string;
  isBinary?: boolean;
  rawLoading?: boolean;
  filePath: string;
  enhancing?: boolean;
  tableOptions?: TableReloadOptions;
  onReloadOptions?: (opts: TableReloadOptions) => void;
}

const FORMAT_OPTIONS = [
  { value: 'auto', label: 'Auto' },
  { value: 'mova', label: 'Mova 4-row' },
  { value: 'standard', label: 'Standard' },
  { value: 'vertical', label: 'Vertical' },
  { value: 'headerless', label: 'Headerless' },
] as const;

type InspectedCell = {
  row: TableRow;
  colIndex: number;
  column: TableColumn;
};

function getColumnHeaderRows(col: TableColumn): string[] {
  if (col.HeaderRows && col.HeaderRows.length > 0) return col.HeaderRows;
  if (col.ColumnDesc) return [col.Name, ...col.ColumnDesc.split('\n')];
  return [col.Name];
}

export function TableLens({
  table,
  rawText,
  isBinary = false,
  rawLoading = false,
  filePath,
  enhancing = false,
  tableOptions,
  onReloadOptions,
}: TableLensProps) {
  const [sheetIdx, setSheetIdx] = useState(0);
  const [format, setFormat] = useState<string>(() => tableOptions?.tableFormat ?? 'auto');
  const [keyCol, setKeyCol] = useState<string>(() => keyValueFromOpts(tableOptions));
  const [changedOnly, setChangedOnly] = useState(false);
  const [viewMode, setViewMode] = useState<'table' | 'raw'>('table');
  const [rawRequested, setRawRequested] = useState(false);
  const [inspected, setInspected] = useState<InspectedCell | null>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const prevFilePathRef = useRef(filePath);
  const savedScrollRef = useRef({ top: 0, left: 0 });

  // Preserve scroll position on Phase 1 -> Phase 2 upgrade or SWR refresh for the same file.
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (prevFilePathRef.current !== filePath) {
      prevFilePathRef.current = filePath;
      savedScrollRef.current = { top: 0, left: 0 };
      setSheetIdx(0);
      setFormat(tableOptions?.tableFormat ?? 'auto');
      setKeyCol(keyValueFromOpts(tableOptions));
      setChangedOnly(false);
      setViewMode('table');
      setRawRequested(false);
      setInspected(null);
      if (el) {
        el.scrollTop = 0;
        el.scrollLeft = 0;
      }
      return;
    }
    if (el) {
      if (savedScrollRef.current.top > 0 && el.scrollTop !== savedScrollRef.current.top) {
        el.scrollTop = savedScrollRef.current.top;
      }
      if (savedScrollRef.current.left > 0 && el.scrollLeft !== savedScrollRef.current.left) {
        el.scrollLeft = savedScrollRef.current.left;
      }
    }
  }, [table, filePath]);

  const sheets = table.Sheets ?? [];
  const activeSheet = sheets[Math.min(sheetIdx, Math.max(0, sheets.length - 1))];

  const { visibleColumns, visibleRows, maxHeaderRows } = useMemo(() => {
    if (!activeSheet) {
      return { visibleColumns: [] as Array<{ col: TableColumn; idx: number }>, visibleRows: [] as TableRow[], maxHeaderRows: 1 };
    }
    const cols = activeSheet.Columns ?? [];
    const rows = activeSheet.Rows ?? [];
    let maxH = 1;
    for (const c of cols) {
      maxH = Math.max(maxH, getColumnHeaderRows(c).length);
    }

    const filteredRows = changedOnly
      ? rows.filter(
          (r) =>
            normalizeDiffStatus(r.Status) !== 'unchanged' ||
            Boolean(r.Moved) ||
            r.Cells.some((c) => c.Changed),
        )
      : rows;

    const colEntries = cols.map((col, idx) => ({ col, idx }));
    const filteredCols = changedOnly
      ? colEntries.filter(({ col, idx }) => {
          if (normalizeDiffStatus(col.Status) !== 'unchanged') return true;
          if (idx === 0 || col.Name === activeSheet.KeyColumn) return true;
          return filteredRows.some((r) => r.Cells[idx]?.Changed);
        })
      : colEntries;

    return {
      visibleColumns: filteredCols,
      visibleRows: filteredRows,
      maxHeaderRows: maxH,
    };
  }, [activeSheet, changedOnly]);

  const rowVirtualizer = useVirtualizer({
    count: visibleRows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 26,
    overscan: 16,
  });

  if (table.Error) {
    return (
      <div className="g-empty">
        <strong>Unable to diff table</strong>
        <span>{table.Error}</span>
      </div>
    );
  }

  if (table.TooLarge) {
    return (
      <div className="g-empty">
        <strong>Table exceeds size limit</strong>
        <span>Open in raw mode or native editor to inspect {filePath}.</span>
      </div>
    );
  }

  const activeFormat = tableOptions !== undefined ? (tableOptions.tableFormat ?? 'auto') : format;
  const activeKey = tableOptions !== undefined ? keyValueFromOpts(tableOptions) : keyCol;
  const isBinaryWorkbook = Boolean(isBinary || BINARY_WORKBOOK_RE.test(filePath));
  const totalColWidth = 76 + visibleColumns.length * 168;

  const emitReload = (next: { format?: string; key?: string; requestRaw?: boolean }) => {
    const fmt = next.format ?? activeFormat;
    const key = next.key ?? activeKey;
    const wantRaw = next.requestRaw ?? (tableOptions?.requestRaw || rawRequested);
    const { tableKeyColumn, alignByRow } = parseKeyValue(key);
    onReloadOptions?.({
      tableFormat: fmt === 'auto' ? undefined : fmt,
      tableKeyColumn,
      alignByRow,
      ...(wantRaw ? { requestRaw: true } : {}),
    });
  };

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
      {/* Lens controls bar */}
      <div
        className="g-lens-bar"
        role="toolbar"
        aria-label="Table diff controls"
        style={{
          height: 'auto',
          minHeight: 'var(--g-subheader-h)',
          flexWrap: 'wrap',
          padding: '4px 10px',
          gap: '4px 8px',
        }}
      >
        <div className="g-toolbar-group" style={{ gap: 5, flexWrap: 'wrap' }}>
          {sheets.length > 0 ? (
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: 3, fontSize: 11, color: 'var(--g-fg-2)', flexShrink: 1, minWidth: 0 }}>
              <span>Sheet</span>
              <select
                aria-label="Sheet"
                className="g-select"
                style={{ maxWidth: 94 }}
                value={sheetIdx}
                onChange={(e) => {
                  setSheetIdx(Number(e.target.value));
                  setInspected(null);
                }}
              >
                {sheets.map((s, i) => (
                  <option key={s.Name || i} value={i}>
                    {s.Name || `Sheet ${i + 1}`}
                  </option>
                ))}
              </select>
            </label>
          ) : null}

          <label style={{ display: 'inline-flex', alignItems: 'center', gap: 3, fontSize: 11, color: 'var(--g-fg-2)', flexShrink: 1, minWidth: 0 }}>
            <span>Format</span>
            <select
              aria-label="Format"
              className="g-select"
              style={{ maxWidth: 74 }}
              value={activeFormat}
              onChange={(e) => {
                const next = e.target.value;
                setFormat(next);
                emitReload({ format: next });
              }}
            >
              {FORMAT_OPTIONS.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {opt.label}
                </option>
              ))}
            </select>
          </label>

          {activeSheet ? (
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: 3, fontSize: 11, color: 'var(--g-fg-2)', flexShrink: 1, minWidth: 0 }}>
              <span>Key</span>
              <select
                aria-label="Key column"
                className="g-select"
                style={{ maxWidth: 82 }}
                value={activeKey}
                onChange={(e) => {
                  const next = e.target.value;
                  setKeyCol(next);
                  emitReload({ key: next });
                }}
              >
                <option value={AUTO_KEY_VALUE}>
                  {activeSheet.KeyColumn ? `Auto (${activeSheet.KeyColumn})` : 'Auto'}
                </option>
                <option value={ROW_KEY_SENTINEL}>Row #</option>
                {(activeSheet.Columns ?? []).map((c, idx) => (
                  <option key={`${c.Name}-${idx}`} value={`${COL_KEY_PREFIX}${c.Name}`}>
                    {c.Name}
                  </option>
                ))}
              </select>
            </label>
          ) : null}

          <button
            type="button"
            className={`g-toolbar-btn ${changedOnly ? 'g-badge--pine' : ''}`}
            aria-pressed={changedOnly}
            onClick={() => setChangedOnly((v) => !v)}
          >
            Changed Only
          </button>
        </div>

        <div className="g-toolbar-group" style={{ gap: 6 }}>
          {enhancing ? (
            <span className="g-badge g-badge--pine" role="status" aria-live="polite">
              Enhancing…
            </span>
          ) : null}
          {activeSheet ? (
            <div className="g-toolbar-group" style={{ gap: 4 }}>
              {activeSheet.Added > 0 ? <span className="g-badge g-badge--add">+{activeSheet.Added}</span> : null}
              {activeSheet.Removed > 0 ? <span className="g-badge g-badge--del">-{activeSheet.Removed}</span> : null}
              {activeSheet.Modified > 0 ? <span className="g-badge g-badge--mod">~{activeSheet.Modified}</span> : null}
              {activeSheet.Moved > 0 ? <span className="g-badge g-badge--move">↕{activeSheet.Moved}</span> : null}
            </div>
          ) : null}
          <div className="g-segmented" role="group" aria-label="Table view mode">
            <button
              type="button"
              className={viewMode === 'table' ? 'is-active' : ''}
              onClick={() => setViewMode('table')}
            >
              Table
            </button>
            <button
              type="button"
              className={viewMode === 'raw' ? 'is-active' : ''}
              onClick={() => {
                setViewMode('raw');
                if (!isBinaryWorkbook && !rawText && !tableOptions?.requestRaw && !rawRequested && onReloadOptions) {
                  setRawRequested(true);
                  emitReload({ requestRaw: true });
                }
              }}
            >
              Raw
            </button>
          </div>
        </div>
      </div>

      {viewMode === 'raw' ? (
        <pre
          className="g-mono"
          style={{
            flex: 1,
            margin: 0,
            padding: 12,
            overflow: 'auto',
            whiteSpace: 'pre',
            color: 'var(--g-fg-1)',
          }}
        >
          {isBinaryWorkbook
            ? 'Raw text preview is not available for binary workbooks.'
            : rawText
              ? rawText
              : rawLoading
                ? 'Loading raw text...'
                : 'No raw text diff available.'}
        </pre>
      ) : !activeSheet || visibleRows.length === 0 ? (
        <div className="g-empty">
          <span>{changedOnly ? 'No changed rows in this sheet.' : 'Sheet has no rows.'}</span>
        </div>
      ) : (
        <div
          ref={scrollRef}
          style={{ flex: 1, minHeight: 0, overflow: 'auto', position: 'relative' }}
          onScroll={(e) => {
            savedScrollRef.current = {
              top: e.currentTarget.scrollTop,
              left: e.currentTarget.scrollLeft,
            };
          }}
        >
          <div style={{ minWidth: totalColWidth, position: 'relative' }}>
            {/* Sticky multi-row header (supports Mova 4-row headers) */}
            <div
              style={{
                position: 'sticky',
                top: 0,
                zIndex: 4,
                background: 'var(--g-bg-panel)',
                borderBottom: '1px solid var(--g-border-strong)',
              }}
            >
              {Array.from({ length: maxHeaderRows }, (_, hRowIdx) => (
                <div key={hRowIdx} style={{ display: 'flex' }}>
                  <div
                    className="g-table-cell"
                    style={{
                      width: 76,
                      flexShrink: 0,
                      color: 'var(--g-fg-3)',
                      fontWeight: hRowIdx === 0 ? 600 : 400,
                      fontSize: hRowIdx === 0 ? 11 : 10.5,
                    }}
                  >
                    {hRowIdx === 0 ? 'Row' : hRowIdx === 1 ? 'Meta' : ''}
                  </div>
                  {visibleColumns.map(({ col, idx }) => {
                    const headers = getColumnHeaderRows(col);
                    const text = headers[hRowIdx] ?? '';
                    const oldText = col.OldHeaderRows?.[hRowIdx];
                    const headerChanged = oldText !== undefined && oldText !== text;
                    const colStatus = normalizeDiffStatus(col.Status);
                    return (
                      <div
                        key={`${col.Name}-${idx}`}
                        className="g-table-cell"
                        style={{
                          width: 168,
                          flexShrink: 0,
                          fontWeight: hRowIdx === 0 ? 600 : 400,
                          color:
                            colStatus === 'added'
                              ? 'var(--g-add)'
                              : colStatus === 'removed'
                                ? 'var(--g-del)'
                                : hRowIdx === 0
                                  ? 'var(--g-fg-1)'
                                  : 'var(--g-fg-3)',
                          fontSize: hRowIdx === 0 ? 11.5 : 10.5,
                        }}
                        title={col.ColumnDesc || text}
                      >
                        {headerChanged ? (
                          <>
                            <span className="g-cell-old">{oldText}</span>
                            <span className="g-cell-new">{text}</span>
                          </>
                        ) : (
                          text
                        )}
                      </div>
                    );
                  })}
                </div>
              ))}
            </div>

            {/* Virtualized rows */}
            <div
              style={{
                height: rowVirtualizer.getTotalSize(),
                position: 'relative',
              }}
            >
              {rowVirtualizer.getVirtualItems().map((vRow) => {
                const row = visibleRows[vRow.index];
                const rowStatus = normalizeDiffStatus(row.Status);
                const rowBg =
                  rowStatus === 'added'
                    ? 'var(--g-add-bg)'
                    : rowStatus === 'removed'
                      ? 'var(--g-del-bg)'
                      : undefined;
                const isSelectedRow = inspected?.row === row;

                return (
                  <div
                    key={`${row.Key}-${row.OldRow}-${row.NewRow}-${vRow.index}`}
                    data-row-status={rowStatus}
                    style={{
                      position: 'absolute',
                      top: 0,
                      left: 0,
                      width: '100%',
                      height: vRow.size,
                      transform: `translateY(${vRow.start}px)`,
                      display: 'flex',
                      background: isSelectedRow ? 'var(--g-pine-soft)' : rowBg,
                    }}
                  >
                    <div
                      className="g-table-cell"
                      style={{
                        width: 76,
                        flexShrink: 0,
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 4,
                        color: 'var(--g-fg-3)',
                      }}
                    >
                      <span>{row.NewRow > 0 ? row.NewRow : row.OldRow}</span>
                      {row.Moved ? (
                        <span
                          className="g-badge g-badge--move"
                          title={`Moved from row ${row.OldRow} to ${row.NewRow}`}
                        >
                          ↕ #{row.OldRow}→#{row.NewRow}
                        </span>
                      ) : null}
                    </div>
                    {visibleColumns.map(({ col, idx }) => {
                      const cell = row.Cells[idx] ?? { Old: '', New: '', Changed: false };
                      const isInspectedCell = isSelectedRow && inspected?.colIndex === idx;
                      return (
                        <div
                          key={`${col.Name}-${idx}`}
                          role="gridcell"
                          tabIndex={0}
                          className="g-table-cell"
                          style={{
                            width: 168,
                            flexShrink: 0,
                            cursor: 'pointer',
                            outline: isInspectedCell ? '1px solid var(--g-pine)' : undefined,
                            background:
                              cell.Changed && !rowBg ? 'var(--g-mod-bg)' : undefined,
                          }}
                          onClick={() => setInspected({ row, colIndex: idx, column: col })}
                          onKeyDown={(e) => {
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.preventDefault();
                              setInspected({ row, colIndex: idx, column: col });
                            }
                          }}
                        >
                          {cell.Changed && rowStatus === 'modified' ? (
                            <>
                              {cell.Old !== '' ? <span className="g-cell-old">{cell.Old}</span> : null}
                              {cell.New !== '' ? (
                                <span className="g-cell-new">{cell.New}</span>
                              ) : (
                                <span style={{ color: 'var(--g-fg-3)', fontStyle: 'italic' }}>(empty)</span>
                              )}
                            </>
                          ) : rowStatus === 'removed' ? (
                            <span className="g-cell-old">{cell.Old}</span>
                          ) : rowStatus === 'added' ? (
                            <span className="g-cell-new">{cell.New}</span>
                          ) : cell.Changed ? (
                            cell.New !== '' ? (
                              <span>{cell.New}</span>
                            ) : (
                              <span style={{ color: 'var(--g-fg-3)', fontStyle: 'italic' }}>(empty)</span>
                            )
                          ) : (
                            <span>{cell.New !== '' ? cell.New : cell.Old}</span>
                          )}
                        </div>
                      );
                    })}
                  </div>
                );
              })}
            </div>
          </div>
        </div>
      )}

      {/* Slide-up Cell Inspector */}
      {inspected ? (
        <div className="g-inspector-drawer" role="region" aria-label="Cell Inspector">
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
              <strong>Cell Inspector</strong>
              <span className="g-badge g-mono">{inspected.column.Name}</span>
              <span className="g-badge g-nums">
                Row {inspected.row.NewRow > 0 ? `#${inspected.row.NewRow}` : `#${inspected.row.OldRow}`}
              </span>
              {inspected.row.Key ? (
                <span className="g-badge g-mono">Key: {inspected.row.Key}</span>
              ) : null}
            </div>
            <button
              type="button"
              className="g-icon-btn"
              aria-label="Close cell inspector"
              onClick={() => setInspected(null)}
            >
              <CloseIcon size={10} />
            </button>
          </div>

          {(() => {
            const headers = getColumnHeaderRows(inspected.column);
            const metaLines = headers.slice(1).filter(Boolean);
            const cell = inspected.row.Cells[inspected.colIndex] ?? {
              Old: '',
              New: '',
              Changed: false,
            };
            return (
              <>
                {metaLines.length > 0 ? (
                  <div style={{ fontSize: 11, color: 'var(--g-fg-2)', display: 'flex', flexWrap: 'wrap', gap: 8 }}>
                    {metaLines.map((line, i) => (
                      <span key={i} className="g-badge">
                        {line}
                      </span>
                    ))}
                  </div>
                ) : null}
                <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
                  <div
                    style={{
                      padding: 8,
                      borderRadius: 'var(--g-radius-sm)',
                      background: 'var(--g-del-bg)',
                      border: '1px solid var(--g-border)',
                    }}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                      <span style={{ fontSize: 10.5, color: 'var(--g-fg-3)' }}>OLD VALUE</span>
                      <button
                        type="button"
                        style={{ height: 20, minHeight: 20, fontSize: 10.5 }}
                        onClick={() => copyText(cell.Old, 'old cell value')}
                      >
                        Copy Old
                      </button>
                    </div>
                    <div className="g-mono" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                      {cell.Old || '(empty)'}
                    </div>
                  </div>
                  <div
                    style={{
                      padding: 8,
                      borderRadius: 'var(--g-radius-sm)',
                      background: 'var(--g-add-bg)',
                      border: '1px solid var(--g-border)',
                    }}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                      <span style={{ fontSize: 10.5, color: 'var(--g-fg-3)' }}>NEW VALUE</span>
                      <button
                        type="button"
                        style={{ height: 20, minHeight: 20, fontSize: 10.5 }}
                        onClick={() => copyText(cell.New, 'new cell value')}
                      >
                        Copy New
                      </button>
                    </div>
                    <div className="g-mono" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                      {cell.New || '(empty)'}
                    </div>
                  </div>
                </div>
              </>
            );
          })()}
        </div>
      ) : null}
    </div>
  );
}
