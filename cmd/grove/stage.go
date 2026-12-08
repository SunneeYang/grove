package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"grove/internal/core/diff"
	"grove/internal/core/history"
	"grove/internal/core/lfs"
	"grove/internal/core/model"
)

const commitPage = 200

type stageMode int

const (
	stageCommits stageMode = iota
	stageChanges
	stageStash
)

type stageFocus int

const (
	stageGraph stageFocus = iota
	stageFiles
	stageDiff
)

type revision struct{ sha, name string }
type stageState struct {
	mode, previous         stageMode
	focus                  stageFocus
	sort                   model.CommitSortOrder
	commits                []model.CommitItem
	cursor, lanes          int
	more, graphBusy        bool
	graphErr               error
	selectSHA, filePath    string
	graphLoad, previewLoad request
	a, b                   revision
	metadata               bool
	detail                 model.CommitItem
	stash                  model.StashItem

	allFiles, files                          []model.FileChange
	fileCursor                               int
	flat                                     bool
	folders                                  map[string]bool
	wantFile                                 model.FileChange
	filesBusy, patchBusy                     bool
	fileErr, patchErr                        error
	patch                                    model.FileDiff
	oldPtr, newPtr                           *model.LFSPointer
	downloaded, raw, split                   bool
	lines                                    []model.DiffLine
	hunks                                    []int
	splitRows                                []splitRow
	splitMarks                               []int
	offset, horizontal, hunk, metadataOffset int
}

func newStage() stageState {
	return stageState{sort: model.SortByDate, folders: make(map[string]bool)}
}

type graphMsg struct {
	id           int
	commits      []model.CommitItem
	lanes, count int
	err          error
}

type inspectorMsg struct {
	id     int
	detail model.CommitItem
	files  []model.FileChange
	err    error
}

type patchMsg struct {
	id             int
	patch          model.FileDiff
	oldPtr, newPtr *model.LFSPointer
	downloaded     bool
	lines          []model.DiffLine
	hunks          []int
	splitRows      []splitRow
	splitMarks     []int
	err            error
}

func (m *app) selectedCommit() model.CommitItem {
	s := &m.stage
	if s.cursor >= 0 && s.cursor < len(s.commits) {
		return s.commits[s.cursor]
	}
	return model.CommitItem{}
}

func (m *app) loadGraph(appendPage bool) tea.Cmd {
	s, target := &m.stage, m.active.target()
	if target == "" {
		return nil
	}
	ctx, id := s.graphLoad.start(m.ctx)
	s.graphBusy, s.graphErr = true, nil
	head := m.active.repo.HeadSHA
	if m.active.tree != nil {
		head = m.active.tree.HeadSHA
	}
	if !appendPage {
		if s.selectSHA == "" && m.queries[2] == "" && s.filePath == "" {
			s.selectSHA = defaultText(m.selectedCommit().Hash, head)
		}
		s.commits, s.cursor, s.more = nil, 0, false
		if s.mode == stageCommits {
			s.previewLoad.stop()
			s.allFiles, s.files, s.detail = nil, nil, model.CommitItem{}
			s.filesBusy, s.fileErr = false, nil
			s.resetPatch()
		}
	}
	var previous []model.CommitItem
	if appendPage {
		previous = slices.Clone(s.commits)
	}
	query := history.CommitQuery{AllBranches: true, Limit: commitPage, Skip: len(previous), Search: m.queries[2], FilePath: s.filePath, SortOrder: s.sort}
	svc := m.svc.history
	return func() tea.Msg {
		if err := requireCheckout(target); err != nil {
			return graphMsg{id: id, err: err}
		}
		items, err := svc.ListCommits(ctx, target, query)
		if err != nil {
			return graphMsg{id: id, err: err}
		}
		count := len(items)
		items = append(previous, items...)
		return graphMsg{id: id, commits: items, lanes: history.BuildGraph(items, head), count: count}
	}
}

func (m *app) applyGraph(msg graphMsg) tea.Cmd {
	s := &m.stage
	if msg.id != s.graphLoad.id {
		return nil
	}
	s.graphBusy, s.graphErr = false, msg.err
	if msg.err != nil {
		return nil
	}
	s.commits, s.lanes, s.more = msg.commits, msg.lanes, msg.count == commitPage
	if s.selectSHA != "" {
		i := slices.IndexFunc(s.commits, func(c model.CommitItem) bool { return c.Hash == s.selectSHA })
		if i >= 0 {
			s.cursor = i
		} else if s.more {
			return m.loadGraph(true)
		}
		s.selectSHA = ""
	}
	if s.mode == stageCommits && s.b.sha == "" {
		return m.inspect()
	}
	if s.mode == stageCommits && s.b.sha != "" && s.allFiles == nil {
		return m.inspect()
	}
	return nil
}

