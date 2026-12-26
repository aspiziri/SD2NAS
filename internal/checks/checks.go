// Package checks runs the archive checks (M8): small rules over the catalog
// and the archive files' headers that list findings for the owner to review.
// Acting on a finding moves files into a quarantine folder outside Archive/
// (quarantine.go); nothing is deleted until the owner purges it.
package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aspiziri/SD2NAS/internal/archivefs"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// ArchiveDir must equal indexer.ArchiveDir (internal/api test).
const ArchiveDir = "Archive"

// Check ids.
const (
	CheckDuplicates = "duplicates"
	CheckBroken     = "broken"
)

const (
	TriggerManual  = "manual"
	TriggerNightly = "nightly"
)

// Phases of a run, in the order a check goes through them.
const (
	PhaseIndex    = "index"    // reading the catalog
	PhaseHeaders  = "headers"  // the header pass: new content only
	PhasePictures = "pictures" // comparing thumbnails (HEIC/JPG)
	PhaseFolders  = "folders"  // listing the archive's folders (unsupported formats)
	PhaseContents = "contents" // reading whole files (silent damage)
	PhaseDecoding = "decoding" // reading pictures all the way through (damaged pictures)
	PhaseChecking = "checking" // applying the rule
	PhasePurging  = "purging"  // a purge (PurgeJob), its only phase
)

var (
	// ErrClosed is returned once the service has been closed.
	ErrClosed = errors.New("checks: shutting down")
	// ErrUnknownCheck names a check id that doesn't exist.
	ErrUnknownCheck = errors.New("checks: no such check")
	// ErrNotQueued: Cancel found the check neither queued nor running.
	ErrNotQueued = errors.New("checks: that check is not queued or running")
	// ErrPurging: a purge is queued or running already.
	ErrPurging = errors.New("checks: a purge is already queued or running")
	// ErrNotRunning: Pause or Resume found no running check.
	ErrNotRunning = errors.New("checks: no check is running")
	// ErrBadRequest wraps a request the owner's UI should never send; its text is a sentence.
	ErrBadRequest = errors.New("checks: bad request")
)

func badRequest(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, fmt.Sprintf(format, args...))
}

// Config wires the service.
type Config struct {
	DB         *catalog.DB
	PhotosRoot string
	// Lock takes the name locks of archive folders (the shared staging
	// locks, holder "checks") without waiting; a held one fails it. nil:
	// nothing is locked (tests).
	Lock func(names []string) (release func(), err error)
	// Held reports whether an archive path or a parent of it is locked by
	// someone (a promote writing into it). nil: never.
	Held    func(rel string) bool
	Busy    func() bool         // an import or a promote runs: a run waits between files; nil: never
	Thumbs  Thumbnailer         // renders thumbnails for picture comparison; nil: pictures can't be compared
	Decoder PictureDecoder      // reads pictures all the way through; nil: Damaged pictures can't run
	Removed func(shas []string) // purged content that left the catalog's view: drop its cached thumbnails; nil: nothing
	Now     func() time.Time    // nil: time.Now
	Log     *slog.Logger        // nil: slog.Default()
}

// Thumbnailer renders a small thumbnail of a file and returns its path (a JPEG).
type Thumbnailer interface {
	Thumb(ctx context.Context, sha, path string, kind media.Kind) (string, error)
}

// option is one setting a check offers; its value is a bool or an int.
type option struct {
	key      string
	def      any // bool or int
	min, max int // ints only
}

// check is one rule.
type check struct {
	id       string
	title    string
	headers  bool // needs the header pass
	pics     bool // compares pictures (shows the pictures phase)
	contents bool // reads a part of the archive in full on each run (shows the contents phase)
	lists    bool // lists the archive's folders itself (shows the folders phase)
	decodes  bool // reads pictures all the way through (shows the decoding phase)
	grouped  bool // its findings carry a Group; Summary.Groups counts the open ones
	options  []option
	act      action // what quarantining a finding does; actNone: Dismiss only
	run      func(*run) ([]Finding, error)
	// stored lists what the catalog knows so far, for a check that records
	// what it finds as it goes: a stopped run lists that. nil: a stopped
	// run's findings are dropped.
	stored func(*run) ([]Finding, error)
	// coverage is how much of the archive a check that covers it over many
	// runs has read so far (Summary.Coverage); nil: each run covers it all.
	coverage func(context.Context, *catalog.DB) (Coverage, error)
}

