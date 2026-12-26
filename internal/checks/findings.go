package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/media"
)

// Member is one file of a finding.
type Member struct {
	SHA256  string     `json:"sha256"`
	RelPath string     `json:"rel_path"`
	Size    int64      `json:"size"`
	Kind    media.Kind `json:"kind"`
	Keep    bool       `json:"keep"` // the suggestion: keep this one (the rest would be quarantined)
	Width   int        `json:"width,omitempty"`
	Height  int        `json:"height,omitempty"`
	Capture string     `json:"capture_time,omitempty"` // YYYY-MM-DDTHH:MM:SS wall clock
	Note    string     `json:"note,omitempty"`         // e.g. "modified later", "edited in Photoshop"
	NewName string     `json:"new_name,omitempty"`     // old file names: the name a rename gives it

	// silent damage: how the file last read (StateDamaged …), when, and
	// whether it sits in quarantine (RelPath is where it was)
	State       string    `json:"state,omitempty"`
	ReadAt      time.Time `json:"read_at,omitzero"`
	Quarantined bool      `json:"quarantined,omitempty"`
}

// IngestRef is the import a file came from.
type IngestRef struct {
	ID   int64     `json:"id"`
	Card string    `json:"card"`
	At   time.Time `json:"at"`
	Gone bool      `json:"forgotten,omitempty"`
}

// Finding is one thing a check found, as stored (Data) and as the API sends it.
type Finding struct {
	ID       int64    `json:"id"`
	Key      string   `json:"key"`
	State    string   `json:"state"`
	Possible bool     `json:"possible"`
	Folder   string   `json:"folder"` // what the review page groups by
	Members  []Member `json:"members"`
	Reason   string   `json:"reason"`           // a check's own code
	Detail   string   `json:"detail,omitempty"` // a sentence
	Bytes    int64    `json:"bytes"`            // what quarantining the suggested files frees (unsupported formats: their size)

	ExpectedSize int64      `json:"expected_size,omitempty"` // broken: the size the file's layout asks for
	Ingest       *IngestRef `json:"ingest,omitempty"`        // broken, silent damage: where it came from
	CaptureOne   bool       `json:"capture_one,omitempty"`   // a member sits in a Capture One session
	FoundAt      time.Time  `json:"found_at,omitzero"`       // silent damage: when it was first found

	// folder/date mismatch
	FolderDate string   `json:"folder_date,omitempty"`
	Outside    int      `json:"outside,omitempty"`
	Total      int      `json:"total,omitempty"`
	From       string   `json:"from,omitempty"` // the outside files' dates, YYYY-MM-DD
	To         string   `json:"to,omitempty"`
	Suggest    string   `json:"suggest,omitempty"`
	Samples    []Member `json:"samples,omitempty"`
	OffsetDays int      `json:"offset_days,omitempty"` // how many days the folder's date is off From
	Group      string   `json:"group,omitempty"`       // impossible | year | month | days | utc: how urgent (silent damage: none | healthy; unsupported formats: the extension); Summary.Groups counts them
	Cameras    []Camera `json:"cameras,omitempty"`     // the folder's dated files by camera: is the name wrong, or one camera's clock?

	// stray photos (with FolderDate, From, OffsetDays; Outside and Total count
	// the folder's strays and its dated files): the folders the file fits, best first
	Fits []string `json:"fits,omitempty"`

	// GPS clock (with Cameras and Samples)
	Clock *ClockOff `json:"clock,omitempty"`

	// old file names: the folder's files by tier (MYPR-587)
	Names *NameCounts `json:"names,omitempty"`

	// Change is the changeset that fixed a fixed finding (the Fixed tab);
	// set when listed, never stored.
	Change *catalog.Changeset `json:"change,omitempty"`
}

// Camera is one camera's dated files in a folder.
type Camera struct {
	Camera string `json:"camera"` // "" = the files name none
	Files  int    `json:"files"`
	From   string `json:"from"` // their folder dates, YYYY-MM-DD
	To     string `json:"to"`
}

// maxFindings is the most findings one request returns.
const maxFindings = 5000

