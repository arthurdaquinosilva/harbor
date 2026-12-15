package ui

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/plan"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// row is one line of the containers table: a compose project, or a
// container, under its project's line when grouped.
type row struct {
	proj   *engine.Project
	c      *engine.Container
	nested bool
}

// projectRow is the selection ID of a project's line. Container IDs are
// hexadecimal, so the two cannot meet.
func projectRow(name string) string { return "project:" + name }

func (r row) id() string {
	if r.proj != nil {
		return projectRow(r.proj.Name)
	}
	return r.c.ID
}

// groupRows arranges the containers to show, already sorted, under their
// projects: projects first, then containers in none.
func (m *Model) groupRows(list []*engine.Container) []row {
	var out []row
	if !m.grouped {
		for _, c := range list {
			out = append(out, row{c: c})
		}
		return out
	}
	visible := map[string][]*engine.Container{}
	for _, c := range list {
		visible[engine.ProjectOf(c)] = append(visible[engine.ProjectOf(c)], c)
	}
	projects := slices.DeleteFunc(engine.Projects(m.snap.Containers), func(p *engine.Project) bool { return len(visible[p.Name]) == 0 })
	sort.SliceStable(projects, func(i, j int) bool {
		ci, mi, ri := projects[i].Totals()
		cj, mj, rj := projects[j].Totals()
		switch {
		case (ri > 0) != (rj > 0):
			return ri > 0
		case m.sortBy == sortCPU && ci != cj:
			return ci > cj
		case m.sortBy == sortMem && mi != mj:
			return mi > mj
		}
		return projects[i].Name < projects[j].Name
	})
	for _, p := range projects {
		out = append(out, row{proj: p})
		if m.folded[p.Name] && m.filter == "" {
			continue
		}
		for _, c := range visible[p.Name] {
			out = append(out, row{c: c, nested: true})
		}
	}
	for _, c := range visible[""] {
		out = append(out, row{c: c})
	}
	return out
}

// selectedProject is the project whose line is selected, or nil.
func (m Model) selectedProject() *engine.Project {
	if name, ok := strings.CutPrefix(m.selID, "project:"); ok {
		return m.snap.FindProject(name)
	}
	return nil
}

func (m Model) projectKey(p *engine.Project, k string) (tea.Model, tea.Cmd) {
	switch k {
	case "enter", "left", "right":
		m.folded = maps.Clone(m.folded) // Update works on a copy of the model: leave the original's alone
		m.folded[p.Name] = !m.folded[p.Name]
		m.rebuildRows()
	case "l":
		return m, m.openProjectLogs(p)
	case "x":
		return m, m.openMenu(projectMenu(p.Name))
	case "r":
		return m, m.openProjectPlan(p.Name, plan.RestartProject)
	case "d":
		return m, m.openProjectPlan(p.Name, plan.DownProject)
	case "e", "i", "p", "K":
		m.setStatus("select one of "+sanitize(p.Name)+"'s containers for that", true)
	}
	return m, nil
}

func projectMenu(name string) *menu {
	return &menu{title: name + ": the whole project", build: func(m *Model) []menuItem {
		p := m.snap.FindProject(name)
		if p == nil {
			return nil
		}
		st := m.planState()
		item := func(key, label, desc string, make func(plan.State, *engine.Project) plan.Plan) menuItem {
			pl := make(st, p)
			it := menuItem{run: func(m *Model) tea.Cmd { return m.openProjectPlan(name, make) }}
			it.Key, it.Label, it.Desc, it.Disabled = key, label, desc, pl.Blocked
			return it
		}
		logs := menuItem{run: func(m *Model) tea.Cmd { return m.openProjectLogs(m.snap.FindProject(name)) }}
		logs.Key, logs.Label, logs.Desc = "l", "Logs", "every container's, merged by time"
		return []menuItem{
			item("s", "Stop", "docker compose stop: dependents first, nothing removed", plan.StopProject),
			item("u", "Start", "docker compose start: what is stopped, dependencies first", plan.StartProject),
			item("r", "Restart", "docker compose restart: one at a time", plan.RestartProject),
			item("d", "Take down", "docker compose down: removes containers and networks, keeps volumes", plan.DownProject),
			logs,
		}
	}}
}

// projectStatus sums up a project for the status column.
func projectStatus(p *engine.Project) (string, lipgloss.Color) {
	_, _, running := p.Totals()
	restarting, color := 0, style.C.Muted
	for _, c := range p.Containers {
		if c.State == "restarting" {
			restarting++
		}
	}
	s := fmt.Sprintf("%d of %d running", running, len(p.Containers))
	if restarting > 0 {
		s += fmt.Sprintf(" · %d ↻", restarting)
		color = style.C.Red
	}
	return s, color
}

