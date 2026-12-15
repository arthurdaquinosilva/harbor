package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/style"
)

// settle runs the job or pull under way to its end, and then what that
// leads to (reading the containers, images and disk again).
func settle(t *testing.T, m tea.Model) Model {
	t.Helper()
	for i := 0; i < 1000; i++ {
		mm := m.(Model)
		var step tea.Cmd
		switch {
		case mm.job != nil:
			step = mm.jobStep()
		case mm.pull != nil:
			step = mm.pull.wait()
		default:
			return mm
		}
		var next tea.Cmd
		m, next = m.Update(step())
		if mm = m.(Model); mm.job == nil && mm.pull == nil {
			m = run(m, next)
		}
	}
	t.Fatal("it never ended")
	return Model{}
}

func cmdOnly(m tea.Model, k string) tea.Model { // the key, without running what it starts
	m, _ = m.Update(key(k))
	return m
}

func names(m Model) string {
	var out []string
	for _, c := range m.snap.Containers {
		out = append(out, c.Name()+":"+c.State)
	}
	return strings.Join(out, " ")
}

func frameHas(t *testing.T, m tea.Model, wants ...string) {
	t.Helper()
	f := m.View()
	for _, w := range wants {
		if !strings.Contains(f, w) {
			t.Errorf("no %q in:\n%s", w, f)
		}
	}
}

func mono(t *testing.T) {
	style.Set("mono")
	t.Cleanup(func() { style.Set("dark") })
}

func TestRemoveContainerFlow(t *testing.T) {
	mono(t)
	m := press(demoModel(160, 48), "1", "d")
	frameHas(t, m, "What will this do?", "harbor stops it first", "docker stop api && docker rm api", "do it")

	if c := press(m, "esc").(Model); c.plan != nil || !strings.Contains(names(c), "api:running") {
		t.Error("esc should cancel and change nothing")
	}
	got := settle(t, cmdOnly(m, "enter"))
	if strings.Contains(names(got), "api:") || got.plan != nil {
		t.Errorf("api is still there: %s", names(got))
	}
	frameHas(t, got, "removed api, freed 9.00 MiB")
}

// What deletes data for good needs y: enter, which opens everything on the
// way there, does nothing.
func TestDataNeedsItsOwnKey(t *testing.T) {
	mono(t)
	m := press(demoModel(160, 48), "1", "P", "v")
	frameHas(t, m, "deleted for good", "uploads", "delete for good")
	e := press(m, "enter").(Model)
	if e.plan == nil || e.job != nil {
		t.Fatal("enter ran it")
	}
	got := settle(t, cmdOnly(e, "y"))
	if n := len(got.du.Volumes); n != 2 {
		t.Errorf("%d volumes left: %+v", n, got.du.Volumes)
	}
	// And the other way around: y does not run what enter should.
	if y := press(demoModel(160, 48), "1", "d", "y").(Model); y.plan == nil {
		t.Error("y ran a plan that asks for enter")
	}
}

func TestPlanThatDependsOnTheDiskWaitsForIt(t *testing.T) {
	m := demoModel(160, 48)
	m = cmdOnly(cmdOnly(m, "P"), "l").(Model)
	if m.plan == nil || !m.plan.wait {
		t.Fatalf("plan = %+v", m.plan)
	}
	if x := cmdOnly(m, "enter").(Model); x.job != nil {
		t.Error("it ran before measuring")
	}
	failed, _ := m.Update(diskMsg{err: errors.New("df: too slow")})
	if x := cmdOnly(failed, "enter").(Model); x.job != nil {
		t.Error("it ran without measuring")
	}
}

func TestBlockedPlanDoesNotRun(t *testing.T) {
	mono(t)
	m := press(demoModel(160, 48), "3", "d") // pgdata
	frameHas(t, m, "The engine will refuse", "db mounts it")
	for _, k := range []string{"enter", "y"} {
		if cmdOnly(m, k).(Model).job != nil {
			t.Errorf("%s ran it", k)
		}
	}
}

func TestProjectFlow(t *testing.T) {
	mono(t)
	m := press(demoModel(160, 48), "1", "home")
	if m.(Model).selectedProject() == nil {
		t.Fatal("no project selected")
	}
	folded := press(m, "enter").(Model)
	if n := len(folded.rowIDs); n != 2 {
		t.Errorf("%d rows when folded, want shop and report", n)
	}
	if n := len(press(folded, "enter").(Model).rowIDs); n != 9 {
		t.Errorf("%d rows unfolded", n)
	}
	frameHas(t, press(m, "x"), "docker compose stop", "nothing removed", "merged by time")

	down := press(m, "d")
	frameHas(t, down, "docker compose -p shop down", "pgdata stays", "shop_default")
	got := settle(t, cmdOnly(down, "enter"))
	if names(got) != "report:exited" {
		t.Errorf("left: %s", names(got))
	}
	flat := press(demoModel(160, 48), "1", "c").(Model)
	if len(flat.rowIDs) != 8 {
		t.Errorf("%d rows ungrouped", len(flat.rowIDs))
	}
}

func TestLifecycleKeys(t *testing.T) {
	m := press(demoModel(160, 48), "1", "p").(Model)
	if m = settle(t, m); !strings.Contains(names(m), "api:paused") {
		t.Errorf("pause: %s", names(m))
	}
	k := press(m, "K").(Model)
	if k.question == nil {
		t.Fatal("kill does not ask")
	}
	if n := cmdOnly(k, "n").(Model); n.job != nil {
		t.Error("n killed it")
	}
	if got := settle(t, cmdOnly(k, "y")); !strings.Contains(names(got), "api:exited") {
		t.Errorf("kill: %s", names(got))
	}
}

