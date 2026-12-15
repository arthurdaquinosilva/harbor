package ui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/record"
	"github.com/arthurdaquinosilva/tuikit/frametest"
)

// demoRecording records 10 readings of the demo engine and opens it.
func demoRecording(t *testing.T) *record.Player {
	t.Helper()
	now := t0
	clock := func() time.Time { return now }
	path := filepath.Join(t.TempDir(), "demo.harbor")
	w, err := record.Create(path, record.Header{Harbor: "test", Interval: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	w.SetClock(clock)
	rec := record.NewRecorder(engine.NewDemo(clock), w)
	ctx := context.Background()
	if err := rec.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	s := engine.NewSampler(rec, clock)
	for range 10 {
		if _, err := s.Sample(ctx); err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Second)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := record.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Every view works on a replay, and the header says it is one; space and
// + and - control it.
func TestReplayUI(t *testing.T) {
	p := demoRecording(t)
	m := New(Options{Version: "test", Source: p, Replay: p, Interval: p.Header().Interval})
	tm, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m = tm.(Model)
	snap, err := m.sampler.Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m.apply(snap)
	if !strings.Contains(ansi.Strip(m.View()), "replay ×1") {
		t.Errorf("the header does not say it is a replay:\n%s", ansi.Strip(m.View()))
	}
	for _, k := range []string{"1", "2", "3", "4", "5", "6"} {
		v := press(m, k)
		frametest.Check(t, "replay tab "+k, v.(Model).View(), 120, 36)
	}

	m = press(m, "+").(Model)
	m = press(m, "+").(Model)
	if p.Speed() != 4 || !strings.Contains(ansi.Strip(m.View()), "replay ×4") {
		t.Errorf("after + +: speed %v", p.Speed())
	}
	m = press(m, "-").(Model)
	if p.Speed() != 2 {
		t.Errorf("after -: speed %v", p.Speed())
	}
	m = press(m, " ").(Model)
	if !p.Paused() || !strings.Contains(ansi.Strip(m.View()), "replay paused") {
		t.Error("space did not pause the replay")
	}
	m = press(m, " ").(Model)
	if p.Paused() {
		t.Error("space did not resume the replay")
	}

	// Logs and actions say they need a live engine.
	m.selID = snap.Containers[0].ID
	d := press(m, "enter")
	l := press(d.(Model), "l") // runs the log request to its end
	if !strings.Contains(ansi.Strip(l.(Model).View()), "need a live engine") {
		t.Errorf("logs in a replay:\n%s", ansi.Strip(l.(Model).View()))
	}
	stop(l)
}
