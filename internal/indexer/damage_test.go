package indexer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aspiziri/SD2NAS/internal/catalog"
)

// damage is a live damage row by content: the file at rel should read as
// want and reads as found.
type damage struct{ rel, want, found string }

// wantDamage checks the live damage rows and returns them.
func wantDamage(t *testing.T, db *catalog.DB, want ...damage) []catalog.ArchiveDamage {
	t.Helper()
	all, err := db.ArchiveDamages(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var live []catalog.ArchiveDamage
	for _, d := range all {
		if d.Live {
			live = append(live, d)
		}
	}
	ok := len(live) == len(want)
	for i := 0; ok && i < len(want); i++ {
		ok = live[i].RelPath == want[i].rel && live[i].SHA256 == sum(want[i].want) && live[i].FoundSHA256 == sum(want[i].found)
	}
	if !ok {
		t.Fatalf("live damage = %+v; want %+v", live, want)
	}
	return live
}

// TestReindexFindsDamageBesideADuplicate: the gap where a re-index counted
// a damaged file as "added" because its content survived in a duplicate.
func TestReindexFindsDamageBesideADuplicate(t *testing.T) {
	for _, tc := range []struct{ name, bad string }{
		{"the asset's own path", "Archive/A/a.JPG"},
		{"the copy", "Archive/B/a.JPG"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db, photos := setup(t)
			put(t, photos, "Archive/A/a.JPG", "aaaa", t0)
			rescan(t, s)
			put(t, photos, "Archive/B/a.JPG", "aaaa", t0)
			rescan(t, s)
			put(t, photos, tc.bad, "AAAA", t0)

			r := fullRescan(t, s)
			wantCounts(t, r, ScanResult{Listed: 2, Unchanged: 1, Damaged: 1})
			noErrors(t, r)
			noAsset(t, db, "AAAA")
			wantAsset(t, db, "aaaa", catalog.StateArchived, "Archive/A/a.JPG")
			if cc := copyRows(t, db); len(cc) != 1 || cc[0].RelPath != "Archive/B/a.JPG" || cc[0].SHA256 != sum("aaaa") {
				t.Errorf("copies = %+v", cc)
			}
			wantDamage(t, db, damage{tc.bad, "aaaa", "AAAA"})
			// A later ordinary scan leaves it alone.
			wantCounts(t, rescan(t, s), ScanResult{Listed: 2, Unchanged: 2})
			wantDamage(t, db, damage{tc.bad, "aaaa", "AAAA"})
		})
	}
}

// TestEditsAreNotDamage: a file whose modified time moved is an ordinary
// change, in either kind of scan, even when its size stayed.
func TestEditsAreNotDamage(t *testing.T) {
	for _, full := range []bool{false, true} {
		s, db, photos := setup(t)
		put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
		rescan(t, s)
		put(t, photos, "Archive/T/a.JPG", "AAAA", t0.Add(time.Hour))
		r, err := s.Rescan(t.Context(), TriggerManual, full)
		if err != nil {
			t.Fatal(err)
		}
		wantCounts(t, r, ScanResult{Listed: 1, Changed: 1})
		wantAsset(t, db, "AAAA", catalog.StateArchived, "Archive/T/a.JPG")
		wantDamage(t, db)
	}
}

// TestDamageIsSettled: damage goes when the good content is back, whatever
// its modified time, and when a touch accepts the content as it is now.
func TestDamageIsSettled(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		mtime         time.Time
		full          bool
		asset         string // the archive's content afterwards
	}{
		{"restored with its time, re-indexed", "aaaa", t0, true, "aaaa"},
		{"restored with a new time, scanned", "aaaa", t0.Add(time.Hour), false, "aaaa"},
		{"accepted by a touch, scanned", "AAAA", t0.Add(time.Hour), false, "AAAA"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db, photos := setup(t)
			put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
			rescan(t, s)
			put(t, photos, "Archive/T/a.JPG", "AAAA", t0)
			fullRescan(t, s)
			wantDamage(t, db, damage{"Archive/T/a.JPG", "aaaa", "AAAA"})

			put(t, photos, "Archive/T/a.JPG", tc.content, tc.mtime)
			if _, err := s.Rescan(t.Context(), TriggerManual, tc.full); err != nil {
				t.Fatal(err)
			}
			wantAsset(t, db, tc.asset, catalog.StateArchived, "Archive/T/a.JPG")
			if all, err := db.ArchiveDamages(t.Context()); err != nil || len(all) != 0 {
				t.Errorf("damage = %+v, %v; want none", all, err)
			}
		})
	}
}

