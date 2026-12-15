package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/harbor/internal/record"
)

func TestSecretsAreHiddenUntilAsked(t *testing.T) {
	mono(t)
	for _, view := range []string{"n", "i"} {
		m := press(demoModel(160, 60), "1", view).(Model)
		if view == "i" { // where the environment is
			for i, l := range m.detail.inspect {
				if strings.Contains(l, `"Env"`) {
					m.detail.inspOff = i
				}
			}
		}
		frameHas(t, m, explain.Masked, "postgres://shop:")
		if f := m.View(); strings.Contains(f, "correct-horse") || strings.Contains(f, "sk_demo_4242") {
			t.Errorf("%s shows a secret:\n%s", view, f)
		}
		frameHas(t, press(m, "v"), "correct-horse", "sk_demo_4242")
		press(m, "v") // hidden again: the detail is shared
	}
	// Opening another container hides them again.
	m := press(demoModel(160, 60), "1", "n", "v", "esc", "n").(Model)
	if m.detail.reveal {
		t.Error("secrets stay shown")
	}
}

func TestInsideFollowsTheContainer(t *testing.T) {
	m := press(demoModel(160, 48), "1", "n").(Model)
	if in := m.detail.inside; in.top == nil || len(in.top.List) != 2 || !in.filesIn || in.insp == nil {
		t.Fatalf("not read: %+v", in)
	}
	cmd := m.readInside()
	if cmd == nil || m.readInside() != nil {
		t.Error("want one reading at a time")
	}
	m = run(m, cmd).(Model)
	if m.detail.inside.busy {
		t.Error("still busy after the answer")
	}
	if b := press(m, "[").(Model); b.readInside() != nil || !strings.Contains(b.View(), "not kept for rewind") {
		t.Error("the past should say it has no processes")
	}
}

func TestProcessTreeSurvivesOddParents(t *testing.T) {
	mono(t)
	m := press(demoModel(160, 48), "1", "n").(Model)
	m.detail.inside.top = &docker.Processes{List: []docker.Process{
		{PID: 5, PPID: 5, Command: "itself"}, {PID: 7, PPID: 5, Command: "child\x1b[2J"}, {PID: 9, PPID: 1, Command: "exec", Elapsed: time.Hour},
	}}
	text := strings.Join(m.procLines(80), "\n")
	for _, w := range []string{"itself", "└ child", "exec"} {
		if strings.Count(text, w) != 1 {
			t.Errorf("%q appears %d times in\n%s", w, strings.Count(text, w), text)
		}
	}
	if strings.Contains(text, "\x1b[2J") {
		t.Error("an escape sequence got through")
	}
}

func TestTopEventsAreHarborsOwn(t *testing.T) {
	m := demoModel(120, 36)
	n := len(m.events)
	m.addEvents([]docker.Event{{Type: "container", Action: "top", TimeNano: t0.Add(time.Hour).UnixNano()}})
	if len(m.events) != n {
		t.Error("harbor's own top requests fill the events")
	}
}

func TestInsideInAReplay(t *testing.T) {
	mono(t)
	m := press(demoModel(160, 48), "1", "n").(Model)
	m.detail.inside.top, m.detail.inside.topErr, m.detail.inside.filesErr = nil, record.ErrReplay, record.ErrReplay
	frameHas(t, m, "Not in the recording")
}
