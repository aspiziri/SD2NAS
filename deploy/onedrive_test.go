package deploy

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const oneDriveScript = "onedrive.sh"

// The rclone stub records its call, prints STUB_RCLONE_OUT, creates
// STUB_RCLONE_FILE in the destination unless it is a dry run, and exits with
// STUB_RCLONE_EXIT.
const rcloneStub = `dry=0
for a in "$@"; do [ "$a" = --dry-run ] && dry=1; done
[ -n "$STUB_RCLONE_OUT" ] && printf '%s\n' "$STUB_RCLONE_OUT" >&2
if [ "$dry" = 0 ] && [ -n "$STUB_RCLONE_FILE" ]; then mkdir -p "$3" && echo x > "$3/$STUB_RCLONE_FILE"; fi
exit "${STUB_RCLONE_EXIT:-0}"
`

// oneDrive is one test's host: a temp folder with the stubs, the landing
// folder and the success stamp (next to the absent sd2nas.cfg).
type oneDrive struct {
	script  string
	dir     string
	stubs   string
	landing string
	state   string
}

func newOneDrive(t *testing.T) *oneDrive {
	t.Helper()
	needTools(t)
	o := &oneDrive{script: oneDriveScript, dir: t.TempDir()}
	o.stubs = filepath.Join(o.dir, "stubs")
	o.landing = filepath.Join(o.dir, "photos", "Management", "OneDrive")
	o.state = filepath.Join(o.dir, "onedrive.last-ok")
	for _, d := range []string{o.stubs, o.landing} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeStubs(t, o.stubs)
	if err := os.WriteFile(filepath.Join(o.stubs, "rclone"), []byte("#!/bin/bash\n"+stubRecord+rcloneStub), 0o755); err != nil {
		t.Fatal(err)
	}
	return o
}

