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
	modeInspect
)

// maxLogLines bounds the log lines kept for one container.
const maxLogLines = 5000

// detail is the open container's screen.
type detail struct {
	id, name string
	tty      bool
	mode     detailMode

	logs      []docker.LogLine
	logCh     chan logItem
	logGen    int
	logCancel context.CancelFunc
	logDone   bool
	logErr    error
	follow    bool
	logOff    int // lines scrolled up from the newest, when not following
	logFilter string

	inspect    []string // pretty JSON, one line each
	inspectErr error
	inspOff    int
	inspecting bool
}

type logItem struct {
	line docker.LogLine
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
	if c.Inspect != nil {
		m.detail.tty = c.Inspect.Config.Tty
	}
	return m.setMode(mode)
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

// startLogs follows the container's log from its last 1000 lines.
func (m *Model) startLogs() tea.Cmd {
	d := m.detail
	d.stop()
	d.logGen++
	d.logs, d.logDone, d.logErr = nil, false, nil
	ctx, cancel := context.WithCancel(m.ctx)
	d.logCancel = cancel
	ch := make(chan logItem, 4096)
	d.logCh = ch
	src, id, tty := m.src, d.id, d.tty
	go func() {
		defer close(ch)
		st, err := src.Logs(ctx, id, docker.LogOptions{Tail: 1000, Follow: true, TTY: tty})
		if err != nil {
			ch <- logItem{err: err}
			return
		}
		defer st.Close()
		go func() { <-ctx.Done(); st.Close() }()
		for {
			l, err := st.Next()
			if err != nil {
				if !errors.Is(err, io.EOF) && ctx.Err() == nil {
					ch <- logItem{err: err}
				}
				return
			}
			select {
			case ch <- logItem{line: l}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return waitLogs(ch, d.logGen)
}

// waitLogs waits for the next log lines and takes every line already
// waiting, so a burst costs one frame, not thousands.
func waitLogs(ch <-chan logItem, gen int) tea.Cmd {
	return func() tea.Msg {
		var lines []docker.LogLine
		take := func(it logItem, ok bool) (done bool, msg tea.Msg) {
			if !ok {
				return true, logMsg{gen: gen, lines: lines, done: true}
			}
			if it.err != nil {
				return true, logMsg{gen: gen, lines: lines, done: true, err: it.err}
			}
			lines = append(lines, it.line)
			return false, nil
		}
		it, ok := <-ch
		if done, msg := take(it, ok); done {
			return msg
		}
		for len(lines) < maxLogLines {
			select {
			case it, ok := <-ch:
				if done, msg := take(it, ok); done {
					return msg
				}
			default:
				return logMsg{gen: gen, lines: lines}
			}
		}
		return logMsg{gen: gen, lines: lines}
	}
}

func (d *detail) addLogs(ls []docker.LogLine) {
	if !d.follow && d.logFilter == "" {
		d.logOff += len(ls) // keep the same lines in view
	}
	d.logs = append(d.logs, ls...)
	if over := len(d.logs) - maxLogLines; over > 0 {
		d.logs = d.logs[over:]
	}
}

func (d *detail) filtered() []docker.LogLine {
	if d.logFilter == "" {
		return d.logs
	}
	f := strings.ToLower(d.logFilter)
	var out []docker.LogLine
	for _, l := range d.logs {
		if strings.Contains(strings.ToLower(l.Text), f) {
			out = append(out, l)
		}
	}
	return out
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

func (m Model) viewDetail(w, h int) string {
	d := m.detail
	c := m.snap.Find(d.id)
	if c == nil {
		return widget.Card(d.name, "", []string{"", style.S.Muted.Render("This container no longer exists. Press esc to go back.")}, w, h, true)
	}
	switch d.mode {
	case modeLogs:
		return m.viewLogs(c, w, h)
	case modeInspect:
		return m.viewInspect(w, h)
	}
	return m.viewOverview(c, w, h)
}

// modeStrip names the detail's views, the current one bold, for a card's
// info line.
func modeStrip(cur detailMode) string {
	names := []string{"o overview", "l logs", "i inspect"}
	var parts []string
	for i, n := range names {
		if detailMode(i) == cur {
			parts = append(parts, style.S.Bold.Render(n[2:]))
		} else {
			parts = append(parts, style.S.Muted.Render(n[2:]))
		}
	}
	return strings.Join(parts, style.S.Faint.Render(" · "))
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
			widget.Card(c.Name(), modeStrip(modeOverview), facts, ws[0], topH, true),
			m.happenedCard(c, findings, ws[1], topH))
	} else {
		need := len(m.findingLines(findings, widget.CardInner(w))) + widget.CardChrome + 4 // and a few events
		happenedH := max(topH/2, min(need, topH-layout.GapY-widget.CardChrome-4))
		happenedH = min(happenedH, topH-layout.GapY-widget.CardChrome-2)
		factsH := topH - happenedH - layout.GapY
		top = layout.Stack(
			widget.Card(c.Name(), modeStrip(modeOverview), facts, w, factsH, true),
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
				dot = style.FG(levelColor(f.Level)).Render("●") + " "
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

func (m Model) viewLogs(c *engine.Container, w, h int) string {
	d := m.detail
	inner := widget.CardInner(w)
	rows := widget.CardBody(h)
	lines := d.filtered()
	end := len(lines) - d.logOff
	if d.follow {
		end = len(lines)
	}
	start := max(0, end-rows)
	timeW := 8
	if inner < 60 {
		timeW = 0
	}
	body := make([]string, 0, rows)
	for _, l := range lines[start:max(start, end)] {
		gutter := " "
		if l.Stream == docker.Stderr {
			gutter = style.FG(style.C.Red).Render("▌")
		}
		t := ""
		if timeW > 0 {
			t = style.S.Faint.Render(l.Time.Local().Format("15:04:05")) + "  "
		}
		body = append(body, gutter+" "+t+style.S.Text.Render(sanitize(l.Text)))
	}
	if len(lines) == 0 {
		msg := "waiting for output…"
		switch {
		case d.logErr != nil:
			msg = "could not read logs: " + d.logErr.Error()
		case d.logFilter != "":
			msg = fmt.Sprintf("no lines contain %q", d.logFilter)
		case d.logDone:
			msg = "no output"
		}
		body = append(body, "", style.S.Muted.Render("  "+msg))
	}

	var info []string
	switch {
	case d.logDone:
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
	info = append(info, modeStrip(modeLogs))
	return widget.Card(c.Name()+" logs", strings.Join(info, sep()), body, w, h, true)
}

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
		for _, l := range d.inspect[d.inspOff:end] {
			body = append(body, jsonLine(l))
		}
	}
	info := style.S.Muted.Render("GET /containers/{id}/json")
	if len(d.inspect) > rows {
		info += sep() + style.S.Muted.Render(fmt.Sprintf("%d–%d of %d", d.inspOff+1, min(len(d.inspect), d.inspOff+rows), len(d.inspect)))
	}
	return widget.Card(d.name+" inspect", info+sep()+modeStrip(modeInspect), body, w, h, true)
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
