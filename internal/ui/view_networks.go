package ui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/harbor/internal/plan"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// Columns of the networks table.
const (
	netName = iota
	netSubnet
	netDriver
	netCount
)

type netsMsg struct {
	nets []docker.Network
	err  error
}

func (m Model) loadNets() tea.Cmd {
	src, ctx := m.src, m.ctx
	return func() tea.Msg {
		ns, err := src.Networks(ctx)
		return netsMsg{ns, err}
	}
}

// networks lists the networks: those in use first, then unused ones, the
// engine's own last.
func (m Model) networks() []docker.Network {
	ns := append([]docker.Network(nil), m.nets...)
	rank := func(n docker.Network) int {
		switch {
		case n.Predefined():
			return 2
		case len(m.snap.OnNetwork(n.Name)) > 0:
			return 0
		}
		return 1
	}
	sort.SliceStable(ns, func(i, j int) bool {
		if a, b := rank(ns[i]), rank(ns[j]); a != b {
			return a < b
		}
		return ns[i].Name < ns[j].Name
	})
	return ns
}

func (m Model) selectedNetwork() (docker.Network, bool) {
	if ns := m.networks(); m.ncur.Pos < len(ns) {
		return ns[m.ncur.Pos], true
	}
	return docker.Network{}, false
}

// networksLayout places the table and the map: side by side when wide,
// stacked otherwise, and in a short terminal the map takes what is left.
func (m Model) networksLayout(w, h int) (side bool, tableW, tableH, mapW, mapH int) {
	if w >= 130 {
		ws := layout.Split(w, 0.36, 0.64)
		return true, ws[0], h, ws[1], h
	}
	tableH = max(widget.CardChrome+3, min(len(m.nets)+widget.CardChrome+1, h/3))
	return false, w, tableH, w, h - tableH - layout.GapY
}

func (m Model) networkRows() int {
	bw, bh := m.bodySize()
	_, _, th, _, _ := m.networksLayout(bw, bh)
	return widget.TableRows(th, 0)
}

// mapOverflow is how far the map scrolls.
func (m Model) mapOverflow() int {
	bw, bh := m.bodySize()
	_, _, _, mw, mh := m.networksLayout(bw, bh)
	n, ok := m.selectedNetwork()
	if !ok || m.snap == nil {
		return 0
	}
	return max(0, len(m.mapLines(n, widget.CardInner(mw)))-widget.CardBody(mh))
}

func (m Model) networksKey(k string) (tea.Model, tea.Cmd) {
	if m.mapFocus {
		if d, ok := listMove(k, 10); ok {
			m.mapOff = max(0, min(m.mapOff+d, m.mapOverflow()))
		} else if k == "left" {
			m.mapFocus = false
		}
		return m, nil
	}
	if d, ok := listMove(k, m.networkRows()); ok {
		m.ncur.Move(d, len(m.nets), m.networkRows())
		m.mapOff = 0
		return m, nil
	}
	n, ok := m.selectedNetwork()
	if !ok {
		return m, nil
	}
	switch k {
	case "enter", "right":
		m.mapFocus = true
	case "d":
		return m, m.openPlan(false, func(s plan.State, _ bool) (plan.Plan, bool) { return plan.RemoveNetwork(s, n), true })
	}
	return m, nil
}

func (m Model) viewNetworks(w, h int) string {
	switch {
	case m.netsErr != nil && m.nets == nil:
		return widget.Card("Networks", "", append([]string{""}, muted("could not list networks: "+sanitize(m.netsErr.Error()), widget.CardInner(w))...), w, h, false)
	case m.nets == nil:
		return chrome.Loading(logo, "reading GET /networks …", w, h)
	}
	side, tw, th, mw, mh := m.networksLayout(w, h)
	table, plot := m.networkTable(tw, th), m.mapCard(mw, mh)
	if side {
		return layout.Row(table, plot)
	}
	return layout.Stack(table, plot)
}

func subnetOf(n docker.Network) string {
	for _, c := range n.IPAM.Config { // the first is IPv4's
		return c.Subnet
	}
	return ""
}

func (m Model) networkTable(w, h int) string {
	ns := m.networks()
	cols := []widget.Column{
		{ID: netName, Title: "NETWORK", Width: 14, Flex: true},
		{ID: netSubnet, Title: "ADDRESSES", Width: 18, Prio: 2},
		{ID: netDriver, Title: "DRIVER", Width: 8, Prio: 3},
		{ID: netCount, Title: "USED BY", Width: 7, Right: true},
	}
	cell := func(i int, c widget.Column, sel bool) string {
		n := ns[i]
		paint := func(s string, st func(...string) string) string {
			if sel {
				return s
			}
			return st(s)
		}
		switch c.ID {
		case netName:
			if n.Predefined() {
				return paint(sanitize(n.Name), style.S.Muted.Render)
			}
			return paint(sanitize(n.Name), style.S.Text.Render)
		case netSubnet:
			if s := subnetOf(n); s != "" {
				return paint(sanitize(s), style.S.Subtle.Render)
			}
			return paint(dash, style.S.Faint.Render)
		case netDriver:
			d := n.Driver
			if n.Internal {
				d = "internal"
			}
			return paint(sanitize(d), style.S.Muted.Render)
		case netCount:
			if k := len(m.snap.OnNetwork(n.Name)); k > 0 {
				return paint(fmt.Sprint(k), style.S.Subtle.Render)
			}
			return paint(dash, style.S.Faint.Render)
		}
		return ""
	}
	info := style.S.Subtle.Render(fmt.Sprint(len(ns))) + style.S.Muted.Render(" networks")
	t := widget.Table{Columns: cols, Rows: len(ns), Cell: cell, Cursor: m.ncur, Empty: "No networks."}
	return t.Render("Networks", info, w, h, !m.mapFocus)
}

