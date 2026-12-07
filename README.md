# Grove

Grove is a Git control panel for groups of local repositories and their worktrees. A pure-Go core powers the native macOS GUI, terminal UI, and CLI. The GUI uses MyGo without a WebView. Grove scans on demand, with zero background polling.

## Build and run

On macOS, install Go 1.27.4 or newer and Git. Install `git-lfs` for LFS maintenance, and `lazygit` for the TUI handoff.

```sh
make build             # bin/grove and bin/grove-gui
make app               # ad-hoc-signed dist/Grove.app
bin/grove              # interactive TUI
open dist/Grove.app    # native GUI
```

## CLI and TUI

| Command | Action |
| --- | --- |
| `bin/grove [group]` | Open the TUI, optionally filtered to a group |
| `bin/grove status [group]` | Show branches, changes, upstream counts, and worktrees |
| `bin/grove dirty [group]` | Show repositories with changes or upstream divergence |
| `bin/grove fetch [group]` | Fetch and prune stale remote-tracking refs |
| `bin/grove health [group]` | Check storage, worktrees, agent refs, and Git settings |
| `bin/grove clean --dry-run [group]` | Preview repository maintenance |

Use `--config <path>` to load another config file. Run `bin/grove --help` for all maintenance flags, including `--clean-agent-refs` and `--full-gc`.

| TUI keys | Action |
| --- | --- |
| `j` / `k`, `↑` / `↓` | Move through repositories and worktrees |
| `Space`, `w`, `Enter` | Expand groups or worktrees, manage worktrees, or open lazygit |
| `/`, `d`, `0`–`9` | Search, show dirty or diverged repositories, or switch groups (`0` shows all) |
| `Tab`, `n` / `p`, `L` | Focus the diff, switch files, or load a collapsed text diff |
| `s`, `c` | Stage or unstage a file, or commit staged changes, from the diff pane |
| `r` / `R`, `F` / `Ctrl+F` | Refresh all / selected repository, or fetch selected repository / group |
| `f` / `o`, `H` | Open in Fork / Cursor, or open repository health and maintenance |
| `?`, `q` | Show help or quit |

## Configuration and safety

Save a file at `~/.config/grove/config.toml` to override the defaults. Repositories are grouped by the first directory beneath each root. Repositories directly under a root are grouped under `other`.

```toml
roots = ["~/Documents/work"]
max_scan_depth = 4
scan_concurrency = 12
fetch_concurrency = 8

[diff]
max_file_bytes = 524288
max_file_lines = 5000

[health]
cleanable_ref_prefixes = ["refs/t3/", "refs/jj/", "refs/codex/", "refs/codex-backup/"]
protected_ref_prefixes = []

[external]
editor = "Cursor"
git_gui = "Fork"
terminal = "Terminal"

[groups]
order = ["pineapple", "miwu", "common", "other"]
hidden_repos = []
```

Agent-ref cleanup is opt-in and limited to the allowlist. Grove hardcodes protection for `refs/heads/*`, `refs/remotes/*`, `refs/tags/*`, `refs/stash`, `refs/orca/*`, and `refs/archive/*`. `protected_ref_prefixes` can add to that protection. Worktree removal rejects dirty worktrees by default and requires an explicit force option to remove one. Preview maintenance with `clean --dry-run --clean-agent-refs` to see the eligible refs before deleting them.

## Local verification

`make test` runs the race-enabled tests and architecture guards. `make bench` runs a 24-repository synthetic scan and the read-only real-workspace scan if `/Users/hcm-b0677/Documents/work` exists. Set `GROVE_BENCH_ROOT` to measure another workspace. The scan disables Git's optional index writes and lazy fetches.

Measured on an Apple M4 Pro with macOS 27.2.1 and Go 1.27.4 (`darwin/arm64`). Both scan benchmarks used one iteration (`-benchtime=1x`) and reported zero repository errors. A macOS sandbox blocked network access during the real scan and CLI status timing. It allowed writes only to test scratch space when running the benchmarks.

| Measurement | Result |
| --- | ---: |
| `bin/grove` | 9,005,730 bytes |
| `bin/grove-gui` | 16,645,474 bytes |
| Synthetic `ScanAll`, 24 repositories | 131.740 ms |
| Real `ScanAll`, 25 repositories | 254.859 ms |
| `bin/grove status`, 25 repositories | 553.808 ms |
| `bin/grove --help`, first launch after build | 411.355 ms |
| `bin/grove --help`, five repeat launches | 8.154–21.984 ms |

The real scan and CLI status completed below the design's 1.5 s scan limit. The first `--help` launch exceeded the 100 ms TUI startup target. `--help` measures CLI startup up to printing usage. `codesign --verify dist/Grove.app` passed for the packaged bundle.
