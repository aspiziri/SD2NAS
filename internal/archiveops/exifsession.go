package archiveops

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// exifSession is one "exiftool -stay_open True -@ -" process that an apply
// runs all its exiftool commands through (MYPR-588): starting exiftool
// costs a large part of a second on a NAS, and an apply reads and writes
// two or three times per file. One command runs at a time (Apply holds
// the engine's lock). Any doubt about the stream (a timeout, a broken
// pipe, an unexpected end) kills the process; the next command starts a
// new one.
type exifSession struct {
	cmd    string
	proc   *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr *bufio.Reader
	seq    int
	starts int // processes started, for tests and the log
}

// maxExifOutput bounds what one command may print (a read of every tag of
// two files, maker notes included).
const maxExifOutput = 64 << 20

// errExifStopped: exiftool's output ended before the command's marker.
var errExifStopped = errors.New("exiftool stopped before answering")

// run sends one command (args, none with a line break) and returns its
// stdout and trimmed stderr. A command exiftool itself reports as failed
// still returns its stderr with a nil error: judging it is the caller's
// job.
func (s *exifSession) run(ctx context.Context, args []string) ([]byte, string, error) {
	for _, a := range args {
		if strings.ContainsAny(a, "\r\n") {
			return nil, "", fmt.Errorf("exiftool can't be given %q: it has a line break", a)
		}
	}
	if s.proc == nil {
		if err := s.start(); err != nil {
			return nil, "", err
		}
	}
	s.seq++
	marker := fmt.Sprintf("{ready%d}", s.seq)
	var req strings.Builder
	for _, a := range args {
		req.WriteString(a)
		req.WriteByte('\n')
	}
	fmt.Fprintf(&req, "-echo4\n%s\n-execute%d\n", marker, s.seq)
	if _, err := io.WriteString(s.stdin, req.String()); err != nil {
		s.kill()
		return nil, "", fmt.Errorf("exiftool: send a command: %w", err)
	}
	type reply struct {
		stderr bool
		data   []byte
		err    error
	}
	replies := make(chan reply, 2) // buffered: a reader never blocks after a kill
	out, errOut := s.stdout, s.stderr
	go func() { d, err := readUntil(out, marker); replies <- reply{data: d, err: err} }()
	go func() { d, err := readUntil(errOut, marker); replies <- reply{stderr: true, data: d, err: err} }()
	var stdout, stderr []byte
	for pending := 2; pending > 0; pending-- {
		select {
		case r := <-replies:
			if r.err != nil {
				s.kill()
				if msg := strings.TrimSpace(string(stderr)); msg != "" {
					return nil, "", fmt.Errorf("exiftool: %w: %s", r.err, msg)
				}
				return nil, "", fmt.Errorf("exiftool: %w", r.err)
			}
			if r.stderr {
				stderr = r.data
			} else {
				stdout = r.data
			}
		case <-ctx.Done():
			s.kill()
			return nil, "", fmt.Errorf("exiftool didn't answer in time: %w", ctx.Err())
		}
	}
	return stdout, strings.TrimSpace(string(stderr)), nil
}

// readUntil reads r up to a line that is marker and returns what came
// before it.
func readUntil(r *bufio.Reader, marker string) ([]byte, error) {
	var buf bytes.Buffer
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Equal(bytes.TrimRight(line, "\r\n"), []byte(marker)) {
			return buf.Bytes(), nil
		}
		buf.Write(line)
		if buf.Len() > maxExifOutput {
			return nil, errors.New("exiftool printed too much")
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, errExifStopped
			}
			return nil, err
		}
	}
}

func (s *exifSession) start() error {
	cmd := exec.Command(s.cmd, "-stay_open", "True", "-@", "-")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("exiftool: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("exiftool: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("exiftool: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("exiftool: %w", err)
	}
	s.proc, s.stdin = cmd, stdin
	s.stdout, s.stderr = bufio.NewReaderSize(stdout, 64<<10), bufio.NewReader(stderr)
	s.starts++
	return nil
}

// kill stops the process at once; the next command starts a new one.
func (s *exifSession) kill() {
	if s.proc == nil {
		return
	}
	p := s.proc
	s.proc = nil
	_ = p.Process.Kill()
	go func() { _ = p.Wait() }() // reap; the readers see the pipes close
}

// close asks exiftool to finish, and kills it if it doesn't within a few seconds.
func (s *exifSession) close() {
	if s.proc == nil {
		return
	}
	p, stdin := s.proc, s.stdin
	s.proc = nil
	_, _ = io.WriteString(stdin, "-stay_open\nFalse\n")
	_ = stdin.Close()
	done := make(chan struct{})
	go func() {
		// Drain what is left so exiftool can't block on a full pipe while exiting.
		_, _ = io.Copy(io.Discard, s.stdout)
		_, _ = io.Copy(io.Discard, s.stderr)
		_ = p.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = p.Process.Kill()
		<-done
	}
}
