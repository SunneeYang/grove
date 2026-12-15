import { useEffect, useState } from 'react';
import { KeyIcon, PullIcon, WarnTriangleIcon } from '../icons/GroveIcons';
import { formatBytes, type LFSPointer } from '../types';
import { notify, rpc } from '../vscodeApi';

export interface LfsPointerCardProps {
  repoPath: string;
  filePath: string;
  pointer: LFSPointer;
  onRefresh?: () => void;
}

export function LfsPointerCard({
  repoPath,
  filePath,
  pointer,
  onRefresh,
}: LfsPointerCardProps) {
  const [busy, setBusy] = useState<'pull' | 'lock' | null>(null);
  const [locked, setLocked] = useState(Boolean(pointer.Locked));
  const [lockOwner, setLockOwner] = useState(pointer.LockOwner ?? '');

  useEffect(() => {
    setLocked(Boolean(pointer.Locked));
    setLockOwner(pointer.LockOwner ?? '');
  }, [filePath, pointer.Locked, pointer.LockOwner]);

  async function handlePull() {
    setBusy('pull');
    try {
      await rpc('lfs.pull', { repoPath, paths: [filePath] });
      notify('info', `Pulled LFS object for ${filePath}`);
      onRefresh?.();
    } catch (err) {
      notify('error', `LFS pull failed`, err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function handleToggleLock() {
    setBusy('lock');
    try {
      if (locked) {
        await rpc('lfs.unlock', { repoPath, path: filePath, id: pointer.LockID });
        setLocked(false);
        setLockOwner('');
        notify('info', `Unlocked ${filePath}`);
      } else {
        await rpc('lfs.lock', { repoPath, path: filePath });
        setLocked(true);
        notify('info', `Locked ${filePath}`);
      }
      onRefresh?.();
    } catch (err) {
      notify('error', `LFS lock operation failed`, err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  return (
    <div className="g-empty" style={{ alignItems: 'center', justifyContent: 'center' }}>
      <div
        style={{
          width: '100%',
          maxWidth: 480,
          background: 'var(--g-bg-elevated)',
          border: '1px solid var(--g-border-strong)',
          borderRadius: 'var(--g-radius-lg)',
          padding: 16,
          textAlign: 'left',
          display: 'flex',
          flexDirection: 'column',
          gap: 12,
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
            <WarnTriangleIcon size={14} />
            <span className="g-truncate" style={{ fontWeight: 600 }}>
              Git LFS Pointer
            </span>
          </div>
          <span className={`g-badge ${pointer.Downloaded ? 'g-badge--add' : 'g-badge--mod'}`}>
            {pointer.Downloaded ? 'Downloaded' : 'Pointer Only'}
          </span>
        </div>

        <div className="g-mono g-truncate" style={{ color: 'var(--g-fg-2)', fontSize: 11.5 }}>
          {filePath}
        </div>

        <dl
          style={{
            margin: 0,
            display: 'grid',
            gridTemplateColumns: '92px 1fr',
            gap: '6px 10px',
            fontSize: 11.5,
            padding: '10px 12px',
            background: 'var(--g-bg-panel)',
            borderRadius: 'var(--g-radius-md)',
            border: '1px solid var(--g-border)',
          }}
        >
          <dt style={{ color: 'var(--g-fg-3)' }}>OID (sha256)</dt>
          <dd className="g-mono g-truncate" style={{ margin: 0 }} title={pointer.OID}>
            {pointer.OID}
          </dd>
          <dt style={{ color: 'var(--g-fg-3)' }}>Object Size</dt>
          <dd className="g-mono" style={{ margin: 0 }}>
            {formatBytes(pointer.SizeBytes)}
          </dd>
          <dt style={{ color: 'var(--g-fg-3)' }}>Lock Status</dt>
          <dd style={{ margin: 0 }}>
            {locked ? (
              <span className="g-badge g-badge--mod">
                Locked{lockOwner ? ` by ${lockOwner}` : ''}
              </span>
            ) : (
              <span style={{ color: 'var(--g-fg-2)' }}>Unlocked</span>
            )}
          </dd>
        </dl>

        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <button
            type="button"
            className="g-btn-primary"
            disabled={busy !== null}
            onClick={handlePull}
          >
            <PullIcon size={12} />
            <span>{busy === 'pull' ? 'Pulling...' : 'Pull Object'}</span>
          </button>
          <button
            type="button"
            className="g-btn-secondary"
            disabled={busy !== null}
            onClick={handleToggleLock}
          >
            <KeyIcon size={12} />
            <span>{locked ? 'Unlock' : 'Lock'}</span>
          </button>
        </div>
      </div>
    </div>
  );
}
