package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	groveapp "grove/internal/app"
	"grove/internal/app/remotepath"
	"grove/internal/config"
	"grove/internal/core/eventbus"
	"grove/internal/core/model"
	remoteruntime "grove/internal/remote/runtime"
	remotessh "grove/internal/remote/ssh"
)

// cliSSHBootstrapperFactory allows tests to inject a mock SSH runner/bootstrapper for CLI --host tests.
var cliSSHBootstrapperFactory func(config.HostConfig) *remotessh.Bootstrapper

func dialHostForCLI(ctx context.Context, cfg *config.Config, hostID string, bus *eventbus.Bus) (*groveapp.Services, func(), error) {
	var target *config.HostConfig
	for i := range cfg.Hosts {
		if cfg.Hosts[i].ID == hostID {
			target = &cfg.Hosts[i]
			break
		}
	}
	if target == nil {
		return nil, nil, fmt.Errorf("remote host %q not found in config", hostID)
	}
	var bootFactory func() *remotessh.Bootstrapper
	if cliSSHBootstrapperFactory != nil {
		hc := *target
		bootFactory = func() *remotessh.Bootstrapper {
			return cliSSHBootstrapperFactory(hc)
		}
	}
	mgr := remoteruntime.NewManager(remoteruntime.Options{
		Config:              cfg,
		LocalBus:            bus,
		ClientVersion:       groveSidecarVersion,
		AuthStoreDir:        peerAuthDirOverride,
		BootstrapperFactory: bootFactory,
		// Callbacks.SSHConsent is nil so CLI fails closed on unapproved SSH upload/start.
	})
	svc, _, closeSession, err := mgr.ConnectOneShot(ctx, *target)
	if err != nil {
		mgr.Close()
		if errors.Is(err, remotessh.ErrConsentRequired) {
			return nil, nil, fmt.Errorf("ssh host %q requires interactive confirmation before uploading or starting grove remote-serve; approve in Grove TUI/GUI or set allow_auto_start = true once a compatible remote binary is installed: %w", target.ID, err)
		}
		return nil, nil, err
	}
	cleanup := func() {
		if closeSession != nil {
			closeSession()
		}
		mgr.Close()
	}
	return svc, cleanup, nil
}

const usage = `Grove manages Git repositories and worktrees.

Usage
  grove [--config <path>] [group]
  grove [--host <id>] status|dirty|fetch|health [group]
  grove [--host <id>] clean [options] [group]
  grove [--config <path>] serve --stdio
  grove [--config <path>] remote-serve (--stdio | --daemon | --listen <addr>... | --protocol-info) [--socket <path>]
  grove version | --version
  grove -h | --help

Commands
  status             Show repository status
  dirty              Show repositories with changes or upstream divergence
  fetch              Fetch repositories and prune stale remote-tracking refs
  health             Check repository storage, worktrees, refs and config
  clean              Run repository maintenance
  serve              Run JSON-RPC 2.0 sidecar over stdio (--stdio)
  remote-serve       Run multi-host remote control plane (--stdio, --daemon, --listen, --protocol-info)
  version            Show Grove version

Remote options
  --host <id>        Run CLI command against a configured remote host

Clean options
  --dry-run          Preview maintenance and list refs eligible for deletion
  --full-gc          Run GC with immediate pruning
  --clean-agent-refs Delete allowlisted agent refs
  --prune-lfs        Prune local LFS storage
  --prune-worktrees  Prune stale worktree registrations
  --perf-config      Enable Git performance settings

By default clean prunes worktrees and LFS, packs refs, enables performance
settings and runs automatic GC. Supplying any of --prune-lfs,
--prune-worktrees or --perf-config selects those steps individually.
`

type cliOptions struct {
	command      string
	group        string
	config       string
	host         string
	help         bool
	version      bool
	stdio        bool
	daemon       bool
	protocolInfo bool
	socket       string
	listenAddrs  []string
	maintenance  model.MaintenanceOptions
}

