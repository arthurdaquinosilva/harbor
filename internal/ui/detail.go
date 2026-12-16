package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

type detailMode int

const (
	modeOverview detailMode = iota
	modeLogs
	modeInside
	modeFiles
	modeInspect
)

// maxLogLines bounds the log lines kept for one container.
const maxLogLines = 5000

// detail is the open container's screen.
type detail struct {
	id, name string
	mode     detailMode
	proj     string // the compose project whose merged logs these are, instead of a container

	logs      []logEntry
	sources   []*logSource
	logCh     chan logItem
	logGen    int
	logCtx    context.Context
	logCancel context.CancelFunc
	follow    bool
	logOff    int // lines scrolled up from the newest, when not following
	logFilter string
	logSeq    int64 // numbers the lines, to find one again after older ones go
	search    *logSearch

	inspect    []string // pretty JSON, one line each
	inspectErr error
	inspOff    int
	inspecting bool

	inside *inside
	files  *browser
	reveal bool // show secrets in the environment
}

// logSource is one container whose log is shown.
type logSource struct {
	id, name string
	tty      bool
	ended    bool
	again    bool      // it started again before its old stream ended
	last     time.Time // its newest line, to resume after
	err      error
}

// logEntry is a line and where it came from.
type logEntry struct {
	docker.LogLine
	from *logSource
	seq  int64
}

// logItem is a line from a source, or with done, the end of its stream.
type logItem struct {
	line docker.LogLine
	from *logSource
	done bool
	err  error
}

func (m *Model) openDetail(c *engine.Container, mode detailMode) tea.Cmd {
	if c == nil {
		return nil
	}
	if m.detail != nil {
		m.detail.stop()
	}
	m.detail = &detail{id: c.ID, name: c.Name(), follow: true}
	m.detail.sources = []*logSource{newLogSource(c)}
	return m.setMode(mode)
}

// openProjectLogs follows the logs of all of a project's containers.
func (m *Model) openProjectLogs(p *engine.Project) tea.Cmd {
	if p == nil {
		return nil
	}
	m.closeDetail()
	m.menu = nil
	m.detail = &detail{proj: p.Name, name: p.Name, follow: true}
	for _, c := range p.Containers {
		m.detail.sources = append(m.detail.sources, newLogSource(c))
	}
	return m.setMode(modeLogs)
}

func newLogSource(c *engine.Container) *logSource {
	s := &logSource{id: c.ID, name: c.Name()}
	if c.Inspect != nil {
		s.tty = c.Inspect.Config.Tty
	}
	return s
}

func (m *Model) closeDetail() {
	if m.detail != nil {
		m.detail.stop()
	}
	m.detail = nil
}

func (d *detail) stop() {
	if d.logCancel != nil {
		d.logCancel()
		d.logCancel = nil
	}
}

func (m *Model) setMode(mode detailMode) tea.Cmd {
	d := m.detail
	d.mode = mode
	switch {
	case mode == modeLogs && d.logCh == nil:
		return m.startLogs()
	case mode == modeInside:
		return m.openInside()
	case mode == modeFiles:
		return m.openFiles()
	case mode == modeInspect && d.inspect == nil && !d.inspecting:
		d.inspecting = true
		src, ctx, id := m.src, m.ctx, d.id
		return func() tea.Msg {
			_, raw, err := src.Inspect(ctx, id)
			return inspectMsg{id, raw, err}
		}
	}
	return nil
}

// refreshDetailLayout keeps scroll positions valid after a resize.
func (m *Model) refreshDetailLayout() {
	if d := m.detail; d != nil {
		d.inspOff = max(0, min(d.inspOff, len(d.inspect)-m.inspectRows()))
	}
}

// logTail is how many past lines to start from, shared among the sources.
const logTail = 1000