func (m *app) showStage(mode stageMode) tea.Cmd {
	s := &m.stage
	s.mode, s.focus = mode, stageFiles
	if mode == stageCommits {
		s.focus = stageGraph
	}
	m.jumpFocus(paneStage)
	if mode == stageCommits && len(s.commits) == 0 && !s.graphBusy {
		return m.loadGraph(false)
	}
	return m.inspect()
}

func (m *app) inspect() tea.Cmd {
	s, path := &m.stage, m.active.target()
	ctx, id := s.previewLoad.start(m.ctx)
	s.allFiles, s.files, s.detail = nil, nil, model.CommitItem{}
	s.fileCursor, s.metadataOffset = 0, 0
	s.filesBusy, s.fileErr = false, nil
	s.resetPatch()
	if path == "" {
		return nil
	}
	svc, mode, a, b, st, commit := m.svc, s.mode, s.a.sha, s.b.sha, s.stash.Ref, m.selectedCommit().Hash
	if mode == stageChanges {
		s.allFiles, s.fileErr = m.data.changes, m.data.changeErr
		return m.filterFiles(nil)
	}
	if mode == stageCommits && b == "" && commit == "" {
		return nil
	}
	s.filesBusy = true
	return func() tea.Msg {
		msg := inspectorMsg{id: id}
		switch {
		case mode == stageStash:
			msg.files, msg.err = svc.stash.GetFiles(ctx, path, st)
		case b != "":
			msg.files, msg.err = svc.diff.GetRangeDiff(ctx, path, a, b)
		default:
			detail, err := svc.history.GetCommitDetail(ctx, path, commit)
			msg.detail = detail
			msg.files, msg.err = svc.history.GetCommitFiles(ctx, path, commit)
			msg.err = errors.Join(msg.err, err)
		}
		return msg
	}
}

func (m *app) applyInspector(msg inspectorMsg) tea.Cmd {
	s := &m.stage
	if msg.id != s.previewLoad.id {
		return nil
	}
	s.detail, s.allFiles, s.fileErr, s.filesBusy = msg.detail, msg.files, msg.err, false
	return m.filterFiles(nil)
}

func (s *stageState) resetPatch() {
	s.patch, s.patchErr, s.patchBusy = model.FileDiff{}, nil, false
	s.lines, s.hunks, s.oldPtr, s.newPtr = nil, nil, nil, nil
	s.downloaded, s.raw = false, false
	s.splitRows, s.splitMarks = nil, nil
	s.offset, s.horizontal, s.hunk = 0, 0, 0
}

type stageFileRow struct {
	file       int
	key, label string
	header     bool
}

func (s *stageState) fileRows() []stageFileRow {
	var rows []stageFileRow
	groups := []bool{false}
	if s.mode == stageChanges {
		groups = []bool{true, false}
	}
	for _, staged := range groups {
		if s.mode == stageChanges {
			label := "UNSTAGED"
			if staged {
				label = "STAGED"
			}
			count := 0
			for _, file := range s.files {
				if file.Staged == staged {
					count++
				}
			}
			if count == 0 {
				continue
			}
			rows = append(rows, stageFileRow{file: -1, label: fmt.Sprintf("%s (%d)", label, count), header: true})
		}
		var last string
		for i, file := range s.files {
			if s.mode == stageChanges && file.Staged != staged {
				continue
			}
			dir := path.Dir(file.Path)
			if !s.flat && dir != "." {
				key := fmt.Sprintf("%t:%s", staged, dir)
				if last != dir {
					rows = append(rows, stageFileRow{file: -1, key: key, label: dir})
					last = dir
				}
				if s.folders[key] {
					continue
				}
			} else {
				last = ""
			}
			label := file.Path
			if !s.flat {
				label = path.Base(file.Path)
			}
			rows = append(rows, stageFileRow{file: i, label: label})
		}
	}
	return rows
}

func (s *stageState) file() (model.FileChange, bool) {
	rows := s.fileRows()
	if s.fileCursor < 0 || s.fileCursor >= len(rows) || rows[s.fileCursor].file < 0 {
		return model.FileChange{}, false
	}
	return s.files[rows[s.fileCursor].file], true
}

