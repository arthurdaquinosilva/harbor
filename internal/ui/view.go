package ui

import (
	"fmt"
	"strings"

	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// View implements tea.Model.
func (m Model) View() string {
	bw, bh := m.bodySize()
	var body string
	switch {
	case m.w < chrome.MinWidth || m.h < chrome.MinHeight:
		// chrome.Screen asks for a bigger terminal.
	case m.palette != nil:
		body = m.viewPalette(bw, bh)
	case m.help:
		body = chrome.HelpScrolled(style.S.Muted.Render("harbor "+m.version), helpGroups, helpNote, bw, bh, m.helpOff)
	case m.tab == tabLearn || m.learning:
		body = widget.Card("Learn", style.S.Muted.Render(format.Percent(m.learn.ScrollPercent()*100)),
			strings.Split(m.learn.View(), "\n"), bw, bh, true)
	case m.src == nil:
		body = m.viewDisconnected(bw, bh)
	case m.snap == nil:
		msg := "asking the engine for its containers…"
		if m.err != nil {
			msg = "the engine did not answer: " + m.err.Error()
		}
		body = chrome.Loading(logo, msg, bw, bh)
	case m.menu != nil:
		body = m.viewMenu(bw, bh)
	case m.plan != nil:
		body = m.viewPlan(bw, bh)
	case m.detail != nil:
		body = m.viewDetail(bw, bh)
	default:
		switch m.tab {
		case tabContainers:
			body = m.viewContainers(bw, bh)
		case tabImages:
			body = m.viewImages(bw, bh)
		case tabVolumes:
			body = m.viewVolumes(bw, bh)
		case tabNetworks:
			body = m.viewNetworks(bw, bh)
		case tabEvents:
			body = m.viewEvents(bw, bh)
		}
	}
	return chrome.Screen{Header: m.header(), Body: body, Footer: m.footer()}.Render(m.w, m.h)
}

var helpNote = []string{
	style.S.Muted.Render("harbor reads the Docker Engine API on its Unix socket; the Learn tab (6) explains every number."),
}

func (m Model) header() chrome.Header {
	active := int(m.tab)
	switch {
	case m.help, m.palette != nil:
		active = -1
	case m.learning:
		active = int(tabLearn)
	case m.detail != nil || m.plan != nil || m.menu != nil:
		active = -1
	}
	var status []string
	switch {
	case m.src == nil:
		status = []string{style.FG(style.C.Yellow).Render("○") + style.S.Muted.Render(" no engine")}
	case m.snap == nil:
		status = []string{style.FG(style.C.Yellow).Render("○") + style.S.Muted.Render(" connecting")}
	default:
		i := m.snap.Info
		status = append(status,
			style.S.Muted.Render(fmt.Sprintf("%d CPU · %s", i.NCPU, format.Bytes(i.MemTotal))),
			style.S.Muted.Render(i.OSType+"/"+goArch(i.Architecture)),
			style.S.Subtle.Render(machine(i))+style.S.Muted.Render(" · "+m.snap.Engine()+" "+m.snap.Version.Version))
		state := style.FG(style.C.Green).Render("●") + style.S.Muted.Render(" live "+shortDur(m.interval))
		switch {
		case m.rewound():
			state = style.FG(style.C.Purple).Render("◀") + style.S.Muted.Render(" rewind  ") + style.S.Subtle.Render(m.snap.Time.Local().Format("15:04:05"))
		case m.err != nil:
			state = style.FG(style.C.Red).Render("●") + style.S.Muted.Render(" engine not answering")
		case m.replay != nil:
			at := style.S.Muted.Render(" · " + m.clock().Local().Format("15:04:05"))
			switch {
			case m.replay.Ended():
				state = style.FG(style.C.Purple).Render("■") + style.S.Muted.Render(" replay ended") + at
			case m.paused:
				state = style.FG(style.C.Yellow).Render("‖") + style.S.Muted.Render(" replay paused") + at
			default:
				state = style.FG(style.C.Purple).Render("▶") + style.S.Muted.Render(fmt.Sprintf(" replay ×%g", m.replay.Speed())) + at
			}
		case m.paused:
			state = style.FG(style.C.Yellow).Render("‖") + style.S.Muted.Render(" paused")
		case m.eventsErr != nil:
			state = style.FG(style.C.Yellow).Render("●") + style.S.Muted.Render(" live, events reconnecting")
		}
		status = append(status, state)
	}
	return chrome.Header{Logo: logo, Tabs: tabs, Active: active, Status: status}
}

// goArch names an architecture as Go and Docker images do.
func goArch(a string) string {
	switch a {
	case "aarch64":
		return "arm64"
	case "x86_64":
		return "amd64"
	}
	return a
}

// timelineShown reports whether the footer is the timeline while rewound.
func (m Model) timelineShown() bool {
	return m.question == nil && m.input == nil && m.palette == nil && !m.help && !m.learning && m.menu == nil && m.plan == nil && m.tab != tabLearn
}

func (m Model) footer() string {
	if q := m.question; q != nil {
		return chrome.Question(q.msg, m.w)
	}
	if in := m.input; in != nil {
		if in.done != nil {
			text := tailFit(sanitize(in.text), m.w-layout.Width(in.label)-42) // what Prompt adds
			return chrome.Prompt(in.label, style.S.Text.Render(text)+style.FG(style.C.Accent).Render("▏"), m.w)
		}
		lead := "/"
		if in.label != "filter" {
			lead = in.label
		}
		field := style.S.Key.Render(lead) + " " + style.S.Text.Render(in.text) + style.FG(style.C.Accent).Render("▏")
		hints := chrome.Hint("enter", "apply") + "    " + chrome.Hint("esc", "clear") + "  "
		return layout.Spread("  "+field, hints, m.w)
	}
	if m.rewound() && m.timelineShown() {
		return m.timeline().Render(m.w)
	}
	var hints []string
	switch {
	case m.palette != nil:
		hints = []string{chrome.Hint("↑↓", "choose"), chrome.Hint("enter", "do it"), chrome.Hint("esc", "close")}
	case m.help:
		hints = []string{chrome.Hint("↑↓", "scroll"), chrome.Hint("esc", "close")}
	case m.learning:
		hints = []string{chrome.Hint("esc", "back"), chrome.Hint("↑↓", "scroll"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
	case m.src == nil || m.snap == nil:
		hints = []string{chrome.Hint("tab", "next view"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
	case m.menu != nil:
		hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("enter", "see what it would do"), chrome.Hint("esc", "cancel"), chrome.Hint("q", "quit")}
	case m.plan != nil:
		hints = m.planHints()
	case m.detail != nil && m.detail.mode == modeLogs && m.detail.search != nil:
		hints = []string{chrome.Hint("n", "next below"), chrome.Hint("N", "above"), chrome.Hint("s", "search"), chrome.Hint("f", "follow"),
			chrome.Hint("esc", "end the search"), chrome.Hint("q", "quit")}
	case m.detail != nil && m.detail.proj != "":
		hints = []string{chrome.Hint("↑↓", "scroll"), chrome.Hint("f", "follow"), chrome.Hint("/", "filter"), chrome.Hint("s", "search"), chrome.Hint("S", "save"), chrome.Hint("esc", "back"), chrome.Hint("q", "quit")}
	case m.detail != nil:
		switch m.detail.mode {
		case modeLogs:
			hints = []string{chrome.Hint("↑↓", "scroll"), chrome.Hint("f", "follow"), chrome.Hint("/", "filter"),
				chrome.Hint("s", "search"), chrome.Hint("S", "save"), chrome.Hint("esc", "back"), chrome.Hint("q", "quit")}
		case modeInside:
			hints = []string{chrome.Hint("←→", "part"), chrome.Hint("↑↓", "scroll"), chrome.Hint("v", "secrets"), chrome.Hint("o", "overview"),
				chrome.Hint("l", "logs"), chrome.Hint("esc", "back"), chrome.Hint("q", "quit")}
		case modeFiles:
			hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("enter", "open"), chrome.Hint("←", "up"), chrome.Hint("S", "save here"),
				chrome.Hint("esc", "back"), chrome.Hint("q", "quit")}
			if b := m.detail.files; b != nil && b.file != nil {
				hints = []string{chrome.Hint("↑↓", "scroll"), chrome.Hint("S", "save here"), chrome.Hint("esc", "close the file"), chrome.Hint("q", "quit")}
			}
		case modeInspect:
			hints = []string{chrome.Hint("↑↓", "scroll"), chrome.Hint("o", "overview"), chrome.Hint("l", "logs"),
				chrome.Hint("esc", "back"), chrome.Hint("q", "quit")}
		default:
			hints = []string{chrome.Hint("l", "logs"), chrome.Hint("n", "inside"), chrome.Hint("e", "shell"),
				chrome.Hint("x", "stop/start"), chrome.Hint("d", "remove"), chrome.Hint("esc", "back"), chrome.Hint("q", "quit")}
		}
	default:
		switch m.tab {
		case tabContainers:
			hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("enter", "details"), chrome.Hint("l", "logs"),
				chrome.Hint("e", "shell"), chrome.Hint("d", "remove"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
			if m.selectedProject() != nil {
				hints = []string{chrome.Hint("enter", "fold"), chrome.Hint("l", "logs"), chrome.Hint("x", "stop, start…"),
					chrome.Hint("d", "take down"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
			}
		case tabImages:
			if m.layersFocus {
				hints = []string{chrome.Hint("↑↓", "scroll layers"), chrome.Hint("esc", "images"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
			} else {
				hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("enter", "layers"), chrome.Hint("p", "pull"), chrome.Hint("d", "remove"), chrome.Hint("P", "prune"),
					chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
			}
		case tabVolumes:
			hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("d", "remove"), chrome.Hint("P", "prune"), chrome.Hint("r", "measure again"),
				chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
		case tabNetworks:
			hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("enter", "scroll the map"), chrome.Hint("d", "remove"), chrome.Hint("P", "prune"),
				chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
			if m.mapFocus {
				hints = []string{chrome.Hint("↑↓", "scroll"), chrome.Hint("esc", "networks"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
			}
		case tabEvents:
			hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("enter", "container"), chrome.Hint("/", "filter"),
				chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
		case tabLearn:
			hints = []string{chrome.Hint("↑↓", "scroll"), chrome.Hint("tab", "next view"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
		}
	}
	right := ""
	switch {
	case m.status != "" && m.clock().Before(m.statusUntil):
		c := style.C.Green
		if m.statusErr {
			c = style.C.Red
		}
		right = style.FG(c).Render(m.status)
	case m.job != nil:
		right = style.FG(style.C.Accent).Render(m.job.text())
	case m.pull != nil:
		right = style.FG(style.C.Accent).Render(m.pull.text())
	case m.tab == tabContainers && m.detail == nil && m.filter != "":
		right = style.S.Muted.Render("filter ") + style.FG(style.C.Yellow).Render(m.filter)
	case m.tab == tabEvents && m.detail == nil && m.eventsFilt != "":
		right = style.S.Muted.Render("filter ") + style.FG(style.C.Yellow).Render(m.eventsFilt)
	}
	return chrome.Footer(hints, right, m.w)
}

// tailFit keeps the end of s, where one types, when it is wider than w.
func tailFit(s string, w int) string {
	if layout.Width(s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && layout.Width(string(r)) >= w {
		r = r[1:]
	}
	return "…" + string(r)
}

// viewDisconnected says why there is no engine and what would fix it.
func (m Model) viewDisconnected(w, h int) string {
	inner := widget.CardInner(w)
	body := []string{
		style.S.Big.Render("No Docker engine answered"),
		"",
	}
	for _, l := range format.Wrap("harbor talks to the Docker Engine API on a Unix socket, here or over SSH. It tried these, in the order the docker command itself would:", inner) {
		body = append(body, style.S.Subtle.Render(l))
	}
	body = append(body, "")
	for _, a := range m.attempts {
		why := "no such socket"
		if a.Err != nil && !strings.Contains(a.Err.Error(), "no such file") {
			why = a.Err.Error()
		}
		body = append(body, "  "+style.FG(style.C.Red).Render("✗")+" "+style.S.Text.Render(a.Socket)+
			style.S.Muted.Render("  "+a.Origin+": "+why))
	}
	body = append(body, "")
	for _, l := range format.Wrap("Start your engine (colima start, Docker Desktop, OrbStack, podman machine start), or point harbor at one with --host unix:///path/to/docker.sock, --host ssh://user@host or DOCKER_HOST. `harbor doctor` explains each step. harbor keeps trying every few seconds.", inner) {
		body = append(body, style.S.Muted.Render(l))
	}
	return widget.Card("Not connected", "", body, w, h, true)
}

// shortDur formats a sampling interval: "2s", "500ms".
func shortDur(d interface{ Seconds() float64 }) string {
	s := d.Seconds()
	if s < 1 {
		return fmt.Sprintf("%dms", int(s*1000+0.5))
	}
	return coresText(s) + "s"
}