func (m Model) mapCard(w, h int) string {
	n, ok := m.selectedNetwork()
	if !ok {
		return widget.Card("Map", "", nil, w, h, false)
	}
	lines, shown := scrolled(m.mapLines(n, widget.CardInner(w)), m.mapOff, h)
	return widget.Card("Map · "+sanitize(n.Name), shown, lines, w, h, m.mapFocus)
}

// mapLines draws a network: the way in and out, the containers on it with
// their addresses and what reaches them from outside, then what that
// means.
func (m Model) mapLines(n docker.Network, w int) []string {
	on := m.snap.OnNetwork(n.Name)
	dim, text := style.S.Muted.Render, style.S.Text.Render
	var out []string

	gateway := ""
	for _, c := range n.IPAM.Config {
		gateway = c.Gateway
		break
	}
	wire := func(s string) string { return style.S.Subtle.Render(s) }
	switch {
	case n.Driver == "host" || n.Driver == "null":
		out = append(out, text(sanitize(n.Name))+dim("  on "+machine(m.snap.Info)))
	case n.Internal:
		out = append(out, dim("outside"), wire("  ╳")+dim("   no route"), text(sanitize(n.Name))+dim("  "+sanitize(subnetOf(n))))
	default:
		out = append(out, dim("outside, through "+machine(m.snap.Info)), wire("  │")+dim("   gateway "+sanitize(gateway)), text(sanitize(n.Name))+dim("  "+sanitize(subnetOf(n))))
	}

	nameW := 0
	for _, c := range on {
		nameW = max(nameW, min(26, layout.Width(sanitize(c.Name()))))
	}
	for i, c := range on {
		branch, rest := "  ├─ ", "  │  "
		if i == len(on)-1 {
			branch, rest = "  └─ ", "     "
		}
		l := wire(branch) + style.FG(stateColor(c.State, exitCode(c))).Render(stateGlyph(c)) + " " + text(layout.Fit(sanitize(c.Name()), nameW))
		addr := c.Inspect.NetworkSettings.Networks[n.Name].IPAddress
		switch {
		case addr != "":
			l += "  " + style.S.Subtle.Render(layout.Fit(sanitize(addr), 15))
		case n.Driver != "host" && n.Driver != "null":
			l += "  " + dim(layout.Fit("no address", 15))
		}
		var tail []string
		if !n.Internal && n.Driver != "host" && n.Driver != "null" {
			if p := publishedPorts(c); p != "" {
				tail = append(tail, style.FG(colRx).Render("◀ ")+text(p))
			}
		}
		if also := otherNetworks(c, n.Name); also != "" {
			tail = append(tail, dim("also on "+also))
		}
		t := strings.Join(tail, "  ")
		if layout.Width(l)+2+layout.Width(t) <= w || t == "" {
			out = append(out, strings.TrimRight(l+"  "+t, " "))
			continue
		}
		out = append(out, l)
		for _, t := range tail {
			out = append(out, wire(rest)+"  "+t)
		}
	}
	if len(on) == 0 && n.Driver != "host" && n.Driver != "null" {
		out = append(out, wire("  └─ ")+dim("no containers"))
	}
	out = append(out, "")
	return append(out, m.findingLines(explain.Network(n, m.snap), w)...)
}

// publishedPorts lists what reaches c from outside: ":8080 → 80", with the
// address when it is not every one.
func publishedPorts(c *engine.Container) string {
	var out []string
	seen := map[string]bool{}
	for _, p := range c.Ports {
		if p.PublicPort == 0 {
			continue
		}
		ip := p.IP
		if ip == "0.0.0.0" || ip == "::" {
			ip = ""
		}
		s := fmt.Sprintf("%s:%d → %d", ip, p.PublicPort, p.PrivatePort)
		if p.Type != "tcp" {
			s += "/" + sanitize(p.Type)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return strings.Join(out, ", ")
}

func otherNetworks(c *engine.Container, name string) string {
	var out []string
	for n := range c.Inspect.NetworkSettings.Networks {
		if n != name {
			out = append(out, sanitize(n))
		}
	}
	sort.Strings(out)
	return explain.And(out)
}