// startLogs follows every source's log from its last lines.
func (m *Model) startLogs() tea.Cmd {
	d := m.detail
	d.stop()
	d.logGen++
	d.logs = nil
	d.logCtx, d.logCancel = context.WithCancel(m.ctx)
	d.logCh = make(chan logItem, 4096)
	for _, s := range d.sources {
		go followLog(d.logCtx, m.src, s, s.id, docker.LogOptions{Tail: max(100, logTail/len(d.sources)), Follow: true, TTY: s.tty}, d.logCh)
	}
	return waitLogs(d.logCtx, d.logCh, d.logGen)
}

// followLog sends a container's log lines to ch until its stream ends,
// then says so.
func followLog(ctx context.Context, src engine.Source, from *logSource, id string, o docker.LogOptions, ch chan<- logItem) {
	send := func(it logItem) bool {
		it.from = from
		select {
		case ch <- it:
			return true
		case <-ctx.Done():
			return false
		}
	}
	st, err := src.Logs(ctx, id, o)
	if err != nil {
		send(logItem{done: true, err: err})
		return
	}
	defer st.Close()
	stop := context.AfterFunc(ctx, func() { st.Close() })
	defer stop()
	for {
		l, err := st.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			send(logItem{done: true, err: err})
			return
		}
		if !send(logItem{line: l}) {
			return
		}
	}
}

// waitLogs waits for the next log lines and takes every line already
// waiting, so a burst costs one frame, not thousands.
func waitLogs(ctx context.Context, ch <-chan logItem, gen int) tea.Cmd {
	return func() tea.Msg {
		var items []logItem
		select {
		case it := <-ch:
			items = append(items, it)
		case <-ctx.Done():
			return nil
		}
		for len(items) < maxLogLines {
			select {
			case it := <-ch:
				items = append(items, it)
			default:
				return logMsg{gen: gen, items: items}
			}
		}
		return logMsg{gen: gen, items: items}
	}
}

// resume follows a source again from its newest line.
func (m *Model) resume(s *logSource) {
	s.ended, s.again, s.err = false, false, nil
	ctx, src, id, ch := m.detail.logCtx, m.src, s.id, m.detail.logCh
	o := docker.LogOptions{Tail: logTail, Follow: true, TTY: s.tty, Since: s.last}
	go func() {
		// A container new to the project has not been inspected yet, and
		// its log cannot be read without knowing whether it has a TTY.
		if j, _, err := src.Inspect(ctx, id); err == nil {
			o.TTY = j.Config.Tty
		}
		followLog(ctx, src, s, id, o, ch)
	}()
}

// resumeLogs follows the open log again when its container starts again:
// the engine ends a log's stream when the container stops. A container new
// to the project joins its logs.
func (m *Model) resumeLogs(es []docker.Event) tea.Cmd {
	d := m.detail
	if d == nil || d.logCh == nil || m.replay != nil {
		return nil
	}
	for _, e := range es {
		if e.Type != "container" || e.Action != "start" {
			continue
		}
		var s *logSource
		for _, o := range d.sources {
			if o.id == e.Actor.ID {
				s = o
			}
		}
		switch {
		case s != nil && s.ended:
			m.resume(s)
		case s != nil:
			s.again = true
		case d.proj != "" && e.Actor.Attributes[engine.LabelProject] == d.proj:
			s = &logSource{id: e.Actor.ID, name: e.Actor.Attributes["name"]}
			d.sources = append(d.sources, s)
			m.resume(s)
		}
	}
	return nil // the open waitLogs receives what they say
}

// logEnded reports whether every source's stream has ended.
func (d *detail) logEnded() bool {
	for _, s := range d.sources {
		if !s.ended {
			return false
		}
	}
	return true
}

func (d *detail) logErr() error {
	for _, s := range d.sources {
		if s.err != nil {
			return s.err
		}
	}
	return nil
}