func (m *app) filterFiles(prefer *model.FileChange) tea.Cmd {
	s := &m.stage
	fallback, ok := s.file()
	if !ok {
		fallback = s.wantFile
	}
	if prefer != nil {
		fallback = *prefer
	}
	s.wantFile = model.FileChange{}
	s.files = s.files[:0]
	query := ""
	if s.mode != stageCommits {
		query = strings.ToLower(m.queries[3])
	}
	for _, file := range s.allFiles {
		if query == "" || strings.Contains(strings.ToLower(file.Path), query) {
			s.files = append(s.files, file)
		}
	}
	slices.SortStableFunc(s.files, func(a, b model.FileChange) int {
		if a.Staged != b.Staged {
			if a.Staged {
				return -1
			}
			return 1
		}
		// Keep direct files together and keep each collapsed directory contiguous.
		if dir := strings.Compare(path.Dir(a.Path), path.Dir(b.Path)); dir != 0 {
			return dir
		}
		return strings.Compare(a.Path, b.Path)
	})
	rows := s.fileRows()
	s.fileCursor = 0
	for _, match := range []func(model.FileChange) bool{
		func(f model.FileChange) bool { return f.Path == fallback.Path && f.Staged == fallback.Staged },
		func(f model.FileChange) bool { return f.Path == fallback.Path },
		func(model.FileChange) bool { return true },
	} {
		i := slices.IndexFunc(rows, func(r stageFileRow) bool { return r.file >= 0 && match(s.files[r.file]) })
		if i >= 0 {
			s.fileCursor = i
			break
		}
	}
	return m.loadPatch(false)
}

func (m *app) loadPatch(force bool) tea.Cmd {
	s := &m.stage
	if s.filesBusy {
		return nil
	}
	ctx, id := s.previewLoad.start(m.ctx)
	s.resetPatch()
	f, ok := s.file()
	target := m.active.target()
	if !ok || target == "" {
		return nil
	}
	s.patchBusy = true
	svc, mode, a, b, st, commit, hasLFS := m.svc, s.mode, s.a.sha, s.b.sha, s.stash.Ref, m.selectedCommit().Hash, m.data.lfs.Enabled
	return func() tea.Msg {
		msg := patchMsg{id: id}
		opts := diff.DiffOptions{Staged: f.Staged, Force: force, Highlight: true}
		switch {
		case mode == stageChanges:
			msg.patch, msg.err = svc.diff.GetFileDiff(ctx, target, f.Path, opts)
		case mode == stageStash:
			msg.patch, msg.err = svc.stash.GetFileDiff(ctx, target, st, f.Path, opts)
		case b != "":
			msg.patch, msg.err = svc.diff.GetRangeFileDiff(ctx, target, a, b, f.Path, opts)
		default:
			msg.patch, msg.err = svc.history.GetCommitFileDiff(ctx, target, commit, f.Path, opts)
		}
		if msg.err != nil {
			return msg
		}
		msg.oldPtr, msg.newPtr, _ = lfs.ParseDiffPointers(msg.patch)
		if hasLFS && (msg.oldPtr != nil || msg.newPtr != nil) {
			files, _ := svc.lfs.ListTrackedFiles(ctx, target)
			ptr := msg.newPtr
			if ptr == nil {
				ptr = msg.oldPtr
			}
			msg.downloaded = slices.ContainsFunc(files, func(file model.LFSFile) bool {
				return file.Path == f.Path && file.Downloaded && strings.TrimPrefix(file.OID, "sha256:") == ptr.OID
			})
		}
		msg.lines, msg.hunks = flattenPatch(msg.patch.Hunks)
		msg.splitRows, msg.splitMarks = prepareSplitDiff(msg.patch.Hunks)
		msg.patch.Raw = ""
		return msg
	}
}

func flattenPatch(hunks []model.DiffHunk) ([]model.DiffLine, []int) {
	var lines []model.DiffLine
	var marks []int
	for _, h := range hunks {
		marks = append(marks, len(lines))
		lines = append(lines, model.DiffLine{Kind: model.DiffMeta, Text: h.Header})
		lines = append(lines, h.Lines...)
	}
	return lines, marks
}

func (m *app) applyPatch(msg patchMsg) {
	s := &m.stage
	if msg.id != s.previewLoad.id {
		return
	}
	s.patch, s.patchErr, s.patchBusy = msg.patch, msg.err, false
	s.lines, s.hunks, s.oldPtr, s.newPtr, s.downloaded = msg.lines, msg.hunks, msg.oldPtr, msg.newPtr, msg.downloaded
	s.splitRows, s.splitMarks = msg.splitRows, msg.splitMarks
}

func (m *app) markCompare(sha, name string) tea.Cmd {
	s := &m.stage
	if sha == "" {
		return nil
	}
	if s.a.sha == sha || s.b.sha == sha {
		return m.clearCompare()
	}
	if s.a.sha == "" {
		s.a = revision{sha, name}
		m.setNotice("Marked [A] "+name, nil)
		return nil
	}
	s.b = revision{sha, name}
	if s.mode != stageCommits {
		s.mode, s.focus = stageCommits, stageGraph
	}
	m.jumpFocus(paneStage)
	return m.inspect()
}

func (m *app) clearCompare() tea.Cmd {
	m.stage.a, m.stage.b = revision{}, revision{}
	m.setNotice("", nil)
	return m.inspect()
}

