package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	groveapp "grove/internal/app"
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
	diffCache                                *groveapp.DiffCache[imagePreviews]
	diffCanvas
}

func newStage() stageState {
	return stageState{
		sort:      model.SortByDate,
		folders:   make(map[string]bool),
		diffCache: groveapp.NewDiffCache[imagePreviews](groveapp.DiffCacheMaxEntries, groveapp.DiffCacheMaxBytes),
	}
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
	images         imagePreviews
	cacheKey       groveapp.DiffCacheKey
	cacheable      bool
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
	svc := m.activeServices()
	if svc == nil || svc.History == nil || svc.Workspace == nil {
		s.graphBusy = false
		return nil
	}
	ws, histSvc := svc.Workspace, svc.History
	return func() tea.Msg {
		if err := requireCheckout(ctx, ws, target); err != nil {
			return graphMsg{id: id, err: err}
		}
		items, err := histSvc.ListCommits(ctx, target, query)
		if err != nil {
			return graphMsg{id: id, err: err}
		}
		count := len(items)
		items = append(previous, items...)
		lanes := history.BuildGraph(items, head)
		if query.Filtered() {
			lanes = history.BuildGraphFiltered(items, head)
		}
		return graphMsg{id: id, commits: items, lanes: lanes, count: count}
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
	svc, mode, a, b, st, commit := m.activeServices(), s.mode, s.a.sha, s.b.sha, s.stash.Ref, m.selectedCommit().Hash
	if mode == stageChanges {
		s.allFiles, s.fileErr = m.data.changes, m.data.changeErr
		return m.filterFiles(nil)
	}
	if svc == nil || (mode == stageCommits && b == "" && commit == "") {
		return nil
	}
	s.filesBusy = true
	return func() tea.Msg {
		msg := inspectorMsg{id: id}
		switch {
		case mode == stageStash:
			msg.files, msg.err = svc.Stash.GetFiles(ctx, path, st)
		case b != "":
			msg.files, msg.err = svc.Diff.GetRangeDiff(ctx, path, a, b)
		default:
			detail, err := svc.History.GetCommitDetail(ctx, path, commit)
			msg.detail = detail
			msg.files, msg.err = svc.History.GetCommitFiles(ctx, path, commit)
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
	s.diffCanvas = diffCanvas{}
}

type stageFileRow struct {
	file           int
	key, label     string
	header, staged bool
}

func (s *stageState) fileRows() []stageFileRow {
	rows := make([]stageFileRow, 0, len(s.files)+2)
	groups := []bool{false}
	var counts [2]int
	if s.mode == stageChanges {
		groups = []bool{false, true}
		for _, file := range s.files {
			if file.Staged {
				counts[1]++
			} else {
				counts[0]++
			}
		}
	}
	hasFolded := len(s.folders) > 0
	for _, staged := range groups {
		if s.mode == stageChanges {
			label, count := "UNSTAGED", counts[0]
			if staged {
				label, count = "STAGED", counts[1]
			}
			if count == 0 {
				continue
			}
			rows = append(rows, stageFileRow{file: -1, label: fmt.Sprintf("%s (%d)", label, count), header: true, staged: staged})
		}
		var last string
		for i, file := range s.files {
			if s.mode == stageChanges && file.Staged != staged {
				continue
			}
			dir := path.Dir(file.Path)
			if !s.flat && dir != "." {
				if hasFolded && s.ancestorFolded(dir, staged) {
					continue
				}
				var key string
				if last != dir || hasFolded {
					key = folderKey(dir, staged)
				}
				if last != dir {
					rows = append(rows, stageFileRow{file: -1, key: key, label: dir, staged: staged})
					last = dir
				}
				if hasFolded && s.folders[key] {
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

func folderKey(dir string, staged bool) string {
	if staged {
		return "true:" + dir
	}
	return "false:" + dir
}

func (s *stageState) ancestorFolded(dir string, staged bool) bool {
	for parent := path.Dir(dir); parent != "." && parent != "/"; parent = path.Dir(parent) {
		if s.folders[folderKey(parent, staged)] {
			return true
		}
	}
	return false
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

func (m *app) stageDiffCacheKey(target, filePath string, force bool) (groveapp.DiffCacheKey, bool) {
	s := &m.stage
	if s.mode != stageCommits || target == "" || filePath == "" {
		return groveapp.DiffCacheKey{}, false
	}
	commitHash, compareHash := m.selectedCommit().Hash, ""
	if s.b.sha != "" {
		if s.a.sha == "" {
			return groveapp.DiffCacheKey{}, false
		}
		commitHash, compareHash = s.a.sha, s.b.sha
	} else if commitHash == "" {
		return groveapp.DiffCacheKey{}, false
	}
	mode := "commits"
	if imageColorEnabled() {
		mode = "commits:color"
	}
	ignoreWS := m.cfg != nil && m.cfg.UI.IgnoreWhitespace
	return groveapp.MakeHostDiffCacheKey(
		groveapp.RepoKey{HostID: m.activeHostID(), Path: target}, mode, commitHash, compareHash, "", filePath,
		ignoreWS, s.tableOpts.Format, s.tableOpts.Keys, s.tableOpts.AlignByRow, force,
	), true
}

func (m *app) loadPatch(force bool) tea.Cmd {
	s := &m.stage
	if s.filesBusy {
		return nil
	}
	ctx, id := s.previewLoad.start(m.ctx)
	f, ok := s.file()
	target := m.active.target()
	table := s.tableState
	s.resetPatch()
	m.viewports[viewportSemantic] = listViewport{}
	if m.lastClick.area == viewportSemantic {
		m.lastClick = clickState{}
	}
	if table.file == f.Path && table.staged == f.Staged {
		s.tableState = table
	}
	s.tableState.file, s.tableState.staged = f.Path, f.Staged
	if !ok || target == "" {
		return nil
	}
	if s.diffCache == nil {
		s.diffCache = groveapp.NewDiffCache[imagePreviews](groveapp.DiffCacheMaxEntries, groveapp.DiffCacheMaxBytes)
	}
	if m.cfg != nil {
		s.diffCache.SyncLimits(m.cfg.Diff)
	}
	cacheKey, cacheable := m.stageDiffCacheKey(target, f.Path, force)
	if cacheable {
		if cached, hit := s.diffCache.Get(cacheKey); hit && cached.Diff != nil {
			m.applyPatch(patchMsg{id: id, patch: *cached.Diff, images: cached.Meta})
			return nil
		}
	}
	s.patchBusy = true
	previewCh := make(chan model.FileDiff, 1)
	opts := diff.DiffOptions{
		Staged: f.Staged, Force: force, Highlight: true, IgnoreWhitespace: m.cfg != nil && m.cfg.UI.IgnoreWhitespace,
		TableDiffOptions: s.tableOpts,
		PublishPreview: func(p model.FileDiff) {
			select {
			case previewCh <- p:
			case <-ctx.Done():
			default:
			}
		},
	}
	if s.mode != stageStash {
		opts.KnownStatus = f.Status
		opts.KnownOldPath = f.OldPath
	}
	svc, mode, a, b, st, commit := m.activeServices(), s.mode, s.a.sha, s.b.sha, s.stash.Ref, m.selectedCommit().Hash
	if svc == nil {
		s.patchBusy = false
		return nil
	}
	loadFinal := func() tea.Msg {
		defer close(previewCh)
		msg := patchMsg{id: id}
		switch {
		case mode == stageChanges:
			msg.patch, msg.err = svc.Diff.GetFileDiff(ctx, target, f.Path, opts)
		case mode == stageStash:
			msg.patch, msg.err = svc.Stash.GetFileDiff(ctx, target, st, f.Path, opts)
		case b != "":
			msg.patch, msg.err = svc.Diff.GetRangeFileDiff(ctx, target, a, b, f.Path, opts)
		default:
			msg.patch, msg.err = svc.History.GetCommitFileDiff(ctx, target, commit, f.Path, opts)
		}
		if msg.err != nil {
			return msg
		}
		msg.oldPtr, msg.newPtr, _ = lfs.ParseDiffPointers(msg.patch)
		if msg.oldPtr != nil || msg.newPtr != nil {
			msg.downloaded = groveapp.CheckLFSDiffPresence(ctx, svc.LFS, target, msg.patch) == groveapp.LFSLocalDownloaded
		}
		msg.images = decodeImagePreviews(ctx, msg.patch.Image)
		msg.patch.Raw = ""
		msg.cacheKey, msg.cacheable = cacheKey, cacheable && ctx.Err() == nil
		return msg
	}
	return tea.Batch(loadFinal, listenPatchPreview(ctx, id, previewCh))
}

type patchPreviewMsg struct {
	id     int
	patch  model.FileDiff
	images imagePreviews
}

func listenPatchPreview(ctx context.Context, id int, previews <-chan model.FileDiff) tea.Cmd {
	return func() tea.Msg {
		select {
		case patch, ok := <-previews:
			if ok && ctx.Err() == nil {
				patch.Raw = ""
				var images imagePreviews
				if patch.Kind == model.DiffKindImage {
					images = decodeImagePreviews(ctx, patch.Image)
				}
				if ctx.Err() != nil {
					return nil
				}
				return patchPreviewMsg{id: id, patch: patch, images: images}
			}
		case <-ctx.Done():
		}
		return nil
	}
}

func (m *app) applyPatchPreview(msg patchPreviewMsg) {
	s := &m.stage
	if msg.id != s.previewLoad.id || !s.patchBusy {
		return
	}
	if msg.patch.Kind == model.DiffKindTable && s.tableRaw && len(msg.patch.Hunks) == 0 {
		return
	}
	s.patch, s.patchBusy, s.enhancing, s.previewApplied = msg.patch, false, true, true
	s.oldPtr, s.newPtr, _ = lfs.ParseDiffPointers(s.patch)
	if msg.patch.Kind == model.DiffKindImage {
		s.images = msg.images
	}
	m.rebuildDiffRows()
	m.clampDiffHorizontal()
	if msg.patch.Kind == model.DiffKindTable {
		s.initTable()
	}
}

func (m *app) applyPatch(msg patchMsg) {
	s := &m.stage
	if msg.id != s.previewLoad.id {
		return
	}
	wasPreview := s.previewApplied
	prevKind, prevTable, prevImages := s.patch.Kind, s.patch.Table, s.images
	if wasPreview && msg.err == nil && msg.patch.Kind == model.DiffKindImage && prevKind == model.DiffKindImage {
		if prevImages.old != nil && msg.images.old != nil {
			msg.images.old = prevImages.old
		}
		if prevImages.next != nil && msg.images.next != nil {
			msg.images.next = prevImages.next
		}
	}
	s.patch, s.patchErr, s.patchBusy, s.enhancing = msg.patch, msg.err, false, false
	s.oldPtr, s.newPtr, s.downloaded, s.images = msg.oldPtr, msg.newPtr, msg.downloaded, msg.images
	if msg.err == nil && msg.cacheable && groveapp.CanCacheDiff(&msg.patch) {
		if s.diffCache == nil {
			s.diffCache = groveapp.NewDiffCache[imagePreviews](groveapp.DiffCacheMaxEntries, groveapp.DiffCacheMaxBytes)
		}
		p := msg.patch
		s.diffCache.Put(msg.cacheKey, &p, msg.images)
	}
	m.rebuildDiffRows()
	m.clampDiffHorizontal()
	if len(s.visibleHunks) > 0 && !slices.Contains(s.visibleHunks, s.hunk) {
		m.setPatchOffset(s.offset)
	} else if wasPreview {
		s.offset = clamp(s.offset, 0, max(0, m.patchLineCount()-1))
	}
	s.previewApplied = false
	if !(wasPreview && prevKind == model.DiffKindTable && prevTable != nil && msg.patch.Kind == model.DiffKindTable && msg.patch.Table == prevTable) {
		s.initTable()
	}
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
	m.toast.text = ""
	return m.inspect()
}

func (m *app) stageEscape() tea.Cmd {
	s := &m.stage
	if s.focus == stageDiff && s.diffQuery != "" {
		s.diffQuery = ""
		m.rebuildDiffMatches(false)
		return nil
	}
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
	if s.mode == stageStash && (s.focus == stageFiles || !s.showTable()) {
		switch k {
		case " ":
			if m.activeBusy() == "" {
				return m.applyStash("apply", s.stash)
			}
			return nil
		case "g":
			if m.activeBusy() == "" {
				return m.applyStash("pop", s.stash)
			}
			return nil
		case "d":
			if m.activeBusy() == "" {
				m.dropStash(s.stash)
			}
			return nil
		}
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
	if k == "f" {
		if m.activeBusy() == "" {
			return m.batch([]string{m.active.repoPath()}, false)
		}
		return nil
	}
	if c.Hash == "" {
		return nil
	}
	if m.activeBusy() != "" && k != "v" && k != "enter" {
		return nil
	}
	activeSvc := m.activeServices()
	if activeSvc == nil {
		return nil
	}
	svc, target := activeSvc.Branch, m.active.target()
	switch k {
	case "enter":
		if s.metadata && s.b.sha == "" {
			s.focus = stageDiff
		} else {
			s.focus = stageFiles
		}
	case " ":
		return m.checkoutCommit(c)
	case "v":
		return m.markCompare(c.Hash, c.ShortHash)
	case "X":
		if s.b.sha != "" {
			s.a, s.b = s.b, s.a
			return m.inspect()
		}
	case "g":
		if !m.guardOperation() {
			m.dialog = &dialog{kind: "reset", ref: c.Hash, description: c.ShortHash + " · " + c.Subject + " · " + c.Author, index: 1}
		}
	case "C":
		if !m.guardOperation() {
			m.openConfirm("Cherry-Pick Commit", "Cherry-pick "+c.ShortHash+" · "+c.Subject+"?", false, "", func(ctx context.Context, _ bool) (string, error) {
				r, err := svc.CherryPick(ctx, target, c.Hash)
				return r.Output, err
			})
			return m.startDialogConflictCheck(m.dialog, model.ConflictCheckCherryPick, func(ctx context.Context) (model.ConflictCheckResult, error) {
				return svc.CheckConflicts(ctx, target, model.ConflictCheckRequest{
					Kind:       model.ConflictCheckCherryPick,
					CommitHash: c.Hash,
				})
			})
		}
	case "t":
		if !m.guardOperation() {
			m.openConfirm("Revert Commit", "Revert "+c.ShortHash+" · "+c.Subject+"?", true, "", func(ctx context.Context, _ bool) (string, error) {
				r, err := svc.Revert(ctx, target, c.Hash)
				return r.Output, err
			})
			return m.startDialogConflictCheck(m.dialog, model.ConflictCheckRevert, func(ctx context.Context) (model.ConflictCheckResult, error) {
				return svc.CheckConflicts(ctx, target, model.ConflictCheckRequest{
					Kind:       model.ConflictCheckRevert,
					CommitHash: c.Hash,
				})
			})
		}
	case "n":
		return m.newBranch(c.Hash, c.ShortHash)
	case "T":
		return m.newTag(c.Hash, c.ShortHash)
	case "y":
		return m.copyText(c.Hash, c.ShortHash)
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
	var row stageFileRow
	if s.fileCursor < len(rows) {
		row = rows[s.fileCursor]
	}
	switch k {
	case "`", "T":
		s.flat = !s.flat
		return m.filterFiles(&file)
	case "f":
		if m.activeBusy() == "" {
			return m.batch([]string{m.active.repoPath()}, false)
		}
	case "enter":
		if row.key != "" {
			s.folders[row.key] = !s.folders[row.key]
		} else if ok {
			s.focus = stageDiff
		}
	case " ":
		if row.key != "" {
			if s.mode == stageChanges {
				if m.activeBusy() == "" {
					var paths []string
					if row.staged {
						paths, _ = s.filesUnder(row.label, true)
					} else {
						paths, _ = m.stageableFilesUnder(row.label, false)
					}
					return m.stagePaths(row.staged, paths)
				}
			} else {
				s.folders[row.key] = !s.folders[row.key]
			}
		} else if s.mode == stageChanges && ok && m.activeBusy() == "" {
			if m.isConflictedFile(file) {
				return m.promptResolveConflict(file, model.ConflictMarkResolved)
			}
			return m.stagePaths(file.Staged, changePaths(file))
		}
	case "m":
		if s.mode == stageChanges && ok && m.activeBusy() == "" && m.isConflictedFile(file) {
			return m.promptResolveConflict(file, model.ConflictOurs)
		}
	case "t":
		if s.mode == stageChanges && ok && m.activeBusy() == "" && m.isConflictedFile(file) {
			return m.promptResolveConflict(file, model.ConflictTheirs)
		}
	case "v":
		if m.showConflictView() && m.canShowConflictTwoWay() {
			s.conflictSummary = !s.conflictSummary
			s.offset = 0
			m.rebuildDiffMatches(false)
		}
	case "V":
		m.toggleSplit()
	case "c":
		if s.mode == stageChanges && m.activeBusy() == "" {
			return m.openCommit(false)
		}
	case "A":
		if s.mode == stageChanges && m.activeBusy() == "" {
			return m.openCommit(true)
		}
	case "s":
		if s.mode == stageChanges && m.activeBusy() == "" {
			m.openStash("")
		}
	case "S":
		if s.mode == stageChanges && m.activeBusy() == "" {
			if ok {
				m.openStash(file.Path)
			} else {
				m.openStash("")
			}
		}
	case "y":
		if ok {
			return m.copyText(file.Path, "path")
		}
	case "a", "u", "d", "D":
		return m.fileAction(k, row, file, ok)
	}
	return nil
}

func changePaths(file model.FileChange) []string {
	if file.OldPath != "" && file.OldPath != file.Path {
		return []string{file.Path, file.OldPath}
	}
	return []string{file.Path}
}

func (s *stageState) filesUnder(dir string, staged bool) ([]string, int) {
	var paths []string
	count := 0
	for _, file := range s.allFiles {
		if file.Staged == staged && (dir == "" || strings.HasPrefix(file.Path, dir+"/")) {
			paths = append(paths, changePaths(file)...)
			count++
		}
	}
	return slices.Compact(paths), count
}

func (m *app) stageableFilesUnder(dir string, staged bool) ([]string, int) {
	var paths []string
	count := 0
	for _, file := range m.stage.allFiles {
		if file.Staged == staged && !m.isConflictedFile(file) && (dir == "" || strings.HasPrefix(file.Path, dir+"/")) {
			paths = append(paths, changePaths(file)...)
			count++
		}
	}
	return slices.Compact(paths), count
}

func (m *app) fileAction(k string, row stageFileRow, file model.FileChange, ok bool) tea.Cmd {
	s := &m.stage
	if m.activeBusy() != "" {
		return nil
	}
	if s.mode != stageChanges {
		return nil
	}
	switch k {
	case "a":
		if paths, _ := m.stageableFilesUnder("", false); len(paths) > 0 {
			return m.stagePaths(false, paths)
		}
		paths, _ := s.filesUnder("", true)
		return m.stagePaths(true, paths)
	case "u":
		paths, _ := s.filesUnder("", true)
		return m.stagePaths(true, paths)
	case "d", "D":
		var paths []string
		var prompt, result string
		switch {
		case k == "D":
			all, n := m.stageableFilesUnder("", false)
			paths, prompt = all, fmt.Sprintf("Discard ALL %d unstaged & untracked changes?", n)
			result = fmt.Sprintf("Discarded %d unstaged changes", n)
		case ok && !file.Staged && !m.isConflictedFile(file):
			paths, prompt = changePaths(file), "Discard unstaged changes in "+file.Path+"?"
			result = "Discarded " + file.Path
		case row.key != "" && !row.staged:
			folder, n := m.stageableFilesUnder(row.label, false)
			paths, prompt = folder, fmt.Sprintf("Discard all %d unstaged file(s) in %s/?", n, row.label)
			result = fmt.Sprintf("Discarded %d unstaged changes in %s/", n, row.label)
		}
		if len(paths) != 0 {
			activeSvc := m.activeServices()
			if activeSvc == nil {
				return nil
			}
			svc, target := activeSvc.Diff, m.active.target()
			m.openConfirm("Discard Changes", prompt, true, "", func(ctx context.Context, _ bool) (string, error) {
				return result, svc.DiscardFiles(ctx, target, paths)
			})
		}
	}
	return nil
}

func (m *app) stagePaths(unstage bool, paths []string) tea.Cmd {
	if len(paths) == 0 {
		return nil
	}
	activeSvc := m.activeServices()
	if activeSvc == nil {
		return nil
	}
	svc, target := activeSvc.Diff, m.active.target()
	m.stage.wantFile, _ = m.stage.file()
	return m.repoAction("Updating index…", nil, func(ctx context.Context) (string, error) {
		if unstage {
			return "Unstaged changes", svc.UnstageFiles(ctx, target, paths)
		}
		return "Staged changes", svc.StageFiles(ctx, target, paths)
	})
}

func (m *app) resolveConflict(file model.FileChange, resolution model.ConflictResolution, allowMarkers bool) tea.Cmd {
	filePath := file.Path
	if filePath == "" {
		return nil
	}
	activeSvc := m.activeServices()
	if activeSvc == nil || activeSvc.Branch == nil || activeSvc.Diff == nil {
		return nil
	}
	branchSvc, diffSvc, target := activeSvc.Branch, activeSvc.Diff, m.active.target()
	expOpKind, expOpInProgress, expOpSHA := m.data.op.Kind, m.data.op.InProgress, m.data.op.CurrentSHA
	var expConflict *model.ConflictDiff
	if m.stage.patch.Path == filePath {
		expConflict = m.stage.patch.Conflict
	}
	expCode := tuiConflictCode(file, expConflict)
	expOursOID, expTheirsOID := "", ""
	if expConflict != nil {
		expOursOID = expConflict.Ours.BlobOID
		expTheirsOID = expConflict.Theirs.BlobOID
	}

	m.stage.wantFile = file
	label, done := "Resolving conflict…", "Marked conflict resolved"
	switch resolution {
	case model.ConflictOurs:
		label, done = "Accepting ours…", "Resolved with ours"
	case model.ConflictTheirs:
		label, done = "Accepting theirs…", "Resolved with theirs"
	}
	return m.repoAction(label, nil, func(ctx context.Context) (string, error) {
		if resolution == model.ConflictMarkResolved && !allowMarkers {
			liveOp, opErr := branchSvc.OperationState(ctx, target)
			if opErr != nil {
				return "", fmt.Errorf("verify operation state: %w", opErr)
			}
			if liveOp.Kind != expOpKind || liveOp.InProgress != expOpInProgress || liveOp.CurrentSHA != expOpSHA {
				return "", fmt.Errorf("conflict state changed; refreshed — please review again")
			}
			liveDiff, diffErr := diffSvc.GetFileDiff(ctx, target, filePath, diff.DiffOptions{
				KnownStatus: "U",
				Highlight:   false,
			})
			if diffErr != nil {
				return "", fmt.Errorf("verify conflict markers for %s: %w", filePath, diffErr)
			}
			if liveDiff.Conflict == nil {
				return "", fmt.Errorf("conflict state changed for %s; refreshed — please review again", filePath)
			}
			if expCode != "" && expCode != "U" && !strings.EqualFold(liveDiff.Conflict.Code, expCode) {
				return "", fmt.Errorf("conflict state changed for %s (%s -> %s); refreshed — please review again", filePath, expCode, liveDiff.Conflict.Code)
			}
			if expOursOID != "" && liveDiff.Conflict.Ours.BlobOID != expOursOID {
				return "", fmt.Errorf("conflict state changed for %s; refreshed — please review again", filePath)
			}
			if expTheirsOID != "" && liveDiff.Conflict.Theirs.BlobOID != expTheirsOID {
				return "", fmt.Errorf("conflict state changed for %s; refreshed — please review again", filePath)
			}
			if liveDiff.Conflict.WorkingMarkers != 0 {
				return "", fmt.Errorf("conflict markers detected on disk for %s; refresh and confirm Stage Anyway", filePath)
			}
		}
		return done, branchSvc.ResolveConflict(ctx, target, filePath, resolution)
	})
}

func (m *app) styledMetadataLines(w int) []string {
	c := m.stage.detail
	if c.Hash == "" {
		return nil
	}
	s := m.styles
	bodyW := max(1, w-2)
	row := func(label, value string) string {
		return " " + s.Muted.Render(fit(label, 9)) + value
	}
	lines := []string{
		row("SHA", s.Branch.Render(terminalText(c.Hash))),
		row("Author", s.RepoRow.Render(terminalText(c.Author))+" "+s.Muted.Render("<"+terminalText(c.Email)+">")),
		row("Date", s.RepoRow.Render(c.Date.Format(time.RFC1123))+" "+s.Muted.Render("("+relativeDate(c.Date)+")")),
	}
	if len(c.Parents) > 0 {
		lines = append(lines, row("Parents", s.Muted.Render(terminalText(strings.Join(c.Parents, " ")))))
	}
	if len(c.Refs) > 0 {
		if badges := s.refBadges(c.Refs, 0, max(1, bodyW-9)); badges != "" {
			lines = append(lines, row("Refs", badges))
		}
	}
	lines = append(lines, insideRule(w, false))
	for _, part := range wrapText(terminalText(c.Subject), bodyW) {
		lines = append(lines, " "+s.RepoName.Render(part))
	}
	if body := strings.TrimRight(c.Body, "\n"); body != "" {
		lines = append(lines, "")
		for _, raw := range strings.Split(body, "\n") {
			if raw == "" {
				lines = append(lines, "")
				continue
			}
			for _, part := range wrapText(terminalText(raw), bodyW) {
				lines = append(lines, " "+s.RepoRow.Render(part))
			}
		}
	}
	return lines
}

func (m *app) stageTitleStyledRight(focused bool) string {
	s := &m.stage
	if m.zoom {
		if focused {
			return m.styles.PaneDividerActive.Render("[ZOOM]")
		}
		return m.styles.PaneDivider.Render("[ZOOM]")
	}
	if s.mode != stageCommits {
		return ""
	}
	active := m.styles.TabInactive
	if focused {
		active = m.styles.Brand
	}
	muted := m.styles.Muted
	var sortLabel string
	if s.sort == model.SortByTopo {
		sortLabel = muted.Render("By Date") + " " + active.Render("[Topo]")
	} else {
		sortLabel = active.Render("[By Date]") + " " + muted.Render("Topo")
	}
	parts := []string{sortLabel}
	if m.queries[2] != "" {
		parts = append(parts, m.styles.FilterBadge.Render("/"+terminalText(m.queries[2])))
	}
	if s.filePath != "" {
		parts = append(parts, m.styles.FilterBadge.Render("File: "+terminalText(path.Base(s.filePath))+" ✕"))
	}
	return strings.Join(parts, muted.Render(" · "))
}

func (m *app) stageCompanionTab() string {
	if m.active.target() == "" || m.zoom {
		return ""
	}
	s := m.styles
	sep := s.TabInactive.Render(" │ ")
	switch m.stage.mode {
	case stageCommits:
		label := s.TabInactive.Render("Local Changes")
		if n := len(m.data.changes); n > 0 {
			label += " " + s.UnstagedCount.Render(fmt.Sprint(n))
		}
		return sep + label
	case stageChanges:
		return sep + s.TabInactive.Render("All Commits")
	default:
		return ""
	}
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
	if m.hasConflictBanner() {
		lines = append(lines, m.conflictBanner(w))
	}
	if s.mode == stageStash {
		lines = append(lines, m.stashBar(w))
	}
	parts := m.stageRects(rect{w: w, h: h})
	if parts.graph.h > 0 {
		lines = append(lines, fillLines(m.graphLines(w, parts.graph.h), w, parts.graph.h)...)
	}
	if parts.summary.h > 0 {
		lines = append(lines, insideRule(w, m.focus == paneStage && s.focus == stageGraph), m.inspectorSummary(w))
	}
	if parts.metadata && parts.diff.h > 0 {
		return append(lines, m.metadataView(w, parts.diff.h)...)
	}
	files, patch := parts.files, parts.diff
	if files.h > 0 && patch.h > 0 && files.y == patch.y {
		left := fillLines(m.stageFiles(files.w, files.h), files.w, files.h)
		right := fillLines(m.patchLines(patch.w, patch.h), patch.w, patch.h)
		rule := m.styles.PaneDivider
		if m.focus == paneStage && (s.focus == stageFiles || s.focus == stageDiff) {
			rule = m.styles.PaneDividerActive
		}
		for i := range left {
			lines = append(lines, left[i]+rule.Render("│")+right[i])
		}
		return lines
	}
	if files.h > 0 {
		lines = append(lines, fillLines(m.stageFiles(files.w, files.h), files.w, files.h)...)
		if patch.h > 0 {
			lines = append(lines, insideRule(w, m.focus == paneStage && s.focus == stageFiles))
		}
	}
	return append(lines, m.patchLines(patch.w, patch.h)...)
}

func (m *app) stashBar(w int) string {
	bar := m.styles.WithRowBg(tuiBgPane)
	st := m.stage.stash
	left := " " + bar.Brand.Render(terminalText(st.Ref))
	if st.Branch != "" {
		left += bar.Muted.Render(" · ") + bar.Branch.Render(terminalText(st.Branch))
	}
	if st.Message != "" {
		left += bar.Muted.Render(" · ") + bar.RepoRow.Render(terminalText(st.Message))
	}
	right := bar.Muted.Render(wholeHints("[Space] Apply · [g] Apply & Del · [d] Drop · [Esc] Close", max(0, w-12)))
	return onSurface(alignStyled(left, right, w, bar.RowSpace), tuiBgPane)
}

func (m *app) conflictBanner(w int) string {
	op := m.data.op
	kind := strings.ToUpper(string(op.Kind))
	progress := ""
	if op.InProgress && m.data.progress.Total > 0 {
		progress = fmt.Sprintf(" %d/%d", m.data.progress.Step, m.data.progress.Total)
	}
	commitContext := ""
	if op.CurrentSHA != "" {
		commitContext = op.CurrentSHA
		if op.CurrentSubject != "" {
			commitContext += " " + clip(terminalText(op.CurrentSubject), 28)
		}
	}
	if op.InProgress && len(op.ConflictFiles) == 0 && !op.HasConflicts {
		text := fmt.Sprintf(" ✓ %s%s READY TO CONTINUE", kind, progress)
		if commitContext != "" && lipgloss.Width(text)+lipgloss.Width(commitContext)+24 < w {
			text += " · " + commitContext
		}
		budget := w - lipgloss.Width(text) - 3
		hintText := "[C] Continue · [A] Abort"
		if m.canSkipOperation() {
			hintText = "[C] Continue · [K] Skip · [A] Abort"
		}
		if hints := wholeHints(hintText, budget); hints != "" {
			text += " · " + hints
		}
		st := lipgloss.NewStyle().Foreground(tuiHealthOK).Background(tuiAddedBg).Bold(true)
		return st.Render(fit(text, w))
	}
	noun := "files"
	if len(op.ConflictFiles) == 1 {
		noun = "file"
	}
	var text string
	if op.InProgress {
		text = fmt.Sprintf(" ▲ %s CONFLICT%s (%d %s)", kind, progress, len(op.ConflictFiles), noun)
		if commitContext != "" && lipgloss.Width(text)+lipgloss.Width(commitContext)+32 < w {
			text += " · " + commitContext
		}
	} else {
		text = fmt.Sprintf(" ▲ UNRESOLVED CONFLICTS (%d %s)", len(op.ConflictFiles), noun)
	}
	budget := w - lipgloss.Width(text) - 3
	open := "[o] " + m.openInLabel()
	if lipgloss.Width(open) > budget/2 {
		open = "[o] Open In"
	}
	var actions string
	if op.InProgress {
		if m.canSkipOperation() {
			actions = "[K] Skip · [A] Abort · [m] Ours · [t] Theirs · [Space] Resolve · [E] lazygit · " + open
		} else {
			actions = "[A] Abort · [m] Ours · [t] Theirs · [Space] Resolve · [E] lazygit · " + open
		}
	} else {
		actions = "[m] Ours · [t] Theirs · [Space] Resolve · [E] lazygit · " + open
	}
	if hints := wholeHints(actions, budget); hints != "" {
		text += " · " + hints
	}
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
	start := m.listStart(viewportGraph, s.cursor, count, h)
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
	bar := m.styles.WithRowBg(tuiBgPane)
	if s.b.sha != "" {
		left := bar.Muted.Render(" Comparing ") + bar.SelectionBar.Render("[A "+terminalText(s.a.name)+"]") +
			bar.Muted.Render(" ↔ ") +
			lipgloss.NewStyle().Foreground(tuiRenamed).Background(tuiRenamedBg).Render("[B "+terminalText(s.b.name)+"]")
		if tally := fileTallyStyled(bar, s.allFiles); tally != "" {
			left += bar.Muted.Render(" · ") + tally
		}
		right := bar.Muted.Render("[X] Swap ↔ · [Esc] Clear ")
		return onSurface(alignStyled(left, right, w, bar.RowSpace), tuiBgPane)
	}
	commit := s.detail
	if commit.Hash == "" {
		commit = m.selectedCommit()
	}
	tabs := bar.DiffHeaderActive.Render("[Changes]") + bar.RowSpace.Render(" ") + bar.Muted.Render("Commit")
	if s.metadata {
		tabs = bar.Muted.Render("Changes") + bar.RowSpace.Render(" ") + bar.DiffHeaderActive.Render("[Commit]")
	}
	left := bar.RowSpace.Render(" ") + tabs
	if commit.Hash != "" {
		sep := bar.Muted.Render(" · ")
		left += bar.Muted.Render(" │ ") + bar.Branch.Render(terminalText(commit.Author)) + sep +
			bar.Muted.Render(terminalText(commit.ShortHash)) + sep +
			bar.Muted.Render(relativeDate(commit.Date)) + sep +
			bar.RepoRow.Render(terminalText(commit.Subject))
	}
	right := fileTallyStyled(bar, s.allFiles)
	if right != "" {
		right += bar.RowSpace.Render(" ")
	}
	return onSurface(alignStyled(left, right, w, bar.RowSpace), tuiBgPane)
}

func fileTallyStyled(s Styles, files []model.FileChange) string {
	if len(files) == 0 {
		return ""
	}
	var added, removed int
	for _, file := range files {
		added += file.Additions
		removed += file.Deletions
	}
	sp := s.RowSpace.Render(" ")
	noun := "files"
	if len(files) == 1 {
		noun = "file"
	}
	return s.Muted.Render(fmt.Sprintf("%d %s", len(files), noun)) + sp +
		s.StagedCount.Render(fmt.Sprintf("+%d", added)) + sp +
		s.DiffDelSign.Render(fmt.Sprintf("−%d", removed))
}

func (m *app) metadataView(w, h int) []string {
	s := &m.stage
	lines := m.styledMetadataLines(w)
	if len(lines) == 0 {
		return []string{m.styles.Muted.Render(" Loading commit details…")}
	}
	start := min(s.metadataOffset, max(0, len(lines)-h))
	return fillLines(lines[start:], w, h)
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
			clean := []string{m.styles.HealthOK.Render(" ✓") + m.styles.Muted.Render(" Working tree is clean.")}
			if h >= 2 {
				clean = append(clean, m.styles.Muted.Render("   [A] Amend · [\\] All Commits"))
			}
			return clean
		}
		return []string{m.styles.Muted.Render(" " + msg)}
	}
	var lines []string
	capacity := m.fileListHeight(h)
	start := m.listStart(viewportFiles, s.fileCursor, len(rows), capacity)
	for i := start; i < min(len(rows), start+capacity); i++ {
		r := rows[i]
		rs, mark := rowStyle(m.styles, i == s.fileCursor, m.focus == paneStage && s.focus == stageFiles)
		if r.file < 0 {
			label := terminalText(r.label)
			if r.header {
				style, hints := rs.UnstagedCount, "[a] [D]"
				if r.staged {
					style, hints = rs.StagedCount, "[u]"
				}
				lines = append(lines, alignStyled(mark+style.Bold(true).Render(label), rs.Muted.Render(hints), w, rs.RowSpace))
				continue
			}
			fold := GlyphFoldOpen
			if s.folders[r.key] {
				fold = GlyphFoldClosed
			}
			label = fold + " " + label
			lines = append(lines, fitStyled(mark+rs.GroupHeader.Render(label), w, rs.RowSpace))
			continue
		}
		f := s.files[r.file]
		statusBadge := rs.RenderFileStatus(f.Status)
		if m.isConflictedFile(f) {
			statusBadge = rs.renderConflictCode(f, nil)
		}
		prefix := mark + statusBadge + rs.RowSpace.Render(" ")
		telemetry := rs.fileDelta(f)
		lines = append(lines, alignStyled(prefix+rs.RepoRow.Render(terminalText(r.label)), telemetry, w, rs.RowSpace))
	}
	if capacity < h {
		lines = append(fillLines(lines, w, capacity), m.stagedSummary(w)...)
	}

	return lines
}

func (m *app) stagedSummary(w int) []string {
	bar := m.styles.WithRowBg(tuiBgPane)
	staged, add, del := stagedTally(m.data.changes)
	tally := bar.Muted.Render("0 staged")
	if staged > 0 {
		tally = bar.StagedCount.Render(fmt.Sprintf("%d staged", staged)) +
			bar.Muted.Render(" (") +
			bar.StagedCount.Render(fmt.Sprintf("+%d", add)) + bar.RowSpace.Render(" ") +
			bar.DiffDelSign.Render(fmt.Sprintf("−%d", del)) + bar.Muted.Render(")")
	}
	actions := bar.Muted.Render(wholeHints("[c] Commit · [s] Stash", max(0, w-2)))
	if combined := " " + tally + bar.Muted.Render(" · ") + actions; lipgloss.Width(combined) <= w && actions != "" {
		return []string{insideRule(w, false), onSurface(fitStyled(combined, w, bar.RowSpace), tuiBgPane)}
	}
	return []string{
		onSurface(fitStyled(" "+tally, w, bar.RowSpace), tuiBgPane),
		onSurface(fitStyled(" "+actions, w, bar.RowSpace), tuiBgPane),
	}
}

func (m *app) fileListHeight(h int) int {
	if m.stage.mode == stageChanges && h >= 7 {
		return h - 2
	}
	return h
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