func (m *Model) addLogs(items []logItem) {
	d := m.detail
	n, sorted := 0, true
	for _, it := range items {
		if it.done {
			it.from.ended, it.from.err = true, it.err
			if it.from.again {
				m.resume(it.from)
			}
			continue
		}
		if t := it.line.Time; t.After(it.from.last) {
			it.from.last = t
		}
		if k := len(d.logs); k > 0 && it.line.Time.Before(d.logs[k-1].Time) {
			sorted = false
		}
		d.logSeq++
		e := logEntry{it.line, it.from, d.logSeq}
		d.logs = append(d.logs, e)
		if d.passes(e) {
			n++
		}
	}
	if !sorted && len(d.sources) > 1 { // streams arrive side by side
		sort.SliceStable(d.logs, func(i, j int) bool { return d.logs[i].Time.Before(d.logs[j].Time) })
	}
	if !d.follow {
		d.logOff += n // keep the same lines in view
	}
	if over := len(d.logs) - maxLogLines; over > 0 {
		d.logs = d.logs[over:]
	}
}

func (d *detail) filtered() []logEntry {
	if d.logFilter == "" {
		return d.logs
	}
	var out []logEntry
	for _, l := range d.logs {
		if d.passes(l) {
			out = append(out, l)
		}
	}
	return out
}

// passes reports whether the filter lets l by.
func (d *detail) passes(l logEntry) bool {
	if d.logFilter == "" {
		return true
	}
	f := strings.ToLower(d.logFilter)
	return strings.Contains(strings.ToLower(l.Text), f) || (d.proj != "" && strings.Contains(strings.ToLower(l.from.name), f))
}

// scrollLogs moves up (positive up) through the log, following again on
// reaching the end.
func (d *detail) scrollLogs(up, rows int) {
	n := len(d.filtered())
	d.logOff = max(0, min(d.logOff+up, n-rows))
	d.follow = d.logOff == 0
}

func (d *detail) setInspect(raw []byte, err error) {
	d.inspecting = false
	d.inspectErr = err
	if err != nil {
		return
	}
	var b bytes.Buffer
	if json.Indent(&b, raw, "", "  ") != nil {
		b.Reset()
		b.Write(raw)
	}
	d.inspect = strings.Split(b.String(), "\n")
}

// ------------------------------------------------------------- geometry ---

func (m Model) bodySize() (int, int) { return chrome.BodySize(m.w, m.h) }

func (m Model) logRows() int {
	_, bh := m.bodySize()
	return max(0, widget.CardBody(bh))
}

func (m Model) inspectRows() int { return m.logRows() }

// ---------------------------------------------------------------- views ---

func (m Model) goneText() string {
	if m.rewound() {
		return "This container did not exist at " + m.snap.Time.Local().Format("15:04:05") + ". Press ] to go forward, or esc to return to live."
	}
	return "This container no longer exists. Press esc to go back."
}

func (m Model) viewDetail(w, h int) string {
	d := m.detail
	if d.proj != "" {
		return m.viewLogs(w, h)
	}
	c := m.snap.Find(d.id)
	if c == nil {
		return widget.Card(d.name, "", []string{"", style.S.Muted.Render(m.goneText())}, w, h, true)
	}
	switch d.mode {
	case modeLogs:
		return m.viewLogs(w, h)
	case modeInside:
		return m.viewInside(w, h)
	case modeFiles:
		return m.viewFiles(w, h)
	case modeInspect:
		return m.viewInspect(w, h)
	}
	return m.viewOverview(c, w, h)
}

// modeNames are a container's views, in order, each after its key.
var modeNames = []string{"o overview", "l logs", "n inside", "b files", "i inspect"}

// modeStrip names the views with their keys, the current one in bold.
// Its text is modeStripText, which a click looks for.
func modeStrip(cur detailMode) string {
	var parts []string
	for i, n := range modeNames {
		key, name, _ := strings.Cut(n, " ")
		if detailMode(i) == cur {
			parts = append(parts, style.S.Key.Render(key)+" "+style.S.Bold.Render(name))
		} else {
			parts = append(parts, style.S.Key.Render(key)+" "+style.S.Muted.Render(name))
		}
	}
	return strings.Join(parts, style.S.Faint.Render(modeSep))
}

