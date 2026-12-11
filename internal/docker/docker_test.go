package docker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeEngine serves handler on a Unix socket and returns its path.
func fakeEngine(t *testing.T, handler http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hb") // short: socket paths are limited to ~104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

func TestDialNegotiatesVersion(t *testing.T) {
	for _, tc := range []struct{ server, want string }{
		{"1.41", "1.41"}, {"1.99", MaxAPIVersion}, {"", MinAPIVersion}, {"1.54", "1.54"},
	} {
		var path string
		sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/_ping" {
				if tc.server != "" {
					w.Header().Set("Api-Version", tc.server)
				}
				w.Write([]byte("OK"))
				return
			}
			path = r.URL.Path
			w.Write([]byte(`{"NCPU":8,"Name":"colima"}`))
		}))
		c, err := Dial(context.Background(), sock)
		if err != nil {
			t.Fatal(err)
		}
		if c.APIVersion() != tc.want {
			t.Errorf("server %q: negotiated %q, want %q", tc.server, c.APIVersion(), tc.want)
		}
		info, err := c.Info(context.Background())
		if err != nil || info.NCPU != 8 || path != "/v"+tc.want+"/info" {
			t.Errorf("info = %+v, %v via %s", info, err, path)
		}
	}
}

func TestAPIErrorCarriesMessage(t *testing.T) {
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			return
		}
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"message":"No such container: nope"}`))
	}))
	c, err := Dial(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.Inspect(context.Background(), "nope")
	if !IsNotFound(err) || !strings.Contains(err.Error(), "No such container") {
		t.Errorf("err = %v", err)
	}
}

func frame(stream byte, s string) []byte {
	b := make([]byte, 8+len(s))
	b[0] = stream
	binary.BigEndian.PutUint32(b[4:], uint32(len(s)))
	copy(b[8:], s)
	return b
}

func TestLogReaderDemultiplexes(t *testing.T) {
	var buf bytes.Buffer
	// Frames split lines anywhere; the two streams interleave.
	buf.Write(frame(1, "2026-12-11T17:42:28.1Z hel"))
	buf.Write(frame(2, "2026-12-11T17:42:28.2Z oops\n"))
	buf.Write(frame(1, "lo\n2026-12-11T17:42:28.3Z world\r\nno newline"))
	r := NewLogReader(io.NopCloser(&buf), false)
	var got []string
	for {
		l, err := r.Next()
		if err != nil {
			break
		}
		got = append(got, string(rune('0'+l.Stream))+" "+l.Text)
	}
	want := []string{"2 oops", "1 hello", "1 world", "1 no newline"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLogReaderTTY(t *testing.T) {
	r := NewLogReader(io.NopCloser(strings.NewReader("2026-12-11T17:42:28Z a\nb\n")), true)
	l, _ := r.Next()
	if l.Text != "a" || l.Time.IsZero() || l.Stream != Stdout {
		t.Errorf("first = %+v", l)
	}
	if l, _ := r.Next(); l.Text != "b" {
		t.Errorf("second = %+v", l)
	}
}

func TestCandidatesFollowDockerContext(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_CONFIG", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	// The meta directory is named by the sha256 of the context's name.
	sum := sha256.Sum256([]byte("colima"))
	dir := filepath.Join(home, ".docker/contexts/meta", hex.EncodeToString(sum[:]))
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(home, ".docker/config.json"), []byte(`{"currentContext":"colima"}`), 0o644)
	os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{"Name":"colima","Endpoints":{"docker":{"Host":"unix:///c/docker.sock"}}}`), 0o644)

	c := Candidates("unix:///x.sock")
	if len(c) != 1 || c[0].Socket != "/x.sock" || c[0].Origin != "--host" {
		t.Errorf("explicit host: %+v", c)
	}
	c = Candidates("")
	if c[0].Socket != "/c/docker.sock" || c[0].Origin != "docker context colima" || c[1].Socket != "/var/run/docker.sock" {
		t.Errorf("candidates = %+v", c[:2])
	}
	t.Setenv("DOCKER_HOST", "tcp://1.2.3.4:2375")
	if c2 := Candidates(""); len(c2) != len(c) {
		t.Errorf("tcp DOCKER_HOST should be skipped: %+v", c2)
	}
}

// TestLive talks to a real engine when HARBOR_LIVE is set.
func TestLive(t *testing.T) {
	if os.Getenv("HARBOR_LIVE") == "" {
		t.Skip("set HARBOR_LIVE=1 to test against the local engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var c *Client
	for _, cand := range Candidates("") {
		if cl, err := Dial(ctx, cand.Socket); err == nil {
			c = cl
			t.Logf("engine at %s (%s), API %s", cand.Socket, cand.Origin, cl.APIVersion())
			break
		}
	}
	if c == nil {
		t.Fatal("no engine found")
	}
	info, err := c.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %s, %d CPUs, %d MiB, cgroup v%s", info.Name, info.OperatingSystem, info.NCPU, info.MemTotal>>20, info.CgroupVersion)
	cs, err := c.Containers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ct := range cs {
		if ct.State != "running" {
			continue
		}
		s, err := c.Stats(ctx, ct.ID)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%-10s cpu %dms mem %d KiB", ct.Name(), s.CPUStats.CPUUsage.TotalUsage/1e6, s.MemoryStats.Usage>>10)
		j, _, err := c.Inspect(ctx, ct.ID)
		if err != nil {
			t.Fatal(err)
		}
		lr, err := c.Logs(ctx, ct.ID, LogOptions{Tail: 3, TTY: j.Config.Tty})
		if err != nil {
			t.Fatal(err)
		}
		for {
			l, err := lr.Next()
			if err != nil {
				break
			}
			t.Logf("   log %d %s", l.Stream, l.Text)
		}
		lr.Close()
	}
	ex, err := c.Exec(ctx, firstRunning(cs), []string{"sh", "-c", "echo hi-from-exec; exit 7"}, 24, 80)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(ex.Conn)
	ex.Conn.Close()
	ei, _ := c.InspectExec(ctx, ex.ID)
	if !strings.Contains(string(out), "hi-from-exec") || ei.ExitCode != 7 {
		t.Errorf("exec output %q, exit %d", out, ei.ExitCode)
	}
}

func firstRunning(cs []Container) string {
	for _, c := range cs {
		if c.State == "running" {
			return c.ID
		}
	}
	return ""
}

func TestImageName(t *testing.T) {
	for _, tc := range []struct {
		im   Image
		want string
	}{
		{Image{RepoTags: []string{"nginx:1.29"}}, "nginx:1.29"},
		{Image{RepoTags: []string{"python@sha256:9aaa474097d094040649f2162a"}}, "python@9aaa474097d0"},
		{Image{RepoTags: []string{"<none>:<none>"}, RepoDigests: []string{"redis@sha256:0123456789abcdef0123"}}, "redis@0123456789ab"},
		{Image{ID: "sha256:6e0f7594ad92ffff"}, "<none> 6e0f7594ad92"},
	} {
		if got := tc.im.Name(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.im, got, tc.want)
		}
	}
}
