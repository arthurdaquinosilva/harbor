package ui

import (
	"reflect"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/style"
)

// Rewind keeps the recent past in memory, as pulse does, so the containers
// and events can be shown as they were a few minutes ago. Every reading is
// kept; a past moment's graphs are rebuilt from the readings before it, so
// the same code draws the past and the present.

const (
	// maxPastReadings and maxPastContainers bound the memory rewind takes,
	// whatever the window, the interval and the number of containers: a
	// container in a reading takes about 700 bytes, so 40 MiB at most.
	maxPastReadings   = 3600
	maxPastContainers = 60_000
	// momentQuiet is how many readings a sign must have been away before
	// its return is a new moment on the timeline, so that one hovering at
	// its threshold does not fill it.
	momentQuiet = 30
)

// pastReading is one reading, and what "What's happening" said then.
type pastReading struct {
	snap  *engine.Snapshot
	signs []explain.Sign
}

// moment is a reading worth jumping to: a sign appeared.
type moment struct {
	seq   int64
	key   string
	level explain.Level
	text  string
}

// past holds readings addressed by number: the first harbor took is 0, and
// numbers keep growing as old readings drop out.
type past struct {
	limit      int
	readings   []pastReading
	first      int64
	containers int // in all the readings held
	moments    []moment
	seen       map[string]int64 // the newest reading with each sign
}

// newPast holds window's worth of readings taken every interval, at least
// as many as a graph shows. A window of zero turns rewind off.
func newPast(window, interval time.Duration) *past {
	if window <= 0 || interval <= 0 {
		return nil
	}
	n := int(window / interval)
	return &past{limit: max(historyLen, min(maxPastReadings, n)), seen: map[string]int64{}}
}

func (p *past) newest() int64             { return p.first + int64(len(p.readings)) - 1 }
func (p *past) at(seq int64) *pastReading { return &p.readings[seq-p.first] }

// span is how far back the readings reach.
func (p *past) span() time.Duration {
	if len(p.readings) < 2 {
		return 0
	}
	return p.at(p.newest()).snap.Time.Sub(p.at(p.first).snap.Time)
}

func (p *past) add(s *engine.Snapshot, signs []explain.Sign) {
	var before *engine.Snapshot
	if len(p.readings) > 0 {
		before = p.at(p.newest()).snap
	}
	p.readings = append(p.readings, pastReading{share(s, before), signs})
	p.containers += len(s.Containers)
	for len(p.readings) > 2 && (len(p.readings) > p.limit || p.containers > maxPastContainers) {
		p.containers -= len(p.readings[0].snap.Containers)
		p.readings[0] = pastReading{} // the slice still holds it: let go of the reading
		p.readings = p.readings[1:]
		p.first++
	}
	for len(p.moments) > 0 && p.moments[0].seq < p.first {
		p.moments = p.moments[1:]
	}
	seq := p.newest()
	for _, g := range signs {
		last, known := p.seen[g.Key]
		p.seen[g.Key] = seq
		if g.Level < explain.Warn || (known && seq-last <= momentQuiet) {
			continue
		}
		p.moments = append(p.moments, moment{seq, g.Key, g.Level, g.Text})
	}
	for k, last := range p.seen {
		if seq-last > momentQuiet {
			delete(p.seen, k)
		}
	}
}

// share copies s, using before's names, labels, ports and mounts for each
// container where they are the same: every reading decodes its own, and
// they rarely change.
func share(s, before *engine.Snapshot) *engine.Snapshot {
	out := *s
	out.Containers = make([]*engine.Container, len(s.Containers))
	byID := map[string]*engine.Container{}
	if before != nil {
		for _, c := range before.Containers {
			byID[c.ID] = c
		}
	}
	for i, c := range s.Containers {
		cp := *c
		if old := byID[c.ID]; old != nil {
			same := old.Container
			same.Status = c.Status // "Up 3 minutes": the only part that moves
			if reflect.DeepEqual(same, c.Container) {
				cp.Container = same
			}
		}
		out.Containers[i] = &cp
	}
	return &out
}

// ---------------------------------------------------------------- model ---

// rewound reports whether the screen shows the past.
func (m Model) rewound() bool { return m.past != nil && m.at >= 0 }

// hasPast reports whether a view can show the past: the other ones are
// read when they are opened, and not kept.
func (t tab) hasPast() bool { return t == tabContainers || t == tabEvents }