const modeSep = " · "

// withModes adds the strip to a card's info, for a card of width w titled
// title: with the keys if they fit, otherwise the names alone, otherwise
// not at all. What info says comes first, and is never dropped for it.
func withModes(cur detailMode, title, info string, w int) string {
	room := w - layout.Width(title) - 8 // the corners, and a space around both
	var names []string
	for i, n := range modeNames {
		_, name, _ := strings.Cut(n, " ")
		if detailMode(i) == cur {
			names = append(names, style.S.Bold.Render(name))
		} else {
			names = append(names, style.S.Muted.Render(name))
		}
	}
	for _, strip := range []string{modeStrip(cur), strings.Join(names, style.S.Faint.Render(modeSep))} {
		s := strip
		if info != "" {
			s = info + sep() + strip
		}
		if layout.Width(s) <= room {
			return s
		}
	}
	return info
}

var modeStripText = strings.Join(modeNames, modeSep)

// modeAt is the view whose name is under column x of a line of the
// screen, if the line shows the strip.
func modeAt(line string, x int) (detailMode, bool) {
	plain := ansi.Strip(line)
	i := strings.Index(plain, modeStripText)
	if i < 0 {
		return 0, false
	}
	col := layout.Width(plain[:i])
	for m, n := range modeNames {
		if x >= col && x < col+len(n) {
			return detailMode(m), true
		}
		col += len(n) + len(modeSep)
	}
	return 0, false
}

// nextMode is the view after the current one, or before it.
func (m *Model) nextMode(d int) tea.Cmd {
	n := len(modeNames)
	return m.setMode(detailMode((int(m.detail.mode) + d + n) % n))
}

func (m Model) viewOverview(c *engine.Container, w, h int) string {
	statsH := 0
	if c.Sampled && h >= 28 {
		statsH = min(12, max(9, h/3))
	}
	topH := h
	if statsH > 0 {
		topH = h - statsH - layout.GapY
	}
	facts := m.factLines(c)
	findings := explain.Container(c, m.containerEvents(c.ID), m.snap)

	var top string
	if w >= 110 {
		ws := layout.Split(w, 0.45, 0.55)
		top = layout.Row(
			widget.Card(c.Name(), withModes(modeOverview, c.Name(), "", ws[0]), facts, ws[0], topH, true),
			m.happenedCard(c, findings, ws[1], topH))
	} else {
		need := len(m.findingLines(findings, widget.CardInner(w))) + widget.CardChrome + 4 // and a few events
		happenedH := max(topH/2, min(need, topH-layout.GapY-widget.CardChrome-4))
		happenedH = min(happenedH, topH-layout.GapY-widget.CardChrome-2)
		factsH := topH - happenedH - layout.GapY
		top = layout.Stack(
			widget.Card(c.Name(), withModes(modeOverview, c.Name(), "", w), facts, w, factsH, true),
			m.happenedCard(c, findings, w, happenedH))
	}
	if statsH == 0 {
		return top
	}
	return layout.Stack(top, m.statCards(c, w, statsH))
}

