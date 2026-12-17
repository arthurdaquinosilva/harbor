package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// containersLayout splits the body between the table and the selected
// container's cards. Both drawing and mouse hit-testing use it.

// Columns of the containers table.
const (
	ccState = iota
	ccName
	ccImage
	ccCpu
	ccCpuBar
	ccMem
	ccMemBar
	ccLimit
	ccNet
	ccDisk
	ccPorts
	ccStatus
)

func (m Model) containersLayout(w, h int) (happH, tableH, cardsH int) {
	if happH = m.happeningH(w, h); happH > 0 {
		h -= happH + layout.GapY
	}
	if h < 21 {
		return happH, h, 0
	}
	need := widget.CardChrome + 1 + max(len(m.rowIDs), 2)
	tableH = max(min(need, h*3/5), h-layout.GapY-16) // cards stop growing at 16 rows
	tableH = min(tableH, h-layout.GapY-9)            // and never shrink below 9
	return happH, tableH, h - tableH - layout.GapY
}

func (m Model) containerRows() int {
	bw, bh := m.bodySize()
	_, tableH, _ := m.containersLayout(bw, bh)
	return widget.TableRows(tableH, 0)
}

// containerTableGeometry is the screen row of the first table row and how
// many rows show.
func (m Model) containerTableGeometry() (first, rows int) {
	bw, bh := m.bodySize()
	first = chrome.Top + widget.CardTop + 1 // the card's top, column titles
	if happH, _, _ := m.containersLayout(bw, bh); happH > 0 {
		first += happH + layout.GapY
	}
	return first, m.containerRows()
}

func (m Model) viewContainers(w, h int) string {
	happH, tableH, cardsH := m.containersLayout(w, h)
	var parts []string
	if happH > 0 {
		parts = append(parts, m.happeningCard(w, happH))
	}
	parts = append(parts, m.containerTable(w, tableH))
	if cardsH > 0 {
		c, p := m.selected(), m.selectedProject()
		switch {
		case p != nil:
			parts = append(parts, m.projectCards(p, w, cardsH))
		case c == nil:
			parts = append(parts, widget.Card("Usage", "", []string{"", style.S.Muted.Render("No container selected.")}, w, cardsH, false))
		case !c.Sampled:
			parts = append(parts, m.stoppedCard(c, w, cardsH))
		default:
			parts = append(parts, m.statCards(c, w, cardsH))
		}
	}
	return layout.Stack(parts...)
}

