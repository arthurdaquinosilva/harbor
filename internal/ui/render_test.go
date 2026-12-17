package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/frametest"
	"github.com/arthurdaquinosilva/tuikit/style"
)

func key(k string) tea.KeyMsg {
	switch k {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "ctrl+p":
		return tea.KeyMsg{Type: tea.KeyCtrlP}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// press sends keys and runs the commands they return that load data
// (logs, inspect, layers), so the frame shows what a user would see.
func press(m tea.Model, keys ...string) tea.Model {
	for _, k := range keys {
		var cmd tea.Cmd
		m, cmd = m.Update(key(k))
		m = run(m, cmd)
	}
	return m
}

// patience is how long run waits for an answer before leaving it.
var patience = 300 * time.Millisecond

// run executes cmd, and the commands it leads to, a few levels deep,
// skipping ticks and anything that blocks.
func run(m tea.Model, cmd tea.Cmd) tea.Model {
	for depth := 0; cmd != nil && depth < 3; depth++ {
		done := make(chan tea.Msg, 1)
		go func() { done <- cmd() }()
		var msg tea.Msg
		select {
		case msg = <-done:
		case <-time.After(patience):
			return m
		}
		switch msg := msg.(type) {
		case tea.BatchMsg:
			for _, c := range msg {
				m = run(m, c)
			}
			return m
		case tickMsg, nil:
			return m
		default:
			m, cmd = m.Update(msg)
		}
	}
	return m
}

var t0 = time.Date(2026, 12, 11, 15, 0, 0, 0, time.Local)

// demoModel is a model that has watched the demo engine for a minute.
func demoModel(w, h int) Model {
	now := t0
	clock := func() time.Time { return now }
	demo := engine.NewDemo(clock)
	m := New(Options{Version: "test", Source: demo, Now: clock, Rewind: 30 * time.Minute})
	mm, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = mm.(Model)
	ctx := context.Background()
	for i := 0; i < 40; i++ {
		snap, err := m.sampler.Sample(ctx)
		if err != nil {
			panic(err)
		}
		m.apply(snap)
		now = now.Add(2 * time.Second)
	}
	ectx, cancel := context.WithCancel(ctx)
	ch, _ := demo.Events(ectx, now.Add(-time.Hour))
	for len(ch) > 0 {
		m.addEvents([]docker.Event{<-ch})
	}
	cancel()
	is, _ := demo.Images(ctx)
	m.images = is
	sortImages(m.images)
	for _, im := range is {
		m.layers[im.ID], _ = demo.History(ctx, im.ID)
	}
	du, _ := demo.DiskUsage(ctx)
	m.du, m.duTaken = &du, now.Add(-time.Minute)
	return m
}

// screens are the key sequences that reach every screen worth checking.
var screens = []struct{ name, keys string }{
	{"containers", "1"},
	{"stopped", "1 end"},
	{"restarting", "1 end up up"},
	{"filtered-empty", "1 / z z z enter"},
	{"detail", "1 enter"},
	{"detail-oom", "1 end up up enter"},
	{"logs", "1 l"},
	{"logs-filter", "1 l / G E T enter"},
	{"logs-search", "1 l s G E T enter N"},
	{"logs-stamps", "1 l t"},
	{"logs-save", "1 l S"},
	{"palette", "ctrl+p"},
	{"palette-find", "ctrl+p l o g"},
	{"palette-none", "ctrl+p z z z"},
	{"inspect", "1 i"},
	{"inside", "1 n"},
	{"files", "1 b"},
	{"files-root", "1 b left down"},
	{"file", "1 b end enter"},
	{"file-binary", "1 b enter enter enter enter"},
	{"inside-env", "1 n left v"},
	{"inside-stopped", "1 end n right"},
	{"rewind", "1 [ [ ["},
	{"rewind-logs", "1 l [ [ [ [ [ ["},
	{"rewind-events", "5 [ [ ["},
	{"project", "1 home"},
	{"project-menu", "1 home x"},
	{"project-logs", "1 home l"},
	{"take-down", "1 home d"},
	{"remove", "1 d"},
	{"limits-ask", "1 u"},
	{"limits", "1 u enter"},
	{"limits-change", "1 down u backspace 2 g enter"},
	{"remove-anon", "1 down d v"},
	{"prune-menu", "1 P"},
	{"prune-leftovers", "1 P l"},
	{"prune-volumes", "1 P v"},
	{"why", "1 w"},
	{"image-in-use", "2 d"},
	{"pull", "2 p"},
	{"images", "2"},
	{"layers", "2 enter down down"},
	{"volumes", "3"},
	{"networks", "4"},
	{"network-internal", "4 enter down"},
	{"remove-network", "4 down d"},
	{"events", "5"},
	{"learn", "6"},
	{"help", "?"},
	{"confirm", "1 r"},
}

// Every view must fill every terminal size exactly, in every theme.
func TestFramesFitTerminal(t *testing.T) {
	for _, cards := range style.CardStyles() {
		t.Run(cards, func(t *testing.T) {
			frametest.WithCards(t, cards)
			testFramesFitTerminal(t)
		})
	}
}

func testFramesFitTerminal(t *testing.T) {
	for _, theme := range style.Names() {
		frametest.WithTheme(t, theme, termenv.TrueColor)
		for _, sz := range frametest.Sizes {
			base := demoModel(sz[0], sz[1])
			for _, s := range screens {
				m := press(base, strings.Fields(s.keys)...)
				name := fmt.Sprintf("%s/%dx%d/%s", theme, sz[0], sz[1], s.name)
				frame := m.View()
				frametest.Check(t, name, frame, sz[0], sz[1])
				if theme == "mono" {
					frametest.NoColour(t, name, frame)
				}
				stop(m)
			}
		}
	}
}

func TestDisconnectedAndLoading(t *testing.T) {
	for _, sz := range frametest.Sizes {
		m := New(Options{Attempts: []engine.Attempt{
			{Candidate: docker.Candidate{Socket: "/var/run/docker.sock", Origin: "default"}, Err: errors.New("dial unix: no such file or directory")},
			{Candidate: docker.Candidate{Socket: "/Users/me/.colima/default/docker.sock", Origin: "colima"}, Err: errors.New("connection refused")},
		}})
		mm, _ := m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		frame := mm.View()
		frametest.Check(t, fmt.Sprintf("disconnected/%dx%d", sz[0], sz[1]), frame, sz[0], sz[1])
		if !strings.Contains(frame, "No Docker engine answered") {
			t.Errorf("%dx%d: no explanation:\n%s", sz[0], sz[1], frame)
		}
		loading := New(Options{Source: engine.NewDemo(nil)})
		ml, _ := loading.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		frametest.Check(t, fmt.Sprintf("loading/%dx%d", sz[0], sz[1]), ml.View(), sz[0], sz[1])
	}
}

func TestTabClicks(t *testing.T) {
	m := demoModel(120, 36)
	for i, sp := range m.header().Layout(120) {
		got, _ := m.Update(tea.MouseMsg{X: sp.X, Y: 2, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		if got.(Model).tab != tab(i) {
			t.Errorf("clicking %q selected tab %d", sp.Label, got.(Model).tab)
		}
	}
}

// A click on a container's row selects it, where the row is drawn.
func TestRowClick(t *testing.T) {
	for _, cards := range style.CardStyles() {
		t.Run(cards, func(t *testing.T) {
			frametest.WithCards(t, cards)
			testRowClick(t)
		})
	}
}

func testRowClick(t *testing.T) {
	m := demoModel(120, 36)
	first, _ := m.containerTableGeometry()
	lines := strings.Split(m.View(), "\n")
	for i := 0; i < 3; i++ {
		got, _ := m.Update(tea.MouseMsg{X: 10, Y: first + i, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		var name string
		if p, c := got.(Model).selectedProject(), got.(Model).selected(); p != nil {
			name = p.Name
		} else if c != nil {
			name = c.Name()
		}
		if name == "" || !strings.Contains(lines[first+i], name) {
			t.Errorf("row %d: selected %q, but the line drawn there is %q", i, name, lines[first+i])
		}
	}
}

func TestDetailExplainsOOMLoop(t *testing.T) {
	style.Set("mono")
	defer style.Set("dark")
	m := press(demoModel(160, 48), "1", "end", "up", "up", "enter")
	frame := m.View()
	for _, want := range []string{"importer", "Restarting: killed by the kernel", "Restarted 14 times", "exited 137"} {
		if !strings.Contains(frame, want) {
			t.Errorf("detail lacks %q:\n%s", want, frame)
		}
	}
	stop(m)
}

func TestSplitInstruction(t *testing.T) {
	for in, want := range map[string]string{
		"/bin/sh -c #(nop)  CMD [\"nginx\"]":          "CMD|[\"nginx\"]",
		"/bin/sh -c apt-get update":                   "RUN|apt-get update",
		"RUN /bin/sh -c set -x && echo hi # buildkit": "RUN|set -x && echo hi",
		"COPY docker-entrypoint.sh / # buildkit":      "COPY|docker-entrypoint.sh /",
		"# debian.sh --arch 'arm64' out/ 'trixie'":    "FROM|base image (debian.sh --arch 'arm64' out/ 'trixie')",
		"ENV PATH=/usr/local/bin:/usr/bin":            "ENV|PATH=/usr/local/bin:/usr/bin",
		"|1 VERSION=3 /bin/sh -c make":                "RUN||1 VERSION=3 /bin/sh -c make",
	} {
		i, r := splitInstruction(in)
		if got := i + "|" + r; got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// TestDumpFrames prints every screen when TUIKIT_DUMP is set (make frames).
func TestDumpFrames(t *testing.T) {
	if os.Getenv(frametest.DumpEnv) == "" {
		t.Skip("set " + frametest.DumpEnv + "=1 to print frames")
	}
	style.Set("mono")
	defer style.Set("dark")
	for _, sz := range [][2]int{{70, 20}, {120, 36}, {160, 48}} {
		base := demoModel(sz[0], sz[1])
		for _, s := range screens {
			m := press(base, strings.Fields(s.keys)...)
			fmt.Printf("\n===== %s %dx%d\n%s\n", s.name, sz[0], sz[1], m.View())
			stop(m)
		}
	}
}

// stop ends a test model's log stream. It leaves the root context alone:
// every screen of a test shares it with the base model.
func stop(m tea.Model) {
	if d := m.(Model).detail; d != nil {
		d.stop()
	}
}

// A terminal can report any size, 0×0 included (script(1) does, and so do
// some terminals while they start): below chrome's minimum harbor says the
// terminal is too small, but nothing may panic on the way.
func TestTinyTerminals(t *testing.T) {
	for _, sz := range [][2]int{{0, 0}, {1, 1}, {3, 2}, {10, 5}, {40, 10}, {69, 19}} {
		m := demoModel(120, 36)
		for _, tb := range []string{"1", "2", "3", "4", "5", "6"} {
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%dx%d tab %s: panic: %v", sz[0], sz[1], tb, r)
					}
				}()
				tm, _ := m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
				tm = press(tm.(Model), tb)
				_ = tm.(Model).View()
				d := press(tm.(Model), "enter")
				_ = d.(Model).View()
			}()
		}
	}
}

// Cards cut lines that are too long, so frametest cannot see text laid out
// wider than its card: check the Learn text fits the viewport it is in.
func TestLearnTextFits(t *testing.T) {
	for _, sz := range frametest.Sizes {
		m := demoModel(sz[0], sz[1])
		for i, l := range strings.Split(learnText(m.learn.Width), "\n") {
			if w := ansi.StringWidth(strings.TrimRight(ansi.Strip(l), " ")); w > m.learn.Width {
				t.Fatalf("%dx%d: line %d is %d wide, the viewport %d: %q", sz[0], sz[1], i, w, m.learn.Width, ansi.Strip(l))
			}
		}
	}
}

// On a cgroup v1 machine the Details card names v1's limit files, which
// are longer than v2's: they must fit the card at every size.
func TestCgroupV1FileNamesFit(t *testing.T) {
	for _, sz := range frametest.Sizes {
		m := demoModel(sz[0], sz[1])
		v1 := *m.snap
		v1.Info.CgroupVersion = "1"
		m.snap = &v1
		found := false
		for i := range m.snap.Containers {
			c := m.snap.Containers[i]
			if c.Inspect == nil || c.Inspect.HostConfig.CPULimit() == 0 || c.Inspect.HostConfig.Memory == 0 {
				continue
			}
			found = true
			mm := m
			mm.openDetail(c, modeOverview)
			frame := ansi.Strip(mm.View())
			// A short card may not reach these lines; where it shows them,
			// they must be whole.
			for label, want := range map[string]string{"CPU limit": "(cpu.cfs_quota_us quota)", "Memory    ": "(memory.limit_in_bytes)"} {
				if strings.Contains(frame, label) && !strings.Contains(frame, want) {
					t.Errorf("%dx%d %s: %q is cut:\n%s", sz[0], sz[1], c.Name(), want, frame)
				}
				if sz[1] >= 36 && !strings.Contains(frame, want) {
					t.Errorf("%dx%d %s: %q is missing", sz[0], sz[1], c.Name(), want)
				}
			}
			stop(mm)
		}
		if !found {
			t.Fatal("no demo container has both a CPU and a memory limit")
		}
	}
}

// A sorted column's title ends in " ▼", and must not be cut.
func TestSortArrowSpaced(t *testing.T) {
	for _, s := range []sortKey{sortCPU, sortMem} {
		m := demoModel(160, 40)
		m.sortBy = s
		frame := ansi.Strip(m.View())
		want := map[sortKey]string{sortCPU: "CPU ▼", sortMem: "MEMORY ▼"}[s]
		if !strings.Contains(frame, want) {
			t.Errorf("sorted by %v: no %q in\n%s", s, want, frame)
		}
	}
	for _, tab := range []string{"2", "3"} {
		if frame := ansi.Strip(press(demoModel(160, 40), tab).View()); !strings.Contains(frame, "SIZE ▼") {
			t.Errorf("tab %s: no \"SIZE ▼\"", tab)
		}
	}
}