// factLines describes a container's configuration as label–value rows.
func (m Model) factLines(c *engine.Container) []string {
	j := c.Inspect
	kv := func(label, value string) string {
		return style.S.Muted.Render(layout.Fit(label, 12)) + value
	}
	st := style.FG(stateColor(c.State, exitCode(c))).Render(c.State)
	lines := []string{kv("Image", style.S.Text.Render(sanitize(shortImage(c.Image))))}
	if j == nil {
		return append(lines, kv("State", st), kv("ID", style.S.Subtle.Render(docker.ShortID(c.ID))))
	}
	cmd := sanitize(strings.TrimSpace(strings.Join(append([]string{j.Path}, j.Args...), " ")))
	lines = append(lines, kv("Command", style.S.Subtle.Render(format.Truncate(cmd, 200))))
	switch {
	case j.State.Running && !j.State.Restarting:
		st += style.S.Muted.Render(" · up " + format.Uptime(m.now().Sub(j.State.StartedAt)))
	case !j.State.FinishedAt.IsZero() && j.State.FinishedAt.Year() > 1:
		st += style.S.Muted.Render(fmt.Sprintf(" · exit %d, %s", j.State.ExitCode, format.Ago(j.State.FinishedAt, m.now())))
	}
	if j.State.Health != nil {
		st += style.S.Muted.Render(" · ") + style.FG(healthColor(j.State.Health.Status)).Render(j.State.Health.Status)
	}
	lines = append(lines, kv("State", st))
	policy := j.HostConfig.RestartPolicy.Name
	if policy == "" {
		policy = "no"
	}
	restarts := style.S.Subtle.Render(fmt.Sprint(j.RestartCount))
	if j.RestartCount > 0 {
		restarts = style.FG(style.C.Yellow).Render(fmt.Sprint(j.RestartCount))
	}
	lines = append(lines, kv("Restarts", restarts+style.S.Muted.Render(" · policy "+policy)))

	cpu := style.S.Muted.Render(fmt.Sprintf("no limit: may use all %d CPUs", m.snap.Info.NCPU))
	if l := j.HostConfig.CPULimit(); l > 0 {
		cpu = style.S.Subtle.Render(coresText(l)+" CPUs") + style.S.Muted.Render(" ("+explain.CPUFile(m.snap.Info.CgroupVersion)+" quota)")
	}
	mem := style.S.Muted.Render("no limit: may use all " + format.Bytes(m.snap.Info.MemTotal))
	if j.HostConfig.Memory > 0 {
		mem = style.S.Subtle.Render(format.Bytes(uint64(j.HostConfig.Memory))) + style.S.Muted.Render(" ("+explain.MemFile(m.snap.Info.CgroupVersion)+")")
	}
	lines = append(lines, "", kv("CPU limit", cpu), kv("Memory", mem))

	nets := make([]string, 0, len(j.NetworkSettings.Networks))
	for name, n := range j.NetworkSettings.Networks {
		s := style.S.Subtle.Render(name)
		if n.IPAddress != "" {
			s += style.S.Muted.Render("  " + n.IPAddress)
		}
		nets = append(nets, s)
	}
	sort.Strings(nets)
	lines = append(lines, "")
	if len(nets) == 0 {
		nets = []string{style.S.Muted.Render(j.HostConfig.NetworkMode)}
	}
	for i, n := range nets {
		label := ""
		if i == 0 {
			label = "Network"
		}
		lines = append(lines, kv(label, n))
	}
	ports := portLines(c)
	for i, p := range ports {
		label := ""
		if i == 0 {
			label = "Ports"
		}
		lines = append(lines, kv(label, p))
	}
	for i, mt := range c.Mounts {
		label := ""
		if i == 0 {
			label = "Mounts"
		}
		src := mt.Name
		if mt.Type != "volume" {
			src = mt.Source
		}
		mode := ""
		if !mt.RW {
			mode = style.S.Muted.Render(" (read-only)")
		}
		lines = append(lines, kv(label, style.S.Subtle.Render(src)+style.S.Muted.Render(" → ")+style.S.Text.Render(mt.Destination)+
			style.S.Muted.Render("  "+mt.Type)+mode))
	}
	lines = append(lines, "")
	if j.State.Pid > 0 {
		lines = append(lines, kv("PID", style.S.Subtle.Render(fmt.Sprint(j.State.Pid))+style.S.Muted.Render(" on "+machine(m.snap.Info)+", 1 inside")))
	}
	lines = append(lines, kv("ID", style.S.Subtle.Render(docker.ShortID(c.ID))))
	if j.GraphDriver.Name != "" {
		lines = append(lines, kv("Filesystem", style.S.Subtle.Render(j.GraphDriver.Name)+style.S.Muted.Render(" (layers + writable)")))
	}
	return lines
}

