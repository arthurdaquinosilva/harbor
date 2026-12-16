package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/harbor/internal/record"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// The parts of the Inside view, in the order ← and → go through them.
const (
	partProcs = iota
	partFiles
	partHealth
	partEnv
	numParts
)

var partNames = [numParts]string{"Processes", "Changed files", "Health check", "Environment"}

// inside is what the Inside view knows about the open container: its
// processes and health, read again with every reading, and its files and
// environment, read when the view opens.
type inside struct {
	busy     bool
	top      *docker.Processes
	topErr   error
	insp     *docker.ContainerJSON
	files    []explain.FileChange
	size     int64
	filesErr error
	filesIn  bool     // files has been read
	imageEnv []string // nil when unknown
	part     int
	off      [numParts]int
}

type insideMsg struct {
	id   string
	top  docker.Processes
	err  error
	insp *docker.ContainerJSON
}

type filesMsg struct {
	id    string
	files []explain.FileChange
	size  int64
	err   error
}

type imageEnvMsg struct {
	id  string
	env []string
}

func (m *Model) openInside() tea.Cmd {
	d := m.detail
	d.inside = &inside{part: partProcs}
	src, ctx, id := m.src, m.ctx, d.id
	image := ""
	if c := m.snap.Find(id); c != nil {
		image = c.ImageID
	}
	files := func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		w, err := src.Changes(ctx, id)
		return filesMsg{id: id, files: explain.FoldChanges(w.Changes), size: w.Size, err: err}
	}
	env := func() tea.Msg { // apart: comparing files can take seconds
		im, err := src.InspectImage(ctx, image)
		if err != nil {
			return nil
		}
		return imageEnvMsg{id: id, env: append([]string{}, im.Config.Env...)}
	}
	return tea.Batch(m.readInside(), env, files)
}

// readInside reads the open container's processes and health, when the
// Inside view shows them.
func (m *Model) readInside() tea.Cmd {
	d := m.detail
	if d == nil || d.mode != modeInside || d.inside == nil || d.inside.busy || m.rewound() {
		return nil
	}
	d.inside.busy = true
	src, ctx, id := m.src, m.ctx, d.id
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		msg := insideMsg{id: id}
		msg.top, msg.err = src.Top(ctx, id)
		if j, _, err := src.Inspect(ctx, id); err == nil {
			msg.insp = &j
		}
		return msg
	}
}

func (m *Model) takeInside(msg insideMsg) {
	if d := m.detail; d != nil && d.id == msg.id && d.inside != nil {
		in := d.inside
		in.busy, in.topErr = false, msg.err
		if msg.err == nil {
			in.top = &msg.top
		}
		if msg.insp != nil {
			in.insp = msg.insp
		}
	}
}

func (m *Model) takeFiles(msg filesMsg) {
	if d := m.detail; d != nil && d.id == msg.id && d.inside != nil {
		in := d.inside
		in.files, in.size, in.filesErr, in.filesIn = msg.files, msg.size, msg.err, true
	}
}

func (m Model) insideKey(k string) (tea.Model, tea.Cmd) {
	in := m.detail.inside
	if in == nil {
		return m, nil
	}
	_, rows := m.insidePart(in.part)
	if d, ok := listMove(k, rows); ok {
		lines, _ := m.insidePart(in.part)
		in.off[in.part] = max(0, min(in.off[in.part]+d, len(lines)-rows))
		return m, nil
	}
	switch k {
	case "right":
		in.part = (in.part + 1) % numParts
	case "left":
		in.part = (in.part + numParts - 1) % numParts
	}
	return m, nil
}

// insideLayout gives each part its size: all four at once when there is
// room, otherwise the chosen one alone.
func (m Model) insideLayout(w, h int) (all bool, size [numParts][2]int) {
	if w < 110 || h < 22 {
		for i := range size {
			size[i] = [2]int{w, h}
		}
		return false, size
	}
	ws := layout.Split(w, 0.56, 0.44)
	procs := 3
	if in := m.detail.inside; in.top != nil {
		procs = len(in.top.List) + 2
	}
	topH := max(h*2/5, min(h*3/5, procs+widget.CardChrome+3))
	healthH := h * 2 / 5
	size[partProcs] = [2]int{ws[0], topH}
	size[partFiles] = [2]int{ws[0], h - topH - layout.GapY}
	size[partHealth] = [2]int{ws[1], healthH}
	size[partEnv] = [2]int{ws[1], h - healthH - layout.GapY}
	return true, size
}

