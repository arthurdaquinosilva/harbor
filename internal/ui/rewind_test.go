package ui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
)

func more(t *testing.T, m Model, n int) Model {
	t.Helper()
	for i := 0; i < n; i++ {
		s, err := m.sampler.Sample(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		s.Time = m.liveSnap.Time.Add(2 * time.Second)
		m.apply(s)
	}
	return m
}

func TestRewindStepsBackAndReturns(t *testing.T) {
	mono(t)
	m := demoModel(120, 36)
	live, cpu := m.snap, slices.Clone(m.hist[m.selID].cpu.Last(historyLen))

	r := press(m, "[", "[", "[").(Model)
	if !r.rewound() || live.Time.Sub(r.snap.Time) != 6*time.Second {
		t.Fatalf("shows %v before live, want 6s", live.Time.Sub(r.snap.Time))
	}
	frameHas(t, r, "◀ rewind", "6s ago", "esc live")
	if past := r.hist[m.selID].cpu.Last(historyLen); !slices.Equal(past, cpu[:len(cpu)-3]) {
		t.Error("the past's graph is not the one that was on screen then")
	}
	if f := press(r, "]").(Model); live.Time.Sub(f.snap.Time) != 4*time.Second {
		t.Error("] did not step forward")
	}
	// Readings keep coming; the screen stays, and live is the newest.
	when := r.snap.Time
	r = more(t, r, 5)
	if !r.snap.Time.Equal(when) {
		t.Error("the past moved")
	}
	for _, k := range []string{"esc", "}"} {
		l := press(r, k).(Model)
		if k == "}" {
			l = press(l, "}", "}", "}").(Model)
		}
		if l.rewound() || l.snap != r.liveSnap || l.hist[m.selID].cpu.Len() != len(cpu)+5 {
			t.Errorf("%s did not return to live", k)
		}
	}
	if b := press(m, slices.Repeat([]string{"["}, 60)...).(Model); b.at != b.past.first || !strings.Contains(b.status, "remembers back to here") {
		t.Errorf("at %d of %d, %q", b.at, b.past.first, b.status)
	}
}

func TestRewindJumpsToMoments(t *testing.T) {
	p := newPast(time.Hour, 2*time.Second)
	sign := explain.Sign{Key: "loop x", Level: explain.Bad, Text: "x keeps crashing"}
	calm := explain.Sign{Key: "calm", Level: explain.Good}
	at := func(i int) *engine.Snapshot {
		return &engine.Snapshot{Time: t0.Add(time.Duration(i) * 2 * time.Second)}
	}
	for i := 0; i < 200; i++ {
		signs := []explain.Sign{calm}
		if i == 10 || i == 12 || i == 100 { // 12 is the same trouble, still hovering
			signs = []explain.Sign{sign}
		}
		p.add(at(i), signs)
	}
	var seqs []int64
	for _, mo := range p.moments {
		seqs = append(seqs, mo.seq)
	}
	if !slices.Equal(seqs, []int64{10, 100}) {
		t.Errorf("moments at %v", seqs)
	}
}

func TestPastIsBounded(t *testing.T) {
	p := newPast(time.Hour, 2*time.Second)
	s := &engine.Snapshot{}
	for i := 0; i < 1000; i++ {
		s.Containers = append(s.Containers, &engine.Container{})
	}
	for i := 0; i < 500; i++ {
		s.Time = t0.Add(time.Duration(i) * time.Second)
		p.add(s, nil)
	}
	if n := len(p.readings); n != maxPastContainers/1000 || p.newest() != 499 || !p.at(p.newest()).snap.Time.Equal(s.Time) {
		t.Errorf("%d readings held, newest %d", n, p.newest())
	}
	if newPast(0, time.Second) != nil {
		t.Error("a window of 0 should turn it off")
	}
}

// While rewound, logs and events end at the moment shown, and nothing can
// be changed.
func TestRewoundScreensEndThere(t *testing.T) {
	m := press(demoModel(160, 48), slices.Concat([]string{"1", "l"}, slices.Repeat([]string{"["}, 20))...).(Model)
	defer stop(m)
	lines := m.detail.filtered()
	end := m.logEnd(lines)
	if end == 0 || end == len(lines) || lines[end-1].Time.After(m.snap.Time) || !lines[end].Time.After(m.snap.Time) {
		t.Errorf("the log ends at %d of %d", end, len(lines))
	}
	up := press(m, "up").(Model)
	if got := len(lines) - up.detail.logOff; got != end-1 {
		t.Errorf("one line up ends at %d, want %d", got, end-1)
	}
	for _, e := range m.shownEvents() {
		if e.When().After(m.snap.Time) {
			t.Error("an event from after the moment shown")
		}
	}
	for _, k := range []string{"d", "x", "r", "K", "e"} {
		if g := press(m, k).(Model); g.plan != nil || g.job != nil || g.question != nil || !strings.Contains(g.status, "the past") {
			t.Errorf("%s: status %q", k, g.status)
		}
	}
	// Views that are read now leave the past.
	if im := press(m, "2").(Model); im.rewound() {
		t.Error("images cannot be shown in the past")
	}
}

func TestTimelineClick(t *testing.T) {
	m := press(demoModel(120, 36), "[").(Model)
	left, right := -1, -1 // the ends of the bar
	for x := range m.w {
		if _, ok := m.timeline().PosAt(x, m.w); ok {
			if left < 0 {
				left = x
			}
			right = x
		}
	}
	click := func(x int) Model {
		got, _ := m.Update(tea.MouseMsg{X: x, Y: 35, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		return got.(Model)
	}
	if g := click(left); g.at != m.past.first {
		t.Errorf("the left end shows %d", g.at)
	}
	if g := click(right); g.at != m.past.newest() {
		t.Errorf("the right end shows %d", g.at)
	}
}
