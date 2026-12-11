import { useEffect, useState } from 'react';
import { CheckIcon, CloseIcon, WarnTriangleIcon } from '../icons/GroveIcons';
import { patchWorkbenchState, useEffectiveRepoPath, useWorkbenchSlice } from '../store/useWorkbenchStore';
import { formatBytes, type HealthReport } from '../types';
import { notify, rpc } from '../vscodeApi';

export function HealthDialog() {
  const open = useWorkbenchSlice('healthOpen');
  const repoPath = useEffectiveRepoPath();
  const [report, setReport] = useState<HealthReport | null>(null);
  const [loading, setLoading] = useState(false);
  const [applying, setApplying] = useState(false);

  useEffect(() => {
    if (!open || !repoPath) return;
    let active = true;
    setLoading(true);
    rpc<HealthReport | { report?: HealthReport }>('health.inspect', { repoPath })
      .then((res) => {
        const rep = res && 'report' in res && res.report ? res.report : (res as HealthReport);
        if (active) setReport(rep);
      })
      .catch((err) => {
        notify('error', 'Health inspect failed', err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [open, repoPath]);

  if (!open) return null;

  const close = () => patchWorkbenchState({ healthOpen: false });

  async function applyMaintenance() {
    setApplying(true);
    try {
      await rpc('health.apply', {
        repoPath,
        options: {
          PruneWorktrees: true,
          PackRefs: true,
          EnablePerfConfig: true,
        },
      });
      notify('info', 'Repository maintenance completed');
      const nextRes = await rpc<HealthReport | { report?: HealthReport }>('health.inspect', {
        repoPath,
      });
      const next =
        nextRes && 'report' in nextRes && nextRes.report ? nextRes.report : (nextRes as HealthReport);
      setReport(next);
    } catch (err) {
      notify('error', 'Maintenance failed', err instanceof Error ? err.message : String(err));
    } finally {
      setApplying(false);
    }
  }

  return (
    <div className="g-backdrop" role="dialog" aria-modal="true" onClick={close}>
      <div className="g-modal" onClick={(e) => e.stopPropagation()}>
        <div className="g-modal-header">
          <strong>Repository Health</strong>
          <button type="button" className="g-icon-btn" aria-label="Close" onClick={close}>
            <CloseIcon size={10} />
          </button>
        </div>
        <div className="g-modal-body">
          {loading || !report ? (
            <span>Inspecting repository health...</span>
          ) : (
            <>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                {report.Status === 'ok' ? <CheckIcon size={12} /> : <WarnTriangleIcon size={12} />}
                <span className="g-badge">{report.Status.toUpperCase()}</span>
                <span className="g-mono" style={{ fontSize: 11.5 }}>
                  Git Objects: {formatBytes(report.GitObjectsBytes)} · LFS:{' '}
                  {formatBytes(report.LFSBytes)}
                </span>
              </div>
              {report.Issues && report.Issues.length > 0 ? (
                <ul style={{ margin: 0, paddingLeft: 18, fontSize: 11.5 }}>
                  {report.Issues.map((issue, idx) => (
                    <li key={idx}>{issue}</li>
                  ))}
                </ul>
              ) : (
                <div style={{ color: 'var(--g-fg-2)', fontSize: 11.5 }}>
                  No repository health issues detected.
                </div>
              )}
            </>
          )}
        </div>
        <div className="g-modal-footer">
          <button type="button" className="g-btn-secondary" onClick={close}>
            Close
          </button>
          <button
            type="button"
            className="g-btn-primary"
            disabled={applying || loading}
            onClick={applyMaintenance}
          >
            {applying ? 'Applying...' : 'Optimize Repository'}
          </button>
        </div>
      </div>
    </div>
  );
}