func (m Model) containerTable(w, h int) string {
	rows := m.rowList
	ncpu := m.snap.Info.NCPU
	cols := []widget.Column{
		{ID: ccState, Width: 1, Prio: 0},
		{ID: ccName, Title: "NAME", Width: 12, Flex: true},
		{ID: ccImage, Title: "IMAGE", Width: 16, Prio: 4},
		{ID: ccCpu, Title: "CPU", Width: 5, Right: true},
		{ID: ccCpuBar, Width: 8, Prio: 6},
		{ID: ccMem, Title: "MEMORY", Width: 8, Right: true}, // room for "MEMORY ▼"
		{ID: ccMemBar, Width: 8, Prio: 5},
		{ID: ccLimit, Title: "LIMIT", Width: 6, Right: true, Prio: 7},
		{ID: ccNet, Title: "NET I/O", Width: 7, Right: true, Prio: 8},
		{ID: ccDisk, Title: "DISK I/O", Width: 8, Right: true, Prio: 8},
		{ID: ccPorts, Title: "PORTS", Width: 11, Prio: 9},
		{ID: ccStatus, Title: "STATUS", Width: 26, Prio: 1},
	}
	if s := m.sortBy; s != sortName {
		for i := range cols {
			if (s == sortCPU && cols[i].ID == ccCpu) || (s == sortMem && cols[i].ID == ccMem) {
				cols[i].Active = true
				cols[i].Title += " ▼"
			}
		}
	}
	cell := func(i int, col widget.Column, sel bool) string {
		if p := rows[i].proj; p != nil {
			return m.projectCell(p, col, sel)
		}
		c := rows[i].c
		paint := func(s string, color lipgloss.Color) string {
			if sel {
				return s
			}
			return style.FG(color).Render(s)
		}
		switch col.ID {
		case ccState:
			return paint(stateGlyph(c), stateColor(c.State, exitCode(c)))
		case ccName:
			if rows[i].nested {
				return paint("  "+sanitize(c.Name()), style.C.Text)
			}
			return paint(sanitize(c.Name()), style.C.Text)
		case ccImage:
			return paint(format.Truncate(shortImage(c.Image), col.Width), style.C.Muted)
		case ccCpu:
			if !c.Primed {
				return paint(dash, style.C.Faint)
			}
			return paint(format.Percent(c.CPU*100), cpuColor(c.CPUFrac(ncpu)))
		case ccCpuBar:
			if !c.Primed {
				return ""
			}
			if sel {
				return widget.PlainBar(c.CPUFrac(ncpu), col.Width)
			}
			return widget.Bar(c.CPUFrac(ncpu), col.Width, cpuColor(c.CPUFrac(ncpu)))
		case ccMem:
			if !c.Sampled {
				return paint(dash, style.C.Faint)
			}
			return paint(format.BytesShort(c.Mem), style.C.Text)
		case ccMemBar:
			if !c.Sampled {
				return ""
			}
			if sel {
				return widget.PlainBar(c.MemFrac(), col.Width)
			}
			return widget.Bar(c.MemFrac(), col.Width, style.Severity(c.MemFrac()))
		case ccLimit:
			if !c.MemLimitSet {
				return paint(dash, style.C.Faint)
			}
			return paint(format.BytesShort(c.MemLimit), style.C.Muted)
		case ccNet:
			if !c.Primed {
				return ""
			}
			return paint(format.RateShort(c.RxBps+c.TxBps), style.C.Subtle)
		case ccDisk:
			if !c.Primed {
				return ""
			}
			return paint(format.RateShort(c.ReadBps+c.WriteBps), style.C.Subtle)
		case ccPorts:
			return paint(portsShort(c), style.C.Muted)
		case ccStatus:
			s, color := m.statusText(c)
			return paint(s, color)
		}
		return ""
	}
	_, running := 0, 0
	for _, c := range m.snap.Containers {
		if c.Running() {
			running++
		}
	}
	info := style.S.Subtle.Render(strconv.Itoa(len(m.snap.Containers))) + style.S.Muted.Render(" containers") + sep() +
		style.FG(style.C.Green).Render(strconv.Itoa(running)) + style.S.Muted.Render(" running")
	if m.runOnly {
		info += sep() + style.S.Muted.Render("hiding stopped")
	}
	empty := "No containers. Start one: docker run -d -p 8080:80 nginx"
	if m.filter != "" {
		empty = fmt.Sprintf("No container matches %q.", m.filter)
	}
	t := widget.Table{Columns: cols, Rows: len(rows), Cell: cell, Cursor: m.ccur, Empty: empty}
	return t.Render("Containers", info, w, h, true)
}

// shortImage drops the default registry Podman spells out:
// docker.io/library/nginx:1.29 is nginx:1.29.
func shortImage(s string) string {
	s = strings.TrimPrefix(s, "docker.io/")
	return strings.TrimPrefix(s, "library/")
}

// stateGlyph is a dot for running containers and a ring for the rest.
func stateGlyph(c *engine.Container) string {
	switch c.State {
	case "running":
		return "●"
	case "restarting":
		return "↻"
	case "paused":
		return "‖"
	}
	return "○"
}

