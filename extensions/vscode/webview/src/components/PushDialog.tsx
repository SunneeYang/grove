import { useEffect, useMemo, useRef, useState } from 'react';
import {
  BranchIcon,
  ChevronUpDownIcon,
  CloseIcon,
  PushIcon,
  RemoteGlobeIcon,
  WarnTriangleIcon,
} from '../icons/GroveIcons';
import {
  getWorkbenchState,
  makeContextKey,
  normalizeRepoPath,
  patchWorkbenchState,
  useEffectiveRepoPath,
  useWorkbenchSlice,
} from '../store/useWorkbenchStore';
import type { BranchInfo } from '../types';
import { notify, rpc } from '../vscodeApi';
import { openRecoveryForError } from './RecoveryDialog';
import { useDismiss, useFocusTrap } from './useDismiss';

export interface PushTargetOption {
  key: string;
  remote: string;
  remoteBranch: string;
  label: string;
  isDefault: boolean;
  setUpstream: boolean;
  createsNew: boolean;
}

export function localBranchName(b: BranchInfo): string {
  if (b.FullRef?.startsWith('refs/heads/')) {
    return b.FullRef.slice('refs/heads/'.length);
  }
  return b.Name;
}

function splitRemoteBranch(
  fullRef?: string,
  shortName?: string,
): { remote: string; branch: string } | null {
  const raw = fullRef?.startsWith('refs/remotes/')
    ? fullRef.slice('refs/remotes/'.length)
    : shortName || '';
  const slash = raw.indexOf('/');
  if (slash <= 0 || slash === raw.length - 1) return null;
  const remote = raw.slice(0, slash);
  const branch = raw.slice(slash + 1);
  if (!remote || !branch || branch === 'HEAD') return null;
  return { remote, branch };
}

export function buildPushTargets(
  branch: BranchInfo | undefined,
  branches: BranchInfo[],
  defaultRemote = 'origin',
): PushTargetOption[] {
  if (!branch) return [];
  const local = localBranchName(branch);
  if (!local) return [];
  const defRemote = defaultRemote.trim() || 'origin';

  const remoteSet = new Set<string>([defRemote]);
  const existing = new Set<string>();
  const remoteRefs: Array<{ remote: string; branch: string }> = [];

  for (const rb of branches) {
    if (!rb.IsRemote) continue;
    const parsed = splitRemoteBranch(rb.FullRef, rb.Name);
    if (!parsed) continue;
    remoteSet.add(parsed.remote);
    const key = `${parsed.remote}\0${parsed.branch}`;
    if (!existing.has(key)) {
      existing.add(key);
      remoteRefs.push(parsed);
    }
  }

  const upstream = splitRemoteBranch(branch.UpstreamRef, branch.Upstream);
  if (upstream) remoteSet.add(upstream.remote);

  const remotes = [...remoteSet].sort((a, b) => {
    if (a === defRemote && b !== defRemote) return -1;
    if (b === defRemote && a !== defRemote) return 1;
    return a.localeCompare(b);
  });
  remoteRefs.sort((a, b) => {
    if (a.remote !== b.remote) {
      if (a.remote === defRemote) return -1;
      if (b.remote === defRemote) return 1;
      return a.remote.localeCompare(b.remote);
    }
    return a.branch.localeCompare(b.branch);
  });

  const targets: PushTargetOption[] = [];
  const seen = new Set<string>();
  const add = (opt: PushTargetOption) => {
    if (seen.has(opt.key)) return;
    seen.add(opt.key);
    targets.push(opt);
  };

  if (upstream) {
    const key = `${upstream.remote}\0${upstream.branch}`;
    add({
      key,
      remote: upstream.remote,
      remoteBranch: upstream.branch,
      label: `default (${upstream.remote}/${upstream.branch})`,
      isDefault: true,
      setUpstream: false,
      createsNew: !existing.has(key),
    });
  } else {
    const key = `${defRemote}\0${local}`;
    add({
      key,
      remote: defRemote,
      remoteBranch: local,
      label: `default (${defRemote}/${local})`,
      isDefault: true,
      setUpstream: true,
      createsNew: !existing.has(key),
    });
  }

  for (const r of remotes) {
    const key = `${r}\0${local}`;
    add({
      key,
      remote: r,
      remoteBranch: local,
      label: `${r}/${local}`,
      isDefault: false,
      setUpstream: !upstream,
      createsNew: !existing.has(key),
    });
  }

  for (const ref of remoteRefs) {
    const key = `${ref.remote}\0${ref.branch}`;
    add({
      key,
      remote: ref.remote,
      remoteBranch: ref.branch,
      label: `${ref.remote}/${ref.branch}`,
      isDefault: false,
      setUpstream: false,
      createsNew: false,
    });
  }

  return targets;
}