// TestAcceptedThenRestoredIsHealthy: the good file put back after its
// damage was accepted isn't damaged, although path, size and time are again
// those of the damage.
func TestAcceptedThenRestoredIsHealthy(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
	rescan(t, s)
	put(t, photos, "Archive/T/a.JPG", "AAAA", t0)
	fullRescan(t, s)
	put(t, photos, "Archive/T/a.JPG", "AAAA", t0.Add(time.Hour))
	rescan(t, s)
	put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
	rescan(t, s)
	wantAsset(t, db, "aaaa", catalog.StateArchived, "Archive/T/a.JPG")
	wantDamage(t, db)
}

// TestRenamedAmongThemselvesIsNotDamage: two files of one size and time
// whose names were swapped each hold content the catalog knows.
func TestRenamedAmongThemselvesIsNotDamage(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
	put(t, photos, "Archive/T/b.JPG", "bbbb", t0)
	rescan(t, s)
	put(t, photos, "Archive/T/a.JPG", "bbbb", t0)
	put(t, photos, "Archive/T/b.JPG", "aaaa", t0)
	if r := fullRescan(t, s); r.Damaged != 0 {
		t.Errorf("damaged = %d; want 0", r.Damaged)
	}
	wantDamage(t, db)
}

// TestOneBadReadIsNotDamage: a mismatch is read a second time first.
func TestOneBadReadIsNotDamage(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
	rescan(t, s)
	inner, reads := s.hash, 0
	s.hash = func(ctx context.Context, p string) (string, error) {
		if reads++; reads == 1 {
			return sum("noise"), nil
		}
		return inner(ctx, p)
	}
	r := fullRescan(t, s)
	wantCounts(t, r, ScanResult{Listed: 1, Unchanged: 1})
	if reads != 2 {
		t.Errorf("reads = %d; want 2", reads)
	}
	wantDamage(t, db)
}

// TestMovedDamagedFileStaysDamaged: moving a damaged file by hand doesn't
// turn it into good content, even when the damage is outside what the
// quick fingerprint reads.
func TestMovedDamagedFileStaysDamaged(t *testing.T) {
	good := strings.Repeat("x", 300<<10)
	bad := good[:150<<10] + "!" + good[150<<10+1:]
	for _, tc := range []struct {
		name    string
		copyBad bool // the damaged file is a copy, not the asset's own
		full    bool
	}{{"asset, scanned", false, false}, {"asset, re-indexed", false, true}, {"copy, scanned", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			s, db, photos := setup(t)
			at := "Archive/A/a.JPG"
			put(t, photos, "Archive/A/a.JPG", good, t0)
			rescan(t, s)
			if tc.copyBad {
				at = "Archive/B/a.JPG"
				put(t, photos, at, good, t0)
				rescan(t, s)
			}
			put(t, photos, at, bad, t0)
			fullRescan(t, s)
			wantDamage(t, db, damage{at, good, bad})

			remove(t, photos, at)
			put(t, photos, "Archive/C/a.JPG", bad, t0)
			r, err := s.Rescan(t.Context(), TriggerManual, tc.full)
			if err != nil || r.Moved != 1 || r.Added != 0 {
				t.Fatalf("scan = %+v, %v", r, err)
			}
			noAsset(t, db, bad)
			wantDamage(t, db, damage{"Archive/C/a.JPG", good, bad})
		})
	}
}

