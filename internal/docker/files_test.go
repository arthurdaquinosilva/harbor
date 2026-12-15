package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func tarOf(t testing.TB, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, n := range names {
		h := &tar.Header{Name: n, Mode: 0o644, Typeflag: tar.TypeReg, Size: 4}
		switch {
		case strings.HasSuffix(n, "/"):
			h.Typeflag, h.Size, h.Mode = tar.TypeDir, 0, 0o755
		case strings.Contains(n, "->"):
			h.Name, h.Linkname, _ = strings.Cut(n, "->")
			h.Typeflag, h.Size = tar.TypeSymlink, 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			io.WriteString(w, "data")
		}
	}
	w.Close()
	return b.Bytes()
}

func names(d Dir) string {
	var out []string
	for _, f := range d.Files {
		n := f.Name
		if f.Mode.IsDir() {
			n += "/"
		}
		if f.Link != "" {
			n += "->" + f.Link
		}
		out = append(out, n)
	}
	return strings.Join(out, " ")
}

func TestReadDir(t *testing.T) {
	for what, tc := range map[string]struct {
		in   []string
		want string
	}{
		"a directory, by its name": {[]string{"etc/", "etc/hosts", "etc/ssl/", "etc/ssl/certs/", "etc/ssl/certs/a", "etc/mtab->/proc/mounts"}, "hosts mtab->/proc/mounts ssl/"},
		"the root":                 {[]string{"/", "/etc/", "/etc/hosts", "/pause"}, "etc/ pause"},
		"a name like its parent's": {[]string{"a/", "a/a/", "a/a/a"}, "a/"},
		"out of the directory":     {[]string{"a/", "a/../../../etc/passwd", "a/ok"}, "etc/ ok"},
		"empty":                    {[]string{"a/"}, ""},
	} {
		d, err := readDir(bytes.NewReader(tarOf(t, tc.in...)), 1<<20)
		if err != nil || names(d) != tc.want || d.Partial {
			t.Errorf("%s: %q, partial %v, %v; want %q", what, names(d), d.Partial, err, tc.want)
		}
	}
	if _, err := readDir(bytes.NewReader(tarOf(t, "file")), 1<<20); err == nil {
		t.Error("a file is listed as a directory")
	}
	whole := tarOf(t, "a/", "a/1", "a/2", "a/3") // a header, then a header and a block each
	for _, limit := range []int64{512 * 3, 512*3 + 100, 512 * 4} {
		if d, err := readDir(bytes.NewReader(whole), limit); err != nil || !d.Partial || len(d.Files) == 0 || len(d.Files) == 3 {
			t.Errorf("the first %d bytes: %+v, %v", limit, d, err)
		}
	}
}

func TestReadStdout(t *testing.T) {
	in := append(frame(Stdout, "a\n"), append(frame(Stderr, "ls: oops\n"), frame(Stdout, "b\n")...)...)
	if out, partial, err := readStdout(bytes.NewReader(in), 100); string(out) != "a\nb\n" || partial || err != nil {
		t.Errorf("%q %v %v", out, partial, err)
	}
	if out, partial, _ := readStdout(bytes.NewReader(in), 3); string(out) != "a\n" || !partial {
		t.Errorf("limit: %q %v", out, partial)
	}
	huge := make([]byte, 8)
	huge[0] = Stdout
	binary.BigEndian.PutUint32(huge[4:], 1<<31)
	if out, partial, _ := readStdout(bytes.NewReader(huge), 1000); len(out) != 0 || !partial {
		t.Error("a frame larger than the limit is read")
	}
}

func FuzzReadDir(f *testing.F) {
	f.Add(tarOf(f, "etc/", "etc/hosts", "etc/l->/x"))
	f.Fuzz(func(t *testing.T, b []byte) {
		d, _ := readDir(bytes.NewReader(b), 1<<20)
		for _, e := range d.Files {
			if e.Name == "" || strings.Contains(e.Name, "/") || e.Name == ".." {
				t.Errorf("entry %q", e.Name)
			}
		}
	})
}

// The test containers of make fixtures can be listed and read, with and
// without an ls (noshell), running or not (once). Others are not touched.
func TestLiveFiles(t *testing.T) {
	if os.Getenv("HARBOR_LIVE") == "" {
		t.Skip("set HARBOR_LIVE=1 to test against the local engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var c *Client
	for _, cand := range Candidates(Choice{}) {
		if cl, err := Dial(ctx, cand.Socket); err == nil {
			c = cl
			break
		}
	}
	if c == nil {
		t.Fatal("no engine found")
	}
	cs, err := c.Containers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ct := range cs {
		switch ct.Name() {
		case "web", "noshell", "once", "busy":
		default:
			continue
		}
		d, err := c.ListDir(ctx, ct.ID, "/")
		if err != nil {
			t.Errorf("%s: %v", ct.Name(), err)
			continue
		}
		known := 0
		for _, f := range d.Files {
			if f.Known {
				known++
			}
		}
		t.Logf("%s (%s): / has %d entries, %d known, partial %v", ct.Name(), ct.State, len(d.Files), known, d.Partial)
		if len(d.Files) == 0 || known == 0 {
			t.Errorf("%s: / is empty", ct.Name())
		}
		a, err := c.Archive(ctx, ct.ID, "/etc/hostname")
		if err != nil {
			t.Errorf("%s: %v", ct.Name(), err)
			continue
		}
		r, err := OpenArchived(a)
		if err != nil {
			t.Errorf("%s: %v", ct.Name(), err)
			continue
		}
		if b, err := io.ReadAll(r); err != nil {
			t.Errorf("%s: /etc/hostname: %q, %v", ct.Name(), b, err)
		}
		r.Close()
	}
}