func parseArgs(args []string) (cliOptions, error) {
	var options cliOptions
	var words []string
	var extraFlags []string
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch {
		case arg == "--":
			words = append(words, args...)
			args = nil
		case arg == "-h" || arg == "--help":
			options.help = true
		case arg == "--version":
			options.version = true
		case arg == "--config":
			if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
				return options, errors.New("--config requires a path")
			}
			options.config, args = args[0], args[1:]
		case strings.HasPrefix(arg, "--config="):
			options.config = strings.TrimPrefix(arg, "--config=")
			if options.config == "" {
				return options, errors.New("--config requires a path")
			}
		case arg == "--host":
			if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
				return options, errors.New("--host requires a host ID")
			}
			options.host, args = args[0], args[1:]
		case strings.HasPrefix(arg, "--host="):
			options.host = strings.TrimPrefix(arg, "--host=")
			if options.host == "" {
				return options, errors.New("--host requires a host ID")
			}
		case arg == "--socket":
			if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
				return options, errors.New("--socket requires a path")
			}
			options.socket, args = args[0], args[1:]
		case strings.HasPrefix(arg, "--socket="):
			options.socket = strings.TrimPrefix(arg, "--socket=")
			if options.socket == "" {
				return options, errors.New("--socket requires a path")
			}
		case arg == "--listen":
			if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
				return options, errors.New("--listen requires an address")
			}
			options.listenAddrs = append(options.listenAddrs, args[0])
			args = args[1:]
		case strings.HasPrefix(arg, "--listen="):
			addr := strings.TrimPrefix(arg, "--listen=")
			if addr == "" {
				return options, errors.New("--listen requires an address")
			}
			options.listenAddrs = append(options.listenAddrs, addr)
		case !strings.HasPrefix(arg, "-"):
			words = append(words, arg)
		default:
			extraFlags = append(extraFlags, arg)
		}
	}
	if len(words) > 0 && slices.Contains([]string{"status", "dirty", "fetch", "health", "clean", "serve", "remote-serve", "version"}, words[0]) {
		options.command, words = words[0], words[1:]
	}
	if options.command == "version" {
		if len(words) > 0 {
			return options, errors.New("version does not accept positional arguments; see grove --help")
		}
		if options.host != "" {
			return options, errors.New("version does not accept --host; see grove --help")
		}
		if len(extraFlags) > 0 {
			return options, fmt.Errorf("unknown version option %q; see grove --help", extraFlags[0])
		}
		options.version = true
		return options, nil
	}
	if options.command == "remote-serve" {
		if len(words) > 0 {
			return options, errors.New("remote-serve does not accept positional arguments; see grove --help")
		}
		if options.host != "" {
			return options, errors.New("remote-serve does not accept --host; see grove --help")
		}
		for _, flag := range extraFlags {
			switch flag {
			case "--stdio":
				options.stdio = true
			case "--daemon":
				options.daemon = true
			case "--protocol-info":
				options.protocolInfo = true
			default:
				return options, fmt.Errorf("unknown remote-serve option %q; see grove --help", flag)
			}
		}
		if !options.help {
			modes := 0
			if options.stdio {
				modes++
			}
			if options.daemon {
				modes++
			}
			if options.protocolInfo {
				modes++
			}
			if len(options.listenAddrs) > 0 {
				modes++
			}
			if modes == 0 {
				return options, errors.New("remote-serve requires one of --stdio, --daemon, --listen, or --protocol-info; see grove --help")
			}
			if modes > 1 {
				return options, errors.New("remote-serve accepts only one of --stdio, --daemon, --listen, or --protocol-info; see grove --help")
			}
		}
		return options, nil
	}
	if options.socket != "" {
		return options, errors.New("unknown option \"--socket\"; see grove --help")
	}
	if len(options.listenAddrs) > 0 {
		return options, errors.New("unknown option \"--listen\"; see grove --help")
	}
	if options.command == "serve" {
		if len(words) > 0 {
			return options, errors.New("serve does not accept positional arguments; see grove --help")
		}
		if options.host != "" {
			return options, errors.New("serve does not accept --host; see grove --help")
		}
		for _, flag := range extraFlags {
			if flag == "--stdio" {
				options.stdio = true
				continue
			}
			return options, fmt.Errorf("unknown serve option %q; see grove --help", flag)
		}
		if !options.stdio && !options.help {
			return options, errors.New("serve requires --stdio; see grove --help")
		}
		return options, nil
	}
	if options.command == "" && options.host != "" && !options.help {
		return options, errors.New("--host requires a CLI command (status, dirty, fetch, health, clean); see grove --help")
	}
	if len(words) > 1 {
		return options, errors.New("expected at most one group; see grove --help")
	}
	if len(words) == 1 {
		options.group = words[0]
	}
	for _, flag := range extraFlags {
		if options.command != "clean" {
			return options, fmt.Errorf("unknown option %q; see grove --help", flag)
		}
		switch flag {
		case "--dry-run":
			options.maintenance.DryRun = true
		case "--full-gc":
			options.maintenance.FullGC = true
		case "--clean-agent-refs":
			options.maintenance.CleanAgentRefs = true
		case "--prune-lfs":
			options.maintenance.PruneLFS = true
		case "--prune-worktrees":
			options.maintenance.PruneWorktrees = true
		case "--perf-config":
			options.maintenance.EnablePerfConfig = true
		default:
			return options, fmt.Errorf("unknown clean option %q; see grove --help", flag)
		}
	}
	if m := &options.maintenance; !m.PruneLFS && !m.PruneWorktrees && !m.EnablePerfConfig {
		defaults := defaultMaintenance()
		defaults.DryRun, defaults.FullGC, defaults.CleanAgentRefs = m.DryRun, m.FullGC, m.CleanAgentRefs
		*m = defaults
	}
	return options, nil
}

