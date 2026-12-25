package model

import "time"

type RepoSummary struct {
	ID             string
	Name           string
	Group          string
	Path           string
	Branch         string
	Detached       bool
	HeadSHA        string
	StagedCount    int
	UnstagedCount  int
	UntrackedCount int
	Ahead          int
	Behind         int
	WorktreeCount  int
	HealthStatus   HealthStatus
	LastError      string
	ScannedAt      time.Time
	Worktrees      []WorktreeInfo
}

type WorktreeInfo struct {
	Path       string
	Branch     string
	HeadSHA    string
	IsMain     bool
	IsDetached bool
	IsDirty    bool
	IsMerged   bool
	IsPrunable bool
	Locked     bool
}

type FileChange struct {
	Path         string
	OldPath      string
	Status       string
	ConflictCode string `json:",omitempty"`
	Staged       bool
	Additions    int
	Deletions    int
	IsBinary     bool
}

type DiffLineKind string

const (
	DiffContext  DiffLineKind = "context"
	DiffAddition DiffLineKind = "addition"
	DiffDeletion DiffLineKind = "deletion"
	DiffMeta     DiffLineKind = "meta"
)

type DiffLine struct {
	Kind         DiffLineKind
	Text         string
	OldLine      int
	NewLine      int
	Tokens       []HighlightToken
	IndexContext *string // Exact preimage context for staging a whitespace-filtered hunk.
}

type DiffHunk struct {
	IgnoreWhitespace bool
	Header           string
	Scope            string
	OldStart         int
	OldCount         int
	NewStart         int
	NewCount         int
	Lines            []DiffLine
}

type DiffKind string

const (
	DiffKindText  DiffKind = "text"
	DiffKindImage DiffKind = "image"
	DiffKindTable DiffKind = "table"
)

type ImageSide struct {
	Data          []byte
	Format        string
	Width, Height int
	ByteSize      int64
}

type ImageDiff struct {
	Old, New                   *ImageSide
	DiffPNG                    []byte
	ChangedPixels, TotalPixels int
	ChangedPercent             float64
	TooLarge                   bool
	Error                      string
}

type TableDiff struct {
	Sheets             []TableSheetDiff
	OldBytes, NewBytes int64
	TooLarge           bool
	Error              string
}

type TableSheetDiff struct {
	Name, HeaderMode, KeyColumn, Status string
	HeaderNameRow                       int
	Columns                             []TableColumn
	AddedColumns, RemovedColumns        []string
	Rows                                []TableRow
	Added, Removed, Modified, Moved     int
	SkippedBlankRows                    int
}

type TableColumn struct {
	Name          string
	ColumnDesc    string
	HeaderRows    []string
	OldHeaderRows []string
	Status        string
}

type TableRow struct {
	Key            string
	OldRow, NewRow int
	Status         string
	Moved          bool
	Cells          []TableCell
}

type TableCell struct {
	Old, New string
	Changed  bool
}

type WordSpan struct {
	Start int
	End   int
}

type ConflictSide struct {
	Label             string
	ShortSHA          string
	BlobOID           string
	ByteSize          int64
	Absent            bool
	IsBinary          bool
	NoTrailingNewline bool `json:",omitempty"`
}

// ConflictRegion spans rows [StartRow, EndRow] (inclusive) in ConflictDiff.Rows.
type ConflictRegion struct {
	Index       int
	StartRow    int
	EndRow      int
	OursLines   int
	TheirsLines int
}

type ConflictCell struct {
	LineNum   int
	Text      string
	Tokens    []HighlightToken
	WordSpans []WordSpan
	Spacer    bool
}

type ConflictAlignedRow struct {
	Kind        string
	RegionIndex int
	Ours        *ConflictCell
	Theirs      *ConflictCell
}

type ConflictDiff struct {
	Code           string
	Ours           ConflictSide
	Theirs         ConflictSide
	Regions        []ConflictRegion
	Rows           []ConflictAlignedRow
	WorkingMarkers int
	TooLarge       bool
	SummaryOnly    bool
}

type FileDiff struct {
	Kind                 DiffKind
	Image                *ImageDiff
	Table                *TableDiff
	Conflict             *ConflictDiff `json:",omitempty"`
	Path                 string
	OldPath              string
	Status               string
	IsBinary             bool
	Truncated            bool
	TooLarge             bool
	FileBytes            int64
	TotalLines           int
	Hunks                []DiffHunk
	Raw                  string
	Structure            *StructuralDiff
	SemanticData         *SemanticDataDiff
	OldLines, NewLines   []string
	OldTokens, NewTokens [][]HighlightToken
}

