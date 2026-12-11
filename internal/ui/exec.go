package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/charmbracelet/x/term"
	"github.com/muesli/cancelreader"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

// shell runs an interactive shell inside a container, as `docker exec -it`
// does. It implements tea.ExecCommand: Bubble Tea hands it the terminal
// and takes it back when Run returns.
type shell struct {
	ctx      context.Context
	live     *engine.Live
	id, name string
	stdin    io.Reader
	stdout   io.Writer
}

func newShell(ctx context.Context, live *engine.Live, id, name string) *shell {
	return &shell{ctx: ctx, live: live, id: id, name: name, stdin: os.Stdin, stdout: os.Stdout}
}

func (s *shell) SetStdin(r io.Reader)  { s.stdin = r }
func (s *shell) SetStdout(w io.Writer) { s.stdout = w }
func (s *shell) SetStderr(io.Writer)   {}

// Run connects the terminal to a new exec session until the shell exits.
func (s *shell) Run() error {
	in, out := os.Stdin, os.Stdout
	w, h, _ := term.GetSize(out.Fd())
	sess, err := s.live.Exec(s.ctx, s.id, docker.DefaultShell, uint(h), uint(w))
	if err != nil {
		return err
	}
	defer sess.Conn.Close()
	fmt.Fprintf(s.stdout, "\r\nharbor: shell in %s. It is a new process in the container's namespaces; exit to return.\r\n\r\n", s.name)

	// Raw mode: keys go to the shell as typed, ctrl+c included.
	if st, err := term.MakeRaw(in.Fd()); err == nil {
		defer term.Restore(in.Fd(), st)
	}

	// Follow the terminal's size.
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	go func() {
		for range winch {
			if w, h, err := term.GetSize(out.Fd()); err == nil {
				s.live.ResizeExec(s.ctx, sess.ID, uint(h), uint(w))
			}
		}
	}()

	// stdin must be readable in a way that can be cancelled: otherwise a
	// goroutine left blocked on it would swallow the next key pressed in
	// harbor.
	cr, err := cancelreader.NewReader(s.stdin)
	if err != nil {
		return err
	}
	defer cr.Close()
	go func() {
		io.Copy(sess.Conn, cr)
	}()
	head := &headWriter{max: 1024}
	_, copyErr := io.Copy(io.MultiWriter(s.stdout, head), sess.Conn)
	cr.Cancel()
	ei, ierr := s.live.InspectExec(s.ctx, sess.ID)
	if s.ctx.Err() != nil {
		return nil // harbor is quitting
	}
	return shellOutcome(s.name, head.b, ei.ExitCode, ierr, copyErr)
}

// shellOutcome says how a shell session ended, from the start of what it
// printed, its exit code (when the engine could say), and the error that
// ended the copy from it, if any. nil means it ended as shells do.
func shellOutcome(name string, head []byte, code int, inspectErr, copyErr error) error {
	out := string(head)
	switch {
	case copyErr != nil && !errors.Is(copyErr, net.ErrClosed):
		return fmt.Errorf("lost the connection to the engine (%v): the shell may still be running in %s", copyErr, name)
	case inspectErr != nil:
		return fmt.Errorf("the session ended, and the engine stopped answering: %v", inspectErr)
	case (code == 126 || code == 127) && strings.Contains(out, "OCI runtime") && strings.Contains(out, "sh"):
		// The runtime could not start /bin/sh: the error is the session's
		// only output.
		return fmt.Errorf("%s has no shell: its image has no /bin/sh, only the program it runs (a distroless or scratch image)", name)
	case code != 0 && code != 130:
		// An interactive shell exits with its last command's status.
		return fmt.Errorf("the shell exited with code %d", code)
	}
	return nil
}

// headWriter keeps the first max bytes written to it.
type headWriter struct {
	b   []byte
	max int
}

func (h *headWriter) Write(p []byte) (int, error) {
	if n := h.max - len(h.b); n > 0 {
		h.b = append(h.b, p[:min(n, len(p))]...)
	}
	return len(p), nil
}
