package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/config"
	"github.com/arthurdaquinosilva/harbor/internal/ui"
)

// guarded writes a crash report when harbor panics, and lets the panic go
// on to Bubble Tea, which puts the terminal back.
type guarded struct {
	ui.Model
	report *string // where the report was written, for run to say
}

func (g guarded) Init() tea.Cmd { return g.guard(g.Model.Init()) }

func (g guarded) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer g.recover()
	m, cmd := g.Model.Update(msg)
	g.Model = m.(ui.Model)
	return g, g.guard(cmd)
}

func (g guarded) View() string {
	defer g.recover()
	return g.Model.View()
}

// guard does the same for a command, which runs on a goroutine of its own,
// and for those in the batch it may return.
func (g guarded) guard(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		defer g.recover()
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for i := range batch {
				batch[i] = g.guard(batch[i])
			}
		}
		return msg
	}
}

func (g guarded) recover() {
	if r := recover(); r != nil {
		*g.report = writeCrash(r, debug.Stack())
		panic(r)
	}
}

// writeCrash keeps what is needed to find a crash's cause, and returns
// where; "" when it could not be written. It holds harbor's own state, the
// stack, and nothing read from the engine but what the panic may quote.
func writeCrash(r any, stack []byte) string {
	dir := config.StateDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	now := time.Now()
	path := filepath.Join(dir, "crash-"+now.Format("20060102-150405")+".txt")
	report := fmt.Sprintf("harbor %s, %s, %s/%s, %s\n\npanic: %v\n\n%s", version, runtime.Version(), runtime.GOOS, runtime.GOARCH,
		now.Format(time.RFC3339), r, stack)
	if err := os.WriteFile(path, []byte(report), 0o600); err != nil {
		return ""
	}
	return path
}
