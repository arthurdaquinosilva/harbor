package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// visibleEvents are the events shown, newest first, without the chatter
// of exec bookkeeping and network attachments unless filtered for.
func (m Model) visibleEvents() []docker.Event {
	f := strings.ToLower(m.eventsFilt)
	var out []docker.Event
	evs := m.shownEvents()
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		text, _ := explain.EventIn(e, m.events)
		line := strings.ToLower(e.Type + " " + e.Action + " " + explain.Subject(e) + " " + text)
		if f != "" {
			if strings.Contains(line, f) {
				out = append(out, e)
			}
			continue
		}
		if quiet(e) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// quiet events happen as a side effect of others.
func quiet(e docker.Event) bool {
	switch {
	case e.Type == "network" && (e.Action == "connect" || e.Action == "disconnect"):
		return true
	case e.Type == "volume" && (e.Action == "mount" || e.Action == "unmount"):
		return true
	case strings.HasPrefix(e.Action, "exec_create") || strings.HasPrefix(e.Action, "exec_die"):
		return true
	case e.Action == "attach" || e.Action == "resize" || e.Action == "top" || e.Action == "archive-path" || e.Action == "init":
		return true
	}
	return false
}

// eventsLayout puts the explanation of the selected event beside or below
// the list.
func (m Model) eventsLayout(w, h int) (side bool, listH, explH int) {
	if w >= 130 {
		return true, h, h
	}
	if h >= 24 {
		explH = 9
		return false, h - explH - layout.GapY, explH
	}
	return false, h, 0
}

func (m Model) eventRows() int {
	bw, bh := m.bodySize()
	side, lh, _ := m.eventsLayout(bw, bh)
	lw := bw
	if side {
		lw = m.eventListWidth(bw)
	}
	return eventListRows(widget.CardBody(lh), len(m.eventsNote(widget.CardInner(lw))))
}

// eventListRows is how many events fit in a list body rows tall, with a
// note of noteN lines above them when it fits.
func eventListRows(rows, noteN int) int {
	if noteN > 0 && noteN+2 < rows {
		return rows - noteN - 1
	}
	return max(0, rows)
}

// eventListWidth is the event list's width beside the explanation.
func (m Model) eventListWidth(w int) int { return layout.Split(w, 0.6, 0.4)[0] }

func (m Model) viewEvents(w, h int) string {
	side, listH, explH := m.eventsLayout(w, h)
	if side {
		lw := m.eventListWidth(w)
		return layout.Row(m.eventList(lw, listH), m.eventExplain(w-lw-layout.GapX, explH))
	}
	if explH == 0 {
		return m.eventList(w, h)
	}
	return layout.Stack(m.eventList(w, listH), m.eventExplain(w, explH))
}

func (m Model) eventList(w, h int) string {
	evs := m.visibleEvents()
	inner := widget.CardInner(w)
	rows := widget.CardBody(h)
	var body []string
	note := m.eventsNote(inner)
	if n := eventListRows(rows, len(note)); n < rows {
		body = append(note, "")
		rows = n
	}
	cur := m.eventCur
	cur.Scroll(len(evs), rows)
	now := m.now()
	for i := cur.Offset; i < len(evs) && i < cur.Offset+rows; i++ {
		line := eventLine(evs[i], m.events, now, true, inner)
		if i == cur.Pos {
			text, _ := explain.EventIn(evs[i], m.events)
			plain := evs[i].When().Local().Format("15:04:05") + "  ● " + layout.Fit(explain.Subject(evs[i]), 14) + "  " + text
			line = style.Selected().Render(layout.Fit(plain, inner))
		}
		body = append(body, line)
	}
	if len(evs) == 0 {
		msg := "Nothing happened in the last hour. Events appear here as they happen: try docker run --rm alpine false"
		if m.eventsFilt != "" {
			msg = fmt.Sprintf("No event matches %q.", m.eventsFilt)
		}
		for _, l := range format.Wrap(msg, inner) {
			body = append(body, style.S.Muted.Render(l))
		}
	}
	info := style.S.Muted.Render("GET /events") + sep() + style.S.Subtle.Render(fmt.Sprint(len(evs))) + style.S.Muted.Render(" since "+m.clock().Add(-time.Hour).Local().Format("15:04"))
	if m.eventsErr != nil {
		info = style.FG(style.C.Yellow).Render("○ reconnecting") + sep() + info
	}
	return widget.Card("Events", info, body, w, h, true)
}

// eventsNote says, when the event stream stopped, why and what harbor does
// about it.
func (m Model) eventsNote(w int) []string {
	if m.eventsErr == nil {
		return nil
	}
	msg := "The event stream stopped: " + sanitize(m.eventsErr.Error()) + ". harbor reconnects on its own and fetches what it missed."
	var out []string
	for _, l := range format.Wrap(msg, w) {
		out = append(out, style.FG(style.C.Yellow).Render(l))
	}
	return out
}

// eventExplain explains the selected event: for a container's death, the
// meaning of its exit code.
func (m Model) eventExplain(w, h int) string {
	evs := m.visibleEvents()
	if m.eventCur.Pos >= len(evs) {
		return widget.Card("What it means", "", nil, w, h, false)
	}
	e := evs[m.eventCur.Pos]
	inner := widget.CardInner(w)
	text, lvl := explain.EventIn(e, m.events)
	body := []string{style.FG(levelColor(lvl)).Render("●") + " " + style.S.Bold.Render(explain.Subject(e)+": "+text), ""}
	for _, l := range format.Wrap(eventMeaning(e, m.snap.Info.CgroupVersion), inner) {
		body = append(body, style.S.Muted.Render(l))
	}
	body = append(body, "", style.S.Faint.Render(fmt.Sprintf("%s %s · %s", e.Type, e.Action, e.When().Local().Format("2006-01-02 15:04:05.000"))))
	return widget.Card("What it means", "", body, w, h, false)
}

// eventMeaning is a paragraph about an event.
func eventMeaning(e docker.Event, cgroupVersion string) string {
	a := e.Actor.Attributes
	action, _, _ := strings.Cut(e.Action, ":")
	switch e.Type + " " + action {
	case "container die":
		var code int
		fmt.Sscan(a["exitCode"], &code)
		f := explain.Exit(code, false, 0)
		d := f.Detail
		if code == 137 {
			d += " When an oom event for the same container comes just before, the kernel's OOM killer did it."
		}
		return d
	case "container oom":
		return explain.ExitOn(137, true, 0, cgroupVersion).Detail
	case "container start":
		return "The runtime (runc) created the container's namespaces and cgroup, mounted its layered filesystem, and started its main process as PID 1 inside them."
	case "container create":
		return "Docker prepared the container: its configuration and a fresh writable layer on top of the image's read-only layers. Nothing runs yet."
	case "container kill":
		return "Docker delivered a signal to the container's main process. docker stop sends SIGTERM, waits for its grace period, then SIGKILL."
	case "container stop":
		return "The container was stopped on request (docker stop, or a compose down)."
	case "container restart":
		return "docker restart: a stop followed by a start, in the same container with the same writable layer."
	case "container destroy":
		return "The container and its writable layer are gone. Named volumes it used survive."
	case "container exec_start":
		return "Someone ran a command inside the container (docker exec): a new process joined the container's namespaces and cgroup."
	case "container health_status":
		return "The image's HEALTHCHECK command ran and changed the container's health. Docker only reports health; it does not act on it by itself."
	case "container pause", "container unpause":
		return "The cgroup freezer stopped (or resumed) every process in the container at once, without them noticing."
	case "image pull":
		return "Layers were downloaded from a registry and unpacked into the storage driver; layers already present were reused."
	case "image delete", "image untag":
		return "An image or one of its tags was removed. Layers still used by other images stay on disk."
	case "volume create":
		return "A volume is a directory Docker manages (under /var/lib/docker/volumes), mounted into containers. Its data outlives any container."
	case "volume destroy":
		return "The volume and its data were deleted."
	case "network create", "network destroy":
		return "A network is a Linux bridge with its own subnet; containers on it reach each other by name through Docker's DNS server (127.0.0.11)."
	}
	return "An event from GET /events, the daemon's stream of everything that happens."
}