func defaultMaintenance() model.MaintenanceOptions {
	return model.MaintenanceOptions{PruneLFS: true, PruneWorktrees: true, PackRefs: true, EnablePerfConfig: true, GC: true}
}

func inGroup(wanted, group string) bool {
	return wanted == "" || wanted == group
}

func isDirty(repo model.RepoSummary) bool {
	return groveapp.RepoDirty(repo) || repo.Ahead+repo.Behind > 0
}

func runCLI(ctx context.Context, svc *groveapp.Services, bus *eventbus.Bus, opts cliOptions, out io.Writer) error {
	s := NewStyles()
	if opts.command == "status" || opts.command == "dirty" {
		repos, err := svc.Workspace.ScanAll(ctx)
		if err != nil {
			return err
		}
		return printStatus(out, s, repos, opts.group, opts.command == "dirty")
	}

	repos, err := svc.Workspace.Discover(ctx)
	if err != nil {
		return err
	}
	var paths []string
	names := make(map[string]string)
	for _, repo := range repos {
		if inGroup(opts.group, repo.Group) {
			paths = append(paths, repo.Path)
			names[repo.Path] = repo.Name
			if repo.Group != "" {
				names[repo.Path] = repo.Group + "/" + repo.Name
			}
		}
	}
	switch opts.command {
	case "fetch":
		return fetchCLI(ctx, svc, bus, paths, names, out)
	case "health":
		reports, err := svc.Health.CheckAll(ctx, paths)
		return errors.Join(err, printHealth(out, s, reports))
	case "clean":
		var failed int
		for _, path := range paths {
			if err := ctx.Err(); err != nil {
				return err
			}
			result, err := svc.Health.RunMaintenance(ctx, path, opts.maintenance)
			lines := maintenanceLines(result)
			if err != nil {
				lines = append(lines, "✕ "+terminalText(err.Error()))
			}
			for i, line := range lines {
				switch {
				case strings.HasPrefix(line, "✓"):
					lines[i] = s.HealthOK.Render(line)
				case strings.HasPrefix(line, "•"):
					lines[i] = s.Brand.Render(line)
				case strings.HasPrefix(line, "✕"):
					lines[i] = s.HealthErr.Render(line)
				}
			}
			heading := s.Brand.Render("◆ "+terminalText(remotepath.Base(path))) + "  " + s.Muted.Render(terminalText(path))
			if _, err := fmt.Fprintf(out, "%s\n  %s\n", heading, strings.Join(lines, "\n  ")); err != nil {
				return err
			}
			if err != nil || maintenanceFailed(result) {
				failed++
			}
		}
		if failed > 0 {
			return fmt.Errorf("maintenance failed in %d repos", failed)
		}
		if len(paths) == 0 {
			_, err := fmt.Fprintln(out, "No matching repositories.")
			return err
		}
	}
	return nil
}