// run runs the script against f and returns the commands it called and its
// output. An empty value in env removes that variable.
func (o *oneDrive) run(t *testing.T, f *fake, env map[string]string, args ...string) ([]call, string) {
	t.Helper()
	script, err := filepath.Abs(o.script)
	if err != nil {
		t.Fatal(err)
	}
	callsFile := filepath.Join(o.dir, "calls")
	if err := os.Remove(callsFile); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	vars := map[string]string{
		"PATH":              o.stubs + string(os.PathListSeparator) + os.Getenv("PATH"),
		"SD2NAS_CONF":       filepath.Join(o.dir, "sd2nas.cfg"),
		"SD2NAS_NOTIFY":     filepath.Join(o.stubs, "notify"),
		"SD2NAS_TEST_CALLS": callsFile,
		"SD2NAS_URL":        f.srv.URL,
		"ONEDRIVE_LANDING":  o.landing,
	}
	for k, v := range env {
		vars[k] = v
	}
	var environ []string
	for k, v := range vars {
		if v != "" {
			environ = append(environ, k+"="+v)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", append([]string{script}, args...)...)
	cmd.Env = environ
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("script failed: %v\n%s", err, out.String())
	}
	raw, err := os.ReadFile(callsFile)
	if os.IsNotExist(err) {
		return nil, out.String()
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls []call
	for _, rec := range strings.Split(string(raw), "\x1e") {
		if rec == "" {
			continue
		}
		parts := strings.Split(rec, "\x1f")
		calls = append(calls, call{name: parts[0], args: parts[1:]})
	}
	return calls, out.String()
}

// writeAged writes a file under root whose modification time is age ago.
func writeAged(t *testing.T, root, rel string, age time.Duration) string {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
	return p
}

// renewed seeds the success stamp 2 days old and returns a check that reports
// whether the run renewed it.
func (o *oneDrive) renewed(t *testing.T) func() bool {
	t.Helper()
	writeAged(t, filepath.Dir(o.state), filepath.Base(o.state), 2*day)
	return func() bool {
		info, err := os.Stat(o.state)
		if err != nil {
			t.Fatal(err)
		}
		return time.Since(info.ModTime()) < time.Hour
	}
}

func exists(t *testing.T, p string) bool {
	t.Helper()
	_, err := os.Stat(p)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// notifies returns the levels and messages of the notify calls.
func notifies(calls []call) [][2]string {
	var out [][2]string
	for _, c := range named(calls, "notify") {
		if len(c.args) == 8 {
			out = append(out, [2]string{c.args[7], c.args[5]})
		}
	}
	return out
}

func wantNotifies(t *testing.T, calls []call, want ...[2]string) {
	t.Helper()
	got := notifies(calls)
	if !slices.Equal(got, want) {
		t.Errorf("notifies =\n  %q\nwant\n  %q", got, want)
	}
	for _, c := range named(calls, "notify") {
		if !slices.Equal(c.args[:4], []string{"-e", "SD2NAS", "-s", "SD2NAS"}) {
			t.Errorf("notify args = %q", c.args)
		}
	}
}

const day = 24 * time.Hour

func TestOneDriveSyntax(t *testing.T) {
	needTools(t)
	if out, err := exec.Command("bash", "-n", oneDriveScript).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
}

func TestOneDriveImports(t *testing.T) {
	o := newOneDrive(t)
	f := newFake(t)
	f.ingest = reply(200, "normal\nOneDrive: 2 new, 3 already known. Card safe to format.\n")
	calls, _ := o.run(t, f, map[string]string{"STUB_RCLONE_FILE": "IMG_0001.JPG"})

	rest := except(calls, "logger")
	if len(rest) != 2 {
		t.Fatalf("calls = %q, want rclone then notify", rest)
	}
	wantCall(t, rest[0], "rclone", []string{"copy", "onedrive:Pictures/Camera Roll", o.landing, "--max-age", "30d", "--log-level", "NOTICE"})
	if !exists(t, filepath.Join(o.landing, "IMG_0001.JPG")) {
		t.Errorf("rclone stub did not run")
	}

	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want only the import", len(reqs))
	}
	in := reqs[0]
	if in.method != "POST" || in.path != "/api/ingest" || in.query != "wait=1&format=text" {
		t.Errorf("ingest request = %s %s?%s", in.method, in.path, in.query)
	}
	if in.header.Get("X-SD2NAS") != "1" || in.header.Get("Content-Type") != "application/json" || in.header.Get("Authorization") != "" {
		t.Errorf("ingest headers = %v", in.header)
	}
	if got, want := decodeIngest(t, in.body), (ingestBody{"/cards/onedrive", "OneDrive", ""}); got != want {
		t.Errorf("ingest body = %+v, want %+v", got, want)
	}
	wantNotifies(t, calls, [2]string{"normal", "OneDrive: 2 new, 3 already known."})
	if !exists(t, o.state) {
		t.Errorf("a successful run left no stamp at %s", o.state)
	}
}

// Without ONEDRIVE_LANDING the script copies into the folder the README maps
// to /cards/onedrive.
func TestOneDriveDefaultLanding(t *testing.T) {
	o := newOneDrive(t)
	f := newFake(t)
	f.ingest = reply(200, "normal\nOneDrive: 0 new, 3 already known. Card safe to format.\n")
	calls, _ := o.run(t, f, map[string]string{"ONEDRIVE_LANDING": ""})
	rc := named(calls, "rclone")
	if len(rc) != 1 {
		t.Fatalf("rclone calls = %q", rc)
	}
	wantCall(t, rc[0], "rclone", []string{"copy", "onedrive:Pictures/Camera Roll", "/mnt/user/photos/Management/OneDrive", "--max-age", "30d", "--log-level", "NOTICE"})
}

func TestOneDriveReplies(t *testing.T) {
	for _, tc := range []struct {
		name  string
		h     http.HandlerFunc
		want  [2]string
		stamp bool
	}{
		{
			"unsupported files",
			reply(200, "warning\nOneDrive: 1 new, 0 already known, 2 files not imported (.heic). Do not format the card.\n"),
			[2]string{"warning", "OneDrive: 1 new, 0 already known, 2 files not imported (.heic)."},
			true,
		},
		{
			"clock warning",
			reply(200, "warning\nOneDrive: 1 new, 0 already known. Card safe to format. Check the camera clock: 1 file has suspicious capture times.\n"),
			[2]string{"warning", "OneDrive: 1 new, 0 already known. Check the camera clock: 1 file has suspicious capture times."},
			true,
		},
		{
			"refused",
			reply(507, "alert\nOneDrive: not imported, staging would drop below the 50.0 GB free-space reserve (1.0 GB free). Card left mounted.\n"),
			[2]string{"alert", "OneDrive: not imported, staging would drop below the 50.0 GB free-space reserve (1.0 GB free)."},
			false,
		},
		{
			"bad path",
			reply(400, "alert\ningest: not a card folder: resolve /cards/onedrive: lstat /cards/onedrive: no such file or directory\n"),
			[2]string{"alert", "OneDrive: ingest: not a card folder: resolve /cards/onedrive: lstat /cards/onedrive: no such file or directory"},
			false,
		},
		{
			"not SD2NAS",
			reply(404, `{"error":"not found"}`),
			[2]string{"alert", "OneDrive: SD2NAS could not import /cards/onedrive (HTTP 404). Check SD2NAS."},
			false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newOneDrive(t)
			f := newFake(t)
			f.ingest = tc.h
			renewed := o.renewed(t)
			calls, _ := o.run(t, f, nil)
			wantNotifies(t, calls, tc.want)
			if got := renewed(); got != tc.stamp {
				t.Errorf("stamp renewed = %v, want %v", got, tc.stamp)
			}
		})
	}
}

func TestOneDriveContainerDown(t *testing.T) {
	o := newOneDrive(t)
	f := newFake(t)
	f.srv.Close()
	calls, _ := o.run(t, f, nil)
	wantNotifies(t, calls, [2]string{"alert", "OneDrive: SD2NAS did not answer, so nothing was imported. Is the container running?"})
}

func TestOneDriveTimeout(t *testing.T) {
	o := newOneDrive(t)
	f := newFake(t)
	f.ingest = func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	calls, _ := o.run(t, f, map[string]string{"SD2NAS_MAX_TIME": "1"})
	wantNotifies(t, calls, [2]string{"alert", "OneDrive: SD2NAS did not finish importing in time. Check SD2NAS."})
}

func TestOneDriveRcloneFails(t *testing.T) {
	const imported = "OneDrive: 0 new, 4 already known. Card safe to format."
	for _, tc := range []struct {
		name, out, want string
	}{
		{
			"other",
			"2026/12/01 03:00:01 ERROR : Attempt 3/3 failed with 1 errors and: directory not found",
			"OneDrive: rclone failed (exit 3), so new photos may not have been downloaded. rclone said: 2026/12/01 03:00:01 ERROR : Attempt 3/3 failed with 1 errors and: directory not found",
		},
		{
			"token expired",
			`2026/12/01 03:00:01 CRITICAL: Failed to create file system for "onedrive:Pictures/Camera Roll": failed to get root: couldn't fetch token: invalid_grant: maybe token expired? - try refreshing with "rclone config reconnect onedrive:"`,
			`OneDrive: rclone failed (exit 3), so new photos may not have been downloaded. The OneDrive sign-in has expired or was revoked: run rclone config reconnect onedrive: in the Unraid terminal. rclone said: 2026/12/01 03:00:01 CRITICAL: Failed to create file system for "onedrive:Pictures/Camera Roll": failed to get root: couldn't fetch token: invalid_grant: maybe token expired? - try refreshing with "rclone config reconnect onedrive:"`,
		},
		{
			"token error before the summary",
			"2026/12/01 03:00:01 ERROR : IMG_0001.JPG: Failed to copy: unauthenticated: InvalidAuthenticationToken: Access token has expired.\n2026/12/01 03:00:02 ERROR : Attempt 3/3 failed with 1 errors",
			"OneDrive: rclone failed (exit 3), so new photos may not have been downloaded. The OneDrive sign-in has expired or was revoked: run rclone config reconnect onedrive: in the Unraid terminal. rclone said: 2026/12/01 03:00:02 ERROR : Attempt 3/3 failed with 1 errors",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newOneDrive(t)
			f := newFake(t)
			f.ingest = reply(200, "normal\n"+imported+"\n")
			renewed := o.renewed(t)
			calls, _ := o.run(t, f, map[string]string{"STUB_RCLONE_EXIT": "3", "STUB_RCLONE_OUT": tc.out})
			// What did land is still imported.
			if len(f.requests()) != 1 {
				t.Errorf("requests = %d, want the import", len(f.requests()))
			}
			wantNotifies(t, calls, [2]string{"alert", tc.want}, [2]string{"normal", "OneDrive: 0 new, 4 already known."})
			if renewed() {
				t.Errorf("a run whose download failed renewed the success stamp")
			}
		})
	}
}

