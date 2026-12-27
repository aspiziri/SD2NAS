// Package archiveops is the changeset engine (MYPR-586): the one code path,
// besides quarantine, that changes Archive/. An action on a check's finding
// is planned into a changeset of steps (renames), shown to the owner, then
// applied exactly as planned: each step is checked again just before it
// runs, journalled as pending, moved without ever overwriting, and recorded
// in the catalog in one transaction with its paths. Every applied changeset
// can be reverted, and is also written to an undo log outside the catalog.
//
// The engine knows no check: each action is a planner a check registers
// (an id, its check, and a function from a finding and the owner's input to
// steps). It imports internal/catalog, internal/staging (folder names only)
// and the standard library.
package archiveops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archivefs"
	"github.com/aspiziri/SD2NAS/internal/catalog"
)

var (
	// ErrDisabled: the master switch ("Let SD2NAS change the archive") is off.
	ErrDisabled = errors.New("archiveops: changing the archive is off")
	// ErrNotFound names an action or a changeset that doesn't exist.
	ErrNotFound = errors.New("archiveops: not found")
	// ErrBadRequest wraps input the owner's UI should catch; its text is a sentence.
	ErrBadRequest = errors.New("archiveops: bad request")
	// ErrRefused wraps a plan or a change the engine won't make (a merge, a
	// changeset in the wrong state); its text is a sentence.
	ErrRefused = errors.New("archiveops: refused")
	// ErrBusy wraps a refusal because something else is using the archive; its text is a sentence.
	ErrBusy = errors.New("archiveops: busy")
)

// BadInput is a planner's answer to input it can't use; msg is a sentence.
func BadInput(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, fmt.Sprintf(format, args...))
}

// Refuse is a planner's (or the engine's) refusal; msg is a sentence.
func Refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

func busy(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBusy, fmt.Sprintf(format, args...))
}

// Step is what a planner asks for: one rename of a file, or with Dir of a
// folder and everything in it; or (catalog.OpRewrite) a file's content
// rewritten by its action's Rewrite, and renamed to To when To differs
// from From. The engine fills in what it expects to find. Steps with the
// same non-zero Group (a RAW and its JPG, a Live Photo and its MOV) are
// applied and reverted together or not at all; a group's steps follow
// each other in the plan. Rewrite steps are never grouped.
type Step struct {
	Op    string // catalog.OpRename or catalog.OpRewrite
	Dir   bool
	From  string // slash paths below the photos root, inside Archive/
	To    string
	Group int
	Note  string // a line for the preview (a file's old and new capture time)
	// Finding is the finding this step fixes, when a change fixes several
	// (MYPR-608: Set date, one photo's finding a step): applied, each
	// finding whose step is done is fixed; reverted, they open again.
	// 0: the changeset's finding.
	Finding int64
}

// Plan is a planner's answer: what the change does, in one line, its
// steps, and the files it leaves alone (with why), for the preview.
type Plan struct {
	Title string
	Steps []Step
	Left  []catalog.LeftOut
}

// PlanRequest is what a planner plans from: the finding (open, of the
// action's check) and the owner's input, JSON the action defines.
type PlanRequest struct {
	Finding catalog.Finding
	Input   json.RawMessage
}

// Action is one thing the owner can do to a finding of a check.
type Action struct {
	ID      string // unique, e.g. "rename_folder"
	CheckID string
	Title   string // the button's words, "Rename folder"
	Plan    func(ctx context.Context, req PlanRequest) (Plan, error)
	// Enabled, when set, is the action's own switch on top of the master
	// switch: off, it isn't listed and can't be previewed or applied.
	Enabled func(ctx context.Context) (bool, error)
	// Recheck, when set, is asked again just before a planned change is
	// applied (the folder locks held), for what the steps' own checks can't
	// see: a reason ("" = go ahead) refuses the whole change.
	Recheck func(ctx context.Context, cs catalog.Changeset) (why string, err error)
	// Rewrite is how the action's rewrite steps change a file's content;
	// required when its plans have rewrite steps.
	Rewrite *Rewrite
	// Inspect, when set, answers the action's dialog before a preview: what
	// it needs to show to ask for the owner's input (JSON the action
	// defines), from the finding and the input so far.
	Inspect func(ctx context.Context, req PlanRequest) (any, error)
}

// Rewrite is how an action's rewrite steps change a file's content. The
// engine runs exiftool, so every write into Archive/ stays in this package
// (parent safety rule 9): the action gives exiftool's arguments and checks
// the copy before it takes the original's place.
type Rewrite struct {
	// Label is the quarantine batch the originals go to (its check_id), e.g. "shift_times".
	Label string
	// Args are exiftool's arguments that write step st's new copy, from
	// the original's tags; the engine adds -o <copy> and the original's
	// path. An error is a reason the file is left as it is.
	Args func(cs catalog.Changeset, st catalog.ChangeStep, before Tags) ([]string, error)
	// Verify compares the copy with the original: a reason refuses the copy
	// (it is deleted and the step skipped). It also says what the catalog
	// records for the new content.
	Verify func(ctx context.Context, req VerifyRequest) (Verified, error)
}

