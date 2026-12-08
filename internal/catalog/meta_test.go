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
		Width: 4032, Height: 3024, Software: "11.2", Duration: 0}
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
	if !got.CaptureTime.Equal(capture) || got.Camera != m.Camera || got.Width != 4032 || got.Software != "11.2" || got.DHash != m.DHash || !got.ReadAt.Equal(t0) {
		t.Fatalf("meta = %+v", got)
	}
	all, err := d.AssetMetas(ctx)
	if err != nil || len(all) != 1 || all[sha].Camera != m.Camera {
		t.Fatalf("metas = %+v, %v; want only the archived one", all, err)
	}
	if _, err := d.AssetMetaOf(ctx, hexN(9)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
}
