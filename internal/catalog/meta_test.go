package catalog

import (
	"errors"
	"testing"
	"time"
)

func TestAssetMetaRoundTrip(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	sha := archivedAt(t, d, 5, "Archive/a/x.heic", 0)
	archivedAt(t, d, 6, "Staging/b/y.jpg", 0)
	capture := time.Date(2017, 6, 18, 10, 0, 1, 0, time.Local)
	m := AssetMeta{SHA256: sha, Reader: 2, ReadAt: t0, CaptureTime: capture, CaptureSource: "exif", Camera: "Apple iPhone 7",
		Width: 4032, Height: 3024, Software: "11.2", Duration: 0,
		GPSTime: time.Date(2017, 6, 18, 8, 0, 2, 0, time.UTC), TZOffset: "+02:00"}
	if err := d.PutAssetMeta(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := d.PutAssetMeta(ctx, AssetMeta{SHA256: hexN(6), Reader: 2, ReadAt: t0, Problem: ProblemEmpty}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetAssetDHash(ctx, sha, "0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetAssetDHash(ctx, hexN(9), "0123456789abcdef"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dhash of unread content: %v", err)
	}
	got, err := d.AssetMetaOf(ctx, sha)
	if err != nil {
		t.Fatal(err)
	}
	m.DHash = "0123456789abcdef"
	if !got.CaptureTime.Equal(capture) || got.Camera != m.Camera || got.Width != 4032 || got.Software != "11.2" || got.DHash != m.DHash || !got.ReadAt.Equal(t0) ||
		!got.GPSTime.Equal(m.GPSTime) || got.TZOffset != "+02:00" {
		t.Fatalf("meta = %+v", got)
	}
	all, err := d.AssetMetas(ctx)
	if err != nil || len(all) != 1 || all[sha].Camera != m.Camera || !all[sha].GPSTime.Equal(m.GPSTime) || all[sha].TZOffset != "+02:00" {
		t.Fatalf("metas = %+v, %v; want only the archived one", all, err)
	}
	if _, err := d.AssetMetaOf(ctx, hexN(9)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	// A newer reader's row replaces the read but keeps the content's picture hash.
	if err := d.PutAssetMeta(ctx, AssetMeta{SHA256: sha, Reader: 3, ReadAt: t0, Camera: "Apple iPhone 8"}); err != nil {
		t.Fatal(err)
	}
	if got, err = d.AssetMetaOf(ctx, sha); err != nil || got.Reader != 3 || got.Camera != "Apple iPhone 8" || got.Width != 0 || !got.CaptureTime.IsZero() ||
		!got.GPSTime.IsZero() || got.TZOffset != "" || got.DHash != m.DHash {
		t.Fatalf("re-read meta = %+v, %v; want the new read with the old dhash", got, err)
	}
}

func TestMetaToReadAndBatches(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	a := archivedAt(t, d, 1, "Archive/a/1.jpg", 0)
	b := archivedAt(t, d, 2, "Archive/a/2.jpg", 0)
	c := archivedAt(t, d, 3, "Archive/a/3.jpg", 0)
	archivedAt(t, d, 4, "Staging/x/4.jpg", 0)
	if err := d.PutAssetMetas(ctx, []AssetMeta{{SHA256: a, Reader: 2, ReadAt: t0}, {SHA256: b, Reader: 1, ReadAt: t0}}); err != nil {
		t.Fatal(err)
	}
	todo, err := d.MetaToRead(ctx, 2)
	if err != nil || len(todo) != 2 || todo[0].SHA256 != b || todo[1].SHA256 != c {
		t.Fatalf("to read = %+v, %v; want the old reader's row and the unread one", todo, err)
	}
	// A bad row fails the whole batch.
	if err := d.PutAssetMetas(ctx, []AssetMeta{{SHA256: c, Reader: 2, ReadAt: t0}, {SHA256: "bad", Reader: 2, ReadAt: t0}}); err == nil {
		t.Fatal("a batch with a bad hash was stored")
	}
	if todo, _ := d.MetaToRead(ctx, 2); len(todo) != 2 {
		t.Fatalf("after the failed batch: %d to read; want it rolled back", len(todo))
	}
}

// A file known to be damaged isn't read again: what an older reader read
// from it is from when it was whole. One never read is read.
func TestMetaToReadLeavesDamagedFiles(t *testing.T) {
	d := openTest(t)
	ctx := t.Context()
	photos := func(want ...int) {
		t.Helper()
		n, read, err := d.PhotosRead(ctx, 2)
		if err != nil || n != want[0] || read != want[1] {
			t.Errorf("photos read: %d of %d, %v; want %d of %d", read, n, err, want[1], want[0])
		}
	}
	for i := range 3 {
		sha := archivedAt(t, d, byte(i+1), []string{"Archive/a/1.jpg", "Archive/a/2.jpg", "Archive/a/3.jpg"}[i], 0)
		if i < 2 {
			if err := d.PutAssetMeta(ctx, AssetMeta{SHA256: sha, Reader: 1 + i, ReadAt: t0}); err != nil {
				t.Fatal(err)
			}
		}
	}
	archivedAt(t, d, 4, "Staging/x/4.jpg", 0)
	photos(3, 1)
	for i := range 3 {
		aa, err := d.AssetsByHash(ctx, []string{hexN(byte(i + 1))})
		if err != nil {
			t.Fatal(err)
		}
		a := aa[hexN(byte(i+1))]
		if err := d.RecordDamage(ctx, ArchiveDamage{RelPath: a.RelPath, SHA256: a.SHA256, FoundSHA256: hexN(9), Size: a.Size, Mtime: a.Mtime}, t0); err != nil {
			t.Fatal(err)
		}
	}
	todo, err := d.MetaToRead(ctx, 2)
	if err != nil || len(todo) != 1 || todo[0].RelPath != "Archive/a/3.jpg" {
		t.Fatalf("to read = %+v, %v; want only the one never read", todo, err)
	}
	photos(2, 1)
}