// insidePart is a part's lines, and how many of them its card shows.
func (m Model) insidePart(part int) (lines []string, rows int) {
	bw, bh := m.bodySize()
	_, size := m.insideLayout(bw, bh)
	inner := widget.CardInner(size[part][0])
	switch part {
	case partProcs:
		lines = m.procLines(inner)
	case partFiles:
		lines = m.fileLines(inner)
	case partHealth:
		lines = m.healthLines(inner)
	case partEnv:
		lines = m.envLines(inner)
	}
	return lines, widget.CardBody(size[part][1])
}

func (m Model) viewInside(w, h int) string {
	d := m.detail
	if m.rewound() {
		return widget.Card(sanitize(d.name)+" inside", withModes(modeInside, sanitize(d.name)+" inside", "", w), append([]string{""}, muted("Processes, files and health checks are read live, and are not kept for rewind. Press esc to return to live.", widget.CardInner(w))...), w, h, true)
	}
	in := d.inside
	all, size := m.insideLayout(w, h)
	card := func(part int) string {
		lines, _ := m.insidePart(part)
		lines, shown := scrolled(lines, in.off[part], size[part][1])
		title, info := partNames[part], shown
		if !all {
			title = fmt.Sprintf("%s inside · %s", sanitize(d.name), strings.ToLower(partNames[part]))
			info = style.S.Muted.Render(fmt.Sprintf("%d of %d", part+1, numParts))
			if shown != "" {
				info = shown + sep() + info
			}
		} else if part == partHealth {
			info = withModes(modeInside, title, shown, size[part][0])
		}
		return widget.Card(title, info, lines, size[part][0], size[part][1], part == in.part)
	}
	if !all {
		return card(in.part)
	}
	return layout.Row(layout.Stack(card(partProcs), card(partFiles)), layout.Stack(card(partHealth), card(partEnv)))
}

// muted wraps text for a card's body.
func muted(s string, w int) []string {
	var out []string
	for _, l := range format.Wrap(s, max(10, w)) {
		out = append(out, style.S.Muted.Render(l))
	}
	return out
}

// whyNot says why something could not be read.
func whyNot(err error, w int) []string {
	if errors.Is(err, record.ErrReplay) {
		return muted("Not in the recording: this is read from a live engine only.", w)
	}
	return muted("could not read it: "+sanitize(err.Error()), w)
}