// VerifyRequest is a rewritten copy to check against its original.
type VerifyRequest struct {
	Changeset catalog.Changeset
	Step      catalog.ChangeStep
	Original  string // absolute paths
	Copy      string
	NewSHA256 string // the copy's content hash
	// Before and After are every tag exiftool reads from each file
	// (keyed "Group0:Group1:Name", as Tags), without the System group.
	Before, After map[string]any
	// Tags are the original's tags with their groups: what Args was given.
	Tags Tags
}

// Verified is what Verify found.
type Verified struct {
	Why     string            // "" = the copy may replace the original; stored and shown, so kept short
	Detail  string            // with Why: every reason, for the log; "" = Why says it all
	Capture time.Time         // the asset's new capture_time; zero: kept
	Meta    catalog.AssetMeta // the new content's header data; its hash is filled in
}

// enabled reports whether action a is switched on (the master switch aside).
func (a Action) enabled(ctx context.Context) (bool, error) {
	if a.Enabled == nil {
		return true, nil
	}
	return a.Enabled(ctx)
}

// ActionInfo is an action as the review page lists it.
type ActionInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Config wires the engine.
type Config struct {
	DB         *catalog.DB
	PhotosRoot string
	// Lock takes the name locks of archive folders (the shared staging
	// locks) without waiting; a held one fails it. nil: nothing is locked (tests).
	Lock func(names []string) (release func(), err error)
	// Held reports whether an archive path or a parent of it is locked by
	// someone (a promote writing into it). nil: never.
	Held func(rel string) bool
	// Scanning reports whether an archive index pass is running: a change
	// waits for it, since the pass works from the paths it read at its
	// start. nil: never.
	Scanning func() bool
	// Checking says what the archive checks are doing: "" (nothing),
	// CheckRunning, CheckQueued, CheckPaused (by the owner) or CheckWaiting
	// (for an import or promote). A change waits for any of them, for the
	// same reason as for a scan. nil: never.
	Checking func() string
	// Rewrite moves the paths a stored finding names (internal/checks owns
	// their JSON). nil: findings are left as they are.
	Rewrite catalog.FindingRewrite
	// Changed runs after every apply and revert (the checks' counts move). nil: nothing.
	Changed func()
	// Exiftool is the command rewrite steps run; "" is "exiftool".
	Exiftool string
	// FreeSpace returns the bytes free on the photos share's filesystem:
	// a rewrite keeps its original in quarantine, so its new copy needs
	// that much room above the free-space reserve. nil: not checked.
	FreeSpace func(path string) (uint64, error)
	Now       func() time.Time // nil: time.Now
	Log       *slog.Logger     // nil: slog.Default()
}

// Engine plans, applies and reverts changesets, one at a time.
type Engine struct {
	db        *catalog.DB
	photos    string
	fs        *archivefs.FS
	lock      func([]string) (func(), error)
	held      func(string) bool
	scanning  func() bool
	checking  func() string
	rewrite   catalog.FindingRewrite
	changed   func()
	exiftool  string
	freeSpace func(string) (uint64, error)
	now       func() time.Time
	log       *slog.Logger

	actions map[string]Action

	mu       sync.Mutex  // one apply or revert at a time
	applying atomic.Bool // an apply or revert holds mu: the indexer and the checks wait

	stuckMu sync.Mutex
	stuck   []int64 // changesets interrupted with a step that couldn't be settled

	// crash, when set (tests), is asked at each journal point; true stops
	// the apply or revert right there, as a stop of SD2NAS would.
	crash func(point string, step catalog.ChangeStep) bool

	// exif is the exiftool process of the apply running now (rewrite
	// steps); nil when none has started. Guarded by mu.
	exif *exifSession
	// afterCopy, when set (tests), runs on each rewritten copy before it is checked.
	afterCopy func(path string)
}

// What Config.Checking reports.
const (
	CheckRunning = "running"
	CheckQueued  = "queued"
	CheckPaused  = "paused"  // by the owner
	CheckWaiting = "waiting" // for an import or promote
)

// errCrashed is what an apply or revert returns when a test stopped it.
var errCrashed = errors.New("archiveops: stopped (test)")

// Journal points a test can stop at.
const (
	pointPending  = "pending"  // the step is journalled; nothing moved yet
	pointMoved    = "moved"    // moved on disk; the catalog doesn't know yet
	pointDone     = "done"     // moved and recorded; the changeset isn't finished
	pointFinished = "finished" // applied; its undo log isn't written yet

	// A rewrite's own points, between pending and moved (apply) or moved (revert).
	pointCopied      = "copied"      // the new copy is written, checked and journalled; nothing moved yet
	pointQuarantined = "quarantined" // the original is in quarantine; the copy isn't in its place yet
	pointAside       = "aside"       // revert: the edited copy is in quarantine; the original isn't back yet
)

// plannedTTL is how long a preview the owner never applied is kept.
const plannedTTL = 24 * time.Hour