// TestDamagedFileBackAfterGoingMissing: the damage isn't forgotten while a
// file is away.
func TestDamagedFileBackAfterGoingMissing(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
	put(t, photos, "Archive/T/b.JPG", "bbbb", t0)
	rescan(t, s)
	put(t, photos, "Archive/T/a.JPG", "AAAA", t0)
	fullRescan(t, s)
	remove(t, photos, "Archive/T/a.JPG")
	rescan(t, s)
	wantAsset(t, db, "aaaa", catalog.StateMissing, "Archive/T/a.JPG")
	wantDamage(t, db)
	put(t, photos, "Archive/T/a.JPG", "AAAA", t0)
	rescan(t, s)
	noAsset(t, db, "AAAA")
	wantDamage(t, db, damage{"Archive/T/a.JPG", "aaaa", "AAAA"})
	// The good file back instead is simply good.
	remove(t, photos, "Archive/T/a.JPG")
	rescan(t, s)
	put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
	rescan(t, s)
	wantAsset(t, db, "aaaa", catalog.StateArchived, "Archive/T/a.JPG")
	wantDamage(t, db)
}

// TestDamagedCopyIsNotTheNewPrimary: when the asset's own file goes, the
// asset moves to a good copy, not to a damaged one.
func TestDamagedCopyIsNotTheNewPrimary(t *testing.T) {
	for _, bad := range []string{"Archive/B/a.JPG", "Archive/C/a.JPG"} {
		s, db, photos := setup(t)
		put(t, photos, "Archive/A/a.JPG", "aaaa", t0)
		rescan(t, s)
		put(t, photos, "Archive/B/a.JPG", "aaaa", t0)
		put(t, photos, "Archive/C/a.JPG", "aaaa", t0)
		rescan(t, s)
		put(t, photos, bad, "AAAA", t0)
		fullRescan(t, s)
		remove(t, photos, "Archive/A/a.JPG")
		rescan(t, s)
		if a := asset(t, db, "aaaa"); a.State != catalog.StateArchived || a.RelPath == bad {
			t.Errorf("asset = %s at %s; want it at the good copy (%s is damaged)", a.State, a.RelPath, bad)
		}
		wantDamage(t, db, damage{bad, "aaaa", "AAAA"})
	}
}

// wantGone checks that rel's damage is kept though the file went missing.
func wantGone(t *testing.T, db *catalog.DB, rel, want string) {
	t.Helper()
	wantAsset(t, db, want, catalog.StateMissing, rel)
	if xs, err := db.ArchiveDamagesOf(t.Context(), sum(want)); err != nil || len(xs) != 1 || !xs[0].Missing || xs[0].RelPath != rel {
		t.Fatalf("damage = %+v, %v; want %s kept as missing", xs, err, rel)
	}
}

// TestDamageSurvivesACopyOfTheDamagedFile: somebody copied the damaged file,
// and the copy is catalogued with the damaged contents. That is no rename,
// whether the damage was found before the copy or not.
func TestDamageSurvivesACopyOfTheDamagedFile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		found bool // a re-index found the damage before the copy was made
	}{{"damage found first", true}, {"damage not found yet", false}} {
		t.Run(tc.name, func(t *testing.T) {
			s, db, photos := setup(t)
			put(t, photos, "Archive/A/a.JPG", "aaaa", t0)
			rescan(t, s)
			put(t, photos, "Archive/A/a.JPG", "AAAA", t0)
			if tc.found {
				fullRescan(t, s)
			}
			put(t, photos, "Archive/B/a.JPG", "AAAA", t0) // cp -p
			rescan(t, s)
			for range 2 {
				if r := fullRescan(t, s); r.Missing != 0 || r.Damaged != 1 {
					t.Fatalf("re-index = %+v; want the damage found", r)
				}
				wantAsset(t, db, "aaaa", catalog.StateArchived, "Archive/A/a.JPG")
				wantAsset(t, db, "AAAA", catalog.StateArchived, "Archive/B/a.JPG")
				wantDamage(t, db, damage{"Archive/A/a.JPG", "aaaa", "AAAA"})
			}
		})
	}
}