func fetchCLI(ctx context.Context, svc *groveapp.Services, bus *eventbus.Bus, paths []string, names map[string]string, out io.Writer) error {
	events, unsubscribe := bus.Subscribe(len(paths) + 1)
	printed := make(chan error, 1)
	s := NewStyles()
	countWidth, nameWidth := len(strconv.Itoa(max(1, len(paths)))), 0
	for _, name := range names {
		nameWidth = max(nameWidth, lipgloss.Width(terminalText(name)))
	}
	go func() {
		var err error
		for event := range events {
			if event.Type == model.EventBatchProgress && event.Batch != nil && err == nil {
				progress := *event.Batch
				name := defaultText(names[progress.Item.RepoPath], defaultText(progress.Item.RepoName, progress.Item.RepoPath))
				icon, state := s.HealthOK.Render("✓"), "fetched"
				if progress.Item.Skipped {
					icon, state = s.Muted.Render("○"), "skipped: "+progress.Item.Output
				} else if progress.Item.Error != "" {
					icon, state = s.HealthErr.Render("✕"), "failed: "+progress.Item.Error
				}
				_, err = fmt.Fprintf(out, "[%*d/%d] %s %s  %s\n", countWidth, progress.Completed, progress.Total, icon,
					fit(terminalText(name), max(nameWidth, lipgloss.Width(terminalText(name)))), terminalText(state))
			}
		}
		printed <- err
	}()
	result, err := svc.Workspace.BatchFetch(ctx, paths)
	unsubscribe()
	if printErr := <-printed; printErr != nil {
		return errors.Join(err, printErr)
	}
	summary := batchSummary(result)
	_, printErr := fmt.Fprintln(out, s.HeaderRule.Render(strings.Repeat("─", lipgloss.Width(summary)))+"\n"+s.Brand.Render(summary))
	if result.Failed > 0 {
		err = errors.Join(err, fmt.Errorf("fetch failed in %d repos", result.Failed))
	}
	return errors.Join(err, printErr)
}

func fetchProgress(progress model.BatchProgress) string {
	item := progress.Item
	name := item.RepoName
	if name == "" {
		name = item.RepoPath
	}
	state := "succeeded"
	switch {
	case item.Skipped:
		state = "skipped: " + item.Output
	case item.Error != "":
		state = "failed: " + item.Error
	}
	return fmt.Sprintf("[%d/%d] %s  %s", progress.Completed, progress.Total, terminalText(name), terminalText(state))
}

func batchSummary(result model.BatchResult) string {
	action := "Fetch"
	if result.Operation == "pull" {
		action = "Pull"
	}
	return fmt.Sprintf("%s complete · %d succeeded · %d failed · %d skipped", action, result.Succeeded, result.Failed, result.Skipped)
}