func (m *app) stageEscape() tea.Cmd {
	s := &m.stage
	if s.mode == stageStash {
		return m.showStage(s.previous)
	}
	if s.a.sha != "" {
		return m.clearCompare()
	}
	if s.mode == stageCommits && s.filePath != "" {
		s.filePath, s.selectSHA = "", ""
		return m.loadGraph(false)
	}
	return m.applySearch("")
}

func (m *app) fileHistory() tea.Cmd {
	file, ok := m.stage.file()
	if !ok {
		return nil
	}
	m.stage.mode, m.stage.focus, m.stage.filePath = stageCommits, stageGraph, file.Path
	m.stage.a, m.stage.b = revision{}, revision{}
	m.queries[2], m.stage.selectSHA = "", ""
	return m.loadGraph(false)
}

func (m *app) stageKey(k string) tea.Cmd {
	s := &m.stage
	if m.focus != paneStage || m.active.target() == "" {
		return nil
	}
	if s.mode == stageCommits && k == "i" && s.b.sha == "" {
		s.metadata = !s.metadata
		s.metadataOffset = 0
		if s.metadata && s.focus == stageFiles {
			s.focus = stageDiff
		}
		return nil
	}
	switch s.focus {
	case stageGraph:
		return m.graphKey(k)
	case stageFiles:
		return m.fileKey(k)
	case stageDiff:
		return m.patchKey(k)
	}
	return nil
}

func (m *app) graphKey(k string) tea.Cmd {
	s := &m.stage
	count := len(s.commits)
	if s.more {
		count++
	}
	if index, ok := listMove(k, s.cursor, count, max(4, m.height/3)); ok {
		s.selectSHA = ""
		if index >= len(s.commits) && s.more && !s.graphBusy {
			return m.loadGraph(true)
		}
		if index != s.cursor && index < len(s.commits) {
			s.cursor = index
			if s.b.sha == "" {
				return m.inspect()
			}
		}
		return nil
	}
	c := m.selectedCommit()
	if k == "s" {
		if s.sort == model.SortByTopo {
			s.sort = model.SortByDate
		} else {
			s.sort = model.SortByTopo
		}
		s.selectSHA = c.Hash
		return m.loadGraph(false)
	}
	if c.Hash == "" {
		return nil
	}
	if m.busy != "" && k != "v" {
		return nil
	}
	svc, target := m.svc.branch, m.active.target()
	switch k {
	case "enter":
		if s.a.sha != "" && s.a.sha != c.Hash && s.b.sha == "" {
			return m.markCompare(c.Hash, c.ShortHash)
		}
		return m.checkoutDetached(c.Hash, c.ShortHash+" · "+c.Subject, "Commit")
	case "v":
		return m.markCompare(c.Hash, c.ShortHash)
	case "X":
		if s.b.sha != "" {
			s.a, s.b = s.b, s.a
			return m.inspect()
		}
		if !m.guardOperation() {
			m.dialog = &dialog{kind: "reset", ref: c.Hash, description: c.ShortHash + " · " + c.Subject + " · " + c.Author, index: 1}
		}
	case "C":
		if !m.guardOperation() {
			return m.branchAction("Cherry-picking…", nil, func(ctx context.Context) (model.BranchOpResult, error) { return svc.CherryPick(ctx, target, c.Hash) })
		}
	case "V":
		if !m.guardOperation() {
			m.openConfirm("Revert Commit", "Revert "+c.ShortHash+" · "+c.Subject+"?", true, "", func(ctx context.Context, _ bool) (string, error) {
				r, err := svc.Revert(ctx, target, c.Hash)
				return r.Output, err
			})
		}
	case "n":
		return m.newBranch(c.Hash, c.ShortHash)
	case "t":
		return m.newTag(c.Hash, c.ShortHash)
	case "y":
		out := m.output
		return func() tea.Msg {
			_, err := fmt.Fprintf(out, "\x1b]52;c;%s\x07", base64.StdEncoding.EncodeToString([]byte(c.Hash)))
			return clipboardMsg{short: c.ShortHash, err: err}
		}
	}
	return nil
}

type clipboardMsg struct {
	short string
	err   error
}

func (m *app) fileKey(k string) tea.Cmd {
	s := &m.stage
	rows := s.fileRows()
	if index, ok := listMove(k, s.fileCursor, len(rows), 5); ok {
		if index != s.fileCursor {
			s.fileCursor = index
			return m.loadPatch(false)
		}
		return nil
	}
	file, ok := s.file()
	switch k {
	case "T":
		s.flat = !s.flat
		return m.filterFiles(&file)
	case "enter":
		if ok {
			s.focus = stageDiff
		}
	case " ":
		if !ok && s.fileCursor < len(rows) && rows[s.fileCursor].key != "" {
			key := rows[s.fileCursor].key
			s.folders[key] = !s.folders[key]
			return nil
		}
		if s.mode == stageChanges && ok && m.busy == "" {
			return m.stagePaths(file.Staged, changePaths(file))
		}
	case "V":
		s.split = !s.split
	case "c":
		if s.mode == stageChanges && m.busy == "" {
			return m.openCommit()
		}
	case "s":
		if s.mode == stageChanges && ok && m.busy == "" {
			m.openStash(file.Path)
		}
	case "a", "u", "x":
		return m.fileAction(k, file, ok)
	}
	return nil
}