export interface PushDialogProps {
  onRefresh: () => void;
}

export function PushDialog({ onRefresh }: PushDialogProps) {
  const dialog = useWorkbenchSlice('pushDialog');
  const hostId = useWorkbenchSlice('hostId');
  const hostName = useWorkbenchSlice('hostName');
  const hostKind = useWorkbenchSlice('hostKind');
  const mainRepoPath = useWorkbenchSlice('repoPath');
  const worktreePath = useWorkbenchSlice('worktreePath');
  const repoPath = useEffectiveRepoPath();
  const repoName = useWorkbenchSlice('repoName');
  const snapshot = useWorkbenchSlice('snapshot');
  const dialogRef = useRef<HTMLDivElement>(null);

  const close = () => patchWorkbenchState({ pushDialog: null });
  useDismiss(Boolean(dialog), close);
  useFocusTrap(Boolean(dialog), dialogRef);

  const branches = snapshot?.Branches ?? [];
  const localBranches = useMemo(
    () => branches.filter((b) => !b.IsRemote && localBranchName(b) !== ''),
    [branches],
  );

  const defaultBranchName = useMemo(() => {
    if (!dialog) return '';
    if (dialog.preferredBranch) {
      const trimmed = dialog.preferredBranch.replace(/^refs\/heads\//, '');
      const hit = localBranches.find(
        (b) =>
          b.FullRef === dialog.preferredBranch ||
          localBranchName(b) === trimmed ||
          b.Name === dialog.preferredBranch,
      );
      if (hit) return localBranchName(hit);
    }
    const cur = localBranches.find((b) => b.IsCurrent);
    return cur ? localBranchName(cur) : '';
  }, [dialog, localBranches]);

  const [selectedBranch, setSelectedBranch] = useState('');
  const [selectedTargetKey, setSelectedTargetKey] = useState('');
  const [pushAllTags, setPushAllTags] = useState(false);
  const [forcePush, setForcePush] = useState(false);

  // Restore remembered Push all tags when dialog opens; Force push is never remembered.
  useEffect(() => {
    if (!dialog) return;
    setSelectedBranch(defaultBranchName);
    const br = localBranches.find((b) => localBranchName(b) === defaultBranchName);
    const targets = buildPushTargets(br, branches);
    setSelectedTargetKey(targets[0]?.key ?? '');
    setPushAllTags(getWorkbenchState().pushAllTags);
    setForcePush(false);
  }, [dialog, defaultBranchName]);

  if (!dialog) return null;

  const branchObj = localBranches.find((b) => localBranchName(b) === selectedBranch);
  const targets = buildPushTargets(branchObj, branches);
  const targetObj = targets.find((t) => t.key === selectedTargetKey) ?? targets[0];
  const ready = Boolean(repoPath && branchObj && targetObj);
  const originContextKey = makeContextKey(hostId, repoPath);

  const normMain = normalizeRepoPath(mainRepoPath);
  const normWT = normalizeRepoPath(worktreePath);
  const wtBase = normWT && normWT !== normMain ? normWT.split('/').pop() || '' : '';
  const scopeText =
    wtBase && repoName && wtBase !== repoName ? `${repoName} / ${wtBase}` : repoName || wtBase;
  const remoteHost = hostKind !== 'local' ? hostName : '';

  function handleBranchChange(nextBranch: string) {
    setSelectedBranch(nextBranch);
    const nextObj = localBranches.find((b) => localBranchName(b) === nextBranch);
    const nextTargets = buildPushTargets(nextObj, branches);
    setSelectedTargetKey(nextTargets[0]?.key ?? '');
  }

  async function handleSubmit() {
    if (!ready || !branchObj || !targetObj) return;
    const localName = localBranchName(branchObj);
    const params: Record<string, unknown> = {
      repoPath,
      remote: targetObj.remote,
      branch: localName,
      setUpstream: targetObj.setUpstream,
      forceWithLease: forcePush,
      pushAllTags,
      ...(targetObj.remoteBranch && targetObj.remoteBranch !== localName
        ? { remoteBranch: targetObj.remoteBranch }
        : {}),
    };
    const label = forcePush ? 'Force Push' : 'Push';
    patchWorkbenchState({ pushAllTags });
    close();
    try {
      await rpc('diff.push', params);
      const cur = getWorkbenchState();
      if (makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) === originContextKey) {
        notify(
          'info',
          pushAllTags
            ? `${label} succeeded (with tags)`
            : `${label} succeeded`,
        );
        onRefresh();
      }
    } catch (err) {
      const cur = getWorkbenchState();
      const sameContext =
        makeContextKey(cur.hostId, cur.repoPath, cur.worktreePath) === originContextKey;
      if (sameContext) {
        if (!openRecoveryForError(err, repoPath)) {
          notify('error', `${label} failed`, err instanceof Error ? err.message : String(err), {
            repoPath,
            currentBranch: localName,
          });
        }
        onRefresh();
      }
    }
  }

  const branchDisabled = localBranches.length === 0;
  const destDisabled = !branchObj || targets.length === 0;

  return (
    <div
      ref={dialogRef}
      className="g-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="Push"
      onClick={(e) => {
        if (e.target === e.currentTarget) close();
      }}
    >
      <div className="g-modal g-push-modal" onClick={(e) => e.stopPropagation()}>
        <div className="g-push-header">
          <div className={`g-push-icon${forcePush ? ' g-push-icon--danger' : ''}`}>
            <PushIcon size={13} />
          </div>
          <div className="g-push-title-group">
            <div className="g-push-title">Push</div>
            {scopeText || remoteHost ? (
              <div className="g-push-scope">
                {remoteHost ? (
                  <span className="g-badge g-badge--remote g-truncate" title={remoteHost}>
                    {remoteHost}
                  </span>
                ) : null}
                {scopeText ? (
                  <span className="g-truncate" title={scopeText}>
                    {scopeText}
                  </span>
                ) : null}
              </div>
            ) : null}
          </div>
          <button
            type="button"
            className="g-icon-btn"
            aria-label="Close"
            onClick={close}
          >
            <CloseIcon size={11} />
          </button>
        </div>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            void handleSubmit();
          }}
        >
          <div className="g-push-body">
            <div className="g-push-route">
              <div className={`g-push-row${branchDisabled ? ' is-disabled' : ''}`}>
                <span className="g-push-row-label">Branch</span>
                <span className="g-push-row-icon g-push-row-icon--accent">
                  <BranchIcon size={12} />
                </span>
                <span
                  className={`g-push-row-value g-mono${!selectedBranch ? ' g-push-row-value--muted' : ''}`}
                  title={selectedBranch || undefined}
                >
                  {selectedBranch || 'Select a local branch…'}
                </span>
                <span className="g-push-row-meta">
                  {branchObj && branchObj.Ahead > 0 ? (
                    <span className="g-badge g-nums g-push-badge-ahead">↑{branchObj.Ahead}</span>
                  ) : null}
                  {branchObj && branchObj.Behind > 0 ? (
                    <span className="g-badge g-nums g-push-badge-behind">↓{branchObj.Behind}</span>
                  ) : null}
                </span>
                <span className="g-push-chevron">
                  <ChevronUpDownIcon size={11} />
                </span>
                <select
                  aria-label="Push branch"
                  className="g-push-native-select"
                  value={selectedBranch}
                  disabled={branchDisabled}
                  onChange={(e) => handleBranchChange(e.target.value)}
                >
                  {!selectedBranch ? (
                    <option value="">Select a local branch…</option>
                  ) : null}
                  {localBranches.map((b) => {
                    const name = localBranchName(b);
                    const meta = [
                      b.IsCurrent ? 'current' : '',
                      b.Ahead > 0 ? `↑${b.Ahead}` : '',
                      b.Behind > 0 ? `↓${b.Behind}` : '',
                    ]
                      .filter(Boolean)
                      .join(', ');
                    return (
                      <option key={b.FullRef || name} value={name}>
                        {meta ? `${name} (${meta})` : name}
                      </option>
                    );
                  })}
                </select>
              </div>

              <div className="g-push-divider" />

              <div className={`g-push-row${destDisabled ? ' is-disabled' : ''}`}>
                <span className="g-push-row-label">To</span>
                <span className="g-push-row-icon">
                  <RemoteGlobeIcon size={12} />
                </span>
                <span
                  className={`g-push-row-value g-mono${!targetObj ? ' g-push-row-value--muted' : ''}`}
                  title={targetObj ? `${targetObj.remote}/${targetObj.remoteBranch}` : undefined}
                >
                  {targetObj ? (
                    <>
                      <span className="g-push-remote-prefix">{targetObj.remote}/</span>
                      <span>{targetObj.remoteBranch}</span>
                    </>
                  ) : (
                    'Select destination…'
                  )}
                </span>
                <span className="g-push-row-meta">
                  {targetObj && targetObj.createsNew && targetObj.setUpstream ? (
                    <span className="g-badge g-badge--pine g-mono">new (-u)</span>
                  ) : targetObj && targetObj.createsNew ? (
                    <span className="g-badge g-badge--pine g-mono">new</span>
                  ) : targetObj && targetObj.isDefault ? (
                    <span className="g-push-meta-text">default</span>
                  ) : null}
                </span>
                <span className="g-push-chevron">
                  <ChevronUpDownIcon size={11} />
                </span>
                <select
                  aria-label="Push destination"
                  className="g-push-native-select"
                  value={targetObj?.key ?? ''}
                  disabled={destDisabled}
                  onChange={(e) => setSelectedTargetKey(e.target.value)}
                >
                  {targets.map((t) => {
                    const ref = `${t.remote}/${t.remoteBranch}`;
                    const suffix =
                      t.createsNew && t.setUpstream
                        ? ' (new, -u)'
                        : t.createsNew
                          ? ' (new)'
                          : t.isDefault
                            ? ' (default)'
                            : '';
                    return (
                      <option key={t.key} value={t.key}>
                        {ref}
                        {suffix}
                      </option>
                    );
                  })}
                </select>
              </div>
            </div>

            {localBranches.length === 0 ? (
              <div className="g-push-callout g-push-callout--warn">
                <WarnTriangleIcon size={12} />
                <span>No local branches available to push.</span>
              </div>
            ) : !branchObj ? (
              <div className="g-push-callout g-push-callout--warn">
                <WarnTriangleIcon size={12} />
                <span>HEAD is detached in this worktree — choose a local branch above to push.</span>
              </div>
            ) : branchObj.Behind > 0 && targetObj?.isDefault && !forcePush ? (
              <div className="g-push-callout g-push-callout--warn">
                <WarnTriangleIcon size={12} />
                <span>
                  &apos;{branchObj.Name}&apos; is {branchObj.Behind} commit(s) behind{' '}
                  {targetObj.remote}/{targetObj.remoteBranch} — pull first, or enable Force push.
                </span>
              </div>
            ) : targetObj &&
              !targetObj.isDefault &&
              targetObj.remoteBranch !== localBranchName(branchObj) ? (
              <div className="g-push-note">
                Pushes &apos;{branchObj.Name}&apos; to &apos;{targetObj.remote}/
                {targetObj.remoteBranch}&apos; without changing upstream tracking.
              </div>
            ) : null}

            <div className="g-push-options">
              <label className="g-push-option-row">
                <span className="g-push-option-check">
                  <input
                    type="checkbox"
                    checked={pushAllTags}
                    onChange={(e) => setPushAllTags(e.target.checked)}
                  />
                  <span>Push all tags</span>
                </span>
                <span className="g-push-flag g-mono">--tags</span>
              </label>

              <label className="g-push-option-row">
                <span className="g-push-option-check g-push-option-check--danger">
                  <input
                    type="checkbox"
                    checked={forcePush}
                    onChange={(e) => setForcePush(e.target.checked)}
                  />
                  <span>Force push</span>
                </span>
                <span
                  className={`g-push-flag g-mono${forcePush ? ' g-push-flag--danger' : ''}`}
                >
                  --force-with-lease
                </span>
              </label>

              {forcePush ? (
                <div className="g-push-callout g-push-callout--danger">
                  <WarnTriangleIcon size={12} />
                  <span>Rewrites remote history only if it matches your last fetch.</span>
                </div>
              ) : null}
            </div>
          </div>

          <div className="g-modal-footer g-push-footer">
            <button type="button" className="g-btn-secondary" onClick={close}>
              Cancel
            </button>
            <button
              type="submit"
              className={forcePush ? 'g-btn-danger-solid' : 'g-btn-primary'}
              disabled={!ready}
            >
              {forcePush ? 'Force Push' : 'Push'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