func printStatus(out io.Writer, s Styles, repos []model.RepoSummary, group string, dirtyOnly bool) error {
	rows := [][]string{{"Group", "Repo", "Branch", "S/U/?", "↑/↓", "WT", "Health"}}
	dirty, trees := 0, 0
	for _, repo := range repos {
		if !inGroup(group, repo.Group) || (dirtyOnly && !isDirty(repo)) {
			continue
		}
		if isDirty(repo) {
			dirty++
		}
		trees += repo.WorktreeCount
		wt := s.Muted.Render(strconv.Itoa(repo.WorktreeCount))
		if repo.WorktreeCount > 1 {
			wt = s.RenderWorktreeBadge(repo.WorktreeCount)
		}
		if slices.ContainsFunc(repo.Worktrees, func(wt model.WorktreeInfo) bool { return !wt.IsMain && wt.IsDirty }) {
			wt += " " + s.UnstagedCount.Render("●")
		}
		health := s.Muted.Render(GlyphHealthOK)
		if repo.HealthStatus == model.HealthWarn || repo.HealthStatus == model.HealthError {
			health = s.RenderHealthDot(repo.HealthStatus)
		}
		rows = append(rows, []string{
			s.TabInactive.Render(terminalText(repo.Group)),
			s.RepoName.Render(terminalText(repo.Name)),
			s.renderBranch(repo.Branch, repo.Detached, repo.HeadSHA),
			defaultText(s.RenderGitStatus(repo.StagedCount, repo.UnstagedCount, repo.UntrackedCount), s.Muted.Render("–")),
			defaultText(s.RenderAheadBehind(repo.Ahead, repo.Behind), s.Muted.Render("–")),
			wt,
			health,
		})
	}
	if len(rows) > 1 {
		command := "status"
		if dirtyOnly {
			command = "dirty"
		}
		if _, err := fmt.Fprintf(out, "%s  %d repos · %d dirty · %d wt\n", s.Brand.Render("◆ grove "+command), len(rows)-1, dirty, trees); err != nil {
			return err
		}
	}
	return printTable(out, s, rows, []bool{false, false, false, false, true, true, false})
}