// projectCell draws a project's line in the containers table.
func (m Model) projectCell(p *engine.Project, col widget.Column, sel bool) string {
	paint := func(s string, st lipgloss.Style) string {
		if sel {
			return s
		}
		return st.Render(s)
	}
	cpu, mem, running := p.Totals()
	bar := func(f float64, c lipgloss.Color) string {
		if sel {
			return widget.PlainBar(f, col.Width)
		}
		return widget.Bar(f, col.Width, c)
	}
	info := m.snap.Info
	switch col.ID {
	case ccState:
		if m.folded[p.Name] && m.filter == "" {
			return paint("▸", style.S.Subtle)
		}
		return paint("▾", style.S.Subtle)
	case ccName:
		return paint(sanitize(p.Name), style.S.Title)
	case ccImage:
		return paint("compose project", style.S.Faint)
	case ccStatus:
		s, c := projectStatus(p)
		return paint(s, style.FG(c))
	}
	if running == 0 {
		return ""
	}
	var rx, tx, rd, wr float64
	for _, c := range p.Containers {
		rx, tx, rd, wr = rx+c.RxBps, tx+c.TxBps, rd+c.ReadBps, wr+c.WriteBps
	}
	switch col.ID {
	case ccCpu:
		return paint(format.Percent(cpu*100), style.S.Subtle)
	case ccCpuBar:
		f := cpu / float64(max(info.NCPU, 1))
		return bar(f, cpuColor(f))
	case ccMem:
		return paint(format.BytesShort(mem), style.S.Subtle)
	case ccMemBar:
		f := float64(mem) / float64(max(info.MemTotal, 1))
		return bar(f, style.Severity(f))
	case ccNet:
		return paint(format.RateShort(rx+tx), style.S.Subtle)
	case ccDisk:
		return paint(format.RateShort(rd+wr), style.S.Subtle)
	}
	return ""
}

// projectCards describe the selected project: what it is, and the order
// its depends_on puts its services in.
func (m Model) projectCards(p *engine.Project, w, h int) string {
	cpu, mem, running := p.Totals()
	kv := func(label, value string) string { return style.S.Muted.Render(layout.Fit(label, 12)) + value }
	facts := []string{
		style.S.Big.Render(fmt.Sprint(running)) + style.S.Muted.Render(fmt.Sprintf(" of %d containers running", len(p.Containers))),
		"",
		kv("CPU", style.S.Text.Render(coresText(cpu))+style.S.Muted.Render(fmt.Sprintf(" of %d CPUs", m.snap.Info.NCPU))),
		kv("Memory", style.S.Text.Render(format.Bytes(mem))+style.S.Muted.Render(" of "+format.Bytes(m.snap.Info.MemTotal))),
	}
	var ports, vols []string
	for _, c := range p.Containers {
		if s := portsShort(c); s != "" {
			ports = append(ports, s)
		}
		for _, mt := range c.Mounts {
			if mt.Type == "volume" && !plan.Anonymous(mt.Name) && !slices.Contains(vols, mt.Name) {
				vols = append(vols, mt.Name)
			}
		}
	}
	if len(ports) > 0 {
		facts = append(facts, kv("Ports", style.S.Subtle.Render(strings.Join(ports, " "))))
	}
	if len(vols) > 0 {
		facts = append(facts, kv("Volumes", style.S.Subtle.Render(sanitize(strings.Join(vols, ", ")))))
	}
	if d := p.Dir(); d != "" {
		facts = append(facts, kv("Directory", style.S.Subtle.Render(sanitize(d))))
	}
	ws := layout.Split(w, 0.45, 0.55)
	nameW := 0
	for _, c := range p.Containers {
		nameW = max(nameW, min(24, layout.Width(sanitize(c.Name()))))
	}
	var order []string
	for _, c := range p.StartOrder() {
		l := style.FG(stateColor(c.State, exitCode(c))).Render(stateGlyph(c)) + " " + style.S.Text.Render(layout.Fit(sanitize(c.Name()), nameW))
		var after []string
		for _, d := range engine.DependsOn(c) {
			after = append(after, d.Service)
		}
		if len(after) > 0 {
			l += style.S.Muted.Render("  after " + sanitize(strings.Join(after, ", ")))
		}
		order = append(order, l)
	}
	rows := widget.CardBody(h)
	if over := len(order) - rows; over > 0 && rows > 0 {
		order = append(order[:rows-1], style.S.Muted.Render(fmt.Sprintf("  and %d more", over+1)))
	}
	return layout.Row(
		widget.Card(sanitize(p.Name), style.S.Muted.Render("compose project"), facts, ws[0], h, false),
		widget.Card("Start order", style.S.Key.Render("x")+style.S.Muted.Render(" stop, start…"), order, ws[1], h, false))
}
