package media

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestKindOf(t *testing.T) {
	r := DefaultRules()
	cases := []struct {
		name string
		kind Kind
		ok   bool
	}{
		{"DSC00001.JPG", KindImage, true},
		{"photo.jpeg", KindImage, true},
		{"scan.TIF", KindImage, true},
		{"scan.TIFF", KindImage, true},
		{"screen.png", KindImage, true},
		{"anim.GIF", KindImage, true},
		{"IMG_0001.HEIC", KindImage, true},
		{"20261204_032517814_iOS.heic", KindImage, true},
		{"photo.heif", KindImage, true},
		{"DSC00001.HIF", KindImage, true},
		{"DSC00001.ARW", KindRaw, true},
		{"IMG_0001.CR3", KindRaw, true},
		{"IMG_0001.cr2", KindRaw, true},
		{"DSC_0001.NEF", KindRaw, true},
		{"PXL_0001.dng", KindRaw, true},
		{"GX010001.MP4", KindVideo, true},
		{"clip.MOV", KindVideo, true},
		{"clip.M4V", KindVideo, true},
		{"old.avi", KindVideo, true},
		{"GL010001.LRV", "", false},
		{"GX010001.THM", "", false},
		{"README", "", false},
		{"photo.jpg.zip", "", false},
		{filepath.Join("DCIM", "100MSDCF", "DSC00002.JPG"), KindImage, true},
	}
	for _, c := range cases {
		kind, ok := r.KindOf(c.name)
		if kind != c.kind || ok != c.ok {
			t.Errorf("KindOf(%q) = %q, %v; want %q, %v", c.name, kind, ok, c.kind, c.ok)
		}
	}
}

func TestKindOfCustomRules(t *testing.T) {
	r := Rules{ImageFormats: []string{"heic"}}
	if k, ok := r.KindOf("IMG_1.HEIC"); k != KindImage || !ok {
		t.Errorf("custom rules: got %q, %v", k, ok)
	}
	if _, ok := r.KindOf("IMG_1.jpg"); ok {
		t.Error("jpg matched rules that don't list it")
	}
}

func TestTypeSubdir(t *testing.T) {
	r := DefaultRules()
	for kind, want := range map[Kind]string{KindImage: "", KindRaw: "Capture", KindVideo: "Videos", Kind("other"): ""} {
		if got := TypeSubdir(kind, r); got != want {
			t.Errorf("TypeSubdir(%q) = %q, want %q", kind, got, want)
		}
	}
}

func TestUnsupported(t *testing.T) {
	r := DefaultRules()
	for name, want := range map[string]string{"P1.RW2": "rw2", "a.b.mts": "mts", "x.JPE": "jpe", "x.jpg": "", "x.arw": "", "x.mov": "",
		"x.TIFF": "", "x.m4v": "",
		"x.lrv": "", "x.thm": "", "x.psd": "", "x.txt": "", "x.xmp": "", "rw2": "", "x.": "", ".rw2.txt": ""} {
		f, ok := r.Unsupported(name)
		if f.Ext != want || ok != (want != "") {
			t.Errorf("Unsupported(%q) = %+v, %v; want %q", name, f, ok, want)
		}
	}
	seen := map[string]bool{}
	for _, f := range formats {
		if seen[f.Ext] || f.Ext != strings.ToLower(f.Ext) || f.Name == "" || f.Kind == "" {
			t.Errorf("format %+v", f)
		}
		seen[f.Ext] = true
		// A format the rules come to list drops off by itself.
		with := Rules{ImageFormats: []string{f.Ext}}
		if _, ok := with.Unsupported("x." + f.Ext); ok {
			t.Errorf(".%s is unsupported by rules that list it", f.Ext)
		}
		if _, ok := (Rules{}).Unsupported("x." + f.Ext); !ok {
			t.Errorf(".%s is unknown", f.Ext)
		}
	}
}
