package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// remote is an engine on another machine, from ssh://user@host:port/socket.
type remote struct {
	dest   string // user@host, or a Host of ~/.ssh/config
	port   string
	socket string // the engine's socket there
}

// IsRemote reports whether an engine's address is another machine's.
func IsRemote(address string) bool { return strings.HasPrefix(address, "ssh://") }

// parseSSH reads an ssh:// address as the docker command does, and also
// takes the socket's path when it is not the usual one.
func parseSSH(address string) (remote, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" {
		return remote{}, fmt.Errorf("%q is not ssh://user@host", address)
	}
	if _, has := u.User.Password(); has {
		return remote{}, errors.New("an ssh:// address takes no password: use a key, or ssh-agent")
	}
	r := remote{dest: u.Hostname(), port: u.Port(), socket: u.Path}
	if n := u.User.Username(); n != "" {
		r.dest = n + "@" + r.dest
	}
	if r.socket == "" || r.socket == "/" {
		r.socket = "/var/run/docker.sock"
	}
	// ssh would read a leading dash as an option, and a colon in the path
	// as the end of it.
	if strings.HasPrefix(r.dest, "-") || strings.ContainsAny(r.dest, " \t\n") || strings.ContainsAny(r.socket, ":\n") {
		return remote{}, fmt.Errorf("%q is not a usable ssh:// address", address)
	}
	return r, nil
}

// tunnel reaches a remote engine's socket through one ssh process, which
// listens on a socket of its own in a private directory and carries every
// connection to it. It runs the user's ssh, so ~/.ssh/config, keys, the
// agent and known_hosts mean what they always do, and nothing is needed on
// the other machine. When ssh ends, the next connection starts it again.
type tunnel struct {
	to remote

	mu     sync.Mutex
	dir    string
	proc   *sshProc
	next   time.Time // not to start ssh again before
	closed bool
}

type sshProc struct {
	cmd    *exec.Cmd
	socket string
	stderr *tail
	done   chan struct{} // closed when ssh has ended
}

// retryWait keeps a machine that cannot be reached from being asked, and
// its failed logins from piling up, on every reading.
const retryWait = 5 * time.Second

// sshWait is how long ssh may take to log in.
const sshWait = 15 * time.Second

func (t *tunnel) args(socket string) []string {
	a := []string{"-N", "-T",
		"-o", "BatchMode=yes", // the terminal is harbor's: ssh cannot ask in it
		"-o", "ExitOnForwardFailure=yes",
		"-o", "StreamLocalBindMask=0177",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3",
		"-o", "ControlMaster=no", "-o", "ControlPath=none", // so that ending this process ends the tunnel
		"-L", socket + ":" + t.to.socket,
	}
	if t.to.port != "" {
		a = append(a, "-p", t.to.port)
	}
	return append(a, "--", t.to.dest)
}

// start returns the running ssh, starting it when there is none.
func (t *tunnel) start(ctx context.Context) (*sshProc, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, net.ErrClosed
	}
	if p := t.proc; p != nil {
		select {
		case <-p.done:
			t.proc = nil
		default:
			return p, nil
		}
	}
	if wait := time.Until(t.next); wait > 0 {
		return nil, fmt.Errorf("the ssh connection to %s ended; trying again in %s", t.to.dest, wait.Round(time.Second))
	}
	t.next = time.Now().Add(retryWait)
	if t.dir == "" {
		dir, err := os.MkdirTemp("", "harbor-") // mode 0700: only this user reaches the engine through it
		if err != nil {
			return nil, err
		}
		t.dir = dir
	}
	p := &sshProc{socket: filepath.Join(t.dir, "s"), stderr: &tail{}, done: make(chan struct{})}
	os.Remove(p.socket)
	p.cmd = exec.Command("ssh", t.args(p.socket)...)
	p.cmd.Stderr = p.stderr
	if err := p.cmd.Start(); err != nil {
		return nil, err
	}
	go func() { p.cmd.Wait(); close(p.done) }()

	// ssh makes the socket once it has logged in.
	limit := time.NewTimer(sshWait)
	defer limit.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-p.done:
			return nil, t.explain(p, "ssh could not connect")
		case <-ctx.Done():
			p.stop()
			return nil, ctx.Err()
		case <-limit.C:
			p.stop()
			return nil, t.explain(p, "no answer in time")
		case <-poll.C:
			if fi, err := os.Stat(p.socket); err == nil && fi.Mode()&os.ModeSocket != 0 {
				t.proc = p
				return p, nil
			}
		}
	}
}

func (p *sshProc) stop() {
	p.cmd.Process.Kill()
	<-p.done
}

// explain says why ssh failed, in its words, and what would help.
func (t *tunnel) explain(p *sshProc, otherwise string) error {
	said := p.stderr.String()
	msg := strings.TrimSpace(strings.ReplaceAll(said, "\r", ""))
	if msg == "" {
		msg = otherwise
	}
	if i := strings.LastIndex(msg, "\n"); i >= 0 {
		msg = msg[i+1:] // the last line is the reason
	}
	msg = strings.TrimSuffix(msg, ".")
	hint := ""
	switch {
	case strings.Contains(said, "Permission denied"):
		hint = ": harbor cannot type a password or passphrase for you; use a key and ssh-agent (ssh-add)"
	case strings.Contains(said, "Host key verification failed"):
		hint = ": connect once with ssh " + t.to.dest + " to check and accept its key"
	}
	return fmt.Errorf("ssh %s: %s%s", t.to.dest, msg, hint)
}

// dial opens a connection to the remote engine.
func (t *tunnel) dial(ctx context.Context) (net.Conn, error) {
	p, err := t.start(ctx)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, "unix", p.socket)
}

// why explains a connection that the other end closed at once: ssh takes
// it before it knows whether the remote socket can be opened.
func (t *tunnel) why(err error) error {
	t.mu.Lock()
	p := t.proc
	t.mu.Unlock()
	if p == nil {
		return err
	}
	time.Sleep(50 * time.Millisecond) // ssh says why just after it closes
	if s := p.stderr.String(); strings.Contains(s, "open failed") {
		return fmt.Errorf("connected to %s, but it cannot open %s there: is the engine running, and may this user use it? (%w)", t.to.dest, t.to.socket, err)
	}
	return err
}

func (t *tunnel) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.proc != nil {
		t.proc.stop()
		t.proc = nil
	}
	if t.dir != "" {
		os.RemoveAll(t.dir)
	}
}

// tail keeps the end of what is written to it.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if over := len(t.b) - 4096; over > 0 {
		t.b = bytes.Clone(t.b[over:])
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