func changePaths(file model.FileChange) []string {
	if file.OldPath != "" && file.OldPath != file.Path {
		return []string{file.Path, file.OldPath}
	}
	return []string{file.Path}
}

func (m *app) fileAction(k string, file model.FileChange, ok bool) tea.Cmd {
	s := &m.stage
	if m.busy != "" {
		return nil
	}
	if s.mode == stageStash {
		switch k {
		case "a":
			return m.applyStash("apply", s.stash)
		case "x":
			m.dropStash(s.stash)
		}
		return nil
	}
	if s.mode != stageChanges {
		return nil
	}
	switch k {
	case "a", "u":
		var paths []string
		unstage := k == "u"
		for _, change := range s.allFiles {
			if change.Staged == unstage {
				paths = append(paths, changePaths(change)...)
			}
		}
		return m.stagePaths(unstage, paths)
	case "x":
		if !ok || file.Staged {
			return nil
		}
		svc, target := m.svc.diff, m.active.target()
		m.openConfirm("Discard Changes", "Discard unstaged changes in "+file.Path+"?", true, "", func(ctx context.Context, _ bool) (string, error) {
			return "Discarded " + file.Path, svc.DiscardFiles(ctx, target, changePaths(file))
		})
	}
	return nil
}

func (m *app) stagePaths(unstage bool, paths []string) tea.Cmd {
	if len(paths) == 0 {
		return nil
	}
	svc, target := m.svc.diff, m.active.target()
	m.stage.wantFile, _ = m.stage.file()
	return m.repoAction("Updating index…", nil, func(ctx context.Context) (string, error) {
		if unstage {
			return "Unstaged changes", svc.UnstageFiles(ctx, target, paths)
		}
		return "Staged changes", svc.StageFiles(ctx, target, paths)
	})
}

func (m *app) scrollHorizontal(left bool) {
	delta := 8
	if left {
		delta = -8
	}
	m.stage.horizontal = max(0, m.stage.horizontal+delta)
}

func (m *app) patchKey(k string) tea.Cmd {
	s := &m.stage
	if s.mode == stageCommits && s.metadata && s.b.sha == "" {
		if index, ok := listMove(k, s.metadataOffset, len(metadataLines(s.detail)), max(4, m.height/4)); ok {
			s.metadataOffset = index
		}
		return nil
	}
	if index, ok := listMove(k, s.offset, m.patchLineCount(), max(4, m.height/4)); ok {
		s.offset = index
		marks := s.hunks
		if s.split {
			marks = s.splitMarks
		}
		for i, mark := range marks {
			if mark > s.offset {
				break
			}
			s.hunk = i
		}
		return nil
	}
	switch k {
	case ",", ".":
		m.scrollHorizontal(k == ",")
	case "V":
		s.split = !s.split
		marks := s.hunks
		if s.split {
			marks = s.splitMarks
		}
		s.offset = 0
		if s.hunk < len(marks) {
			s.offset = marks[s.hunk]
		}
	case "{", "}":
		if len(s.hunks) == 0 {
			return nil
		}
		delta := 1
		if k == "{" {
			delta = -1
		}
		s.hunk = max(0, min(len(s.hunks)-1, s.hunk+delta))
		s.offset = s.hunks[s.hunk]
		if s.split {
			s.offset = s.splitMarks[s.hunk]
		}
	case "w":
		if s.oldPtr != nil || s.newPtr != nil {
			s.raw = !s.raw
		}
	case "enter":
		if (s.patch.TooLarge || s.patch.Truncated) && !s.patch.IsBinary {
			return m.loadPatch(true)
		}
		if (s.oldPtr != nil || s.newPtr != nil) && !s.raw && m.busy == "" {
			if file, ok := s.file(); ok {
				return m.pullLFS(file.Path, nil)
			}
		}
	case " ":
		if s.mode == stageChanges && m.busy == "" && s.hunk < len(s.patch.Hunks) {
			file, ok := s.file()
			if !ok {
				return nil
			}
			hunk, svc, target := s.patch.Hunks[s.hunk], m.svc.diff, m.active.target()
			s.wantFile = file
			return m.repoAction("Updating hunk…", nil, func(ctx context.Context) (string, error) {
				return "Updated index hunk", svc.StageHunk(ctx, target, file.Path, hunk, file.Staged)
			})
		}
	case "c", "a", "x":
		return m.fileKey(k)
	}
	return nil
}

