package catalog

import (
	"errors"
	"testing"
	"time"
)

func TestCheckConfigRoundTrip(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	if got, err := d.CheckConfigs(ctx); err != nil || len(got) != 0 {
		t.Fatalf("configs = %v, %v; want none", got, err)
	}
	if err := d.SetCheckConfig(ctx, CheckConfig{CheckID: "broken", Nightly: true}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetCheckConfig(ctx, CheckConfig{CheckID: "broken", Options: `{"x":1}`}); err != nil {
		t.Fatal(err)
	}
	got, err := d.CheckConfigs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := got["broken"]; c.Nightly || c.Options != `{"x":1}` || len(got) != 1 {
		t.Fatalf("configs = %+v", got)
	}
}

func TestCheckRunsKeepNewest(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	var last int64
	for i := range runKeep + 3 {
		id, err := d.StartCheckRun(ctx, "duplicates", "manual", at.Add(time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.FinishCheckRun(ctx, id, at.Add(time.Duration(i)*time.Minute+time.Second), `{"n":1}`); err != nil {
			t.Fatal(err)
		}
		last = id
	}
	open, err := d.StartCheckRun(ctx, "duplicates", "nightly", at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM check_runs WHERE finished_at IS NOT NULL").Scan(&n); err != nil || n != runKeep {
		t.Fatalf("finished runs = %d, %v; want %d", n, err, runKeep)
	}
	runs, err := d.LastCheckRuns(ctx)
	if err != nil || runs["duplicates"].ID != last || runs["duplicates"].Result != `{"n":1}` {
		t.Fatalf("last runs = %+v, %v; want run %d", runs, err, last)
	}
	unfinished, err := d.UnfinishedCheckRuns(ctx)
	if err != nil || len(unfinished) != 1 || unfinished[0].ID != open || unfinished[0].Trigger != "nightly" {
		t.Fatalf("unfinished = %+v, %v", unfinished, err)
	}
	if err := d.FinishCheckRun(ctx, 9999, at, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finish unknown run: %v, want ErrNotFound", err)
	}
}

func TestReplaceFindingsKeepsStates(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	if err := d.ReplaceFindings(ctx, "broken", []FindingInput{
		{Key: "a", Data: "1", Folder: "Archive/x"}, {Key: "b", Data: "2"}, {Key: "c", Data: "3", Possible: true},
	}, at, at); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceFindings(ctx, "other", []FindingInput{{Key: "a", Data: "x"}}, at, at); err != nil {
		t.Fatal(err)
	}
	open, total, err := d.Findings(ctx, "broken", FindingOpen, 10)
	if err != nil || total != 3 || len(open) != 3 {
		t.Fatalf("open = %+v, %d, %v", open, total, err)
	}
	ids := map[string]int64{}
	for _, f := range open {
		ids[f.Key] = f.ID
	}
	if n, err := d.SetFindingState(ctx, "broken", []int64{ids["a"]}, []string{FindingOpen}, FindingDismissed, at); err != nil || n != 1 {
		t.Fatalf("dismiss = %d, %v", n, err)
	}
	if n, err := d.SetFindingState(ctx, "broken", []int64{ids["b"], ids["a"]}, []string{FindingOpen}, FindingResolved, at); err != nil || n != 1 {
		t.Fatalf("resolve = %d, %v; want only the open one", n, err)
	}
	if n, err := d.SetFindingState(ctx, "other", []int64{ids["c"]}, []string{FindingOpen}, FindingDismissed, at); err != nil || n != 0 {
		t.Fatalf("another check's id = %d, %v; want 0", n, err)
	}
	counts, err := d.FindingCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := counts["broken"]; c != (FindingCount{Open: 1, Possible: 1, Dismissed: 1, Resolved: 1}) {
		t.Fatalf("counts = %+v", c)
	}

	// The next run finds a (dismissed: stays), b (resolved: open again) and d; c is gone.
	later := at.Add(time.Hour)
	if err := d.ReplaceFindings(ctx, "broken", []FindingInput{{Key: "a", Data: "1b"}, {Key: "b", Data: "2b"}, {Key: "d", Data: "4"}}, later, later); err != nil {
		t.Fatal(err)
	}
	byID, err := d.FindingsByID(ctx, "broken", []int64{ids["a"], ids["b"], ids["c"]})
	if err != nil {
		t.Fatal(err)
	}
	if f := byID[ids["a"]]; f.State != FindingDismissed || f.Data != "1b" || f.Folder != "" || !f.FoundAt.Equal(at) || !f.UpdatedAt.Equal(later) {
		t.Fatalf("a = %+v", f)
	}
	if f := byID[ids["b"]]; f.State != FindingOpen || f.Data != "2b" {
		t.Fatalf("b = %+v", f)
	}
	if _, ok := byID[ids["c"]]; ok {
		t.Fatalf("c is still there")
	}
	counts, err = d.FindingCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := counts["broken"]; c != (FindingCount{Open: 2, Dismissed: 1}) {
		t.Fatalf("counts after = %+v", c)
	}
	if c := counts["other"]; c != (FindingCount{Open: 1}) {
		t.Fatalf("the other check = %+v", c)
	}
	if err := d.ReplaceFindings(ctx, "broken", nil, later, later); err != nil {
		t.Fatal(err)
	}
	if _, total, err := d.Findings(ctx, "broken", FindingDismissed, 10); err != nil || total != 0 {
		t.Fatalf("after an empty run: %d dismissed, %v", total, err)
	}
	if err := d.ReplaceFindings(ctx, "broken", []FindingInput{{Data: "no key"}}, later, later); err == nil {
		t.Fatal("a finding without a key was stored")
	}
}

// A run that started before a quarantine doesn't reopen what it resolved (review #5).
func TestReplaceFindingsKeepsResolvedAfterTheRunStarted(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	t1 := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	if err := d.ReplaceFindings(ctx, "broken", []FindingInput{{Key: "a", Data: "1"}, {Key: "b", Data: "2"}}, t1, t1); err != nil {
		t.Fatal(err)
	}
	open, _, _ := d.Findings(ctx, "broken", FindingOpen, 10)
	ids := map[string]int64{}
	for _, f := range open {
		ids[f.Key] = f.ID
	}
	// a is resolved before the next run starts, b while it runs.
	if _, err := d.SetFindingState(ctx, "broken", []int64{ids["a"]}, []string{FindingOpen}, FindingResolved, t1.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	start := t1.Add(2 * time.Minute)
	if _, err := d.SetFindingState(ctx, "broken", []int64{ids["b"]}, []string{FindingOpen}, FindingResolved, start.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceFindings(ctx, "broken", []FindingInput{{Key: "a", Data: "1"}, {Key: "b", Data: "2"}}, start, start.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _ := d.FindingsByID(ctx, "broken", []int64{ids["a"], ids["b"]})
	if got[ids["a"]].State != FindingOpen || got[ids["b"]].State != FindingResolved {
		t.Fatalf("a %s, b %s; want a open again (resolved before the run), b still resolved", got[ids["a"]].State, got[ids["b"]].State)
	}
}

func TestOpenFindingGroups(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	if err := d.ReplaceFindings(ctx, "folder_dates", []FindingInput{
		{Key: "a", Data: `{"group":"utc"}`}, {Key: "b", Data: `{"group":"utc"}`}, {Key: "c", Data: `{"group":"year"}`},
		{Key: "d", Data: `{"group":"year"}`}, {Key: "e", Data: `{}`}, {Key: "f", Data: `not json`}, {Key: "g", Data: `{"group":""}`},
	}, at, at); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceFindings(ctx, "other", []FindingInput{{Key: "a", Data: `{"group":"utc"}`}}, at, at); err != nil {
		t.Fatal(err)
	}
	open, _, err := d.Findings(ctx, "folder_dates", FindingOpen, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range open {
		if f.Key == "d" {
			if n, err := d.SetFindingState(ctx, "folder_dates", []int64{f.ID}, []string{FindingOpen}, FindingDismissed, at); err != nil || n != 1 {
				t.Fatalf("dismiss = %d, %v", n, err)
			}
		}
	}
	got, err := d.OpenFindingGroups(ctx, "folder_dates")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["utc"] != 2 || got["year"] != 1 {
		t.Fatalf("groups = %v; want utc 2, year 1 (open only, this check only)", got)
	}
	if got, err := d.OpenFindingGroups(ctx, "broken"); err != nil || len(got) != 0 {
		t.Fatalf("no findings = %v, %v", got, err)
	}
}