func TestPull(t *testing.T) {
	m := press(demoModel(160, 48), "2", "p").(Model)
	if m.input == nil {
		t.Fatal("no prompt")
	}
	for range m.input.text {
		m = press(m, "backspace").(Model)
	}
	for _, r := range "alpine" {
		m = press(m, string(r)).(Model)
	}
	got := settle(t, cmdOnly(m, "enter"))
	found := false
	for _, im := range got.images {
		found = found || im.Name() == "alpine:latest"
	}
	if !found || got.statusErr {
		t.Errorf("status %q", got.status)
	}
}

// failing is an engine that refuses everything.
type failing struct{ *engine.Demo }

func (failing) Do(context.Context, engine.Op) (int64, error) {
	return 0, &docker.APIError{Status: 409, Message: "in use\x1b[2J since"}
}

func TestRefusalIsShown(t *testing.T) {
	m := demoModel(160, 48)
	m.src = failing{m.src.(*engine.Demo)}
	got := settle(t, cmdOnly(press(m, "1", "d"), "enter"))
	if !got.statusErr || !strings.Contains(got.status, "2 of 2 steps failed") || strings.Contains(got.status, "\x1b") {
		t.Errorf("status %q", got.status)
	}
}

// Every page w opens exists.
func TestWhyTopicsExist(t *testing.T) {
	text := learnText(100)
	check := func(title string) {
		if learnLine(text, title) < 0 {
			t.Errorf("no Learn topic %q", title)
		}
	}
	for _, title := range topicTitles {
		check(title)
	}
	for _, keys := range []string{"1", "1 home", "1 P", "1 d", "1 l", "1 enter", "1 end", "1 n", "2", "3", "4", "5"} {
		m := press(demoModel(120, 36), strings.Fields(keys)...).(Model)
		check(m.whyTitle())
		stop(m)
	}
	// esc comes back to where w was pressed, an open plan included.
	m := press(demoModel(120, 36), "1", "d", "w").(Model)
	if !m.learning || m.learn.YOffset == 0 {
		t.Error("w did not open the topic")
	}
	if m = press(m, "esc").(Model); m.learning || m.plan == nil {
		t.Error("esc did not come back to the plan")
	}
}

func TestProjectLogs(t *testing.T) {
	mono(t)
	m := press(demoModel(160, 48), "1", "home", "l").(Model)
	defer stop(m)
	for i := 0; i < 5; i++ { // every stream's first lines
		m = run(m, waitLogs(m.detail.logCtx, m.detail.logCh, m.detail.logGen)).(Model)
	}
	seen := map[string]bool{}
	for i, l := range m.detail.logs {
		seen[l.from.name] = true
		if i > 0 && l.Time.Before(m.detail.logs[i-1].Time) {
			t.Fatalf("line %d is out of order", i)
		}
	}
	if len(seen) != 7 {
		t.Errorf("lines from %v", seen)
	}
	frameHas(t, m, "shop logs", "7 containers")
	f := press(m, "/", "d", "b", "enter").(Model)
	for _, l := range f.detail.filtered() {
		if l.from.name != "db" && !strings.Contains(strings.ToLower(l.Text), "db") {
			t.Errorf("filter db shows %s: %s", l.from.name, l.Text)
		}
	}
}

// A log goes on after its container restarts: the engine ends the stream
// when the container stops.
func TestLogsResumeAfterRestart(t *testing.T) {
	for _, startFirst := range []bool{false, true} {
		m := press(demoModel(160, 48), "1", "l").(Model)
		s := m.detail.sources[0]
		start := docker.Event{Type: "container", Action: "start"}
		start.Actor.ID = s.id
		if startFirst { // the event may overtake the old stream's end
			m.resumeLogs([]docker.Event{start})
			m.addLogs([]logItem{{from: s, done: true}})
		} else {
			m.addLogs([]logItem{{from: s, done: true}})
			if !m.detail.logEnded() {
				t.Error("not ended")
			}
			m.resumeLogs([]docker.Event{start})
		}
		if m.detail.logEnded() {
			t.Errorf("start first %v: still ended", startFirst)
		}
		select {
		case it := <-m.detail.logCh:
			if it.done {
				t.Errorf("ended again: %v", it.err)
			}
		case <-time.After(5 * time.Second):
			t.Error("no new lines")
		}
		stop(m)
	}
}

func TestReplayCannotChange(t *testing.T) {
	m := demoModel(120, 36)
	m.replay = fakeReplay{}
	for _, keys := range [][]string{{"1", "d"}, {"1", "P"}, {"1", "x"}, {"1", "home", "x"}, {"2", "p"}, {"2", "d"}, {"3", "d"}, {"4", "d"}} {
		got := press(m, keys...).(Model)
		if got.plan != nil || got.menu != nil || got.job != nil || got.question != nil || got.input != nil || !strings.Contains(got.status, "recording") {
			t.Errorf("%v: status %q", keys, got.status)
		}
	}
}

type fakeReplay struct{}

func (fakeReplay) Now() time.Time   { return t0 }
func (fakeReplay) Speed() float64   { return 1 }
func (fakeReplay) SetSpeed(float64) {}
func (fakeReplay) Paused() bool     { return false }
func (fakeReplay) SetPaused(bool)   {}
func (fakeReplay) Ended() bool      { return false }