func printHealth(out io.Writer, s Styles, reports []model.HealthReport) error {
	rows := [][]string{{"Repo", ".git/objects", ".git/lfs", "Prunable WT", "Cleanable refs", "Missing perf config", "Status"}}
	for _, report := range reports {
		lfs := FormatBytes(report.LFSBytes)
		if report.LFSBytes == 0 {
			lfs = s.Muted.Render(lfs)
		}
		prunable := s.Muted.Render(strconv.Itoa(report.PrunableWorktrees))
		if report.PrunableWorktrees > 0 {
			prunable = s.HealthWarn.Render(strconv.Itoa(report.PrunableWorktrees))
		}
		cleanable := s.Muted.Render(strconv.Itoa(len(report.CleanableRefs)))
		if len(report.CleanableRefs) > 0 {
			cleanable = s.HealthWarn.Render(strconv.Itoa(len(report.CleanableRefs)))
		}
		perf := s.Muted.Render("–")
		if len(report.MissingPerfConfig) > 0 {
			perf = s.HealthWarn.Render(terminalText(strings.Join(report.MissingPerfConfig, ", ")))
		}
		rows = append(rows, []string{
			s.RepoName.Render(terminalText(report.RepoName)),
			FormatBytes(report.GitObjectsBytes),
			lfs,
			prunable,
			cleanable,
			perf,
			s.renderHealthLabel(report.Status),
		})
	}
	if err := printTable(out, s, rows, []bool{false, true, true, true, true, false, false}); err != nil {
		return err
	}
	var failed int
	for _, report := range reports {
		if report.Status == model.HealthError {
			failed++
			if _, err := fmt.Fprintf(out, "%s  %s\n", terminalText(report.RepoPath), terminalText(strings.Join(report.Issues, ", "))); err != nil {
				return err
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("health check failed in %d repos", failed)
	}
	return nil
}

func printTable(out io.Writer, s Styles, rows [][]string, rightAlign []bool) error {
	if len(rows) < 2 {
		_, err := fmt.Fprintln(out, "No matching repositories.")
		return err
	}
	widths := make([]int, len(rows[0]))
	for _, row := range rows {
		for col, cell := range row {
			widths[col] = max(widths[col], lipgloss.Width(cell))
		}
	}
	tableWidth := (len(widths) - 1) * 2
	for _, w := range widths {
		tableWidth += w
	}
	for index, row := range rows {
		var line strings.Builder
		for col, cell := range row {
			if index == 0 {
				cell = s.Brand.Render(cell)
			}
			pad := widths[col] - lipgloss.Width(cell)
			if col < len(rightAlign) && rightAlign[col] {
				line.WriteString(strings.Repeat(" ", pad))
				line.WriteString(cell)
			} else {
				line.WriteString(cell)
				if col < len(row)-1 {
					line.WriteString(strings.Repeat(" ", pad))
				}
			}
			if col < len(row)-1 {
				line.WriteString("  ")
			}
		}
		if _, err := fmt.Fprintln(out, line.String()); err != nil {
			return err
		}
		if index == 0 {
			if _, err := fmt.Fprintln(out, s.HeaderRule.Render(strings.Repeat("─", tableWidth))); err != nil {
				return err
			}
		}
	}
	return nil
}

func maintenanceLines(result model.MaintenanceResult) []string {
	lines := []string{"Maintenance complete"}
	if result.DryRun {
		lines[0] = "Dry run · planned actions"
	} else if maintenanceFailed(result) {
		lines[0] = "Maintenance finished with errors"
	}
	for _, step := range result.Steps {
		if step.Error != "" {
			lines = append(lines, "✕ "+terminalText(step.Action)+"  "+terminalText(step.Error))
		} else if result.DryRun {
			lines = append(lines, "• "+terminalText(step.Action))
		} else {
			lines = append(lines, "✓ "+terminalText(step.Action))
		}
	}
	if len(result.DeletedRefs) > 0 {
		label := "Deleted "
		if result.DryRun {
			label = "Would delete "
		}
		for _, ref := range result.DeletedRefs {
			lines = append(lines, label+terminalText(ref))
		}
	} else if slices.ContainsFunc(result.Steps, func(step model.MaintenanceStepResult) bool {
		return step.Output == "No cleanable refs"
	}) {
		lines = append(lines, "No cleanable refs")
	}
	return lines
}

func maintenanceFailed(result model.MaintenanceResult) bool {
	return slices.ContainsFunc(result.Steps, func(step model.MaintenanceStepResult) bool { return step.Error != "" })
}

func defaultText(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// Escape control characters and expand tabs to 4-column stops before Git-derived text reaches the terminal.
func terminalText(text string) string {
	out, _ := terminalTextAt(text, 0)
	return out
}

func terminalTextAt(text string, col int) (string, int) {
	plain := true
	for i := 0; i < len(text); i++ {
		if b := text[i]; b < 0x20 || b >= 0x7f {
			plain = false
			break
		}
	}
	if plain {
		return text, col + len(text)
	}
	text = sanitizeUTF8(text)
	var b strings.Builder
	b.Grow(len(text))
	state := -1
	for rest := text; len(rest) > 0; {
		var cluster string
		var width int
		cluster, rest, width, state = ansi.FirstGraphemeCluster(rest, state)
		if len(cluster) == 1 {
			switch c := cluster[0]; {
			case c == '\t':
				n := 4 - col%4
				b.WriteString("    "[:n])
				col += n
			case c == '\n' || c == '\r':
				b.WriteRune('↵')
				col++
			case c < 0x20 || c == 0x7f:
				b.WriteRune(utf8.RuneError)
				col++
			default:
				b.WriteByte(c)
				col++
			}
			continue
		}
		if strings.IndexFunc(cluster, unicode.IsControl) >= 0 {
			for _, r := range cluster {
				switch {
				case r == '\t':
					n := 4 - col%4
					b.WriteString("    "[:n])
					col += n
				case r == '\n' || r == '\r':
					b.WriteRune('↵')
					col++
				case unicode.IsControl(r):
					b.WriteRune(utf8.RuneError)
					col++
				default:
					b.WriteRune(r)
					col += ansi.StringWidth(string(r))
				}
			}
			continue
		}
		b.WriteString(cluster)
		col += width
	}
	return b.String(), col
}

// sanitizeUTF8 replaces each invalid UTF-8 byte individually (matching strings.Map / range)
// before grapheme segmentation so col and ansi.StringWidth agree and output stays valid UTF-8.
func sanitizeUTF8(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
		} else {
			b.WriteString(text[i : i+size])
		}
		i += size
	}
	return b.String()
}
