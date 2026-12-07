package staging

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// toMonth runs a Move to month that must succeed.
func (e *opsEnv) toMonth(t *testing.T, req MonthRequest) MonthResult {
	t.Helper()
	res, err := e.svc.MoveToMonth(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// folderNamed is the row named name; it fails when there is none.
func (e *opsEnv) folderNamed(t *testing.T, name string) catalog.StagingFolder {
	t.Helper()
	for _, r := range e.folderRows(t) {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no folder %q; folders: %+v", name, e.folderRows(t))
	return catalog.StagingFolder{}
}

func folderNames(ff []Folder) []string {
	out := make([]string, len(ff))
	for i, f := range ff {
		out[i] = f.Name
	}
	return out
}

func TestIsMonthFolder(t *testing.T) {
	for name, want := range map[string]bool{
		"2024-05-00": true, "2024-05-07": false, "2024-05-00 - Misc": false, "2024-5-00": false, "x2024-05-00": false, "Misc": false,
	} {
		if got := IsMonthFolder(name); got != want {
			t.Errorf("IsMonthFolder(%q) = %v, want %v", name, got, want)
		}
	}
	if got := MonthFolder("2026-11-12"); got != "2026-11-00" {
		t.Errorf("MonthFolder = %q", got)
	}
}

func TestMoveToMonthFolderNew(t *testing.T) {
	e := newOpsEnv(t)
	older := opsNow.Add(-72 * time.Hour)
	f := e.folder(t, "2024-05-07 - Birthday", "2024-05-07")
	if err := e.db.SetStagingFolderInfo(t.Context(), f.ID, f.Dates, older); err != nil {
		t.Fatal(err)
	}
	a := e.stage(t, f, "2024-05-07 10.00.00.JPG", "a", wall(t, "2024-05-07T10:00:00"))
	raw := e.stage(t, f, "Capture/2024-05-07 10.00.00.ARW", "a-raw", wall(t, "2024-05-07T10:00:00"))
	v := e.version()
	res := e.toMonth(t, MonthRequest{FolderIDs: []int64{f.ID}})
	if res.Moved != 2 || res.Skipped != 0 || !slices.Equal(res.Removed, []int64{f.ID}) || !slices.Equal(folderNames(res.Folders), []string{"2024-05-00"}) {
		t.Fatalf("result = %+v", res)
	}
	if res.Folders[0].Files != 2 {
		t.Errorf("month folder files = %d, want 2", res.Folders[0].Files)
	}
	e.wantFiles(t, "Staging/2024-05-00/2024-05-07 10.00.00.JPG", "Staging/2024-05-00/Capture/2024-05-07 10.00.00.ARW")
	e.wantAsset(t, raw, "Staging/2024-05-00/Capture/2024-05-07 10.00.00.ARW", "2024-05-07T10:00:00")
	e.wantAsset(t, a, "Staging/2024-05-00/2024-05-07 10.00.00.JPG", "2024-05-07T10:00:00")
	m := e.folderNamed(t, "2024-05-00")
	e.wantDates(t, m.ID, "2024-05-07")
	if !m.CreatedAt.Equal(older) {
		t.Errorf("created_at = %v, want the source's %v", m.CreatedAt, older)
	}
	e.noFolder(t, f.ID)
	e.mustNotExist(t, "Staging/2024-05-07 - Birthday")
	e.bumped(t, v)
	e.lockFree(t, f.ID, m.ID)
	e.nameKeyFree(t, "2024-05-00")
}

func TestMoveToMonthSelectionSpansMonths(t *testing.T) {
	e := newOpsEnv(t)
	trip := e.folder(t, "2024-05-30 - Trip", "2024-05-30", "2024-06-01")
	other := e.folder(t, "2024-07-04", "2024-07-04")
	may := e.stage(t, trip, "2024-05-30 10.00.00.JPG", "may", wall(t, "2024-05-30T10:00:00"))
	june := e.stage(t, trip, "2024-06-01 10.00.00.JPG", "june", wall(t, "2024-06-01T10:00:00"))
	kept := e.stage(t, trip, "2024-06-01 11.00.00.JPG", "kept", wall(t, "2024-06-01T11:00:00"))
	july := e.stage(t, other, "2024-07-04 10.00.00.JPG", "july", wall(t, "2024-07-04T10:00:00"))
	res := e.toMonth(t, MonthRequest{SHAs: []string{may, june, july}})
	if res.Moved != 3 || !slices.Equal(res.Removed, []int64{other.ID}) {
		t.Fatalf("result = %+v", res)
	}
	if got := folderNames(res.Folders); !slices.Equal(got, []string{"2024-05-00", "2024-06-00", "2024-07-00"}) {
		t.Errorf("folders = %v", got)
	}
	e.wantFiles(t, "Staging/2024-05-00/2024-05-30 10.00.00.JPG", "Staging/2024-06-00/2024-06-01 10.00.00.JPG",
		"Staging/2024-07-00/2024-07-04 10.00.00.JPG", "Staging/2024-05-30 - Trip/2024-06-01 11.00.00.JPG")
	e.wantAsset(t, kept, "Staging/2024-05-30 - Trip/2024-06-01 11.00.00.JPG", "2024-06-01T11:00:00")
	e.wantDates(t, e.folderNamed(t, "2024-06-00").ID, "2024-06-01")
	e.wantDates(t, trip.ID, "2024-05-30", "2024-06-01") // a source keeps its dates, as with Move
}

func TestMoveToMonthExistingTargetAndInPlace(t *testing.T) {
	e := newOpsEnv(t)
	month := e.folder(t, "2024-05-00", "2024-05-02")
	day := e.folder(t, "2024-05-07", "2024-05-07")
	there := e.stage(t, month, "2024-05-02 10.00.00.JPG", "there", wall(t, "2024-05-02T10:00:00"))
	clash := e.stage(t, month, "IMG_1.JPG", "clash-old", wall(t, "2024-05-02T11:00:00"))
	a := e.stage(t, day, "IMG_1.JPG", "clash-new", wall(t, "2024-05-07T10:00:00"))
	plan, err := e.svc.PreviewMonth(t.Context(), MonthRequest{FolderIDs: []int64{month.ID, day.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Moving != 1 || plan.InPlace != 2 || plan.Skipped != 0 || len(plan.Targets) != 1 ||
		plan.Targets[0] != (MonthTarget{Name: "2024-05-00", ID: month.ID, New: false, Files: 1}) ||
		len(plan.Emptied) != 1 || plan.Emptied[0] != (MonthSource{ID: day.ID, Name: "2024-05-07"}) {
		t.Errorf("plan = %+v", plan)
	}
	res := e.toMonth(t, MonthRequest{FolderIDs: []int64{month.ID, day.ID}})
	if res.Moved != 1 || !slices.Equal(res.Removed, []int64{day.ID}) || len(res.Folders) != 1 || res.Folders[0].ID != month.ID || res.Folders[0].Files != 3 {
		t.Fatalf("result = %+v", res)
	}
	e.wantAsset(t, there, "Staging/2024-05-00/2024-05-02 10.00.00.JPG", "2024-05-02T10:00:00")
	e.wantAsset(t, clash, "Staging/2024-05-00/IMG_1.JPG", "2024-05-02T11:00:00")
	e.wantAsset(t, a, "Staging/2024-05-00/IMG_1-1.JPG", "2024-05-07T10:00:00")
	e.wantDates(t, month.ID, "2024-05-02", "2024-05-07")
	if n := len(e.folderRows(t)); n != 1 {
		t.Errorf("folders = %d, want only the month folder", n)
	}
	e.lockFree(t, month.ID, day.ID)
}

func TestMoveToMonthNoCaptureTime(t *testing.T) {
	e := newOpsEnv(t)
	dated := e.folder(t, "2024-05-07", "2024-05-07")
	undated := e.folder(t, "Scans")
	byFolder := e.stage(t, dated, "scan.JPG", "scan", time.Time{})
	lost := e.stage(t, undated, "old.JPG", "old", time.Time{})
	res := e.toMonth(t, MonthRequest{SHAs: []string{byFolder, lost}})
	if res.Moved != 1 || res.Skipped != 1 || !slices.Equal(res.Removed, []int64{dated.ID}) {
		t.Fatalf("result = %+v", res)
	}
	e.wantAsset(t, byFolder, "Staging/2024-05-00/scan.JPG", "")
	e.wantAsset(t, lost, "Staging/Scans/old.JPG", "")
	e.wantDates(t, e.folderNamed(t, "2024-05-00").ID, "2024-05-07")
}

func TestMoveToMonthDayCutoff(t *testing.T) {
	e := newOpsEnv(t)
	f := e.folder(t, "2024-06-01", "2024-05-31", "2024-06-01")
	// 02:30 on June 1 is still May 31 with the default 04:00 day start.
	late := e.stage(t, f, "2024-06-01 02.30.00.JPG", "late", wall(t, "2024-06-01T02:30:00"))
	day := e.stage(t, f, "2024-06-01 10.00.00.JPG", "day", wall(t, "2024-06-01T10:00:00"))
	res := e.toMonth(t, MonthRequest{FolderIDs: []int64{f.ID}})
	if got := folderNames(res.Folders); !slices.Equal(got, []string{"2024-05-00", "2024-06-00"}) || res.Moved != 2 {
		t.Fatalf("result = %+v", res)
	}
	e.wantAsset(t, late, "Staging/2024-05-00/2024-06-01 02.30.00.JPG", "2024-06-01T02:30:00")
	e.wantAsset(t, day, "Staging/2024-06-00/2024-06-01 10.00.00.JPG", "2024-06-01T10:00:00")
	e.wantDates(t, e.folderNamed(t, "2024-05-00").ID, "2024-05-31")
}

func TestMoveToMonthUntrackedDirectory(t *testing.T) {
	e := newOpsEnv(t)
	f := e.folder(t, "2024-05-07", "2024-05-07")
	a := e.stage(t, f, "a.JPG", "a", wall(t, "2024-05-07T10:00:00"))
	if err := os.MkdirAll(filepath.Join(e.photos, Dir, "2024-05-00"), 0o777); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.MoveToMonth(t.Context(), MonthRequest{FolderIDs: []int64{f.ID}})
	if !errors.Is(err, catalog.ErrNameTaken) {
		t.Fatalf("err = %v, want ErrNameTaken", err)
	}
	e.wantAsset(t, a, "Staging/2024-05-07/a.JPG", "2024-05-07T10:00:00")
	if n := len(e.folderRows(t)); n != 1 {
		t.Errorf("folders = %d, want 1: no row for the untracked directory", n)
	}
	e.lockFree(t, f.ID)
	e.nameKeyFree(t, "2024-05-00")
}

func TestMoveToMonthRefusals(t *testing.T) {
	e := newOpsEnv(t)
	f := e.folder(t, "2024-05-07", "2024-05-07")
	empty := e.folder(t, "2024-05-08", "2024-05-08")
	a := e.stage(t, f, "a.JPG", "a", wall(t, "2024-05-07T10:00:00"))
	for name, req := range map[string]MonthRequest{
		"nothing":      {},
		"both":         {SHAs: []string{a}, FolderIDs: []int64{f.ID}},
		"empty folder": {FolderIDs: []int64{empty.ID}},
		"bad hash":     {SHAs: []string{"nope"}},
	} {
		if _, err := e.svc.MoveToMonth(t.Context(), req); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s: err = %v, want ErrBadRequest", name, err)
		}
	}
	if _, err := e.svc.MoveToMonth(t.Context(), MonthRequest{FolderIDs: []int64{9999}}); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("unknown folder: err = %v, want ErrNotFound", err)
	}
	release, err := e.locks.TryLock(HolderPromote, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.MoveToMonth(t.Context(), MonthRequest{SHAs: []string{a}})
	var busy *BusyError
	if !errors.As(err, &busy) || busy.ID != f.ID {
		t.Errorf("busy: err = %v, want a BusyError for the folder", err)
	}
	release()
	e.wantAsset(t, a, "Staging/2024-05-07/a.JPG", "2024-05-07T10:00:00")
}

func TestMoveToMonthBusyTarget(t *testing.T) {
	e := newOpsEnv(t)
	month := e.folder(t, "2024-05-00")
	f := e.folder(t, "2024-05-07", "2024-05-07")
	a := e.stage(t, f, "a.JPG", "a", wall(t, "2024-05-07T10:00:00"))
	release, err := e.locks.TryLock(HolderIngest, month.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = e.svc.MoveToMonth(t.Context(), MonthRequest{SHAs: []string{a}})
	var busy *BusyError
	if !errors.As(err, &busy) || busy.ID != month.ID {
		t.Fatalf("err = %v, want a BusyError for the month folder", err)
	}
	e.wantAsset(t, a, "Staging/2024-05-07/a.JPG", "2024-05-07T10:00:00")
}

// MYPR-491 §5: once a day's files are in a month folder, the next import
// of that day still gets its own day folder.
func TestImportAfterMoveToMonthMakesDayFolder(t *testing.T) {
	e := newOpsEnv(t)
	f := e.folder(t, "2024-05-07", "2024-05-07")
	e.stage(t, f, "a.JPG", "a", wall(t, "2024-05-07T10:00:00"))
	e.toMonth(t, MonthRequest{FolderIDs: []int64{f.ID}})
	month := e.folderNamed(t, "2024-05-00")
	e.wantDates(t, month.ID, "2024-05-07")
	got, err := e.db.StagingFolderForDate(t.Context(), "2024-05-07", opsNow)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == month.ID || got.Name != "2024-05-07" {
		t.Errorf("import folder = %+v, want a new 2024-05-07", got)
	}
	e.wantDates(t, month.ID, "2024-05-07")
}

// A month folder's "YYYY-MM-00" is never recorded as a day: not when a
// rescan adopts one, and not when a file with no capture time leaves one.
func TestMonthFolderNameIsNoDate(t *testing.T) {
	e := newOpsEnv(t)
	e.write(t, "Staging/2024-05-00/IMG_1.JPG", jpeg(t, "2024:05:02 10:00:00"))
	if r := e.reconcile(t); r.AdoptedFolders != 1 || r.AddedFiles != 1 {
		t.Fatalf("rescan = %+v", r)
	}
	month := e.folderNamed(t, "2024-05-00")
	e.wantDates(t, month.ID, "2024-05-02")

	scan := e.stage(t, month, "scan.JPG", "scan", time.Time{})
	day := e.folder(t, "2024-05-09", "2024-05-09")
	if _, err := e.svc.Move(t.Context(), MoveRequest{SHAs: []string{scan}, ToID: day.ID}); err != nil {
		t.Fatal(err)
	}
	e.wantDates(t, day.ID, "2024-05-09")

	// Move to month: back in May it is in place; from a titled
	// "2024-05-00 - Misc" it goes to May and adds no day.
	kept := e.stage(t, month, "kept.JPG", "kept", time.Time{})
	misc := e.folder(t, "2024-05-00 - Misc")
	old := e.stage(t, misc, "old.JPG", "old", time.Time{})
	plan, err := e.svc.PreviewMonth(t.Context(), MonthRequest{SHAs: []string{kept, old}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Moving != 1 || plan.InPlace != 1 || plan.Skipped != 0 {
		t.Errorf("plan = %+v", plan)
	}
	res := e.toMonth(t, MonthRequest{SHAs: []string{kept, old}})
	if res.Moved != 1 || !slices.Equal(res.Removed, []int64{misc.ID}) {
		t.Fatalf("result = %+v", res)
	}
	e.wantAsset(t, old, "Staging/2024-05-00/old.JPG", "")
	e.wantAsset(t, kept, "Staging/2024-05-00/kept.JPG", "")
	e.wantDates(t, month.ID, "2024-05-02")
}