// showPast puts the screen at a reading, with graphs that end there.
func (m *Model) showPast(seq int64) {
	p := m.past
	m.at = seq
	e := p.at(seq)
	m.hist = map[string]*history{}
	for j := max(p.first, seq-historyLen+1); j <= seq; j++ {
		pushReading(m.hist, p.at(j).snap)
	}
	m.snap, m.signs = e.snap, e.signs
	m.eventCur.Move(0, len(m.visibleEvents()), m.eventRows())
	m.rebuildRows()
}

// goLive returns to the present.
func (m *Model) goLive() {
	if !m.rewound() {
		return
	}
	m.at = -1
	m.snap, m.signs, m.hist = m.liveSnap, m.liveSigns, m.liveHist
	m.rebuildRows()
	m.setStatus("live", false)
}

// canRewind says why not when the past cannot be shown.
func (m *Model) canRewind() bool {
	switch {
	case m.past == nil:
		m.setStatus("rewind is off: start harbor with --rewind 30m", true)
	case !m.tab.hasPast():
		m.setStatus("rewind shows containers and events: the rest is read now, and not kept", true)
	case len(m.past.readings) < 2:
		m.setStatus("nothing to rewind to yet", false)
	default:
		return true
	}
	return false
}

// step moves the screen d readings forward, or back when negative. Past
// the newest is live again.
func (m *Model) step(d int64) {
	if !m.canRewind() || (d > 0 && !m.rewound()) {
		return
	}
	cur := m.at
	if !m.rewound() {
		cur = m.past.newest()
	}
	to := cur + d
	switch {
	case to >= m.past.newest():
		m.goLive()
		return
	case to < m.past.first:
		to = m.past.first
		m.setStatus("harbor remembers back to here ("+format.Elapsed(m.past.span())+")", false)
	}
	m.showPast(to)
}

// jump moves to the moment before (dir < 0) or after the one shown.
func (m *Model) jump(dir int) {
	if !m.canRewind() || (dir > 0 && !m.rewound()) {
		return
	}
	cur := m.at
	if !m.rewound() {
		cur = m.past.newest() + 1 // live: the newest moment is an earlier one
	}
	var to *moment
	for i := range m.past.moments {
		mo := &m.past.moments[i]
		if dir < 0 && mo.seq < cur {
			to = mo // the latest so far
		}
		if dir > 0 && mo.seq > cur {
			to = mo
			break
		}
	}
	switch {
	case to != nil:
		m.showPast(to.seq)
		m.setStatus(sanitize(to.text), false)
	case dir > 0:
		m.goLive()
		m.setStatus("nothing later: live", false)
	default:
		m.setStatus("nothing happened earlier that harbor remembers", false)
	}
}

// shownEvents are the events up to the moment shown.
func (m Model) shownEvents() []docker.Event {
	if !m.rewound() {
		return m.events
	}
	n := len(m.events)
	for n > 0 && m.events[n-1].When().After(m.snap.Time) {
		n--
	}
	return m.events[:n]
}

// ------------------------------------------------------------- timeline ---

// timeline is the footer while rewound, with the moments marked as on the
// What's happening card.
func (m Model) timeline() chrome.Timeline {
	p := m.past
	t := chrome.Timeline{Time: m.snap.Time.Local(), Ago: m.liveSnap.Time.Sub(m.snap.Time), Pos: int(m.at - p.first), Len: len(p.readings),
		Right: strings.Join([]string{chrome.Hint("esc", "live"), chrome.Hint("[ ]", "step"), chrome.Hint("{ }", "moments")}, "   ")}
	if m.status != "" && m.clock().Before(m.statusUntil) {
		c := style.C.Green
		if m.statusErr {
			c = style.C.Red
		}
		t.Right = style.FG(c).Render(m.status)
	}
	for _, mo := range p.moments {
		glyph, c := levelMark(mo.level)
		t.Marks = append(t.Marks, chrome.Mark{Pos: int(mo.seq - p.first), Glyph: glyph, Color: c, Rank: int(mo.level)})
	}
	return t
}

// timelineClick moves to the moment under a click on the bar.
func (m *Model) timelineClick(x int) {
	if pos, ok := m.timeline().PosAt(x, m.w); ok {
		m.showPast(m.past.first + int64(pos))
	}
}