func TestOneDriveRcloneMissing(t *testing.T) {
	o := newOneDrive(t)
	f := newFake(t)
	f.ingest = reply(200, "normal\nOneDrive: 0 new, 0 already known. Card safe to format.\n")
	if err := os.Remove(filepath.Join(o.stubs, "rclone")); err != nil {
		t.Fatal(err)
	}
	// The script adds these folders to PATH.
	if _, err := exec.LookPath("rclone"); err == nil {
		t.Skip("rclone is installed")
	}
	for _, d := range []string{"/usr/local/sbin", "/usr/sbin", "/sbin", "/usr/bin", "/bin"} {
		if _, err := os.Stat(filepath.Join(d, "rclone")); err == nil {
			t.Skip("rclone is installed")
		}
	}
	calls, _ := o.run(t, f, nil)
	got := notifies(calls)
	if len(got) != 2 || got[0][0] != "alert" || !strings.HasPrefix(got[0][1], "OneDrive: rclone failed (exit 127)") || !strings.Contains(got[0][1], "not found") {
		t.Errorf("notifies = %q, want an alert that rclone was not found, then the import", got)
	}
}

func TestOneDriveDryRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
	}{
		{"flag", nil, []string{"--dry-run"}},
		{"env", map[string]string{"ONEDRIVE_DRY_RUN": "1"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newOneDrive(t)
			f := newFake(t)
			oldFile := writeAged(t, o.landing, "2026/01/IMG_0001.JPG", 100*day)
			newFile := writeAged(t, o.landing, "2026/11/IMG_0002.JPG", day)
			env := map[string]string{"STUB_RCLONE_FILE": "IMG_0003.JPG"}
			for k, v := range tc.env {
				env[k] = v
			}
			calls, out := o.run(t, f, env, tc.args...)

			rc := named(calls, "rclone")
			if len(rc) != 1 || !slices.Contains(rc[0].args, "--dry-run") {
				t.Errorf("rclone calls = %q, want one with --dry-run", rc)
			}
			if len(f.requests()) != 0 {
				t.Errorf("requests = %+v, want none", f.requests())
			}
			if n := named(calls, "notify"); len(n) != 0 {
				t.Errorf("notify called: %q", n)
			}
			for _, p := range []string{oldFile, newFile} {
				if !exists(t, p) {
					t.Errorf("%s was removed", p)
				}
			}
			if exists(t, filepath.Join(o.landing, "IMG_0003.JPG")) {
				t.Errorf("a dry run downloaded a file")
			}
			if exists(t, o.state) {
				t.Errorf("a dry run wrote the stamp")
			}
			if want := "dry run, would import /cards/onedrive as OneDrive (files in " + o.landing + " now: 2;"; !strings.Contains(out, want) {
				t.Errorf("output does not contain %q:\n%s", want, out)
			}
		})
	}
}