// statusText is the short status column: uptime, or why it stopped.
func (m Model) statusText(c *engine.Container) (string, lipgloss.Color) {
	j := c.Inspect
	if j == nil {
		return sanitize(strings.ToLower(c.Status)), style.C.Muted
	}
	now := m.now()
	switch {
	case j.State.Restarting:
		why := fmt.Sprintf("exit %d", j.State.ExitCode)
		if j.State.OOMKilled {
			why = "OOM"
		}
		return fmt.Sprintf("restarting · %s ×%d", why, j.RestartCount), style.C.Red
	case j.State.Paused:
		return "paused", style.C.Yellow
	case j.State.Running:
		s := "up " + format.Uptime(now.Sub(j.State.StartedAt))
		color := style.C.Muted
		if h := j.State.Health; h != nil && h.Status != "healthy" {
			s += " · " + h.Status
			color = healthColor(h.Status)
		}
		if j.RestartCount > 0 {
			s += fmt.Sprintf(" · %d restarts", j.RestartCount)
			color = style.C.Yellow
		}
		return s, color
	case j.State.Status == "created":
		return "created", style.C.Muted
	case j.State.Dead:
		return "dead", style.C.Red
	}
	why := fmt.Sprintf("exit %d", j.State.ExitCode)
	if j.State.OOMKilled {
		why = "OOM-killed"
	}
	color := style.C.Red
	if j.State.ExitCode == 0 && !j.State.OOMKilled {
		color = style.C.Muted
	}
	return why + " · " + format.Ago(j.State.FinishedAt, now), color
}