func (m *app) patchLineCount() int {
	s := &m.stage
	if !s.split {
		return len(s.lines)
	}
	return len(s.splitRows)
}

func metadataLines(c model.CommitItem) []string {
	if c.Hash == "" {
		return nil
	}
	lines := []string{"SHA      " + c.Hash, "Author   " + c.Author + " <" + c.Email + ">",
		"Date     " + c.Date.Format(time.RFC1123), "Parents  " + strings.Join(c.Parents, " "),
		"Refs     " + strings.Join(c.Refs, ", "), "", c.Subject}
	if c.Body != "" {
		lines = append(lines, "")
		lines = append(lines, strings.Split(c.Body, "\n")...)
	}
	return lines
}

func (m *app) stageName() string {
	switch m.stage.mode {
	case stageChanges:
		return "Local Changes"
	case stageStash:
		return "Stash Preview"
	default:
		return "All Commits"
	}
}

func (m *app) stageTitle() (string, string, string) {
	s := &m.stage
	title, right, bottom := m.stageName(), "", ""
	if s.mode == stageCommits {
		total := fmt.Sprintf("%d", len(s.commits))
		if s.more {
			total += "+"
		}
		title += " · " + total
		if s.b.sha != "" {
			title = "All Commits · Compare " + terminalText(s.a.name) + " ↔ " + terminalText(s.b.name)
		}
		right = "[By Date] Topo"
		if s.sort == model.SortByTopo {
			right = "By Date [Topo]"
		}
		if m.queries[2] != "" {
			right += " · /" + terminalText(m.queries[2])
		}
		if s.filePath != "" {
			right += " · File: " + terminalText(path.Base(s.filePath)) + " ✕"
		}
		if len(s.commits) > 0 {
			bottom = fmt.Sprintf("%d/%s", s.cursor+1, total)
		}
	} else if len(s.files) > 0 {
		bottom = fmt.Sprintf("%d files", len(s.files))
	}
	if m.zoom {
		switch s.focus {
		case stageFiles:
			title += " · Files"
		case stageDiff:
			if s.mode == stageCommits && s.metadata && s.b.sha == "" {
				title += " · Commit"
			} else {
				title += " · Diff"
			}
		}
		// Keep the badge visible even when the stage title needs clipping.
		right = "[ZOOM]"
	}
	return title, right, bottom
}

func (m *app) stageLines(w, h int) []string {
	if w < 1 || h < 1 {
		return nil
	}
	s := &m.stage
	if m.active.target() == "" {
		return []string{m.styles.Muted.Render(" Select a repository or worktree.")}
	}
	var lines []string
	if m.data.op.InProgress {
		lines = append(lines, m.conflictBanner(w))
	}
	if s.mode == stageStash {
		st := s.stash
		label := strings.TrimSpace(strings.Join([]string{st.Ref, st.Branch, st.Message}, " · "))
		lines = append(lines, alignBar(terminalText(label), "[a] Apply · [p] Pop · [x] Drop · [Esc] Close", w))
	}
	h -= len(lines)
	if h <= 0 {
		return lines
	}
	switch {
	case m.zoom && s.focus == stageGraph:
		return append(lines, m.graphLines(w, h)...)
	case m.zoom && s.focus == stageFiles:
		return append(lines, m.stageFiles(w, h)...)
	case m.zoom && s.focus == stageDiff:
		if s.mode == stageCommits && s.metadata && s.b.sha == "" {
			return append(lines, m.metadataView(w, h)...)
		}
		return append(lines, m.patchLines(w, h)...)
	case s.mode != stageCommits:
		return append(lines, m.fileInspector(w, h, 5, m.width >= wideWidth || w >= 78)...)
	}
	percent := 54
	if m.width >= wideWidth {
		percent = 52
	}
	if m.width < narrowWidth {
		percent = 58
	}
	graphH := min(max(1, h-3), max(6, h*percent/100))
	fileLimit := 5
	if h <= 22 {
		graphH = min(graphH, max(5, h-11))
		fileLimit = 3
		if h <= 20 {
			fileLimit = 2
		}
	}
	lines = append(lines, fillLines(m.graphLines(w, graphH), w, graphH)...)
	lines = append(lines, insideRule(w, m.focus == paneStage && s.focus == stageGraph))
	lines = append(lines, m.inspectorSummary(w))
	remaining := h - graphH - 2
	if remaining <= 0 {
		return lines
	}
	if s.metadata && s.b.sha == "" {
		return append(lines, m.metadataView(w, remaining)...)
	}
	return append(lines, m.fileInspector(w, remaining, fileLimit, m.width >= narrowWidth && w >= 78)...)
}