type action int

const (
	actNone      action = iota
	actDuplicate        // removes copies of content that stays in the archive
	actCull             // may remove content that then leaves the archive (a twin's copy, a broken file)
)

// RunResult is one run as stored in check_runs and sent as Summary.Last.
type RunResult struct {
	Trigger    string    `json:"trigger"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Checked    int       `json:"checked"`          // files (or folders) the rule looked at
	Read       int       `json:"read"`             // files whose headers this run read
	Found      int       `json:"found"`            // findings (open, possible or dismissed)
	Unread     int       `json:"unread,omitempty"` // silent damage: files SD2NAS wasn't able to open or read, for a reason other than the disk
	// unsupported formats: folders that couldn't be listed (all of them) and
	// the first few of their paths; what was found in them before is kept.
	UnreadFolders int      `json:"unread_folders,omitempty"`
	UnreadAt      []string `json:"unread_at,omitempty"`

	Error   string `json:"error,omitempty"` // the run failed; the findings are the previous run's
	Stopped bool   `json:"stopped,omitempty"`
	TimeUp  bool   `json:"time_up,omitempty"` // damaged pictures: the run reached its time limit; the next one goes on
}

// Summary is one check as the checks list shows it.
type Summary struct {
	ID        string         `json:"id"`
	Nightly   bool           `json:"nightly"`
	Options   map[string]any `json:"options"`
	Open      int            `json:"open"`
	Possible  int            `json:"possible"`
	Dismissed int            `json:"dismissed"`
	Resolved  int            `json:"resolved"`
	Fixed     int            `json:"fixed"`              // fixed by a change to the archive (the Fixed tab)
	Groups    map[string]int `json:"groups,omitempty"`   // open findings by Finding.Group, for a check that groups them
	Coverage  *Coverage      `json:"coverage,omitempty"` // for a check that covers the archive over many runs
	Last      *RunResult     `json:"last"`               // nil before the first run
}

// Coverage is how much of the archive a check has read so far.
type Coverage struct {
	Files     int `json:"files"`               // silent damage: files under Archive/, copies included; damaged pictures, GPS clock: photos, each content once
	Checked   int `json:"checked"`             // of those, read in full at least once since they were indexed; photos with a result; photos whose header was read for GPS time
	Unchecked int `json:"unchecked,omitempty"` // damaged pictures: of Checked, photos SD2NAS can't decode (format, size, time)
	Skipped   int `json:"skipped,omitempty"`   // damaged pictures: photos an error kept from being checked when last tried
	Disk      int `json:"disk,omitempty"`      // damaged pictures: of Skipped, those only a run of Silent damage can clear
}

// Progress is the running check, or the running purge.
type Progress struct {
	Check     string    `json:"check"` // or PurgeJob
	Trigger   string    `json:"trigger"`
	StartedAt time.Time `json:"started_at"`
	Phases    []string  `json:"phases"` // the phases this check goes through
	Phase     string    `json:"phase"`
	Done      int       `json:"done"`
	Total     int       `json:"total"` // 0 while not measurable
	Current   string    `json:"current"`
	PausedBy  string    `json:"paused_by"` // "" | "user" | "busy"
}

// Totals is what sits in quarantine.
type Totals struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// Status is the checks.progress event data.
type Status struct {
	Version    uint64    `json:"version"` // bumps after each run, settings change and action
	Running    *Progress `json:"running"`
	Queued     []string  `json:"queued"`
	Checks     []Summary `json:"checks"`
	Quarantine Totals    `json:"quarantine"`
}

// publishEvery is the shortest gap between unforced progress frames.
const publishEvery = 250 * time.Millisecond

const msgInterrupted = "SD2NAS stopped before this run finished"

// job is a queued check, or a purge (PurgeJob) of quarantined files ids.
type job struct {
	id, trigger string
	ids         []int64
}

// Service runs the checks one at a time and acts on their findings.
type Service struct {
	db      *catalog.DB
	photos  string
	fs      *archivefs.FS
	lock    func([]string) (func(), error)
	held    func(string) bool
	busy    func() bool
	thumbs  Thumbnailer
	decoder PictureDecoder
	removed func([]string)
	hash    func(context.Context, string) (string, error) // media.HashFileContext; a seam for tests
	header  func(string) (header, error)                  // readHeader; likewise
	readDir func(string) ([]os.DirEntry, error)           // os.ReadDir; likewise
	now     func() time.Time
	log     *slog.Logger
	rules   media.Rules
	checks  []*check
	byID    map[string]*check

	bgCtx    context.Context
	bgCancel context.CancelFunc
	wg       sync.WaitGroup

	act      sync.Mutex  // one quarantine, restore or purged file at a time
	unlisted atomic.Bool // damage was found or settled since Silent damage's findings were last listed

	// mu guards everything below. notify runs under it and only publishes.
	mu         sync.Mutex
	closed     bool
	status     Status
	queue      []job
	working    bool               // the worker goroutine is running
	cancelRun  context.CancelFunc // stops the running check
	userPaused bool
	wake       chan struct{} // Resume wakes a waiting run (buffer 1)
	notify     func(Status)
	lastPub    time.Time
	idleEvery  time.Duration
	listEvery  time.Duration // see lister; tests lower it
}

// New builds the service: it closes runs a stop left unfinished and loads
// the summaries. Nothing runs until asked.
func New(cfg Config) (*Service, error) {
	if cfg.DB == nil {
		return nil, errors.New("checks: no catalog")
	}
	if cfg.PhotosRoot == "" {
		return nil, errors.New("checks: no photos root")
	}
	s := &Service{db: cfg.DB, photos: cfg.PhotosRoot, fs: archivefs.New(cfg.DB, cfg.PhotosRoot), lock: cfg.Lock, held: cfg.Held, busy: cfg.Busy, thumbs: cfg.Thumbs, decoder: cfg.Decoder,
		removed: cfg.Removed, hash: media.HashFileContext, header: readHeader, readDir: os.ReadDir, now: cfg.Now, log: cfg.Log, rules: media.DefaultRules(),
		wake: make(chan struct{}, 1), idleEvery: 2 * time.Second, listEvery: listEvery}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.checks = allChecks()
	s.byID = map[string]*check{}
	for _, c := range s.checks {
		s.byID[c.id] = c
	}
	s.status.Queued = []string{}
	ctx := context.Background()
	open, err := s.db.UnfinishedCheckRuns(ctx)
	if err != nil {
		return nil, err
	}
	for _, o := range open {
		if o.CheckID == PurgeJob {
			if err := s.recoverPurge(ctx, o); err != nil {
				return nil, err
			}
			continue
		}
		r := RunResult{Trigger: o.Trigger, StartedAt: o.StartedAt, FinishedAt: s.now(), Stopped: true, Error: msgInterrupted}
		b, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		if err := s.db.FinishCheckRun(ctx, o.ID, r.FinishedAt, string(b)); err != nil {
			return nil, err
		}
	}
	if err := s.recoverPending(ctx); err != nil {
		return nil, err
	}
	if err := s.dropSupported(ctx); err != nil {
		return nil, err
	}
	if err := s.keepPictures(ctx); err != nil {
		return nil, err
	}
	if err := s.refresh(ctx); err != nil {
		return nil, err
	}
	s.bgCtx, s.bgCancel = context.WithCancel(context.Background())
	return s, nil
}

// allChecks is every check in the order the nightly queue runs them: the
// ones that read whole files last, so they hold up no other.
func allChecks() []*check {
	return []*check{heicJPGCheck(), duplicatesCheck(), brokenCheck(), badDatesCheck(), folderDatesCheck(), strayPhotosCheck(), gpsClockCheck(), oldNamesCheck(), unsupportedCheck(), silentDamageCheck(),
		damagedPicturesCheck()}
}

// IDs returns every check id in list order.
func (s *Service) IDs() []string {
	out := make([]string, len(s.checks))
	for i, c := range s.checks {
		out[i] = c.id
	}
	return out
}

// refresh reloads the summaries and the quarantine totals, bumps the version
// and publishes. Call it without s.mu.
func (s *Service) refresh(ctx context.Context) error {
	configs, err := s.db.CheckConfigs(ctx)
	if err != nil {
		return err
	}
	counts, err := s.db.FindingCounts(ctx)
	if err != nil {
		return err
	}
	runs, err := s.db.LastCheckRuns(ctx)
	if err != nil {
		return err
	}
	files, bytes, err := s.db.QuarantineTotals(ctx)
	if err != nil {
		return err
	}
	sums := make([]Summary, 0, len(s.checks))
	for _, c := range s.checks {
		cfg := configs[c.id]
		n := counts[c.id]
		sum := Summary{ID: c.id, Nightly: cfg.Nightly, Options: c.effective(cfg.Options, s.log),
			Open: n.Open, Possible: n.Possible, Dismissed: n.Dismissed, Resolved: n.Resolved, Fixed: n.Fixed}
		if c.grouped {
			if sum.Groups, err = s.db.OpenFindingGroups(ctx, c.id); err != nil {
				return err
			}
		}
		if c.coverage != nil {
			cov, err := c.coverage(ctx, s.db)
			if err != nil {
				return err
			}
			sum.Coverage = &cov
		}
		if r, ok := runs[c.id]; ok {
			var res RunResult
			if err := json.Unmarshal([]byte(r.Result), &res); err != nil {
				s.log.Error("a check run's result is unreadable", "check", c.id, "run", r.ID, "err", err)
			} else {
				sum.Last = &res
			}
		}
		sums = append(sums, sum)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Checks = sums
	s.status.Quarantine = Totals{Files: files, Bytes: bytes}
	s.status.Version++
	s.reportLocked(true)
	return nil
}

// Refresh reloads the summaries after something else changed the findings
// (an archive change fixed or reopened one) and publishes them.
func (s *Service) Refresh(ctx context.Context) error { return s.refresh(ctx) }

// effective is c's options: the defaults overlaid with the stored JSON.
// Stored keys the check no longer has are ignored.
func (c *check) effective(stored string, log *slog.Logger) map[string]any {
	out := map[string]any{}
	for _, o := range c.options {
		out[o.key] = o.def
	}
	if stored == "" {
		return out
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(stored), &raw); err != nil {
		log.Error("a check's stored options are unreadable; using the defaults", "check", c.id, "err", err)
		return out
	}
	for _, o := range c.options {
		if v, ok := raw[o.key]; ok {
			if norm, err := o.parse(v); err == nil {
				out[o.key] = norm
			}
		}
	}
	return out
}

// parse checks v (decoded JSON) against o and returns it as bool or int.
func (o option) parse(v any) (any, error) {
	switch o.def.(type) {
	case bool:
		b, ok := v.(bool)
		if !ok {
			return nil, badRequest("Setting %s must be true or false.", o.key)
		}
		return b, nil
	case int:
		f, ok := v.(float64)
		if !ok || f != float64(int(f)) || int(f) < o.min || int(f) > o.max {
			return nil, badRequest("Setting %s must be a whole number from %d to %d.", o.key, o.min, o.max)
		}
		return int(f), nil
	}
	return nil, fmt.Errorf("checks: option %s has no type", o.key)
}

// Status returns the current status.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *Service) statusLocked() Status {
	st := s.status
	if st.Running != nil {
		p := *st.Running
		p.Phases = slices.Clone(p.Phases)
		st.Running = &p
	}
	st.Queued = slices.Clone(st.Queued)
	st.Checks = slices.Clone(st.Checks)
	for i := range st.Checks {
		st.Checks[i].Options = maps.Clone(st.Checks[i].Options)
		st.Checks[i].Groups = maps.Clone(st.Checks[i].Groups)
		if st.Checks[i].Last != nil {
			l := *st.Checks[i].Last
			l.UnreadAt = slices.Clone(l.UnreadAt)
			st.Checks[i].Last = &l
		}
	}
	return st
}

// Summary returns check id's summary.
func (s *Service) Summary(id string) (Summary, error) {
	for _, c := range s.Status().Checks {
		if c.ID == id {
			return c, nil
		}
	}
	return Summary{}, ErrUnknownCheck
}

// OnChange sets the function that receives every published Status. Call it
// before serving; fn runs under s.mu and must only publish.
func (s *Service) OnChange(fn func(Status)) {
	s.mu.Lock()
	s.notify = fn
	s.mu.Unlock()
}

func (s *Service) reportLocked(force bool) {
	if s.notify == nil {
		return
	}
	if !force && time.Since(s.lastPub) < publishEvery {
		return
	}
	s.lastPub = time.Now()
	s.notify(s.statusLocked())
}

// Settings is a change to one check's settings; nil fields stay.
type Settings struct {
	Nightly *bool          `json:"nightly"`
	Options map[string]any `json:"options"`
}

// SetSettings changes check id's settings and returns its summary.
func (s *Service) SetSettings(ctx context.Context, id string, set Settings) (Summary, error) {
	c, ok := s.byID[id]
	if !ok {
		return Summary{}, ErrUnknownCheck
	}
	configs, err := s.db.CheckConfigs(ctx)
	if err != nil {
		return Summary{}, err
	}
	cfg := configs[id]
	cfg.CheckID = id
	if set.Nightly != nil {
		cfg.Nightly = *set.Nightly
	}
	if set.Options != nil {
		opts := c.effective(cfg.Options, s.log)
		for k, v := range set.Options {
			i := slices.IndexFunc(c.options, func(o option) bool { return o.key == k })
			if i < 0 {
				return Summary{}, badRequest("This check has no setting %s.", k)
			}
			norm, err := c.options[i].parse(v)
			if err != nil {
				return Summary{}, err
			}
			opts[k] = norm
		}
		b, err := json.Marshal(opts)
		if err != nil {
			return Summary{}, err
		}
		cfg.Options = string(b)
	}
	if err := s.db.SetCheckConfig(ctx, cfg); err != nil {
		return Summary{}, err
	}
	if err := s.refresh(ctx); err != nil {
		return Summary{}, err
	}
	return s.Summary(id)
}

// Run queues check id (manual). It is false when the check is already
// queued or running.
func (s *Service) Run(id string) (bool, error) {
	if _, ok := s.byID[id]; !ok {
		return false, ErrUnknownCheck
	}
	return s.enqueue(id, TriggerManual)
}

// AfterNightly queues every check whose nightly setting is on, in list
// order. The indexer calls it when its nightly pass ends.
func (s *Service) AfterNightly() {
	configs, err := s.db.CheckConfigs(s.bgCtx)
	if err != nil {
		if s.bgCtx.Err() == nil {
			s.log.Error("nightly checks: read the settings", "err", err)
		}
		return
	}
	for _, c := range s.checks {
		if configs[c.id].Nightly {
			if _, err := s.enqueue(c.id, TriggerNightly); err != nil && !errors.Is(err, ErrClosed) {
				s.log.Error("nightly checks: queue", "check", c.id, "err", err)
			}
		}
	}
}

func (s *Service) enqueue(id, trigger string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, ErrClosed
	}
	if s.status.Running != nil && s.status.Running.Check == id {
		return false, nil
	}
	if slices.Contains(s.status.Queued, id) {
		return false, nil
	}
	s.queue = append(s.queue, job{id: id, trigger: trigger})
	s.status.Queued = append(s.status.Queued, id)
	s.startLocked()
	return true, nil
}

// startLocked starts the worker unless it runs, and publishes the queue.
func (s *Service) startLocked() {
	if !s.working {
		s.working = true
		s.wg.Add(1)
		go s.work()
	}
	s.reportLocked(true)
}

// Cancel takes check id (or the purge, PurgeJob) off the queue, or stops it
// when it is running. A stopped check's findings stay those of the run
// before, unless the check stores them as it goes; what a stopped purge
// didn't get to stays in quarantine.
func (s *Service) Cancel(id string) error {
	if _, ok := s.byID[id]; !ok && id != PurgeJob {
		return ErrUnknownCheck
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Running != nil && s.status.Running.Check == id {
		s.cancelRun()
		return nil
	}
	i := slices.IndexFunc(s.queue, func(j job) bool { return j.id == id })
	if i < 0 {
		return ErrNotQueued
	}
	s.queue = slices.Delete(s.queue, i, i+1)
	s.status.Queued = slices.DeleteFunc(s.status.Queued, func(q string) bool { return q == id })
	s.reportLocked(true)
	return nil
}

// Pause holds the running check before its next file.
func (s *Service) Pause() (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Running == nil {
		return Status{}, ErrNotRunning
	}
	if !s.userPaused {
		s.userPaused = true
		s.status.Running.PausedBy = "user"
		s.reportLocked(true)
	}
	return s.statusLocked(), nil
}

// Resume lets a paused check go on.
func (s *Service) Resume() (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Running == nil {
		return Status{}, ErrNotRunning
	}
	if s.userPaused {
		s.userPaused = false
		s.status.Running.PausedBy = ""
		s.reportLocked(true)
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return s.statusLocked(), nil
}

// Close stops the running check and the queue, and waits.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.queue = nil
	s.status.Queued = []string{}
	s.mu.Unlock()
	s.bgCancel()
	s.wg.Wait()
}

// Wait blocks until the queue is empty and no check runs (tests).
func (s *Service) Wait(ctx context.Context) error {
	for {
		s.mu.Lock()
		idle := !s.working
		s.mu.Unlock()
		if idle {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// work runs queued checks until the queue is empty.
func (s *Service) work() {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		if len(s.queue) == 0 || s.closed {
			s.working = false
			s.status.Running = nil
			s.reportLocked(true)
			s.mu.Unlock()
			return
		}
		j := s.queue[0]
		s.queue = s.queue[1:]
		s.status.Queued = slices.DeleteFunc(s.status.Queued, func(q string) bool { return q == j.id })
		ctx, cancel := context.WithCancel(s.bgCtx)
		s.cancelRun = cancel
		s.userPaused = false
		if j.id == PurgeJob {
			s.status.Running = &Progress{Check: PurgeJob, Trigger: j.trigger, StartedAt: s.now(), Phases: []string{PhasePurging},
				Phase: PhasePurging, Total: len(j.ids)}
			s.reportLocked(true)
			s.mu.Unlock()
			s.executePurge(ctx, j.ids)
			cancel()
			continue
		}
		c := s.byID[j.id]
		phases := []string{PhaseIndex}
		if c.headers {
			phases = append(phases, PhaseHeaders)
		}
		if c.pics {
			phases = append(phases, PhasePictures)
		}
		if c.lists {
			phases = append(phases, PhaseFolders)
		}
		if c.contents {
			phases = append(phases, PhaseContents)
		}
		if c.decodes {
			phases = append(phases, PhaseDecoding)
		}
		phases = append(phases, PhaseChecking)
		s.status.Running = &Progress{Check: c.id, Trigger: j.trigger, StartedAt: s.now(), Phases: phases, Phase: PhaseIndex}
		s.reportLocked(true)
		s.mu.Unlock()

		s.execute(ctx, c, j.trigger)
		cancel()
	}
}

// execute runs one check and records it.
func (s *Service) execute(ctx context.Context, c *check, trigger string) {
	dbctx := context.WithoutCancel(ctx)
	started := s.now()
	res := RunResult{Trigger: trigger, StartedAt: started}
	runID, err := s.db.StartCheckRun(dbctx, c.id, trigger, started)
	if err != nil {
		s.log.Error("start a check run", "check", c.id, "err", err)
		return
	}
	configs, err := s.db.CheckConfigs(dbctx)
	var found []Finding
	r := &run{s: s, ctx: ctx, dbctx: dbctx, c: c, opts: c.effective(configs[c.id].Options, s.log), res: &res}
	if err == nil {
		found, err = r.start()
	}
	res.FinishedAt = s.now()
	switch {
	case err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()):
		res.Stopped = true
		if s.bgCtx.Err() != nil {
			res.Error = msgInterrupted
		}
		if c.stored == nil {
			break
		}
		if found, err = c.stored(r); err == nil {
			err = s.store(dbctx, c, found, &res)
		}
		if err != nil {
			s.log.Error("list what a stopped check found", "check", c.id, "err", err) // the next run lists it
		}
	case err != nil:
		res.Error = err.Error()
		s.log.Error("check failed", "check", c.id, "err", err)
	default:
		if err := s.store(dbctx, c, found, &res); err != nil {
			res.Error = err.Error()
			s.log.Error("store a check's findings", "check", c.id, "err", err)
		}
	}
	b, err := json.Marshal(res)
	if err == nil {
		err = s.db.FinishCheckRun(dbctx, runID, res.FinishedAt, string(b))
	}
	if err != nil {
		s.log.Error("finish a check run", "check", c.id, "err", err)
	}
	s.log.Info("archive check", "check", c.id, "trigger", trigger, "checked", res.Checked, "read", res.Read,
		"found", res.Found, "stopped", res.Stopped, "error", res.Error)
	s.mu.Lock()
	s.status.Running = nil
	s.mu.Unlock()
	if err := s.refresh(dbctx); err != nil {
		s.log.Error("refresh the checks", "err", err)
	}
}

// store replaces check c's findings with found, the result of the run res.
func (s *Service) store(ctx context.Context, c *check, found []Finding, res *RunResult) error {
	in := make([]catalog.FindingInput, 0, len(found))
	for _, f := range found {
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		in = append(in, catalog.FindingInput{Key: f.Key, Possible: f.Possible, Folder: f.Folder, Data: string(b)})
	}
	if err := s.db.ReplaceFindings(ctx, c.id, in, res.StartedAt, res.FinishedAt); err != nil {
		return err
	}
	res.Found = len(found)
	return nil
}

// run is one running check.
type run struct {
	s     *Service
	ctx   context.Context
	dbctx context.Context
	c     *check
	opts  map[string]any
	res   *RunResult
	metas map[string]catalog.AssetMeta // after the header pass
	// diskErrs is how many files in a row the header pass got a disk error for.
	diskErrs int
	// paused is called while the run waits for the owner, an import or a promote.
	paused func() error
}

func (r *run) boolOpt(key string) bool { b, _ := r.opts[key].(bool); return b }
func (r *run) intOpt(key string) int   { n, _ := r.opts[key].(int); return n }

// start checks that Archive/ is there, runs the header pass when the check
// needs it, then the check.
func (r *run) start() ([]Finding, error) {
	// Wait before reading the catalog: a change to the archive being
	// applied (Busy) moves paths, and this run would store its findings
	// with the old ones. The engine won't start one while a run is going
	// (MYPR-586).
	if err := r.wait(); err != nil {
		return nil, err
	}
	if err := r.s.archiveThere(); err != nil {
		return nil, err
	}
	if r.c.headers {
		if err := r.readHeaders(); err != nil {
			return nil, err
		}
	}
	return r.c.run(r)
}

// archiveThere returns an error for the owner when Archive/ can't be reached.
func (s *Service) archiveThere() error {
	_, err := os.Stat(filepath.Join(s.photos, ArchiveDir))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("Archive/ isn't there. Is the photos share mounted?")
	case err != nil:
		return fmt.Errorf("Archive/ can't be read: %w", err)
	}
	return nil
}

// phase moves the running check to phase p with total steps (0: unknown).
func (r *run) phase(p string, total int) { r.phaseFrom(p, 0, total) }

// phaseFrom is phase with done of the steps done by earlier runs.
func (r *run) phaseFrom(p string, done, total int) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.status.Running == nil {
		return
	}
	r.s.status.Running.Phase, r.s.status.Running.Done, r.s.status.Running.Total, r.s.status.Running.Current = p, done, total, ""
	r.s.reportLocked(true)
}

// at names the file being worked on, before its step is done.
func (r *run) at(current string) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.status.Running != nil {
		r.s.status.Running.Current = current
		r.s.reportLocked(false)
	}
}

// step records one step done; current is the file being worked on.
func (r *run) step(current string) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.status.Running == nil {
		return
	}
	r.s.status.Running.Done++
	r.s.status.Running.Current = current
	r.s.reportLocked(false)
}

// more adds n steps to the phase's total: work the run came upon.
func (r *run) more(n int) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.status.Running != nil {
		r.s.status.Running.Total += n
	}
}

// wait returns when the run may go on: not paused by the owner and no
// import or promote busy. busy is called without s.mu.
func (r *run) wait() error {
	s := r.s
	for {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		by := ""
		if s.userPaused {
			by = "user"
		}
		s.mu.Unlock()
		if by == "" && s.busy != nil && s.busy() {
			by = "busy"
		}
		s.mu.Lock()
		if s.status.Running != nil && s.status.Running.PausedBy != by {
			s.status.Running.PausedBy = by
			s.reportLocked(true)
		}
		s.mu.Unlock()
		if by == "" {
			return nil
		}
		if r.paused != nil {
			if err := r.paused(); err != nil {
				return err
			}
		}
		select {
		case <-r.ctx.Done():
			return r.ctx.Err()
		case <-s.wake:
		case <-time.After(s.idleEvery):
		}
	}
}
