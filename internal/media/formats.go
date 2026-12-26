// Package media classifies, dates, names, hashes and copies camera files. It is pure functions: no service state.
package media

import (
	"path/filepath"
	"strings"
)

// Kind is the class of a camera file.
type Kind string

const (
	KindImage Kind = "image"
	KindRaw   Kind = "raw"
	KindVideo Kind = "video"
)

// Rules is the import rule set: which extensions are imported as which
// kind, and which subfolder of a session folder each kind goes in
// ("" = the folder itself).
type Rules struct {
	ImageFormats []string // lowercase, no dot
	RawFormats   []string
	VideoFormats []string
	ImageSubdir  string
	RawSubdir    string
	VideoSubdir  string
}

// DefaultRules returns CameraImport's format lists and subfolders, plus cr3,
// the HEIF photo formats (heic, heif, hif), filed with the JPEGs, and the
// other spellings of two it had: tiff and m4v.
func DefaultRules() Rules {
	return Rules{
		ImageFormats: []string{"jpg", "jpeg", "png", "gif", "tif", "tiff", "heic", "heif", "hif"},
		RawFormats:   []string{"arw", "cr2", "cr3", "nef", "dng"},
		VideoFormats: []string{"mp4", "m4v", "avi", "mov"},
		ImageSubdir:  "",
		RawSubdir:    "Capture",
		VideoSubdir:  "Videos",
	}
}

// KindOf classifies name by its extension, case-insensitively. It reports
// false for files the rules do not import.
func (r Rules) KindOf(name string) (Kind, bool) {
	ext := strings.TrimPrefix(filepath.Ext(name), ".")
	if ext == "" {
		return "", false
	}
	if hasFormat(r.ImageFormats, ext) {
		return KindImage, true
	}
	if hasFormat(r.VideoFormats, ext) {
		return KindVideo, true
	}
	if hasFormat(r.RawFormats, ext) {
		return KindRaw, true
	}
	return "", false
}

// Format is a photo or video file format by its extension.
type Format struct {
	Ext  string // lowercase, no dot
	Kind Kind
	Name string // for the owner: "Panasonic RAW"
	Same string // another extension of the same format, when there is one
}

