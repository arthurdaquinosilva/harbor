package docker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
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

	c := Candidates(Choice{Flag: "unix:///x.sock"})
	if len(c) != 1 || c[0].Socket != "/x.sock" || c[0].Origin != "--host" {
		t.Errorf("explicit host: %+v", c)
	}
	c = Candidates(Choice{})
	if c[0].Socket != "/c/docker.sock" || c[0].Origin != "docker context colima" || c[1].Socket != "/var/run/docker.sock" {
		t.Errorf("candidates = %+v", c[:2])
	}
	t.Setenv("DOCKER_HOST", "tcp://1.2.3.4:2375")
	if c2 := Candidates(Choice{}); len(c2) != 1 || c2[0].Socket != "tcp://1.2.3.4:2375" {
		t.Errorf("a tcp DOCKER_HOST should stand alone, for harbor to say it cannot use it: %+v", c2)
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
	for _, cand := range Candidates(Choice{}) {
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
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict {
			// It stopped since the list: a crash loop (hog) does that
			// several times a second on Podman, which restarts at once.
			t.Logf("%-10s stopped since the list: %v", ct.Name(), err)
			continue
		}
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
	ex, err := c.Exec(ctx, shellContainer(cs), []string{"sh", "-c", "echo hi-from-exec; exit 7"}, 24, 80)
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

// shellContainer picks a running container to exec into: web (make
// fixtures) if there is one, otherwise any running container but noshell,
// whose image has no shell.
func shellContainer(cs []Container) string {
	id := ""
	for _, c := range cs {
		switch {
		case c.State != "running" || c.Name() == "noshell":
		case c.Name() == "web":
			return c.ID
		case id == "":
			id = c.ID
		}
	}
	return id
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

// An event stream the engine closes reports ErrStreamEnded, so the caller
// knows to reconnect; one the caller cancels reports nothing.
func TestEventsReportAnEndedStream(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("Api-Version", "1.54")
			w.Write([]byte("OK"))
		case r.URL.Query().Get("since") == "1":
			w.Write([]byte(`{"Type":"container","Action":"start","timeNano":1000000000}` + "\n"))
		default: // stays open until the test ends
			w.(http.Flusher).Flush()
			select {
			case <-block:
			case <-r.Context().Done():
			}
		}
	}))
	c, err := Dial(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	ch, errc := c.Events(context.Background(), time.Unix(1, 0))
	var n int
	for range ch {
		n++
	}
	if err := <-errc; n != 1 || !errors.Is(err, ErrStreamEnded) {
		t.Errorf("closed by the engine: %d events, err %v", n, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	ch, errc = c.Events(ctx, time.Unix(2, 0))
	cancel()
	for range ch {
	}
	select {
	case err := <-errc:
		t.Errorf("cancelled by the caller, yet: %v", err)
	default:
	}
}
