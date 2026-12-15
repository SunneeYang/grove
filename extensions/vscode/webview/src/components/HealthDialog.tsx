import { useEffect, useRef, useState } from 'react';
import { CheckIcon, CloseIcon, WarnTriangleIcon } from '../icons/GroveIcons';
import {
  getWorkbenchState,
  makeContextKey,
  patchWorkbenchState,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import { formatBytes, type HealthReport } from '../types';
import { isAbortError, notify, rpc } from '../vscodeApi';
import { useDismiss, useFocusTrap } from './useDismiss';

type MaintenanceStep = { Action?: string; Output?: string; Error?: string };
type MaintenanceResponse = { Steps?: MaintenanceStep[]; result?: { Steps?: MaintenanceStep[] } };

export function HealthDialog() {
  const open = useWorkbenchSlice('healthOpen');
  const hostId = useWorkbenchSlice('hostId');
  const repoPath = useEffectiveRepoPath();
  const [report, setReport] = useState<HealthReport | null>(null);
  const [inspectError, setInspectError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [applying, setApplying] = useState(false);
  const [retryTick, setRetryTick] = useState(0);
  const modalRef = useRef<HTMLDivElement>(null);
  const sessionRef = useRef(0);
  const applyAbortRef = useRef<AbortController | null>(null);

  const close = () => patchWorkbenchState({ healthOpen: false });
  useDismiss(open, close);
  useFocusTrap(open, modalRef);

  const isCurrent = (reqKey: string, session: number): boolean => {
    const s = getWorkbenchState();
    return (
      sessionRef.current === session &&
      s.healthOpen &&
      makeContextKey(s.hostId, s.repoPath, s.worktreePath) === reqKey
    );
  };

  useEffect(() => {
    const session = ++sessionRef.current;
    applyAbortRef.current?.abort();
    applyAbortRef.current = null;
    setReport(null);
    setInspectError(null);
    setApplying(false);
    if (!open || !repoPath) {
      setLoading(false);
      return;
    }
    const ctrl = new AbortController();
    const reqKey = makeContextKey(hostId, repoPath);
    setLoading(true);
    rpc<HealthReport | { report?: HealthReport }>('health.inspect', { repoPath }, ctrl.signal)
      .then((res) => {
        if (ctrl.signal.aborted || !isCurrent(reqKey, session)) return;
        const rep = res && 'report' in res && res.report ? res.report : (res as HealthReport);
        setReport(rep);
        setInspectError(null);
      })
      .catch((err) => {
        if (ctrl.signal.aborted || isAbortError(err) || !isCurrent(reqKey, session)) return;
        const msg = err instanceof Error ? err.message : String(err);
        setInspectError(msg);
        notify('error', 'Health inspect failed', msg);
      })
      .finally(() => {
        if (!ctrl.signal.aborted && isCurrent(reqKey, session)) {
          setLoading(false);
        }
      });
    return () => {
      ctrl.abort();
      applyAbortRef.current?.abort();
      applyAbortRef.current = null;
    };
  }, [open, hostId, repoPath, retryTick]);

  if (!open) return null;

  async function applyMaintenance() {
    const reqKey = makeContextKey(hostId, repoPath);
    const reqRepoPath = repoPath;
    const session = sessionRef.current;
    setApplying(true);
    try {
      const res = await rpc<MaintenanceResponse>('health.apply', {
        repoPath: reqRepoPath,
        options: {
          PruneWorktrees: true,
          PackRefs: true,
          EnablePerfConfig: true,
        },
      });
      const steps = res?.result?.Steps ?? res?.Steps ?? [];
      const failed = steps.filter((s) => Boolean(s?.Error));
      if (failed.length > 0) {
        const failedSummary = failed
          .map((s) => (s.Action ? `${s.Action}: ${s.Error}` : s.Error))
          .join('; ');
        notify('warn', 'Repository maintenance finished with errors', failedSummary);
      } else {
        notify('info', 'Repository maintenance completed');
      }
    } catch (err) {
      if (!isAbortError(err) && isCurrent(reqKey, session)) {
        notify('error', 'Maintenance failed', err instanceof Error ? err.message : String(err));
      }
      if (isCurrent(reqKey, session)) {
        setApplying(false);
      }
      return;
    }

    if (!isCurrent(reqKey, session)) return;
    applyAbortRef.current?.abort();
    const ctrl = new AbortController();
    applyAbortRef.current = ctrl;
    try {
      const nextRes = await rpc<HealthReport | { report?: HealthReport }>(
        'health.inspect',
        { repoPath: reqRepoPath },
        ctrl.signal,
      );
      if (ctrl.signal.aborted || !isCurrent(reqKey, session)) return;
      const next =
        nextRes && 'report' in nextRes && nextRes.report ? nextRes.report : (nextRes as HealthReport);
      setReport(next);
      setInspectError(null);
    } catch (err) {
      if (ctrl.signal.aborted || isAbortError(err) || !isCurrent(reqKey, session)) return;
      const msg = err instanceof Error ? err.message : String(err);
      setReport(null);
      setInspectError(msg);
      notify('warn', 'Health refresh failed after maintenance', msg);
    } finally {
      if (applyAbortRef.current === ctrl) {
        applyAbortRef.current = null;
      }
      if (isCurrent(reqKey, session)) {
        setApplying(false);
      }
    }
  }

  return (
    <div className="g-backdrop" role="dialog" aria-modal="true" onClick={close}>
      <div ref={modalRef} className="g-modal" onClick={(e) => e.stopPropagation()}>
        <div className="g-modal-header">
          <strong>Repository Health</strong>
          <button type="button" className="g-icon-btn" aria-label="Close" onClick={close}>
            <CloseIcon size={10} />
          </button>
        </div>
        <div className="g-modal-body">
          {inspectError ? (
            <div role="alert" style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', gap: 8 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, color: 'var(--g-danger)' }}>
                <WarnTriangleIcon size={12} />
                <span>Failed to inspect repository health: {inspectError}</span>
              </div>
              <button
                type="button"
                className="g-btn-secondary"
                onClick={() => setRetryTick((n) => n + 1)}
              >
                Retry
              </button>
            </div>
          ) : loading || !report ? (
            <span>Inspecting repository health...</span>
          ) : (
            <>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                {report.Status === 'ok' ? <CheckIcon size={12} /> : <WarnTriangleIcon size={12} />}
                <span className="g-badge">{(report.Status || 'unknown').toUpperCase()}</span>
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
            disabled={applying || loading || Boolean(inspectError) || !report}
            onClick={applyMaintenance}
          >
            {applying ? 'Applying...' : 'Optimize Repository'}
          </button>
        </div>
      </div>
    </div>
  );
}
