package main

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/ui"
)

func TestCrashIsReported(t *testing.T) {
	isolate(t)
	boom := func() tea.Msg { panic("boom") }
	for name, crash := range map[string]func(g guarded){
		"here":         func(g guarded) { defer g.recover(); boom() },
		"in a command": func(g guarded) { g.guard(boom)() },
		"in a batch":   func(g guarded) { g.guard(tea.Batch(boom, boom))().(tea.BatchMsg)[1]() },
	} {
		var report string
		again := func() (r any) {
			defer func() { r = recover() }()
			crash(guarded{ui.New(ui.Options{}), &report})
			return nil
		}()
		if again != "boom" {
			t.Fatalf("%s: the panic did not go on: %v", name, again)
		}
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(name, err)
		}
		if s := string(data); !strings.Contains(s, "panic: boom") || !strings.Contains(s, "crash_test.go") {
			t.Errorf("%s: report:\n%s", name, s)
		}
		if fi, _ := os.Stat(report); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v", fi.Mode())
		}
	}
}
