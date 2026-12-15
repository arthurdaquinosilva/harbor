package main

import (
	"bytes"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/config"
	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

func TestParseArgs(t *testing.T) {
	for _, tc := range []struct {
		args []string
		ok   bool
		want func(options) bool
		err  string // on stderr
	}{
		{nil, true, func(c options) bool { return c.interval == 2*time.Second && !c.demo && c.engine.Flag == "" }, ""},
		{[]string{"--demo", "--interval", "500ms", "--theme", "light"}, true,
			func(c options) bool { return c.demo && c.interval == 500*time.Millisecond && c.theme == "light" }, ""},
		{[]string{"--host", "unix:///tmp/d.sock"}, true, func(c options) bool { return c.engine.Flag == "unix:///tmp/d.sock" }, ""},
		{[]string{"doctor", "--host", "/tmp/d.sock"}, true, func(c options) bool { return c.doctor && c.engine.Flag == "/tmp/d.sock" }, ""},
		{[]string{"--interval", "100ms"}, false, nil, "at least 250ms"},
		{[]string{"--nope"}, false, nil, "flag provided but not defined"},
		{[]string{"stats"}, false, nil, `unexpected argument "stats"`},
		{[]string{"doctor", "--demo"}, false, nil, "flag provided but not defined"},
		{[]string{"--record", "/tmp/r.harbor"}, true, func(c options) bool { return c.record == "/tmp/r.harbor" && !c.headless }, ""},
		{[]string{"--demo", "--record", "/tmp/r.harbor"}, false, nil, "not --demo"},
		{[]string{"record", "--interval", "1s", "--duration", "10m", "r.harbor"}, true, func(c options) bool {
			return c.headless && c.record == "r.harbor" && c.interval == time.Second && c.duration == 10*time.Minute
		}, ""},
		{[]string{"record"}, false, nil, "harbor record needs one FILE"},
		{[]string{"record", "--interval", "10ms", "r.harbor"}, false, nil, "at least 250ms"},
		{[]string{"replay", "--speed", "4", "r.harbor"}, true, func(c options) bool { return c.replay == "r.harbor" && c.speed == 4 }, ""},
		{[]string{"replay", "--speed", "0", "r.harbor"}, false, nil, "--speed must be above 0"},
		{[]string{"replay", "a", "b"}, false, nil, "harbor replay needs one FILE"},
	} {
		var stderr bytes.Buffer
		c, err := parseArgs(tc.args, &stderr)
		switch {
		case tc.ok && (err != nil || !tc.want(c)):
			t.Errorf("%v: %+v, %v (%s)", tc.args, c, err, stderr.String())
		case !tc.ok && (err == nil || !strings.Contains(stderr.String(), tc.err)):
			t.Errorf("%v: err %v, stderr %q; want %q", tc.args, err, stderr.String(), tc.err)
		}
	}
}

func TestRunExitStatus(t *testing.T) {
	isolate(t)
	for _, tc := range []struct {
		args   []string
		status int
		out    string
	}{
		{[]string{"--version"}, 0, "harbor dev"},
		{[]string{"--help"}, 0, "usage:"},
		{[]string{"--interval", "1ms"}, 2, "at least 250ms"},
		{[]string{"--theme", "neon"}, 2, `unknown theme "neon"`},
		{[]string{"--debug", "/nonexistent/dir/log"}, 2, "no such file"},
		{[]string{"replay", "/nonexistent.harbor"}, 1, "no such file"},
		{[]string{"record", "--help"}, 0, "usage: harbor record"},
	} {
		var stdout, stderr bytes.Buffer
		if got := run(tc.args, &stdout, &stderr); got != tc.status || !strings.Contains(stdout.String()+stderr.String(), tc.out) {
			t.Errorf("%v: status %d, output %q; want %d and %q", tc.args, got, stdout.String()+stderr.String(), tc.status, tc.out)
		}
	}
}

func TestTracer(t *testing.T) {
	var b bytes.Buffer
	tr := tracer(log.New(&b, "", 0))
	tr("GET", "/containers/json", 200, 1234567*time.Nanosecond, nil)
	tr("GET", "/events", 0, 80*time.Microsecond, errors.New("connection refused"))
	want := "GET /containers/json → 200 in 1.235ms\nGET /events → 0 in 80µs: connection refused\n"
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

// fakeEngine serves just enough of the Engine API for doctor, on a Unix
// socket it returns the path of.
func fakeEngine(t *testing.T, statsStatus int) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hb") // short: socket paths are limited to ~104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	reply := map[string]string{
		"/info": `{"Name":"colima","OperatingSystem":"Ubuntu 24.04","KernelVersion":"6.8.0","NCPU":4,"MemTotal":8589934592,
			"CgroupVersion":"2","CgroupDriver":"systemd","Driver":"overlayfs","DockerRootDir":"/var/lib/docker",
			"Containers":3,"ContainersRunning":1,"Images":5,"Warnings":["WARNING: bridge-nf-call-iptables is disabled"]}`,
		"/version":         `{"Version":"29.5.2","Os":"linux","Arch":"arm64","Components":[{"Name":"Engine"}]}`,
		"/containers/json": `[{"Id":"abc123","Names":["/web"],"State":"running"}]`,
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("Api-Version", "1.54")
			w.Write([]byte("OK"))
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/v1.54")
		if strings.HasSuffix(path, "/stats") {
			w.WriteHeader(statsStatus)
			if statsStatus != http.StatusOK {
				w.Write([]byte(`{"message":"did not create a cgroup"}`))
				return
			}
			w.Write([]byte(`{}`))
			return
		}
		if b, ok := reply[path]; ok {
			w.Write([]byte(b))
			return
		}
		http.NotFound(w, r)
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return sock
}

func TestDoctor(t *testing.T) {
	var b bytes.Buffer
	if got := doctor(docker.Choice{Flag: "unix://" + fakeEngine(t, http.StatusOK)}, &b); got != 0 {
		t.Errorf("status %d:\n%s", got, b.String())
	}
	out := b.String()
	for _, want := range []string{
		"✓ answers GET /_ping; speaking API v1.54",
		"Engine     Docker 29.5.2 (linux/arm64), API v1.54",
		"Machine    colima: Ubuntu 24.04, kernel 6.8.0",
		"4 CPUs, 8.00 GiB of memory",
		"cgroups    v2, driver systemd\n",
		"Contents   3 containers (1 running), 5 images",
		"Warning    WARNING: bridge-nf-call-iptables is disabled",
		"Stats      ✓ GET /containers/web/stats answered",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	b.Reset()
	doctor(docker.Choice{Flag: "unix://" + fakeEngine(t, http.StatusConflict)}, &b)
	if !strings.Contains(b.String(), "Stats      ✗ web: did not create a cgroup (HTTP 409)") {
		t.Errorf("a failing stats request is not reported:\n%s", b.String())
	}
}

func TestDoctorWithoutEngine(t *testing.T) {
	dir := t.TempDir()
	notSock := filepath.Join(dir, "file")
	os.WriteFile(notSock, nil, 0o600)
	for _, tc := range []struct{ host, want string }{
		{"unix://" + filepath.Join(dir, "missing.sock"), "✗ no such socket"},
		{"unix://" + notSock, "✗ exists but is not a socket"},
	} {
		var b bytes.Buffer
		if got := doctor(docker.Choice{Flag: tc.host}, &b); got != 1 || !strings.Contains(b.String(), tc.want) || !strings.Contains(b.String(), "No engine answered") {
			t.Errorf("%s: status %d:\n%s", tc.host, got, b.String())
		}
	}

	// A socket nobody listens on any more: the engine is stopped.
	sdir, _ := os.MkdirTemp("/tmp", "hb")
	defer os.RemoveAll(sdir)
	sock := filepath.Join(sdir, "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	var b bytes.Buffer
	if got := doctor(docker.Choice{Flag: "unix://" + sock}, &b); got != 1 || !strings.Contains(b.String(), "nothing answers") || !strings.Contains(b.String(), "colima start") {
		t.Errorf("stale socket: status %d:\n%s", got, b.String())
	}
}

// Every flag in harbor's, harbor record's and harbor replay's --help is in
// the man page.
func TestManPageDocumentsEveryFlag(t *testing.T) {
	man, err := os.ReadFile("../../docs/harbor.1")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--help"}, {"record", "--help"}, {"replay", "--help"}, {"doctor", "--help"}, {"why", "--help"}, {"config", "--help"}} {
		var stdout, stderr bytes.Buffer
		run(args, &stdout, &stderr)
		for _, line := range strings.Split(stderr.String(), "\n") {
			f := strings.Fields(line)
			if len(f) == 0 || !strings.HasPrefix(f[0], "-") {
				continue
			}
			name := strings.TrimLeft(f[0], "-")
			if !strings.Contains(string(man), `\-\-`+strings.ReplaceAll(name, "-", `\-`)) {
				t.Errorf("%v: --%s is not in docs/harbor.1", args, name)
			}
			for sh, script := range map[string]string{"bash": bashCompletion, "zsh": zshCompletion, "fish": fishCompletion} {
				want := "--" + name
				if sh == "fish" {
					want = "-l " + name
				}
				if !strings.Contains(script, want) {
					t.Errorf("%v: --%s is not in the %s completion", args, name, sh)
				}
			}
		}
	}
}

// isolate keeps a test away from the user's own settings and session.
func isolate(t *testing.T) (cfg, state string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("NO_COLOR", "")
	return config.Path(), config.StatePath()
}

func TestSettingsAndSession(t *testing.T) {
	cfg, state := isolate(t)
	os.MkdirAll(filepath.Dir(cfg), 0o700)
	os.WriteFile(cfg, []byte("host = \"ssh://far\"\ninterval = \"5s\"\ntheme = \"light\"\nsort = \"cpu\"\nrewind = \"0\"\n"), 0o600)
	config.SaveState(state, config.State{Tab: "events", Sort: "memory", Ungrouped: true})
	for _, tc := range []struct {
		args string
		want func(c options, s config.State) bool
	}{
		{"", func(c options, s config.State) bool {
			return c.engine.Config == "ssh://far" && c.interval == 5*time.Second && c.theme == "light" && c.rewind == 0 &&
				s == config.State{Tab: "events", Sort: "cpu", Ungrouped: true}
		}},
		{"--interval 1s --theme mono --tab images --rewind 1m", func(c options, s config.State) bool {
			return c.interval == time.Second && c.theme == "mono" && c.rewind == time.Minute && s.Tab == "images"
		}},
		{"--no-state", func(c options, s config.State) bool { return s == config.State{Sort: "cpu"} }},
		{"--demo", func(c options, s config.State) bool { return !c.remembers() && s.Tab == "" }},
	} {
		c, err := parseArgs(strings.Fields(tc.args), &bytes.Buffer{})
		if err == nil {
			err = c.settle()
		}
		if err != nil || !tc.want(c, c.session()) {
			t.Errorf("%q: %+v, session %+v, %v", tc.args, c, c.session(), err)
		}
	}
}

func TestConfigCommand(t *testing.T) {
	cfg, _ := isolate(t)
	for _, tc := range []struct {
		args   string
		status int
		out    string
	}{
		{"config", 0, "not created yet"},
		{"config --init", 0, "wrote " + cfg},
		{"config --init", 1, "already exists"},
		{"config", 0, "ok"},
		{"doctor --config /nonexistent", 2, "no such file"},
		{"completion", 2, "bash|zsh|fish"},
		{"completion zsh", 0, "containers images volumes"},
	} {
		var b bytes.Buffer
		if got := run(strings.Fields(tc.args), &b, &b); got != tc.status || !strings.Contains(b.String(), tc.out) {
			t.Errorf("%s: status %d, %s", tc.args, got, b.String())
		}
	}
	os.WriteFile(cfg, []byte("colour = 1\n"), 0o600)
	var b bytes.Buffer
	if got := run([]string{"--demo"}, &b, &b); got != 2 || !strings.Contains(b.String(), "unknown setting") {
		t.Errorf("bad settings: %d, %s", got, b.String())
	}
}
