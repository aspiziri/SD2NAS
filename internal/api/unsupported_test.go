package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
	"github.com/aspiziri/SD2NAS/internal/indexer"
)

// The gap: at night the archive scan runs before the check. With the photos
// share not mounted it marked every file as missing, so the check no longer
// saw that there should be some: it cleared the list, and the dismissals
// were lost for good.
func TestUnsupportedFormatsAfterScanOfUnmountedShare(t *testing.T) {
	for name, c := range map[string]struct {
		photo    bool   // the archive holds an indexed photo too
		leftover string // in the empty Archive/
	}{
		"empty":                     {photo: true},
		"only unsupported files":    {},
		"a leftover @eaDir":         {photo: true, leftover: "@eaDir/IMG_1.JPG"},
		"only those, and an @eaDir": {leftover: "@eaDir/IMG_1.JPG"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFullServer(t)
			if c.photo {
				putArchive(t, f, "2019-08-10 - Lake/DSC_0412.JPG", "photo")
			}
			putArchive(t, f, "2014-06-14 - Alps/P1.RW2", "raw")
			putArchive(t, f, "2015-07-01 - Sea/P2.RW2", "raw 2")
			night := func() checks.Summary {
				t.Helper()
				if _, err := f.idx.Rescan(t.Context(), indexer.TriggerNightly, false); err != nil {
					t.Fatal(err)
				}
				runCheck(t, f, checks.CheckUnsupported)
				sum, err := f.chk.Summary(checks.CheckUnsupported)
				if err != nil {
					t.Fatal(err)
				}
				return sum
			}
			if sum := night(); sum.Open != 2 || sum.Last.Error != "" {
				t.Fatalf("mounted: %+v, %+v", sum, sum.Last)
			}
			ff, _, err := f.chk.Findings(t.Context(), checks.CheckUnsupported, catalog.FindingOpen)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.chk.Dismiss(t.Context(), checks.CheckUnsupported, []int64{ff[0].ID}); err != nil {
				t.Fatal(err)
			}

			archive, away := filepath.Join(f.photos, "Archive"), filepath.Join(f.photos, "away")
			if err := os.Rename(archive, away); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(archive, 0o755); err != nil {
				t.Fatal(err)
			}
			if c.leftover != "" {
				putArchive(t, f, c.leftover, "thumbnail")
			}
			for range 2 { // and the night after
				if sum := night(); sum.Open != 1 || sum.Dismissed != 1 || !strings.Contains(sum.Last.Error, "Is the photos share mounted?") {
					t.Errorf("not mounted: %+v, %+v", sum, sum.Last)
				}
			}

			if err := os.RemoveAll(archive); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(away, archive); err != nil {
				t.Fatal(err)
			}
			if sum := night(); sum.Open != 1 || sum.Dismissed != 1 || sum.Last.Error != "" {
				t.Errorf("mounted again: %+v, %+v", sum, sum.Last)
			}
		})
	}
}
