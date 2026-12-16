package main

import (
	"testing"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/checks"
)

func TestChecksActivity(t *testing.T) {
	for _, c := range []struct {
		st   checks.Status
		want string
	}{
		{checks.Status{}, ""},
		{checks.Status{Queued: []string{"broken"}}, archiveops.CheckQueued},
		{checks.Status{Running: &checks.Progress{}}, archiveops.CheckRunning},
		{checks.Status{Running: &checks.Progress{PausedBy: "user"}, Queued: []string{"broken"}}, archiveops.CheckPaused},
		{checks.Status{Running: &checks.Progress{PausedBy: "busy"}}, archiveops.CheckWaiting},
	} {
		if got := checksActivity(c.st); got != c.want {
			t.Errorf("checksActivity(%+v) = %q, want %q", c.st, got, c.want)
		}
	}
}