func (m *app) conflictBanner(w int) string {
	op := m.data.op
	text := fmt.Sprintf(" ▲ %s CONFLICT (%d files) · [C] Continue · [A] Abort · [E] lazygit · [f] Fork", strings.ToUpper(string(op.Kind)), len(op.ConflictFiles))
	st := lipgloss.NewStyle().Foreground(tuiConflictFg).Background(tuiConflictBg).Bold(true)
	return st.Render(fit(text, w))
}

func (m *app) graphLines(w, h int) []string {
	s := &m.stage
	if h <= 0 {
		return nil
	}
	if s.graphErr != nil {
		return []string{m.styles.HealthErr.Render(" " + terminalText(s.graphErr.Error()))}
	}
	if len(s.commits) == 0 {
		value := "No matching commits."
		if s.graphBusy {
			value = "Loading commits…"
		}
		return []string{m.styles.Muted.Render(" " + value)}
	}
	count := len(s.commits)
	if s.more {
		count++
	}
	start := visibleStart(s.cursor, count, h)
	var lines []string
	for i := start; i < min(count, start+h); i++ {
		if i == len(s.commits) {
			label := "  Load More…"
			if s.graphBusy {
				label = "  Loading commits…"
			}
			lines = append(lines, m.styles.Muted.Render(label))
			continue
		}
		c := s.commits[i]
		tag := ""
		switch c.Hash {
		case s.a.sha:
			tag = "[A]"
		case s.b.sha:
			tag = "[B]"
		}
		lines = append(lines, m.styles.renderGraphRow(c, w, s.lanes, i == s.cursor, m.focus == paneStage && s.focus == stageGraph, tag, s.a.sha != ""))
	}
	return lines
}

func (m *app) inspectorSummary(w int) string {
	s := &m.stage
	if s.b.sha != "" {
		left := " Comparing " + m.styles.SelectionBar.Render("[A "+terminalText(s.a.name)+"]") + " ↔ " +
			lipgloss.NewStyle().Foreground(tuiCompareBFg).Background(tuiCompareBBg).Render("[B "+terminalText(s.b.name)+"]")
		if tally := fileTally(s.allFiles); tally != "" {
			left += " · " + tally
		}
		return alignBar(left, "[X] Swap ↔ · [Esc] Clear", w)
	}
	commit := s.detail
	if commit.Hash == "" {
		commit = m.selectedCommit()
	}
	tabs := "[Changes] Commit"
	if s.metadata {
		tabs = "Changes [Commit]"
	}
	left := " " + m.styles.DiffHeaderActive.Render(tabs)
	if commit.Hash != "" {
		left += " │ " + terminalText(commit.Author) + " · " + terminalText(commit.ShortHash) + " · " + relativeDate(commit.Date) + " · " + terminalText(commit.Subject)
	}
	return alignBar(left, fileTally(s.allFiles), w)
}

func fileTally(files []model.FileChange) string {
	if len(files) == 0 {
		return ""
	}
	var added, removed int
	for _, file := range files {
		added += file.Additions
		removed += file.Deletions
	}
	return fmt.Sprintf("%d files +%d −%d", len(files), added, removed)
}

func (m *app) metadataView(w, h int) []string {
	s := &m.stage
	lines := metadataLines(s.detail)
	if len(lines) == 0 {
		return []string{m.styles.Muted.Render(" Loading commit details…")}
	}
	start := min(s.metadataOffset, max(0, len(lines)-h))
	for i := range lines {
		lines[i] = " " + terminalText(lines[i])
	}
	return fillLines(lines[start:], w, h)
}

func (m *app) fileInspector(w, h, fileLimit int, split bool) []string {
	if h <= 0 {
		return nil
	}
	s := &m.stage
	if split && w >= 40 {
		fileW := clamp(w*34/100, 24, 38)
		diffW := w - fileW - 1
		left, right := fillLines(m.stageFiles(fileW, h), fileW, h), fillLines(m.patchLines(diffW, h), diffW, h)
		rule := m.styles.PaneDivider
		if m.focus == paneStage {
			rule = m.styles.PaneDividerActive
		}
		for i := range left {
			left[i] += rule.Render("│") + right[i]
		}
		return left
	}
	if m.width < narrowWidth && s.mode == stageCommits && s.focus != stageGraph {
		if s.focus == stageDiff {
			return m.patchLines(w, h)
		}
		return m.stageFiles(w, h)
	}
	if h < 4 {
		if s.focus == stageFiles {
			return m.stageFiles(w, h)
		}
		return m.patchLines(w, h)
	}
	rows := len(s.fileRows())
	fileH := min(max(2, rows), fileLimit, h-3)
	lines := fillLines(m.stageFiles(w, fileH), w, fileH)
	lines = append(lines, insideRule(w, m.focus == paneStage && s.focus == stageFiles))
	return append(lines, m.patchLines(w, h-fileH-1)...)
}

