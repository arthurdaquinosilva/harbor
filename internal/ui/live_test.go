package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	live, tries := engine.Connect(ctx, docker.Choice{})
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
	tm = run(tm, tm.(Model).loadRoots())
	tm = run(tm, tm.(Model).loadNets())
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
		if c.Labels["harbor.fixture"] != "" || few {
			patience = 10 * time.Second // Podman takes seconds to compare files
			in := press(mm, "n")
			patience = 300 * time.Millisecond
			show("inside "+c.Name(), in)
			got := in.(Model).detail.inside
			var api *docker.APIError
			if errors.As(got.topErr, &api) && api.Status == 409 && c.Inspect != nil && c.Inspect.RestartCount > 0 {
				t.Logf("%s crashed since the reading, as it does in a loop: %v", c.Name(), got.topErr)
			} else if c.State == "running" && (got.top == nil || len(got.top.List) == 0) {
				t.Errorf("%s: no processes: %v", c.Name(), got.topErr)
			}
			if !got.filesIn || got.filesErr != nil || got.insp == nil || got.imageEnv == nil {
				t.Errorf("%s: not read: files %v, inspect %v, image env %v", c.Name(), got.filesErr, got.insp != nil, got.imageEnv != nil)
			}
		}
		if c.Name() == "web" {
			l := press(mm, "l")
			time.Sleep(500 * time.Millisecond)
			l = run(l, waitLogs(l.(Model).detail.logCtx, l.(Model).detail.logCh, l.(Model).detail.logGen))
			show("logs web", l)
			stop(l)
		}
	}
	show("images", press(tm, "2"))
	show("volumes", press(tm, "3"))
	nt := press(tm, "4")
	for i := range nt.(Model).networks() {
		n, _ := nt.(Model).selectedNetwork()
		show(fmt.Sprintf("network %d %s", i, n.Name), nt)
		nt = press(nt, "down")
	}
	for _, im := range tm.(Model).images {
		if _, ok := tm.(Model).roots[im.ID]; !ok {
			t.Errorf("%s: layers not read", im.Name())
		}
	}
	show("events", press(tm, "5"))
}

// TestLiveShellOutcome runs a shell in noshell (make fixtures), whose image
// has nothing but its program, and checks harbor says so.
func TestLiveShellOutcome(t *testing.T) {
	if os.Getenv("HARBOR_LIVE") == "" {
		t.Skip("set HARBOR_LIVE=1 to use the local engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	live, tries := engine.Connect(ctx, docker.Choice{})
	if live == nil {
		t.Fatalf("no engine: %+v", tries)
	}
	sess, err := live.Exec(ctx, "noshell", docker.DefaultShell, 24, 80)
	if docker.IsNotFound(err) {
		t.Skip("no noshell container: make fixtures")
	}
	if err != nil {
		t.Fatal(err)
	}
	head := &headWriter{max: 1024}
	_, copyErr := io.Copy(head, sess.Conn)
	sess.Conn.Close()
	ei, ierr := live.InspectExec(ctx, sess.ID)
	err = shellOutcome("noshell", head.b, ei.ExitCode, ierr, copyErr)
	if err == nil || !strings.Contains(err.Error(), "noshell has no shell") {
		t.Errorf("outcome %v, from exit %d and %q", err, ei.ExitCode, head.b)
	}
}