// New builds the engine, registers actions and recovers what a stop left
// half done: interrupted steps are finished or undone, so every changeset
// ends fully applied or fully reverted.
func New(cfg Config, actions ...Action) (*Engine, error) {
	if cfg.DB == nil {
		return nil, errors.New("archiveops: no catalog")
	}
	if cfg.PhotosRoot == "" {
		return nil, errors.New("archiveops: no photos root")
	}
	e := &Engine{db: cfg.DB, photos: cfg.PhotosRoot, fs: archivefs.New(cfg.DB, cfg.PhotosRoot), lock: cfg.Lock, held: cfg.Held, scanning: cfg.Scanning, checking: cfg.Checking,
		rewrite: cfg.Rewrite, changed: cfg.Changed, exiftool: cfg.Exiftool, freeSpace: cfg.FreeSpace, now: cfg.Now, log: cfg.Log,
		actions: map[string]Action{}}
	if e.exiftool == "" {
		e.exiftool = "exiftool"
	}
	if e.now == nil {
		e.now = time.Now
	}
	if e.log == nil {
		e.log = slog.Default()
	}
	for _, a := range actions {
		if a.ID == "" || a.CheckID == "" || a.Plan == nil {
			return nil, fmt.Errorf("archiveops: action %q is incomplete", a.ID)
		}
		if a.Rewrite != nil && (a.Rewrite.Label == "" || a.Rewrite.Args == nil || a.Rewrite.Verify == nil) {
			return nil, fmt.Errorf("archiveops: action %q has an incomplete rewrite", a.ID)
		}
		if _, dup := e.actions[a.ID]; dup {
			return nil, fmt.Errorf("archiveops: action %q is registered twice", a.ID)
		}
		e.actions[a.ID] = a
	}
	ctx := context.Background()
	if err := e.recover(ctx); err != nil {
		return nil, err
	}
	if _, err := e.db.DropPlannedBefore(ctx, e.now().Add(-plannedTTL)); err != nil {
		return nil, err
	}
	return e, nil
}

// Stuck lists the changesets an interruption left with a step that is in
// neither place on disk (a share dropped, say), or that the catalog couldn't
// record: they stay applying or reverting, as they are, until a start that
// can settle them.
func (e *Engine) Stuck() []int64 {
	e.stuckMu.Lock()
	defer e.stuckMu.Unlock()
	return slices.Clone(e.stuck)
}

func (e *Engine) isStuck(id int64) bool { return slices.Contains(e.Stuck(), id) }

// Interrupted tells the owner that changeset id is one of Stuck, and what to do.
func Interrupted(id int64) string {
	return fmt.Sprintf("change %d was interrupted. Check that the archive's share is mounted, then restart SD2NAS to finish it. If this message stays, see the log.", id)
}

func (e *Engine) markStuck(id int64) {
	e.stuckMu.Lock()
	defer e.stuckMu.Unlock()
	if !slices.Contains(e.stuck, id) {
		e.stuck = append(e.stuck, id)
	}
}

// Applying reports whether an apply or revert is running: the indexer and
// the checks wait between files while it is.
func (e *Engine) Applying() bool { return e.applying.Load() }

// Enabled reports whether the master switch is on.
func (e *Engine) Enabled(ctx context.Context) (bool, error) {
	set, err := e.db.Settings(ctx)
	if err != nil {
		return false, err
	}
	return set.ArchiveChanges, nil
}

func (e *Engine) requireEnabled(ctx context.Context) error {
	on, err := e.Enabled(ctx)
	if err != nil {
		return err
	}
	if !on {
		return ErrDisabled
	}
	return nil
}

// Actions lists check checkID's actions, by id; none while the master switch is off.
func (e *Engine) Actions(ctx context.Context, checkID string) ([]ActionInfo, error) {
	out := []ActionInfo{}
	on, err := e.Enabled(ctx)
	if err != nil || !on {
		return out, err
	}
	for _, a := range e.actions {
		if a.CheckID != checkID {
			continue
		}
		if ok, err := a.enabled(ctx); err != nil {
			return out, err
		} else if ok {
			out = append(out, ActionInfo{ID: a.ID, Title: a.Title})
		}
	}
	slices.SortFunc(out, func(a, b ActionInfo) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// Changeset returns changeset id.
func (e *Engine) Changeset(ctx context.Context, id int64) (catalog.Changeset, error) {
	cs, err := e.db.Changeset(ctx, id)
	if errors.Is(err, catalog.ErrNotFound) {
		return catalog.Changeset{}, ErrNotFound
	}
	return cs, err
}

// Discard drops a preview the owner closed. One that is no longer planned is left alone.
func (e *Engine) Discard(ctx context.Context, id int64) error {
	err := e.db.DropPlanned(ctx, id)
	if errors.Is(err, catalog.ErrNotFound) {
		return nil
	}
	return err
}

func (e *Engine) abs(rel string) string {
	return filepath.Join(e.photos, filepath.FromSlash(rel))
}

func (e *Engine) notify() {
	if e.changed != nil {
		e.changed()
	}
}