// portsShort lists published ports compactly: "8080→80 3000".
func portsShort(c *engine.Container) string {
	var parts []string
	seen := map[string]bool{}
	for _, p := range c.Ports {
		if p.PublicPort == 0 {
			continue
		}
		s := fmt.Sprintf("%d→%d", p.PublicPort, p.PrivatePort)
		if p.PublicPort == p.PrivatePort {
			s = strconv.Itoa(int(p.PublicPort))
		}
		if !seen[s] {
			seen[s] = true
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

// statCards are the selected container's live CPU, memory, network and
// disk cards; narrow terminals keep CPU and memory.
func (m Model) statCards(c *engine.Container, w, h int) string {
	if w >= 120 {
		ws := layout.Split(w, 0.25, 0.25, 0.25, 0.25)
		return layout.Row(m.cpuCard(c, ws[0], h), m.memCard(c, ws[1], h), m.netCard(c, ws[2], h), m.diskCard(c, ws[3], h))
	}
	ws := layout.Split(w, 0.5, 0.5)
	return layout.Row(m.cpuCard(c, ws[0], h), m.memCard(c, ws[1], h))
}

func (m Model) graphRows(h, used int) int { return max(0, widget.CardBody(h)-used) }

func (m Model) cpuCard(c *engine.Container, w, h int) string {
	inner := widget.CardInner(w)
	ncpu := m.snap.Info.NCPU
	f := c.CPUFrac(ncpu)
	limit := c.CPULimit
	of := fmt.Sprintf(" of %s CPUs", coresText(limit))
	if limit <= 0 {
		of = fmt.Sprintf(" of %d CPUs, no limit", ncpu)
	}
	head := style.FG(cpuColor(f)).Bold(true).Render(coresText(c.CPU)) + style.S.Muted.Render(of)
	user, sys := 0.0, 0.0
	if c.CPU > 0 {
		user, sys = c.CPUUser/c.CPU, c.CPUSystem/c.CPU
	}
	legend := style.Dot(colUser) + style.S.Muted.Render(" user ") + style.S.Subtle.Render(format.Percent(user*100)) + "  " +
		style.Dot(colSystem) + style.S.Muted.Render(" kernel ") + style.S.Subtle.Render(format.Percent(sys*100))
	switch {
	case c.CPULimit > 0 && c.Throttled >= 0.01:
		legend = style.FG(colThrottle).Render(fmt.Sprintf("throttled %.0f%%", c.Throttled*100)) + style.S.Muted.Render(" of periods")
	case !c.ThrottleKnown && c.AtCPULimit():
		legend = style.FG(colThrottle).Render("at its limit") + style.S.Muted.Render(", so throttled")
	}
	body := []string{head, legend, ""}
	var hist []float64
	if hh := m.hist[c.ID]; hh != nil {
		hist = hh.cpu.Last(inner)
	}
	body = append(body, widget.Graph(hist, inner, m.graphRows(h, len(body)), widget.Heat)...)
	return widget.Card("CPU", style.S.Muted.Render(c.Name()), body, w, h, false)
}

func (m Model) memCard(c *engine.Container, w, h int) string {
	inner := widget.CardInner(w)
	f := c.MemFrac()
	of := "  of " + format.Bytes(c.MemLimit)
	head := style.S.Big.Render(format.Bytes(c.Mem)) + style.S.Muted.Render(of)
	body := []string{head, widget.Bar(f, inner, style.Severity(f)), ""}
	var hist []float64
	if hh := m.hist[c.ID]; hh != nil {
		hist = hh.mem.Last(inner)
	}
	body = append(body, widget.Graph(hist, inner, m.graphRows(h, len(body)), widget.Solid(colMem))...)
	info := style.S.Muted.Render(format.Percent(f*100) + " of limit")
	if !c.MemLimitSet {
		info = style.S.Muted.Render("no limit: all of " + machine(m.snap.Info))
	}
	if !c.MemCacheKnown {
		info = style.S.Muted.Render("includes page cache")
	}
	return widget.Card("Memory", info, body, w, h, false)
}

// ioRow is the headline of one direction of an I/O card.
func ioRow(icon string, c lipgloss.Color, rate float64, total uint64, inner int) string {
	left := style.FG(c).Render(icon) + " " + style.S.Big.Render(format.Rate(rate))
	return layout.Spread(left, style.S.Muted.Render(format.Bytes(total)), inner)
}

func (m Model) ioCard(title string, c *engine.Container, w, h int, a, b *ringPair) string {
	inner := widget.CardInner(w)
	g := max(0, (widget.CardBody(h)-3)/2)
	body := []string{ioRow(a.icon, a.color, a.rate, a.total, inner)}
	av, _ := widget.Normalize(a.hist(inner), a.floor)
	body = append(body, widget.Graph(av, inner, g, widget.Solid(a.color))...)
	body = append(body, "", ioRow(b.icon, b.color, b.rate, b.total, inner))
	bv, _ := widget.Normalize(b.hist(inner), b.floor)
	body = append(body, widget.Graph(bv, inner, g, widget.Solid(b.color))...)
	return widget.Card(title, style.S.Muted.Render(a.name+" · "+b.name), body, w, h, false)
}

// ringPair is one direction of an I/O card.
type ringPair struct {
	name, icon string
	color      lipgloss.Color
	rate       float64
	total      uint64
	floor      float64
	hist       func(n int) []float64
}

func (m Model) ring(id string, pick func(*history) *widget.Ring) func(int) []float64 {
	return func(n int) []float64 {
		if h := m.hist[id]; h != nil {
			return pick(h).Last(n)
		}
		return nil
	}
}

func (m Model) netCard(c *engine.Container, w, h int) string {
	return m.ioCard("Network", c, w, h,
		&ringPair{"in", "↓", colRx, c.RxBps, c.RxTotal, 16 << 10, m.ring(c.ID, func(h *history) *widget.Ring { return h.rx })},
		&ringPair{"out", "↑", colTx, c.TxBps, c.TxTotal, 16 << 10, m.ring(c.ID, func(h *history) *widget.Ring { return h.tx })})
}

func (m Model) diskCard(c *engine.Container, w, h int) string {
	return m.ioCard("Disk", c, w, h,
		&ringPair{"read", "↓", colRead, c.ReadBps, c.ReadTotal, 64 << 10, m.ring(c.ID, func(h *history) *widget.Ring { return h.rd })},
		&ringPair{"write", "↑", colWrite, c.WriteBps, c.WriteTotal, 64 << 10, m.ring(c.ID, func(h *history) *widget.Ring { return h.wr })})
}

// stoppedCard stands in for the live cards of a container that is not
// running: it says why.
func (m Model) stoppedCard(c *engine.Container, w, h int) string {
	inner := widget.CardInner(w)
	s, color := m.statusText(c)
	body := []string{style.FG(color).Bold(true).Render(s), ""}
	fs := explainFirst(m, c)
	if fs.Title != "" {
		body = append(body, style.S.Text.Render(fs.Title))
		for _, l := range format.Wrap(fs.Detail, inner) {
			body = append(body, style.S.Muted.Render(l))
		}
	}
	body = append(body, "", style.S.Muted.Render("enter for details · l for its last logs · x to start it"))
	return widget.Card(c.Name(), style.S.Muted.Render("not running"), body, w, h, false)
}

// coresText formats a number of CPUs' worth of time: "1.5", "0.25", "12".
func coresText(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}