// The trim step is in the script but commented out: a normal run deletes nothing.
func TestOneDriveTrimOff(t *testing.T) {
	o := newOneDrive(t)
	f := newFake(t)
	f.ingest = reply(200, "normal\nOneDrive: 0 new, 2 already known. Card safe to format.\n")
	old := writeAged(t, o.landing, "2025/IMG_0001.JPG", 400*day)
	recent := writeAged(t, o.landing, "IMG_0002.JPG", day)
	o.run(t, f, map[string]string{"ONEDRIVE_TRIM_DAYS": "1"})
	for _, p := range []string{old, recent} {
		if !exists(t, p) {
			t.Errorf("%s was deleted with trimming off", p)
		}
	}
	raw, err := os.ReadFile(oneDriveScript)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), trimCall) {
		t.Errorf("the commented-out trim_landing call is missing")
	}
}

// trimCall is the commented-out trim step, gated on a fully successful run.
const trimCall = "\n# [ \"$ok\" = 1 ] && trim_landing "

// trimEnabled is a copy of the script with the trim call uncommented, as the
// owner would turn it on.
func trimEnabled(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(oneDriveScript)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(raw), trimCall, "\n"+strings.TrimPrefix(trimCall, "\n# "), 1)
	if s == string(raw) {
		t.Fatal("no commented-out trim_landing call to enable")
	}
	p := filepath.Join(t.TempDir(), oneDriveScript)
	if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOneDriveTrimEnabled(t *testing.T) {
	setup := func(t *testing.T) (o *oneDrive, old, kept []string) {
		o = newOneDrive(t)
		o.script = trimEnabled(t)
		old = []string{
			writeAged(t, o.landing, "IMG_0001.JPG", 40*day),
			writeAged(t, o.landing, "2025/10/IMG_0002.MOV", 400*day),
		}
		kept = []string{
			writeAged(t, o.landing, "IMG_0003.JPG", 30*day),
			writeAged(t, o.landing, "2026/11/IMG_0004.JPG", day),
			// Next to the landing folder, not in it.
			writeAged(t, filepath.Dir(o.landing), "SD2NAS/catalog-2025-01-01.db", 400*day),
			writeAged(t, filepath.Dir(o.landing), "OneDrive-old/IMG_0005.JPG", 400*day),
		}
		return o, old, kept
	}
	t.Run("run", func(t *testing.T) {
		o, old, kept := setup(t)
		f := newFake(t)
		f.ingest = reply(200, "normal\nOneDrive: 0 new, 4 already known. Card safe to format.\n")
		o.run(t, f, nil)
		for _, p := range old {
			if exists(t, p) {
				t.Errorf("%s is past the trim age but was kept", p)
			}
		}
		for _, p := range kept {
			if !exists(t, p) {
				t.Errorf("%s was deleted", p)
			}
		}
		if !exists(t, o.landing) || !exists(t, filepath.Join(o.landing, "2025", "10")) {
			t.Errorf("trimming removed folders")
		}
	})
	t.Run("dry run", func(t *testing.T) {
		o, old, kept := setup(t)
		f := newFake(t)
		_, out := o.run(t, f, nil, "--dry-run")
		for _, p := range append(old, kept...) {
			if !exists(t, p) {
				t.Errorf("a dry run deleted %s", p)
			}
		}
		for _, p := range old {
			if !strings.Contains(out, "dry run, would trim "+p) {
				t.Errorf("output does not list %s:\n%s", p, out)
			}
		}
		for _, p := range kept {
			if strings.Contains(out, p) {
				t.Errorf("output lists %s, which is not past the trim age or not in the landing folder:\n%s", p, out)
			}
		}
	})
	t.Run("bad days", func(t *testing.T) {
		o, old, _ := setup(t)
		f := newFake(t)
		f.ingest = reply(200, "normal\nOneDrive: 0 new, 4 already known. Card safe to format.\n")
		o.run(t, f, map[string]string{"ONEDRIVE_TRIM_DAYS": "35d"})
		for _, p := range old {
			if !exists(t, p) {
				t.Errorf("trimmed %s with a malformed ONEDRIVE_TRIM_DAYS", p)
			}
		}
	})
	// Old photos are past --max-age, so rclone never downloads them again:
	// a run that didn't fully succeed must keep them for the next import.
	for _, tc := range []struct {
		name string
		h    http.HandlerFunc
		env  map[string]string
		down bool
	}{
		{name: "SD2NAS down", down: true},
		{name: "import refused", h: reply(507, "alert\nOneDrive: not imported, staging would drop below the 50.0 GB free-space reserve (1.0 GB free). Card left mounted.\n")},
		{name: "rclone failed", h: reply(200, "normal\nOneDrive: 0 new, 4 already known. Card safe to format.\n"), env: map[string]string{"STUB_RCLONE_EXIT": "1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, old, kept := setup(t)
			f := newFake(t)
			f.ingest = tc.h
			if tc.down {
				f.srv.Close()
			}
			o.run(t, f, tc.env)
			for _, p := range append(old, kept...) {
				if !exists(t, p) {
					t.Errorf("a run that did not fully succeed trimmed %s", p)
				}
			}
		})
	}
}

