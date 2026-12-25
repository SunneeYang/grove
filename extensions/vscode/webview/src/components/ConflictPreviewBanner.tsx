import { CheckCircleIcon, WarnTriangleIcon } from '../icons/GroveIcons';
import type { ConflictCheckKind, ConflictCheckResult, MergeStrategy } from '../types';

export type ConflictSummaryTone = 'none' | 'loading' | 'clean' | 'warn' | 'neutral';

export interface ConflictSummary {
  tone: ConflictSummaryTone;
  text: string;
  files: string[];
}

function pluralCount(n: number, singular: string): string {
  return n === 1 ? `1 ${singular}` : `${n} ${singular}s`;
}

function formatConflict(verb: string, commit: string | undefined, files: string[]): ConflictSummary {
  let text = `${verb} will result in conflicts`;
  if (commit && files.length > 0) {
    text = `${verb} will result in conflicts at ${commit} (${pluralCount(files.length, 'file')})`;
  } else if (commit) {
    text = `${verb} will result in conflicts at ${commit}`;
  } else if (files.length > 0) {
    text = `${verb} will result in conflicts (${pluralCount(files.length, 'file')})`;
  }
  return { tone: 'warn', text, files };
}

export function formatConflictFilesInline(files: string[], maxFiles = 3): string {
  if (files.length === 0) return '';
  if (files.length <= maxFiles) return files.join(', ');
  return `${files.slice(0, maxFiles).join(', ')} +${files.length - maxFiles} more`;
}

export function summarizeConflictCheck(
  kind: ConflictCheckKind,
  mergeStrategy: MergeStrategy | undefined,
  loading: boolean,
  result: ConflictCheckResult | null | undefined,
): ConflictSummary {
  if (loading) {
    return { tone: 'loading', text: 'Checking for conflicts…', files: [] };
  }
  if (!result) {
    return { tone: 'none', text: '', files: [] };
  }
  const files = result.conflict_files ?? [];

  if (kind === 'merge') {
    if (mergeStrategy === 'ff-only') {
      if (result.status === 'up_to_date') {
        return { tone: 'clean', text: 'Already up to date', files: [] };
      }
      if (result.can_fast_forward) {
        return { tone: 'clean', text: 'Fast-forward can be done without conflicts', files: [] };
      }
      if (result.status === 'unavailable' && result.reason) {
        return { tone: 'warn', text: result.reason, files: [] };
      }
      return { tone: 'warn', text: 'Cannot fast-forward — branches have diverged', files: [] };
    }
    if (result.status === 'up_to_date') {
      return { tone: 'clean', text: 'Already up to date', files: [] };
    }
    if (result.status === 'clean') {
      return { tone: 'clean', text: 'Merge can be done without conflicts', files: [] };
    }
    if (result.status === 'conflict') {
      return formatConflict('Merge', undefined, files);
    }
    if (result.status === 'unavailable' && result.reason) {
      return { tone: 'neutral', text: result.reason, files: [] };
    }
    return { tone: 'none', text: '', files: [] };
  }

  if (kind === 'rebase') {
    if (result.status === 'up_to_date') {
      return { tone: 'clean', text: 'Already up to date', files: [] };
    }
    if (result.status === 'clean') {
      if (result.can_fast_forward) {
        return { tone: 'clean', text: 'Rebase can be fast-forwarded without conflicts', files: [] };
      }
      const n = result.commit_count ?? 0;
      const text =
        n > 0
          ? `Rebase can be done without conflicts (${pluralCount(n, 'commit')})`
          : 'Rebase can be done without conflicts';
      return { tone: 'clean', text, files: [] };
    }
    if (result.status === 'conflict') {
      return formatConflict('Rebase', result.conflict_commit, files);
    }
    if (result.status === 'unavailable' && result.reason) {
      return { tone: 'neutral', text: result.reason, files: [] };
    }
    return { tone: 'none', text: '', files: [] };
  }

  const verb = kind === 'revert' ? 'Revert' : 'Cherry-pick';
  if (result.status === 'clean') {
    return { tone: 'clean', text: `${verb} can be done without conflicts`, files: [] };
  }
  if (result.status === 'conflict') {
    return formatConflict(verb, undefined, files);
  }
  if (result.status === 'unavailable' && result.reason) {
    return { tone: 'neutral', text: result.reason, files: [] };
  }
  return { tone: 'none', text: '', files: [] };
}

export function combineConflictChecks(results: ConflictCheckResult[]): ConflictCheckResult {
  if (results.length === 0) return { status: 'unavailable' };
  const files: string[] = [];
  let hasConflict = false;
  let hasUnavailable = false;
  let unavailReason = '';
  let allUpToDate = true;

  for (const r of results) {
    if (r.status !== 'up_to_date') allUpToDate = false;
    if (r.status === 'conflict') {
      hasConflict = true;
      for (const f of r.conflict_files ?? []) {
        if (!files.includes(f)) files.push(f);
      }
    } else if (r.status === 'unavailable') {
      hasUnavailable = true;
      if (!unavailReason && r.reason) unavailReason = r.reason;
    }
  }
  if (hasConflict) return { status: 'conflict', conflict_files: files };
  if (hasUnavailable) return { status: 'unavailable', reason: unavailReason || undefined };
  if (allUpToDate) return { status: 'up_to_date', can_fast_forward: true };
  return { status: 'clean' };
}

export interface ConflictPreviewBannerProps {
  kind: ConflictCheckKind;
  mergeStrategy?: MergeStrategy;
  loading: boolean;
  result: ConflictCheckResult | null | undefined;
}

export function ConflictPreviewBanner({
  kind,
  mergeStrategy,
  loading,
  result,
}: ConflictPreviewBannerProps) {
  const summary = summarizeConflictCheck(kind, mergeStrategy, loading, result);
  if (summary.tone === 'none') return null;

  if (summary.tone === 'loading') {
    return (
      <div className="g-push-callout g-push-callout--muted" role="status">
        <span>{summary.text}</span>
      </div>
    );
  }
  if (summary.tone === 'clean') {
    return (
      <div className="g-push-callout g-push-callout--ok" role="status">
        <CheckCircleIcon size={13} />
        <span>{summary.text}</span>
      </div>
    );
  }
  if (summary.tone === 'warn') {
    const inlineFiles = formatConflictFilesInline(summary.files, 3);
    return (
      <div
        className="g-push-callout g-push-callout--warn"
        role="status"
        style={{ alignItems: inlineFiles ? 'flex-start' : 'center' }}
        title={summary.files.length > 0 ? summary.files.join('\n') : undefined}
      >
        <WarnTriangleIcon size={12} />
        <div className="g-conflict-body">
          <span>{summary.text}</span>
          {inlineFiles ? <span className="g-conflict-files g-mono">{inlineFiles}</span> : null}
        </div>
      </div>
    );
  }
  return <div className="g-push-note">{summary.text}</div>;
}
