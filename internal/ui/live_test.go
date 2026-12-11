package ui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/frametest"
	"github.com/arthurdaquinosilva/tuikit/style"
)

// TestLiveFrames renders harbor from the local engine when HARBOR_LIVE is
// set (make live-frames), and prints the frames when TUIKIT_DUMP is too.
func TestLiveFrames(t *testing.T) {
	if os.Getenv("HARBOR_LIVE") == "" {
		t.Skip("set HARBOR_LIVE=1 to render from the local engine")
	}
	style.Set("mono")
	defer style.Set("dark")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	live, tries := engine.Connect(ctx, "")
	if live == nil {
		t.Fatalf("no engine: %+v", tries)
	}
	w, h := 140, 40
	m := New(Options{Version: "live", Source: live})
	mm, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = mm.(Model)
	for i := 0; i < 4; i++ {
		snap, err := m.sampler.Sample(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m.apply(snap)
		time.Sleep(time.Second)
	}
	ch, _ := live.Events(ctx, time.Now().Add(-time.Hour))
	drain := time.After(3 * time.Second)
	for quiet := false; !quiet; {
		select {
		case <-drain:
			quiet = true
		case e := <-ch:
			m.addEvents([]docker.Event{e})
		case <-time.After(500 * time.Millisecond):
			quiet = true
		}
	}
	var tm tea.Model = m
	tm = run(tm, tm.(Model).loadImages())
	tm = run(tm, tm.(Model).loadLayers())
	mv := tm.(Model)
	tm = run(tm, mv.loadDisk())

	dump := os.Getenv(frametest.DumpEnv) != ""
	show := func(name string, m tea.Model) {
		frame := m.View()
		frametest.Check(t, name, frame, w, h)
		if dump {
			fmt.Printf("\n===== %s\n%s\n", name, frame)
		}
	}
	show("containers", tm)
	for _, c := range tm.(Model).snap.Containers {
		// On a busy engine, open only the test containers (make fixtures).
		few := len(tm.(Model).snap.Containers) <= 8
		if strings.Contains(c.Image, "podman") || (!few && c.Labels["harbor.fixture"] == "") {
			continue
		}
		mm := tm.(Model)
		mm.selID = c.ID
		mm.rebuildRows()
		show("selected "+c.Name(), mm)
		d := press(mm, "enter")
		show("detail "+c.Name(), d)
		if c.Name() == "web" {
			l := press(mm, "l")
			time.Sleep(500 * time.Millisecond)
			l = run(l, waitLogs(l.(Model).detail.logCh, l.(Model).detail.logGen))
			show("logs web", l)
			stop(l)
		}
	}
	show("images", press(tm, "2"))
	show("volumes", press(tm, "3"))
	show("events", press(tm, "4"))
}