func (m *app) stageFiles(w, h int) []string {
	s := &m.stage
	if h <= 0 {
		return nil
	}
	rows := s.fileRows()
	if len(rows) == 0 {
		msg := "No changed files."
		switch {
		case s.fileErr != nil:
			msg = terminalText(s.fileErr.Error())
		case s.filesBusy:
			msg = "Loading files…"
		case s.mode == stageChanges:
			msg = "Working tree is clean."
		}
		return []string{m.styles.Muted.Render(" " + msg)}
	}
	var lines []string
	start := visibleStart(s.fileCursor, len(rows), h)
	for i := start; i < min(len(rows), start+h); i++ {
		r := rows[i]
		rs, mark := rowStyle(m.styles, i == s.fileCursor, m.focus == paneStage && s.focus == stageFiles)
		if r.file < 0 {
			label := terminalText(r.label)
			if !r.header {
				fold := GlyphFoldOpen
				if s.folders[r.key] {
					fold = GlyphFoldClosed
				}
				label = fold + " " + label
			}
			lines = append(lines, fitStyled(mark+rs.GroupHeader.Render(label), w, rs.RowSpace))
			continue
		}
		f := s.files[r.file]
		prefix := mark + rs.RenderFileStatus(f.Status) + rs.RowSpace.Render(" ")
		telemetry := rs.fileDelta(f)
		lines = append(lines, alignStyled(prefix+rs.RepoRow.Render(terminalText(r.label)), telemetry, w, rs.RowSpace))
	}
	return lines
}

func (m *app) patchLines(w, h int) []string {
	s := &m.stage
	if h <= 0 || w <= 0 {
		return nil
	}
	file, ok := s.file()
	if !ok {
		return []string{m.styles.Muted.Render(" Select a file to inspect.")}
	}
	focus := " "
	if m.focus == paneStage && s.focus == stageDiff {
		focus = "▸"
	}
	mode := "[Unified]"
	if s.split {
		mode = "[Side by Side]"
	}
	title := focus + " " + terminalText(file.Path)
	bar := m.styles.WithRowBg(tuiSurfaceBar)
	space := bar.RowSpace.Render(" ")
	right := bar.RenderFileStatus(file.Status)
	if delta := bar.fileDelta(file); delta != "" {
		right += space + delta
	}
	right += space + bar.RepoRow.Render(mode)
	lines := []string{alignStyled(bar.DiffFileBar.Render(title), right, w, bar.RowSpace)}
	add := func(t string) []string {
		if h > 1 {
			lines = append(lines, t)
		}
		return lines
	}
	switch {
	case s.patchErr != nil:
		return add(m.styles.HealthErr.Render(" " + terminalText(s.patchErr.Error())))
	case s.patchBusy:
		return add(m.styles.Muted.Render(" Loading diff…"))
	case s.patch.IsBinary:
		return add(" ◈ Binary file · " + FormatBytes(s.patch.FileBytes))
	case s.patch.TooLarge || s.patch.Truncated:
		return add(fmt.Sprintf(" ◈ Diff collapsed · %s / %d lines · Enter to load", FormatBytes(s.patch.FileBytes), s.patch.TotalLines))
	case !s.raw && (s.oldPtr != nil || s.newPtr != nil):
		return append(lines, m.styles.renderLFSCard(s.oldPtr, s.newPtr, s.downloaded, w, h-1)...)
	case len(s.lines) == 0:
		return add(m.styles.Muted.Render(" No textual changes."))
	}
	if h == 1 {
		return lines
	}
	if s.split {
		return append(lines, m.styles.renderSplitDiff(s.splitRows, w, h-1, s.offset, s.horizontal, s.hunk)...)
	}
	start := min(s.offset, max(0, len(s.lines)-(h-1)))
	for i := start; i < min(len(s.lines), start+h-1); i++ {
		line, styles := s.lines[i], m.styles
		if line.Kind == model.DiffMeta && s.hunk < len(s.hunks) && i != s.hunks[s.hunk] {
			styles.DiffHunkRange = styles.DiffHunkHeader
		}
		lines = append(lines, styles.renderDiffLine(line, w, s.horizontal, false))
	}
	return lines
}

func insideRule(w int, focus bool) string {
	style := lipgloss.NewStyle().Foreground(tuiBorderSubtle)
	if focus {
		style = style.Foreground(tuiAccent)
	}
	return style.Render(strings.Repeat("─", max(0, w)))
}

func relativeDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute && d >= 0:
		return "now"
	case d < time.Hour && d >= 0:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour && d >= 0:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	case d < 7*24*time.Hour && d >= 0:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	default:
		return t.Format("Jan 2")
	}
}