// formats are the photo and video formats an archive may hold besides
// those DefaultRules has had from the start. One that the rules come to
// list needs no change here: Unsupported asks them first. Left out are
// files a camera or an editor makes next to a photo or video (GoPro's .lrv
// and .thm, .psd).
var formats = []Format{
	{Ext: "tiff", Kind: KindImage, Name: "TIFF photo", Same: "tif"},
	{Ext: "jpe", Kind: KindImage, Name: "JPEG photo", Same: "jpg"},
	{Ext: "jfif", Kind: KindImage, Name: "JPEG photo", Same: "jpg"},
	{Ext: "mpo", Kind: KindImage, Name: "3D photo"},
	{Ext: "insp", Kind: KindImage, Name: "Insta360 photo"},
	{Ext: "jp2", Kind: KindImage, Name: "JPEG 2000 photo"},
	{Ext: "jxl", Kind: KindImage, Name: "JPEG XL photo"},
	{Ext: "webp", Kind: KindImage, Name: "WebP photo"},
	{Ext: "avif", Kind: KindImage, Name: "AVIF photo"},
	{Ext: "heics", Kind: KindImage, Name: "HEIF photo sequence"},
	{Ext: "bmp", Kind: KindImage, Name: "Bitmap picture"},

	{Ext: "rw2", Kind: KindRaw, Name: "Panasonic RAW"},
	{Ext: "raw", Kind: KindRaw, Name: "Panasonic or Leica RAW"},
	{Ext: "rwl", Kind: KindRaw, Name: "Leica RAW"},
	{Ext: "orf", Kind: KindRaw, Name: "Olympus or OM System RAW"},
	{Ext: "ori", Kind: KindRaw, Name: "Olympus RAW"},
	{Ext: "raf", Kind: KindRaw, Name: "Fujifilm RAW"},
	{Ext: "pef", Kind: KindRaw, Name: "Pentax RAW"},
	{Ext: "srw", Kind: KindRaw, Name: "Samsung RAW"},
	{Ext: "sr2", Kind: KindRaw, Name: "Sony RAW"},
	{Ext: "srf", Kind: KindRaw, Name: "Sony RAW"},
	{Ext: "nrw", Kind: KindRaw, Name: "Nikon RAW"},
	{Ext: "crw", Kind: KindRaw, Name: "Canon RAW"},
	{Ext: "gpr", Kind: KindRaw, Name: "GoPro RAW"},
	{Ext: "x3f", Kind: KindRaw, Name: "Sigma RAW"},
	{Ext: "3fr", Kind: KindRaw, Name: "Hasselblad RAW"},
	{Ext: "fff", Kind: KindRaw, Name: "Hasselblad RAW"},
	{Ext: "iiq", Kind: KindRaw, Name: "Phase One RAW"},
	{Ext: "eip", Kind: KindRaw, Name: "Capture One packed RAW"},
	{Ext: "mos", Kind: KindRaw, Name: "Leaf RAW"},
	{Ext: "mrw", Kind: KindRaw, Name: "Minolta RAW"},
	{Ext: "erf", Kind: KindRaw, Name: "Epson RAW"},
	{Ext: "dcr", Kind: KindRaw, Name: "Kodak RAW"},
	{Ext: "kdc", Kind: KindRaw, Name: "Kodak RAW"},
	{Ext: "mef", Kind: KindRaw, Name: "Mamiya RAW"},

	{Ext: "m4v", Kind: KindVideo, Name: "MPEG-4 video"},
	{Ext: "qt", Kind: KindVideo, Name: "QuickTime video", Same: "mov"},
	{Ext: "3gp", Kind: KindVideo, Name: "Phone video"},
	{Ext: "3g2", Kind: KindVideo, Name: "Phone video"},
	{Ext: "mts", Kind: KindVideo, Name: "AVCHD video"},
	{Ext: "m2ts", Kind: KindVideo, Name: "AVCHD video"},
	{Ext: "ts", Kind: KindVideo, Name: "MPEG video"},
	{Ext: "mpg", Kind: KindVideo, Name: "MPEG video"},
	{Ext: "mpeg", Kind: KindVideo, Name: "MPEG video"},
	{Ext: "m2v", Kind: KindVideo, Name: "MPEG video"},
	{Ext: "mod", Kind: KindVideo, Name: "Camcorder video"},
	{Ext: "tod", Kind: KindVideo, Name: "Camcorder video"},
	{Ext: "vob", Kind: KindVideo, Name: "DVD video"},
	{Ext: "dv", Kind: KindVideo, Name: "DV camcorder video"},
	{Ext: "mxf", Kind: KindVideo, Name: "MXF camera video"},
	{Ext: "wmv", Kind: KindVideo, Name: "Windows Media video"},
	{Ext: "asf", Kind: KindVideo, Name: "Windows Media video"},
	{Ext: "mkv", Kind: KindVideo, Name: "Matroska video"},
	{Ext: "webm", Kind: KindVideo, Name: "WebM video"},
	{Ext: "flv", Kind: KindVideo, Name: "Flash video"},
	{Ext: "ogv", Kind: KindVideo, Name: "Ogg video"},
	{Ext: "360", Kind: KindVideo, Name: "GoPro 360° video"},
	{Ext: "insv", Kind: KindVideo, Name: "Insta360 video"},
	{Ext: "braw", Kind: KindVideo, Name: "Blackmagic RAW video"},
	{Ext: "r3d", Kind: KindVideo, Name: "RED RAW video"},
}

// Unsupported reports the format of a photo or video named name that the
// rules don't import; false for one they do, and for any other file.
func (r Rules) Unsupported(name string) (Format, bool) {
	if _, ok := r.KindOf(name); ok {
		return Format{}, false
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	for _, f := range formats {
		if f.Ext == ext {
			return f, true
		}
	}
	return Format{}, false
}

func hasFormat(list []string, ext string) bool {
	for _, f := range list {
		if strings.EqualFold(f, ext) {
			return true
		}
	}
	return false
}

// TypeSubdir returns the session subfolder for kind, "" for the folder
// itself or for an unknown kind.
func TypeSubdir(kind Kind, r Rules) string {
	switch kind {
	case KindImage:
		return r.ImageSubdir
	case KindRaw:
		return r.RawSubdir
	case KindVideo:
		return r.VideoSubdir
	}
	return ""
}