func TestOneDriveStale(t *testing.T) {
	const down = "OneDrive: SD2NAS did not answer, so nothing was imported. Is the container running?"
	stamp := func(t *testing.T, o *oneDrive, age time.Duration) {
		t.Helper()
		writeAged(t, filepath.Dir(o.state), filepath.Base(o.state), age)
	}
	t.Run("failing for 10 days", func(t *testing.T) {
		o := newOneDrive(t)
		stamp(t, o, 10*day+time.Hour)
		f := newFake(t)
		f.srv.Close()
		calls, _ := o.run(t, f, nil)
		wantNotifies(t, calls,
			[2]string{"alert", down},
			[2]string{"alert", "OneDrive: no import has fully succeeded for 10 days. Photos older than 30d are not downloaded, so fix this before they fall out of the window."})
	})
	t.Run("failing for 3 days", func(t *testing.T) {
		o := newOneDrive(t)
		stamp(t, o, 3*day)
		f := newFake(t)
		f.srv.Close()
		calls, _ := o.run(t, f, nil)
		wantNotifies(t, calls, [2]string{"alert", down})
	})
	t.Run("no stamp yet", func(t *testing.T) {
		o := newOneDrive(t)
		f := newFake(t)
		f.srv.Close()
		calls, _ := o.run(t, f, nil)
		wantNotifies(t, calls, [2]string{"alert", down})
		if !exists(t, o.state) {
			t.Errorf("the first failed run did not start the clock")
		}
	})
	t.Run("success renews", func(t *testing.T) {
		o := newOneDrive(t)
		renewed := o.renewed(t)
		f := newFake(t)
		f.ingest = reply(200, "normal\nOneDrive: 1 new, 0 already known. Card safe to format.\n")
		calls, _ := o.run(t, f, nil)
		wantNotifies(t, calls, [2]string{"normal", "OneDrive: 1 new, 0 already known."})
		if !renewed() {
			t.Errorf("a successful run did not renew the stamp")
		}
	})
}

