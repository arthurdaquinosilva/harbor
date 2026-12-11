package docker

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// readAll reads every line of a logs answer, failing if it takes too long
// or too many lines.
func readAll(t testing.TB, b []byte, tty bool) []LogLine {
	t.Helper()
	r := NewLogReader(io.NopCloser(bytes.NewReader(b)), tty)
	var out []LogLine
	deadline := time.Now().Add(5 * time.Second)
	for {
		l, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		out = append(out, l)
		if time.Now().After(deadline) || len(out) > len(b)+2 {
			t.Fatalf("%d lines from %d bytes", len(out), len(b))
		}
	}
}

// A TTY container's raw output read as multiplexed frames (harbor guessed
// the TTY setting wrong) must not allocate what the "header" claims.
func TestLogReaderMisreadTTY(t *testing.T) {
	text := []byte("hello world, this is plain text from a TTY container\n")
	lines := readAll(t, text, false)
	if len(lines) > 2 {
		t.Errorf("%d lines", len(lines))
	}
}

func TestLogReaderSplitsHugeLines(t *testing.T) {
	huge := strings.Repeat("x", 3*maxLineLen+10)
	for _, tty := range []bool{true, false} {
		var b []byte
		if tty {
			b = []byte(huge + "\nafter\n")
		} else {
			for i := 0; i < len(huge); i += 16 << 10 {
				b = append(b, frame(1, huge[i:min(i+16<<10, len(huge))])...)
			}
			b = append(b, frame(1, "\nafter\n")...)
		}
		lines := readAll(t, b, tty)
		total := 0
		for _, l := range lines[:len(lines)-1] {
			if len(l.Text) > maxLineLen {
				t.Errorf("tty=%v: a line of %d bytes", tty, len(l.Text))
			}
			total += len(l.Text)
		}
		if total != len(huge) || lines[len(lines)-1].Text != "after" {
			t.Errorf("tty=%v: %d of %d bytes, then %q", tty, total, len(huge), lines[len(lines)-1].Text)
		}
	}
}

// FuzzLogReader: any bytes, as frames or raw, give lines without panics,
// unbounded memory or lost text.
func FuzzLogReader(f *testing.F) {
	f.Add(frame(1, "2026-12-11T10:00:00.000000000Z hello\n"), false)
	f.Add(append(frame(2, "partial "), frame(2, "line\n")...), false)
	f.Add([]byte("\x01\x00\x00\x00\xff\xff\xff\xffshort"), false)
	f.Add([]byte("raw tty\r\nline two"), true)
	f.Fuzz(func(t *testing.T, b []byte, tty bool) {
		for _, l := range readAll(t, b, tty) {
			if len(l.Text) > maxLineLen+len("\r") {
				t.Fatalf("a line of %d bytes", len(l.Text))
			}
		}
	})
}

// FuzzImageName: any tags and digests give a name without panicking.
func FuzzImageName(f *testing.F) {
	f.Add("sha256:abc", "nginx:1.29", "nginx@sha256:0123456789abcdef")
	f.Add("", "<none>:<none>", "")
	f.Fuzz(func(t *testing.T, id, tag, digest string) {
		im := Image{ID: id, RepoTags: []string{tag}, RepoDigests: []string{digest}}
		_ = im.Name()
	})
}