// procLines lists the processes as a tree: each under the one that
// started it.
func (m Model) procLines(w int) []string {
	d := m.detail
	in := d.inside
	c := m.snap.Find(d.id)
	switch {
	case c != nil && c.State != "running" && c.State != "paused":
		return muted("Nothing runs in it now: a container has processes only between its start and its end. The files it changed are still there.", w)
	case in.top == nil && in.topErr != nil:
		return whyNot(in.topErr, w)
	case in.top == nil:
		return muted("reading GET /containers/{id}/top …", w)
	}
	list := slices.Clone(in.top.List)
	sort.Slice(list, func(i, j int) bool { return list[i].PID < list[j].PID })
	pids, pidW := map[int]bool{}, 3
	for _, p := range list {
		pids[p.PID] = true
		pidW = max(pidW, len(fmt.Sprint(p.PID)))
	}
	const userW, cpuW, memW, upW = 8, 7, 8, 8
	wide := w >= 64
	head := layout.FitLeft("PID", pidW) + "  " + layout.Fit("USER", userW) + layout.FitLeft("AVG CPU", cpuW) + "  " + layout.FitLeft("MEMORY", memW)
	if wide {
		head += "  " + layout.FitLeft("UP", upW)
	}
	out := []string{style.S.Muted.Render(head + "  COMMAND")}
	var walk func(parent, depth int)
	line := func(p docker.Process, depth int) {
		l := style.S.Muted.Render(layout.FitLeft(fmt.Sprint(p.PID), pidW)) + "  " + style.S.Subtle.Render(layout.Fit(sanitize(p.User), userW)) +
			style.S.Text.Render(layout.FitLeft(format.Percent(p.CPU), cpuW)) + "  " + style.S.Text.Render(layout.FitLeft(format.BytesShort(p.RSS), memW))
		if wide {
			l += "  " + style.S.Muted.Render(layout.FitLeft(format.Uptime(p.Elapsed), upW))
		}
		lead := ""
		if depth > 0 {
			lead = strings.Repeat("  ", min(depth, 8)-1) + "└ "
		}
		out = append(out, l+"  "+style.S.Faint.Render(lead)+style.S.Text.Render(sanitize(p.Command)))
	}
	walk = func(parent, depth int) {
		for _, p := range list {
			if p.PPID == parent && p.PID != parent {
				line(p, depth)
				walk(p.PID, depth+1)
			}
		}
	}
	for _, p := range list { // the main process, and what docker exec started
		if !pids[p.PPID] || p.PPID == p.PID {
			line(p, 0)
			walk(p.PID, 1)
		}
	}
	where := "PIDs and users are those of " + machine(m.snap.Info) + ": the kernel shows the container its own, where the first process is PID 1. These are ordinary processes there, each in the container's namespaces."
	if in.top.Inside {
		where = "PIDs and users are the container's own, where the first process is PID 1. On " + machine(m.snap.Info) + " the same processes have other PIDs."
	}
	return append(append(out, ""), muted(where, w)...)
}

func (m Model) fileLines(w int) []string {
	in := m.detail.inside
	switch {
	case !in.filesIn:
		return muted("comparing it with its image (GET /containers/{id}/changes) …", w)
	case in.filesErr != nil:
		return whyNot(in.filesErr, w)
	case len(in.files) == 0:
		return muted("Nothing: it has written no file outside its volumes, so it is still exactly its image.", w)
	}
	var out []string
	if in.size >= 0 {
		out = append(out, style.S.Big.Render(format.Bytes(uint64(in.size)))+style.S.Muted.Render("  in its writable layer"))
	}
	out = append(out, muted("On top of its image and outside its volumes. Removing the container deletes it.", w)...)
	out = append(out, "")
	for _, f := range in.files {
		mark, c, word := "~", style.C.Yellow, "changed"
		switch f.Kind {
		case docker.Added:
			mark, c, word = "+", style.C.Green, "new"
		case docker.Deleted:
			mark, c, word = "−", style.C.Red, "deleted"
		}
		l := style.FG(c).Render(mark) + " " + style.S.Text.Render(sanitize(f.Path)) + style.S.Muted.Render("  "+word)
		if f.Inside > 0 {
			l += style.S.Muted.Render(fmt.Sprintf(", with %d inside", f.Inside))
		}
		out = append(out, l)
	}
	return out
}

func (m Model) healthLines(w int) []string {
	j := m.inspected()
	if j == nil {
		return muted("reading GET /containers/{id}/json …", w)
	}
	hc := j.Config.Healthcheck
	if hc == nil || len(hc.Test) == 0 || hc.Test[0] == "NONE" {
		return muted("None. The engine only knows that the main process is running, not whether it works. A HEALTHCHECK in the Dockerfile, or healthcheck in the compose file, runs a command inside to find out.", w)
	}
	or := func(d, def time.Duration) time.Duration {
		if d == 0 {
			return def
		}
		return d
	}
	cmd := strings.Join(hc.Test[1:], " ")
	out := []string{style.S.Text.Render(sanitize(cmd))}
	retries := hc.Retries
	if retries == 0 {
		retries = 3
	}
	out = append(out, muted(fmt.Sprintf("every %s, for at most %s; unhealthy after %d failures in a row", shortDur(or(hc.Interval, 30*time.Second)), shortDur(or(hc.Timeout, 30*time.Second)), retries), w)...)
	h := j.State.Health
	if h == nil {
		return out
	}
	st := style.FG(healthColor(h.Status)).Render(h.Status)
	if h.FailingStreak > 0 {
		st += style.S.Muted.Render(fmt.Sprintf("  %d failed in a row", h.FailingStreak))
	}
	out = append(out, "", st)
	for i := len(h.Log) - 1; i >= 0; i-- { // the newest first
		r := h.Log[i]
		mark := style.FG(style.C.Green).Render("✓")
		if r.ExitCode != 0 {
			mark = style.FG(style.C.Red).Render("✗")
		}
		l := mark + " " + style.S.Muted.Render(r.Start.Local().Format("15:04:05")+layout.FitLeft(checkTime(r.End.Sub(r.Start)), 8))
		if r.ExitCode != 0 {
			l += style.S.Subtle.Render(fmt.Sprintf("  exit %d", r.ExitCode))
		}
		out = append(out, l+"  "+style.S.Subtle.Render(sanitize(strings.TrimSpace(r.Output))))
	}
	return out
}