// Findings returns check id's findings in state (open, dismissed or fixed)
// and how many there are. A fixed one carries the changeset that fixed it.
func (s *Service) Findings(ctx context.Context, id, state string) ([]Finding, int, error) {
	if _, ok := s.byID[id]; !ok {
		return nil, 0, ErrUnknownCheck
	}
	if state != catalog.FindingOpen && state != catalog.FindingDismissed && state != catalog.FindingFixed {
		return nil, 0, badRequest("state must be open, dismissed or fixed.")
	}
	rows, total, err := s.db.Findings(ctx, id, state, maxFindings)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Finding, 0, len(rows))
	for _, row := range rows {
		f, err := decodeFinding(row)
		if err != nil {
			return nil, 0, err
		}
		if f.Clock != nil {
			f.Clock.Seen = nil
		}
		out = append(out, f)
	}
	if id == CheckOldNames && len(out) > 0 {
		never, err := s.db.RenameNever(ctx)
		if err != nil {
			return nil, 0, err
		}
		for i := range out {
			if out[i].Names != nil {
				out[i].Names.Never = never[out[i].Folder]
			}
		}
	}
	if state == catalog.FindingFixed && len(out) > 0 {
		ids := make([]int64, len(out))
		for i, f := range out {
			ids[i] = f.ID
		}
		changes, err := s.db.ChangesetsOfFindings(ctx, ids)
		if err != nil {
			return nil, 0, err
		}
		own := ownSteps(changes)
		for i := range out {
			if c, ok := changes[out[i].ID]; ok {
				out[i].Key = c.FindingKey // stored under catalog.FixedKey
				if steps, ok := own[c.ID]; ok {
					// A change that fixed several findings (MYPR-608) is listed with
					// each finding's own steps and how many it fixed, so a list of
					// its N findings carries N steps, not N×N.
					c.Steps, c.Left, c.Findings = steps.of[out[i].ID], nil, steps.fixed
					if c.Steps == nil {
						c.Steps = []catalog.ChangeStep{}
					}
				}
				if live := catalog.LiveKey(rows[i].Key, c.ID); live != "" {
					out[i].Key = live // a change that fixed several findings: each its own
				}
				out[i].Change = &c
			}
		}
	}
	return out, total, nil
}

// stepsByFinding are a change's steps by the finding each fixes, and how
// many findings its done steps fixed.
type stepsByFinding struct {
	of    map[int64][]catalog.ChangeStep
	fixed int
}

// ownSteps indexes the steps of each change in changes whose steps name
// their findings (MYPR-608), by changeset id; other changes are absent.
func ownSteps(changes map[int64]catalog.Changeset) map[int64]stepsByFinding {
	out := map[int64]stepsByFinding{}
	for _, c := range changes {
		if _, ok := out[c.ID]; ok {
			continue
		}
		by := stepsByFinding{of: map[int64][]catalog.ChangeStep{}}
		fixed := map[int64]bool{}
		for _, st := range c.Steps {
			if st.FindingID == 0 {
				continue
			}
			by.of[st.FindingID] = append(by.of[st.FindingID], st)
			if st.State == catalog.StepDone {
				fixed[st.FindingID] = true
			}
		}
		if len(by.of) == 0 {
			continue
		}
		by.fixed = len(fixed)
		out[c.ID] = by
	}
	return out
}

func decodeFinding(row catalog.Finding) (Finding, error) {
	var f Finding
	if err := json.Unmarshal([]byte(row.Data), &f); err != nil {
		return Finding{}, fmt.Errorf("finding %d of %s: %w", row.ID, row.CheckID, err)
	}
	f.ID, f.Key, f.State, f.Possible, f.Folder, f.Change = row.ID, row.Key, row.State, row.Possible, row.Folder, nil
	if f.Members == nil {
		f.Members = []Member{}
	}
	return f, nil
}

// Dismiss marks open findings ids of check id as not a problem.
func (s *Service) Dismiss(ctx context.Context, id string, ids []int64) (int, error) {
	return s.setState(ctx, id, ids, catalog.FindingOpen, catalog.FindingDismissed)
}

// Undismiss opens dismissed findings ids of check id again.
func (s *Service) Undismiss(ctx context.Context, id string, ids []int64) (int, error) {
	return s.setState(ctx, id, ids, catalog.FindingDismissed, catalog.FindingOpen)
}

// maxIDs bounds the ids of one request.
const maxIDs = 50_000

func (s *Service) setState(ctx context.Context, id string, ids []int64, from, to string) (int, error) {
	if _, ok := s.byID[id]; !ok {
		return 0, ErrUnknownCheck
	}
	if len(ids) == 0 || len(ids) > maxIDs {
		return 0, badRequest("Pick between 1 and %d findings.", maxIDs)
	}
	n, err := s.db.SetFindingState(ctx, id, ids, []string{from}, to, s.now())
	if err != nil {
		return 0, err
	}
	return n, s.refresh(context.WithoutCancel(ctx))
}

// sessionFolder is the folder a file is grouped under: its directory, but
// a Capture One subfolder (Capture/, Selects/, Videos/ …) counts as its
// session's, so a session's files group together.
func sessionFolder(rel string) string {
	dir := path.Dir(rel)
	if dir == ArchiveDir || dir == "." {
		return dir
	}
	switch strings.ToLower(path.Base(dir)) {
	case "capture", "selects", "videos", "output", "trash", "other":
		return path.Dir(dir)
	}
	return dir
}