// TestNamesShiftedByOneIsNotDamage: 1 to 2, 2 to 3, 3 to 4, all of one size
// and time (a burst). Nothing is lost, also when only the last file's old
// name is free.
func TestNamesShiftedByOneIsNotDamage(t *testing.T) {
	for _, scanned := range []bool{false, true} { // an ordinary scan saw the new names first
		s, db, photos := setup(t)
		for i, c := range []string{"aaaa", "bbbb", "cccc"} {
			put(t, photos, "Archive/T/"+string(rune('1'+i))+".JPG", c, t0)
		}
		rescan(t, s)
		remove(t, photos, "Archive/T/1.JPG")
		for i, c := range []string{"aaaa", "bbbb", "cccc"} {
			put(t, photos, "Archive/T/"+string(rune('2'+i))+".JPG", c, t0)
		}
		if scanned {
			rescan(t, s)
		}
		if r := fullRescan(t, s); r.Damaged != 0 {
			t.Errorf("damaged = %d; want 0", r.Damaged)
		}
		wantDamage(t, db)
		for i, c := range []string{"aaaa", "bbbb", "cccc"} {
			wantAsset(t, db, c, catalog.StateArchived, "Archive/T/"+string(rune('2'+i))+".JPG")
		}
	}
}

// TestDamagedFileDeletedKeepsItsDamage: with the damaged file gone, the good
// contents are still not in the archive. Other files don't settle that; the
// good contents do, wherever they come back.
func TestDamagedFileDeletedKeepsItsDamage(t *testing.T) {
	for _, tc := range []struct {
		name string
		then func(t *testing.T, photos string)
	}{
		{"deleted", func(t *testing.T, photos string) {}},
		{"damaged further, then renamed", func(t *testing.T, photos string) {
			put(t, photos, "Archive/T/renamed.JPG", "A!!A", t0)
		}},
		{"a new file under its name", func(t *testing.T, photos string) {
			put(t, photos, "Archive/T/a.JPG", "another one", t0.Add(time.Hour))
		}},
		{"a known file under its name", func(t *testing.T, photos string) {
			remove(t, photos, "Archive/T/b.JPG")
			put(t, photos, "Archive/T/a.JPG", "bbbb", t0)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db, photos := setup(t)
			put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
			put(t, photos, "Archive/T/b.JPG", "bbbb", t0)
			rescan(t, s)
			put(t, photos, "Archive/T/a.JPG", "AAAA", t0)
			fullRescan(t, s)
			wantDamage(t, db, damage{"Archive/T/a.JPG", "aaaa", "AAAA"})

			remove(t, photos, "Archive/T/a.JPG")
			rescan(t, s)
			wantGone(t, db, "Archive/T/a.JPG", "aaaa")
			tc.then(t, photos)
			rescan(t, s)
			wantGone(t, db, "Archive/T/a.JPG", "aaaa")
			fullRescan(t, s)
			wantGone(t, db, "Archive/T/a.JPG", "aaaa")

			put(t, photos, "Archive/T/back.JPG", "aaaa", t0.Add(2*time.Hour))
			rescan(t, s)
			wantAsset(t, db, "aaaa", catalog.StateArchived, "Archive/T/back.JPG")
			if xs, err := db.ArchiveDamagesOf(t.Context(), sum("aaaa")); err != nil || len(xs) != 0 {
				t.Errorf("the good contents are back, damage = %+v, %v", xs, err)
			}
		})
	}
}

// TestDamagedFileOverwrittenByAKnownOne: in one pass, the damaged file is
// replaced by another catalogued file; its own contents are gone.
func TestDamagedFileOverwrittenByAKnownOne(t *testing.T) {
	s, db, photos := setup(t)
	put(t, photos, "Archive/T/a.JPG", "aaaa", t0)
	put(t, photos, "Archive/T/b.JPG", "bbbb", t0)
	rescan(t, s)
	put(t, photos, "Archive/T/a.JPG", "AAAA", t0)
	fullRescan(t, s)
	put(t, photos, "Archive/T/a.JPG", "bbbb", t0.Add(time.Hour))
	rescan(t, s)
	wantGone(t, db, "Archive/T/a.JPG", "aaaa")
}