// portLines explains each published port: where it listens on the host
// and where traffic goes inside.
func portLines(c *engine.Container) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range c.Ports {
		if p.PublicPort == 0 {
			continue
		}
		ip := p.IP
		if ip == "" || ip == "::" {
			ip = "0.0.0.0"
		}
		s := style.S.Text.Render(fmt.Sprintf("%s:%d", ip, p.PublicPort)) + style.S.Muted.Render(" → ") +
			style.S.Subtle.Render(fmt.Sprintf("%d/%s", p.PrivatePort, p.Type))
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, p := range c.Ports {
		if p.PublicPort == 0 {
			s := style.S.Subtle.Render(fmt.Sprintf("%d/%s", p.PrivatePort, p.Type)) + style.S.Muted.Render(" exposed, not published")
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

func healthColor(s string) (c styleColor) {
	switch s {
	case "healthy":
		return style.C.Green
	case "unhealthy":
		return style.C.Red
	}
	return style.C.Yellow
}

func exitCode(c *engine.Container) int {
	if c.Inspect != nil {
		return c.Inspect.State.ExitCode
	}
	if c.State == "exited" && !strings.HasPrefix(c.Status, "Exited (0)") {
		return 1
	}
	return 0
}

func machine(i docker.Info) string {
	if i.Name != "" {
		return i.Name
	}
	return "the engine's machine"
}

// findingLines renders findings: a coloured dot and title, then the
// explanation, muted.
func (m Model) findingLines(fs []explain.Finding, inner int) []string {
	var body []string
	for i, f := range fs {
		if i > 0 {
			body = append(body, "")
		}
		for k, l := range format.Wrap(sanitize(f.Title), inner-2) {
			dot := "  "
			if k == 0 {
				mark, c := levelMark(f.Level)
				dot = style.FG(c).Render(mark) + " "
			}
			body = append(body, dot+style.S.Bold.Render(l))
		}
		for _, l := range format.Wrap(sanitize(f.Detail), inner-2) {
			body = append(body, "  "+style.S.Muted.Render(l))
		}
	}
	return body
}

// happenedCard explains the container's state and lists its recent events.
func (m Model) happenedCard(c *engine.Container, fs []explain.Finding, w, h int) string {
	inner := widget.CardInner(w)
	body := m.findingLines(fs, inner)
	evs := m.containerEvents(c.ID)
	if room := widget.CardBody(h) - len(body) - 3; room > 0 && len(evs) > 0 {
		body = append(body, "", style.S.Title.Render("Recent events"))
		if len(evs) > room {
			evs = evs[len(evs)-room:]
		}
		for i := len(evs) - 1; i >= 0; i-- {
			body = append(body, eventLine(evs[i], m.events, m.now(), false, inner))
		}
	}
	return widget.Card("What happened", "", body, w, h, false)
}

// sourceColors tell a project's containers apart in their merged logs;
// red and yellow keep their meaning.
func sourceColor(i int) styleColor {
	c := style.C
	return []styleColor{c.Cyan, c.Purple, c.Green, c.Blue, c.Orange, c.Teal, c.Pink}[i%7]
}

// logEnd is where a followed log ends: at its newest line, or while
// rewound, at the last one written by the moment shown.
func (m Model) logEnd(lines []logEntry) int {
	if !m.rewound() {
		return len(lines)
	}
	return sort.Search(len(lines), func(i int) bool { return lines[i].Time.After(m.snap.Time) })
}

func (m Model) viewLogs(w, h int) string {
	d := m.detail
	inner := widget.CardInner(w)
	rows := widget.CardBody(h)
	lines := d.filtered()
	end := len(lines) - d.logOff
	if d.follow {
		end = m.logEnd(lines)
	}
	start := max(0, end-rows)
	stamp := m.stamp
	if inner < 60 {
		stamp = stampNone
	}
	nameW := 0
	names := map[*logSource]string{}
	if d.proj != "" {
		for _, s := range d.sources {
			nameW = max(nameW, min(16, layout.Width(m.serviceName(s))))
		}
		for i, s := range d.sources {
			names[s] = style.FG(sourceColor(i)).Render(layout.Fit(m.serviceName(s), nameW)) + "  "
		}
	}
	body := make([]string, 0, rows)
	for _, l := range lines[start:max(start, end)] {
		t := stamp.format(l.Time)
		if t != "" {
			t = style.S.Faint.Render(t) + "  "
		}
		text := sanitize(l.Text)
		if d.search != nil {
			text = d.search.highlight(text, l.seq == d.search.at)
		} else {
			text = style.S.Text.Render(text)
		}
		body = append(body, gutter(l)+" "+t+names[l.from]+text)
	}
	if len(lines) > 0 && end == 0 {
		body = append(body, "", style.S.Muted.Render("  it had written nothing by then that harbor has: the oldest line here is from "+lines[0].Time.Local().Format("15:04:05")))
	}
	if len(lines) == 0 {
		msg := "waiting for output…"
		switch {
		case d.logErr() != nil:
			msg = "could not read logs: " + sanitize(d.logErr().Error())
		case d.logFilter != "":
			msg = fmt.Sprintf("no lines contain %q", d.logFilter)
		case d.logEnded():
			msg = "no output"
		}
		body = append(body, "", style.S.Muted.Render("  "+msg))
	}

	var info []string
	if s := d.search; s != nil {
		hits, cur := s.hits(m.shownLog())
		found := fmt.Sprintf(" %d of %d", cur+1, len(hits))
		if len(hits) == 0 {
			found = " not found"
		}
		info = append(info, style.FG(style.C.Yellow).Render(sanitize(s.text))+style.S.Muted.Render(found))
	}
	switch {
	case m.rewound() && d.follow:
		info = append(info, style.FG(style.C.Purple).Render("◀")+style.S.Muted.Render(" up to "+m.snap.Time.Local().Format("15:04:05")))
	case d.logEnded():
		info = append(info, style.S.Muted.Render("ended"))
	case d.follow:
		info = append(info, style.FG(style.C.Green).Render("●")+style.S.Muted.Render(" following"))
	default:
		info = append(info, style.FG(style.C.Yellow).Render("‖")+style.S.Muted.Render(fmt.Sprintf(" %d lines up", d.logOff)))
	}
	info = append(info, style.S.Muted.Render(format.Count(float64(len(lines)))+" lines"))
	if d.logFilter != "" {
		info = append(info, style.S.Muted.Render("filter ")+style.FG(style.C.Yellow).Render(d.logFilter))
	}
	title := sanitize(d.name) + " logs"
	if d.proj != "" {
		info = append(info, style.S.Muted.Render(fmt.Sprintf("%d containers", len(d.sources))))
		return widget.Card(title, strings.Join(info, sep()), body, w, h, true)
	}
	return widget.Card(title, withModes(modeLogs, title, strings.Join(info, sep()), w), body, w, h, true)
}

// serviceName is a container's name in its project's logs, without the
// project's own name in front: shop-api-1 is api-1.
func (m Model) serviceName(s *logSource) string {
	n := sanitize(s.name)
	for _, sep := range []string{"-", "_"} {
		if rest, ok := strings.CutPrefix(n, m.detail.proj+sep); ok {
			return rest
		}
	}
	return n
}

// Sanitize is sanitize, for what harbor prints without the UI.
func Sanitize(s string) string { return sanitize(s) }

// sanitize makes text from the engine safe to draw on one line: it drops
// terminal escapes (colours, cursor movement), which would corrupt the
// frame, expands tabs and marks line breaks with ⏎.
func sanitize(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, unsafeRune) {
		return s
	}
	var b strings.Builder
	const (
		text = iota
		esc  // after ESC
		csi  // ESC [ … final byte
		osc  // ESC ] … BEL or ESC \
	)
	state := text
	for i, r := range s {
		switch state {
		case esc:
			switch r {
			case '[':
				state = csi
			case ']', 'P', '_', '^': // OSC, DCS, APC, PM: strings to BEL or ST
				state = osc
			default:
				state = text // a two-character sequence: ESC and r
			}
			continue
		case csi:
			if r >= 0x40 && r <= 0x7e {
				state = text
			}
			continue
		case osc:
			if r == 0x07 || (r == '\\' && i > 0 && s[i-1] == 0x1b) {
				state = text
			}
			continue
		}
		switch {
		case r == 0x1b:
			state = esc
		case r == 0x9b: // the one-character CSI
			state = csi
		case r == '\t':
			b.WriteString("    ")
		case r == '\n':
			b.WriteString(" ⏎ ")
		case r == utf8.RuneError:
			b.WriteRune('\uFFFD') // an invalid byte: shown, never sent raw
		case unsafeRune(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// unsafeRune reports whether r would act on the terminal or reorder the
// text around it instead of showing: C0 and C1 controls, DEL, and the
// bidirectional overrides and isolates (as in "Trojan Source").
func unsafeRune(r rune) bool {
	return r < 0x20 || (r >= 0x7f && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

func (m Model) viewInspect(w, h int) string {
	d := m.detail
	rows := widget.CardBody(h)
	var body []string
	switch {
	case d.inspectErr != nil:
		body = []string{"", style.S.Muted.Render("could not inspect: " + d.inspectErr.Error())}
	case d.inspect == nil:
		body = []string{"", style.S.Muted.Render("reading GET /containers/" + docker.ShortID(d.id) + "/json …")}
	default:
		end := min(len(d.inspect), d.inspOff+rows)
		lines := d.inspect
		if !d.reveal {
			lines = maskInspect(lines)
		}
		for _, l := range lines[d.inspOff:end] {
			body = append(body, jsonLine(l))
		}
	}
	info := style.S.Muted.Render("GET /containers/{id}/json")
	if len(d.inspect) > rows {
		info += sep() + style.S.Muted.Render(fmt.Sprintf("%d–%d of %d", d.inspOff+1, min(len(d.inspect), d.inspOff+rows), len(d.inspect)))
	}
	return widget.Card(d.name+" inspect", withModes(modeInspect, d.name+" inspect", info, w), body, w, h, true)
}

// jsonLine mutes an indented JSON line's key, so values stand out.
func jsonLine(l string) string {
	trim := strings.TrimLeft(l, " ")
	indent := l[:len(l)-len(trim)]
	if strings.HasPrefix(trim, `"`) {
		if i := strings.Index(trim, `": `); i > 0 {
			return indent + style.S.Muted.Render(trim[:i+2]) + " " + style.S.Text.Render(trim[i+3:])
		}
	}
	return indent + style.S.Subtle.Render(trim)
}

// eventLine is one event: when, about what, and what it means.
func eventLine(e docker.Event, all []docker.Event, now time.Time, withSubject bool, w int) string {
	text, lvl := explain.EventIn(e, all)
	when := e.When().Local().Format("15:04:05")
	if now.Sub(e.When()) > 20*time.Hour {
		when = e.When().Local().Format("Jan 02 ")
	}
	s := style.S.Faint.Render(when) + "  " + style.FG(levelColor(lvl)).Render("●") + " "
	if withSubject {
		s += style.S.Subtle.Render(layout.Fit(explain.Subject(e), 14)) + "  "
	}
	return layout.Fit(s+style.S.Text.Render(sanitize(text)), w)
}
