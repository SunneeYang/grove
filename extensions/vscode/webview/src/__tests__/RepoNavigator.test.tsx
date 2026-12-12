import { act, fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { RepoNavigator } from '../components/RepoNavigator';
import { getWorkbenchState, patchWorkbenchState } from '../store/useWorkbenchStore';

describe('RepoNavigator Git Flow highlighting and menu actions', () => {
  it('highlights Flow button in Pine Teal when on an active Git Flow branch and opens Finish dialog', () => {
    patchWorkbenchState({
      repoPath: '/repos/grove',
      repoName: 'grove',
      snapshot: {
        Branches: [
          {
            Name: 'feature/mooneye',
            FullRef: 'refs/heads/feature/mooneye',
            IsCurrent: true,
            IsRemote: false,
            Ahead: 2,
            Behind: 0,
            HeadSHA: '5b25aae',
          },
          {
            Name: 'develop',
            FullRef: 'refs/heads/develop',
            IsCurrent: false,
            IsRemote: false,
            Ahead: 0,
            Behind: 0,
            HeadSHA: '64e80ff',
          },
        ],
        Stashes: [],
        Changes: [{ Path: 'a.ts', Status: 'M', Staged: false }],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: {
          Initialized: true,
          ProductionBranch: 'main',
          DevelopBranch: 'develop',
          FeaturePrefix: 'feature/',
          ReleasePrefix: 'release/',
          HotfixPrefix: 'hotfix/',
          TagPrefix: 'v',
        },
        HasFlowBranch: true,
        LFS: { Installed: true, Enabled: true, TotalFiles: 4, PointerCount: 1 },
      },
    });

    render(<RepoNavigator onRefresh={vi.fn()} />);

    expect(screen.getByText('LFS (4)')).toBeTruthy();

    const flowBtn = screen.getByRole('button', { name: /Flow/i });
    expect(flowBtn.getAttribute('data-flow-active')).toBe('true');
    expect(flowBtn.className).toContain('is-flow-active');

    fireEvent.click(flowBtn);

    const finishItem = screen.getByRole('menuitem', { name: /Finish Feature 'mooneye'/i });
    expect(finishItem).toBeTruthy();
    expect(screen.getByRole('menuitem', { name: /Start Feature/i })).toBeTruthy();
    expect(screen.getByRole('menuitem', { name: /Start Release/i })).toBeTruthy();
    expect(screen.getByRole('menuitem', { name: /Start Hotfix/i })).toBeTruthy();
    expect(screen.getByRole('menuitem', { name: /Configure Git Flow/i })).toBeTruthy();

    fireEvent.click(finishItem);
    expect(getWorkbenchState().gitFlowDialog).toEqual({
      mode: 'finish',
      kind: 'feature',
      name: 'mooneye',
      branch: 'feature/mooneye',
    });
  });

  it('shows Initialize Git Flow when repo has not initialized Git Flow', () => {
    patchWorkbenchState({
      repoPath: '/repos/grove',
      repoName: 'grove',
      snapshot: {
        Branches: [
          {
            Name: 'main',
            FullRef: 'refs/heads/main',
            IsCurrent: true,
            IsRemote: false,
            Ahead: 0,
            Behind: 0,
            HeadSHA: '64e80ff',
          },
        ],
        Stashes: [],
        Changes: [],
        Operation: { Kind: '', InProgress: false, HasConflicts: false },
        Flow: {
          Initialized: false,
          ProductionBranch: 'main',
          DevelopBranch: 'develop',
          FeaturePrefix: 'feature/',
          ReleasePrefix: 'release/',
          HotfixPrefix: 'hotfix/',
          TagPrefix: 'v',
        },
        HasFlowBranch: false,
        LFS: { Installed: false, Enabled: false, TotalFiles: 0, PointerCount: 0 },
      },
    });

    render(<RepoNavigator onRefresh={vi.fn()} />);

    const flowBtn = screen.getByRole('button', { name: /Flow/i });
    expect(flowBtn.getAttribute('data-flow-active')).toBe('false');

    fireEvent.click(flowBtn);
    const initItem = screen.getByRole('menuitem', { name: /Initialize Git Flow/i });
    fireEvent.click(initItem);
    expect(getWorkbenchState().gitFlowDialog).toEqual({ mode: 'init' });
  });

  it('shows compact remote host badge in Col 2 header only for remote repositories', () => {
    patchWorkbenchState({
      repoPath: '/repos/grove',
      repoName: 'grove',
      hostId: 'local',
      hostName: '',
      hostKind: 'local',
    });

    const { rerender } = render(<RepoNavigator onRefresh={vi.fn()} />);
    expect(screen.queryByTestId('rail-remote-host-badge')).toBeNull();

    act(() => {
      patchWorkbenchState({
        repoPath: '/srv/grove',
        repoName: 'grove',
        hostId: 'linux-01',
        hostName: 'build-01',
        hostKind: 'ssh',
      });
    });
    rerender(<RepoNavigator onRefresh={vi.fn()} />);

    const badge = screen.getByTestId('rail-remote-host-badge');
    expect(badge.className).toContain('g-badge--remote');
    expect(badge.textContent).toBe('build-01');
  });
});
