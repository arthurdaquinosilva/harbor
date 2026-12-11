package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/frametest"
)

// flakyEvents is the demo engine with an event stream that the test
// controls: each call to Events takes the next scripted stream.
type flakyEvents struct {
	*engine.Demo
	streams []stream
	since   []time.Time
}

type stream struct {
	events []docker.Event
	err    error
}

func (f *flakyEvents) Events(ctx context.Context, since time.Time) (<-chan docker.Event, <-chan error) {
	f.since = append(f.since, since)
	out, errc := make(chan docker.Event, 16), make(chan error, 1)
	if len(f.streams) == 0 {
		return out, errc // stays open
	}
	s := f.streams[0]
	f.streams = f.streams[1:]
	for _, e := range s.events {
		out <- e
	}
	errc <- s.err
	close(out)
	return out, errc
}

func event(at time.Time, action, name string) docker.Event {
	e := docker.Event{Type: "container", Action: action, Time: at.Unix(), TimeNano: at.UnixNano()}
	e.Actor.ID = name + strings.Repeat("0", 60)
	e.Actor.Attributes = map[string]string{"name": name}
	return e
}

// stream runs m's event subscription, from cmd to the stream's end, as
// Bubble Tea would; it returns the command that waits to retry.
func runStream(t *testing.T, m Model, cmd tea.Cmd) (Model, tea.Cmd) {
	t.Helper()
	for range 10 {
		msg := cmd()
		tm, next := m.Update(msg)
		m = tm.(Model)
		if em, ok := msg.(eventsMsg); ok && em.closed {
			return m, next
		}
		if next == nil {
			t.Fatalf("the subscription stopped at %T", msg)
		}
		cmd = next
	}
	t.Fatal("the stream never ended")
	return m, nil
}

func retry(m Model) tea.Cmd { return func() tea.Msg { return eventsRetryMsg{m.eventsGen} } }

// A dropped event stream must be visible and reconnect by itself, resume
// from the newest event without repeating it, and back off while the
// engine stays away.
func TestEventStreamReconnects(t *testing.T) {
	now := t0
	clock := func() time.Time { return now }
	a, b, c := now.Add(-3*time.Second), now.Add(-2*time.Second), now.Add(-time.Second)
	lost := errors.New("unexpected EOF")
	src := &flakyEvents{Demo: engine.NewDemo(clock), streams: []stream{
		{events: []docker.Event{event(a, "start", "api"), event(b, "die", "api")}, err: lost},
		{err: docker.ErrStreamEnded}, // the engine is restarting: nothing yet
		{events: []docker.Event{event(b, "die", "api"), event(c, "start", "api")}, err: lost},
	}}
	m := New(Options{Version: "test", Source: src, Now: clock})
	tm, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m = tm.(Model)
	snap, err := m.sampler.Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m.apply(snap)
	m.tab = tabEvents

	// The first stream: two events, then it breaks.
	m, again := runStream(t, m, m.startEvents())
	if len(m.events) != 2 || !errors.Is(m.eventsErr, lost) || again == nil || m.eventsWait != eventsWaitMin {
		t.Fatalf("after the first stream: %d events, err %v, wait %v", len(m.events), m.eventsErr, m.eventsWait)
	}
	frame := ansi.Strip(m.View())
	frametest.Check(t, "events reconnecting", m.View(), 120, 36)
	if !strings.Contains(frame, "events reconnecting") || !strings.Contains(frame, "The event stream stopped: unexpected EOF") {
		t.Errorf("the dropped stream is not visible:\n%s", frame)
	}

	// The second: the engine answers but ends the stream at once. harbor
	// waits twice as long before the next try.
	m, _ = runStream(t, m, retry(m))
	if m.eventsWait != 2*eventsWaitMin || !errors.Is(m.eventsErr, docker.ErrStreamEnded) {
		t.Fatalf("after the empty stream: wait %v, err %v", m.eventsWait, m.eventsErr)
	}

	// The third resumes from b, which the engine sends again.
	m, _ = runStream(t, m, retry(m))
	if got := src.since[2]; !got.Equal(b) {
		t.Errorf("resumed from %v, want the newest event's time %v", got, b)
	}
	var actions []string
	for _, e := range m.events {
		actions = append(actions, e.Action)
	}
	if strings.Join(actions, " ") != "start die start" {
		t.Errorf("events after resuming: %v", actions)
	}

	// A stream from before a reconnection is ignored.
	old := m.eventsGen
	tm, _ = m.Update(connectMsg{src: src})
	m = tm.(Model)
	tm, cmd := m.Update(eventsMsg{events: []docker.Event{event(now, "kill", "api")}, gen: old})
	if len(tm.(Model).events) != 3 || cmd != nil {
		t.Error("an old stream's events were added")
	}
	if m.eventsErr != nil || m.eventsWait != 0 {
		t.Errorf("a new engine keeps the old stream's state: %v %v", m.eventsErr, m.eventsWait)
	}
}

func TestBackOffIsBounded(t *testing.T) {
	m := demoModel(120, 36)
	for range 20 {
		tm, _ := m.Update(eventsMsg{closed: true, err: docker.ErrStreamEnded, gen: m.eventsGen})
		m = tm.(Model)
	}
	if m.eventsWait != eventsWaitMax {
		t.Errorf("wait after 20 failures: %v", m.eventsWait)
	}
}