func TestOneDriveConfigFile(t *testing.T) {
	o := newOneDrive(t)
	f := newFake(t)
	f.ingest = reply(200, "normal\nPhone: 1 new, 0 already known. Card safe to format.\n")
	other := filepath.Join(o.dir, "landing two")
	cfg := "SD2NAS_URL=" + f.srv.URL + "\r\nSD2NAS_TOKEN='secret'\r\n" +
		"ONEDRIVE_REMOTE='od:Camera Roll'\r\nONEDRIVE_LANDING='" + other + "'\r\nONEDRIVE_MAX_AGE=14d\r\n" +
		"ONEDRIVE_CARD=/cards/phone\r\nONEDRIVE_LABEL=Phone\r\n"
	if err := os.WriteFile(filepath.Join(o.dir, "sd2nas.cfg"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	calls, _ := o.run(t, f, map[string]string{"SD2NAS_URL": "", "ONEDRIVE_LANDING": ""})
	if slices.ContainsFunc(named(calls, "logger"), func(c call) bool { return c.has("has an error") }) {
		t.Errorf("a valid cfg was logged as having an error: %q", calls)
	}
	rc := named(calls, "rclone")
	if len(rc) != 1 {
		t.Fatalf("rclone calls = %q", rc)
	}
	wantCall(t, rc[0], "rclone", []string{"copy", "od:Camera Roll", other, "--max-age", "14d", "--log-level", "NOTICE"})
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	if got := reqs[0].header.Get("Authorization"); got != "Bearer secret" {
		t.Errorf("Authorization = %q, want Bearer secret", got)
	}
	if got, want := decodeIngest(t, reqs[0].body), (ingestBody{"/cards/phone", "Phone", ""}); got != want {
		t.Errorf("ingest body = %+v, want %+v", got, want)
	}
	wantNotifies(t, calls, [2]string{"normal", "Phone: 1 new, 0 already known."})
}