func checkTime(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// inspected is the open container's newest inspect answer.
func (m Model) inspected() *docker.ContainerJSON {
	if in := m.detail.inside; in != nil && in.insp != nil {
		return in.insp
	}
	if c := m.snap.Find(m.detail.id); c != nil {
		return c.Inspect
	}
	return nil
}

func (m Model) envLines(w int) []string {
	d := m.detail
	j := m.inspected()
	if j == nil {
		return muted("reading GET /containers/{id}/json …", w)
	}
	if len(j.Config.Env) == 0 {
		return muted("It has no environment variables.", w)
	}
	inImage := map[string]bool{}
	imageHas := map[string]bool{}
	for _, kv := range d.inside.imageEnv {
		inImage[kv] = true
		name, _, _ := strings.Cut(kv, "=")
		imageHas[name] = true
	}
	var own, image []string
	hidden := 0
	for _, kv := range j.Config.Env {
		shown := kv
		if masked, is := explain.MaskEnv(kv); is {
			hidden++
			if !d.reveal {
				shown = masked
			}
		}
		name, value, _ := strings.Cut(sanitize(shown), "=")
		l := style.S.Muted.Render(name+"=") + style.S.Text.Render(value)
		switch {
		case inImage[kv]:
			image = append(image, l)
		case imageHas[name]:
			own = append(own, l+style.S.Muted.Render("  overrides the image's"))
		default:
			own = append(own, l)
		}
	}
	sort.Strings(own)
	sort.Strings(image)
	var out []string
	if hidden > 0 {
		what := fmt.Sprintf("%d %s a secret and %s hidden", hidden, plural(hidden, "looks like", "look like"), plural(hidden, "is", "are"))
		if d.reveal {
			what = fmt.Sprintf("%d %s a secret, now shown", hidden, plural(hidden, "looks like", "look like"))
		}
		out = append(out, style.S.Muted.Render(what+"  ")+style.S.Key.Render("v")+style.S.Muted.Render(map[bool]string{true: " hide", false: " show"}[d.reveal]), "")
	}
	if len(own) > 0 {
		title := "Set when it was created"
		if d.inside.imageEnv == nil {
			title = "All"
		}
		out = append(out, style.S.Title.Render(title))
		out = append(out, own...)
	}
	if len(image) > 0 {
		if len(own) > 0 {
			out = append(out, "")
		}
		out = append(out, style.S.Title.Render("From its image"))
		out = append(out, image...)
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// maskInspect hides what looks secret among the environment variables of
// an indented inspect answer.
func maskInspect(lines []string) []string {
	out := slices.Clone(lines)
	in := false
	for i, l := range out {
		t := strings.TrimSpace(l)
		switch {
		case t == `"Env": [`:
			in = true
		case in && strings.HasPrefix(t, "]"):
			in = false
		case in:
			body, comma := strings.CutSuffix(t, ",")
			var kv string
			if json.Unmarshal([]byte(body), &kv) != nil {
				continue
			}
			if masked, hidden := explain.MaskEnv(kv); hidden {
				q, _ := json.Marshal(masked)
				out[i] = l[:len(l)-len(strings.TrimLeft(l, " "))] + string(q)
				if comma {
					out[i] += ","
				}
			}
		}
	}
	return out
}