type StructuralScope struct {
	Kind, Name       string
	OldStart, OldEnd int
	NewStart, NewEnd int
}

type MovedBlock struct {
	Kind, Name       string
	OldStart, OldEnd int
	NewStart, NewEnd int
	Modified         bool
	HunkLines        []DiffLine
}

type StructuralDiff struct {
	Mode, Language, Reason        string
	FormattingOnly, CommentOnly   bool
	FormattingHunks, CommentHunks []int
	Scopes                        []StructuralScope
	Moves                         []MovedBlock
}

type SemanticDataEntry struct {
	Path, Status       string
	OldValue, NewValue string
	OldLine, NewLine   int
}

type SemanticDataDiff struct {
	Format                   string
	FormattingOnly           bool
	Added, Removed, Modified int
	Entries                  []SemanticDataEntry
	Error                    string
}

type HighlightToken struct {
	Text     string
	Type     string
	ColorHex string
	Changed  bool
}

type CommitSortOrder string

const (
	SortByDate CommitSortOrder = "date"
	SortByTopo CommitSortOrder = "topo"
)

type CommitItem struct {
	Hash      string
	ShortHash string
	Author    string
	Email     string
	Date      time.Time // Author date. History date order uses the committer date.
	Subject   string
	Refs      []string
	Parents   []string
	Body      string
	HasBody   bool
	Graph     *CommitGraphRow
}

type GraphEdge struct {
	FromLane int
	ToLane   int
	Color    int
	IsMerge  bool
}

type CommitGraphRow struct {
	Lane        int
	Color       int
	Passing     []GraphEdge // Top to bottom, through the row.
	Incoming    []GraphEdge // Top of the row to the commit node.
	Outgoing    []GraphEdge // Commit node to the bottom of the row.
	ActiveLanes int         // Width in columns, including any gaps between lanes.
	IsHead      bool
	IsMerge     bool

	Disconnected bool `json:"Disconnected,omitempty"` // A parent is outside the displayed graph.
}

type BranchInfo struct {
	Name        string
	FullRef     string
	Upstream    string
	UpstreamRef string
	IsCurrent   bool
	IsRemote    bool
	Ahead       int
	Behind      int
	HeadSHA     string
	LastCommit  string
}

type TagInfo struct {
	Name    string
	HeadSHA string    // Abbreviated object ID stored in the tag ref.
	Date    time.Time // Git creator date, zero for objects without one.
	Subject string
}

type GitFlowKind string

const (
	FlowFeature GitFlowKind = "feature"
	FlowRelease GitFlowKind = "release"
	FlowHotfix  GitFlowKind = "hotfix"
)

type GitFlowConfig struct {
	Initialized      bool
	ProductionBranch string
	DevelopBranch    string
	FeaturePrefix    string
	ReleasePrefix    string
	HotfixPrefix     string
	TagPrefix        string
}

type LFSFile struct {
	Path       string
	OID        string
	SizeBytes  int64
	Downloaded bool
}

type LFSLock struct {
	ID    string
	Path  string
	Owner string
}

type LFSStatus struct {
	Installed       bool
	Enabled         bool
	TrackedPatterns []string
	TotalFiles      int
	PointerCount    int
}

type LFSPointer struct {
	OID       string
	SizeBytes int64
}

type RepoOperationKind string

const (
	OpNone       RepoOperationKind = ""
	OpMerge      RepoOperationKind = "merge"
	OpRebase     RepoOperationKind = "rebase"
	OpCherryPick RepoOperationKind = "cherry-pick"
	OpRevert     RepoOperationKind = "revert"
	OpConflict   RepoOperationKind = "conflict"
)

type ConflictResolution string

const (
	ConflictOurs         ConflictResolution = "ours"
	ConflictTheirs       ConflictResolution = "theirs"
	ConflictMarkResolved ConflictResolution = "resolved"
)

type ResetMode string

const (
	ResetSoft  ResetMode = "soft"
	ResetMixed ResetMode = "mixed"
	ResetHard  ResetMode = "hard"
)

type StashItem struct {
	Ref     string
	Index   int
	Branch  string
	Message string
	Hash    string
	Date    time.Time
}

