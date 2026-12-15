package docker

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain lets this test binary stand in for ssh: run under that name, it
// forwards a socket as ssh -L does, or fails as told.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "ssh" {
		os.Exit(fakeSSH())
	}
	os.Exit(m.Run())
}

func fakeSSH() int {
	if e := os.Getenv("FAKE_SSH_ERROR"); e != "" {
		fmt.Fprintln(os.Stderr, e)
		return 255
	}
	os.WriteFile(os.Getenv("FAKE_SSH_LOG"), []byte(strings.Join(os.Args[1:], " ")), 0o600)
	for i, a := range os.Args {
		if a != "-L" {
			continue
		}
		local, _, _ := strings.Cut(os.Args[i+1], ":")
		ln, err := net.Listen("unix", local)
		if err != nil {
			return 1
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				return 1
			}
			r, err := net.Dial("unix", os.Getenv("FAKE_SSH_ENGINE"))
			if err != nil {
				fmt.Fprintln(os.Stderr, "channel 2: open failed: connect failed: open failed")
				c.Close()
				continue
			}
			go func() { io.Copy(r, c); r.Close() }()
			go func() { io.Copy(c, r); c.Close() }()
		}
	}
	return 2
}

func installFakeSSH(t *testing.T, engine string) (log string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(self, filepath.Join(dir, "ssh")); err != nil {
		t.Fatal(err)
	}
	log = filepath.Join(dir, "log")
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_SSH_ENGINE", engine)
	t.Setenv("FAKE_SSH_LOG", log)
	t.Setenv("FAKE_SSH_ERROR", "")
	return log
}

func TestRemoteEngine(t *testing.T) {
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "[]") }))
	log := installFakeSSH(t, sock)
	ctx := context.Background()
	c, err := Dial(ctx, "ssh://me@far:2222/run/docker.sock")
	if err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(log)
	for _, w := range []string{"BatchMode=yes", ":/run/docker.sock", "-p 2222 -- me@far"} {
		if !strings.Contains(string(args), w) {
			t.Errorf("ssh %s lacks %q", args, w)
		}
	}
	dir := c.tunnel.dir
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the socket's directory: %v, %v", fi, err)
	}

	// ssh dies: the next request after the wait starts it again.
	first := c.tunnel.proc
	first.stop()
	if _, err := c.Containers(ctx); err == nil || !strings.Contains(err.Error(), "trying again") {
		t.Errorf("right after it ended: %v", err)
	}
	c.tunnel.next = time.Time{}
	if _, err := c.Containers(ctx); err != nil {
		t.Errorf("not reconnected: %v", err)
	}
	second := c.tunnel.proc
	c.Close()
	select {
	case <-second.done:
	default:
		t.Error("ssh outlives its client")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the directory is left behind: %v", err)
	}
	if _, err := c.Containers(ctx); err == nil {
		t.Error("a closed client started ssh again")
	}
}

func TestRemoteEngineFailures(t *testing.T) {
	installFakeSSH(t, "/nonexistent")
	for _, tc := range []struct{ said, want string }{
		{"me@far: Permission denied (publickey).", "ssh-add"},
		{"Host key verification failed.", "connect once with ssh me@far"},
		{"warning\nssh: Could not resolve hostname far", "Could not resolve hostname"},
		{"", "cannot open /var/run/docker.sock there"},
	} {
		t.Setenv("FAKE_SSH_ERROR", tc.said)
		_, err := Dial(context.Background(), "ssh://me@far")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want %q", tc.said, err, tc.want)
		}
	}
}

func TestParseSSH(t *testing.T) {
	for in, want := range map[string]remote{
		"ssh://far":                   {"far", "", "/var/run/docker.sock"},
		"ssh://me@far:22/":            {"me@far", "22", "/var/run/docker.sock"},
		"ssh://far/run/podman/p.sock": {"far", "", "/run/podman/p.sock"},
		"ssh://-oProxyCommand=x":      {},
		"ssh://-l@far":                {},
		"ssh://me:secret@far":         {},
		"ssh://far/a:b":               {},
		"ssh://":                      {},
	} {
		got, err := parseSSH(in)
		if got != want || (err == nil) != (want != remote{}) {
			t.Errorf("%s: %+v, %v", in, got, err)
		}
	}
}

// Falling back from another machine's engine to this one's would show, and
// change, the wrong one.
func TestNoFallbackFromRemote(t *testing.T) {
	t.Setenv("DOCKER_HOST", "ssh://me@far")
	if c := Candidates(Choice{}); len(c) != 1 || c[0].Socket != "ssh://me@far" {
		t.Errorf("%+v", c)
	}
	t.Setenv("DOCKER_HOST", "tcp://far:2375")
	c := Candidates(Choice{})
	if len(c) != 1 {
		t.Fatalf("%+v", c)
	}
	if _, err := Dial(context.Background(), c[0].Socket); err == nil || !strings.Contains(err.Error(), "ssh://") {
		t.Errorf("tcp: %v", err)
	}
}
