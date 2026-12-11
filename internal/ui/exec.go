package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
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
	_, err = io.Copy(s.stdout, sess.Conn)
	cr.Cancel()
	if ei, ierr := s.live.InspectExec(s.ctx, sess.ID); ierr == nil && ei.ExitCode != 0 && ei.ExitCode != 130 {
		return fmt.Errorf("the shell exited with code %d", ei.ExitCode)
	}
	return nil
}