type RepoOperationState struct {
	Kind           RepoOperationKind
	InProgress     bool
	HasConflicts   bool
	ConflictFiles  []string
	CurrentSHA     string `json:",omitempty"`
	CurrentSubject string `json:",omitempty"`
	HeadName       string `json:",omitempty"`
	OntoSHA        string `json:",omitempty"`
	OursLabel      string `json:",omitempty"`
	TheirsLabel    string `json:",omitempty"`
}

type PullStrategy string

const (
	PullFFOnly PullStrategy = "ff-only"
	PullRebase PullStrategy = "rebase"
	PullMerge  PullStrategy = "merge"
)

type MergeStrategy string

const (
	MergeDefault MergeStrategy = "default"
	MergeNoFF    MergeStrategy = "no-ff"
	MergeFFOnly  MergeStrategy = "ff-only"
)

type BranchOpResult struct {
	Operation     string
	Target        string
	Output        string
	FastForward   bool
	HasConflicts  bool
	ConflictFiles []string
}

type ConflictCheckKind string

const (
	ConflictCheckMerge      ConflictCheckKind = "merge"
	ConflictCheckRebase     ConflictCheckKind = "rebase"
	ConflictCheckCherryPick ConflictCheckKind = "cherry-pick"
	ConflictCheckRevert     ConflictCheckKind = "revert"
)

type ConflictCheckStatus string

const (
	ConflictCheckClean       ConflictCheckStatus = "clean"
	ConflictCheckConflict    ConflictCheckStatus = "conflict"
	ConflictCheckUpToDate    ConflictCheckStatus = "up_to_date"
	ConflictCheckUnavailable ConflictCheckStatus = "unavailable"
)

type ConflictCheckRequest struct {
	Kind       ConflictCheckKind `json:"kind"`
	SourceRef  string            `json:"source_ref,omitempty"`
	TargetRef  string            `json:"target_ref,omitempty"`
	CommitHash string            `json:"commit_hash,omitempty"`
}

type ConflictCheckResult struct {
	Status         ConflictCheckStatus `json:"status"`
	CanFastForward bool                `json:"can_fast_forward,omitempty"`
	CommitCount    int                 `json:"commit_count,omitempty"`
	ConflictCommit string              `json:"conflict_commit,omitempty"`
	ConflictFiles  []string            `json:"conflict_files,omitempty"`
	Reason         string              `json:"reason,omitempty"`
}

type HealthStatus string

const (
	HealthOK    HealthStatus = "ok"
	HealthWarn  HealthStatus = "warn"
	HealthError HealthStatus = "error"
)

type HealthReport struct {
	RepoPath           string
	RepoName           string
	GitObjectsBytes    int64
	LFSBytes           int64
	PrunableWorktrees  int
	CleanableRefs      []string
	CleanableRefCounts map[string]int
	FileCount          int
	MissingPerfConfig  []string
	Status             HealthStatus
	Issues             []string
}

type MaintenanceOptions struct {
	DryRun           bool
	PruneLFS         bool
	PruneWorktrees   bool
	CleanAgentRefs   bool
	PackRefs         bool
	EnablePerfConfig bool
	GC               bool
	FullGC           bool
}

type MaintenanceStepResult struct {
	Action string
	Output string
	Error  string
}

type MaintenanceResult struct {
	RepoPath    string
	DryRun      bool
	Steps       []MaintenanceStepResult
	DeletedRefs []string
}

type BatchItemResult struct {
	RepoPath string
	RepoName string
	Output   string
	Error    string
	Skipped  bool
}

type BatchProgress struct {
	Operation string
	Completed int
	Total     int
	Item      BatchItemResult
}

type BatchResult struct {
	Operation string
	Items     []BatchItemResult
	Succeeded int
	Failed    int
	Skipped   int
}

type EventType string

const (
	EventRepoUpdated          EventType = "repo_updated"
	EventScanStarted          EventType = "scan_started"
	EventScanCompleted        EventType = "scan_completed"
	EventBatchProgress        EventType = "batch_progress"
	EventBatchCompleted       EventType = "batch_completed"
	EventMaintenanceCompleted EventType = "maintenance_completed"
	EventError                EventType = "error"
)

const EventBranchOperationCompleted EventType = "branch_operation_completed"
const EventLFSOperationCompleted EventType = "lfs_operation_completed"

type Event struct {
	Type        EventType
	At          time.Time
	RepoPath    string
	Repo        *RepoSummary
	Batch       *BatchProgress
	Maintenance *MaintenanceResult
	Err         error
}
