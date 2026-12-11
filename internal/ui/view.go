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
	case m.help:
		body = chrome.Help(style.S.Muted.Render("harbor "+m.version), helpGroups, helpNote, bw, bh)
	case m.tab == tabLearn:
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
		case tabEvents:
			body = m.viewEvents(bw, bh)
		}
	}
	return chrome.Screen{Header: m.header(), Body: body, Footer: m.footer()}.Render(m.w, m.h)
}

var helpNote = []string{
	style.S.Muted.Render("harbor reads the Docker Engine API on its Unix socket; the Learn tab (5) explains every number."),
}

func (m Model) header() chrome.Header {
	active := int(m.tab)
	if m.help || m.detail != nil {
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

func (m Model) footer() string {
	if q := m.question; q != nil {
		return chrome.Question(q.msg, m.w)
	}
	if in := m.input; in != nil {
		field := style.S.Key.Render("/") + " " + style.S.Text.Render(in.text) + style.FG(style.C.Accent).Render("▏")
		hints := chrome.Hint("enter", "apply") + "    " + chrome.Hint("esc", "clear") + "  "
		return layout.Spread("  "+field, hints, m.w)
	}
	var hints []string
	switch {
	case m.help:
		hints = []string{chrome.Hint("esc", "close")}
	case m.src == nil || m.snap == nil:
		hints = []string{chrome.Hint("tab", "next view"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
	case m.detail != nil:
		switch m.detail.mode {
		case modeLogs:
			hints = []string{chrome.Hint("↑↓", "scroll"), chrome.Hint("f", "follow"), chrome.Hint("/", "filter"),
				chrome.Hint("o", "overview"), chrome.Hint("e", "shell"), chrome.Hint("esc", "back"), chrome.Hint("q", "quit")}
		case modeInspect:
			hints = []string{chrome.Hint("↑↓", "scroll"), chrome.Hint("o", "overview"), chrome.Hint("l", "logs"),
				chrome.Hint("esc", "back"), chrome.Hint("q", "quit")}
		default:
			hints = []string{chrome.Hint("l", "logs"), chrome.Hint("i", "inspect"), chrome.Hint("e", "shell"),
				chrome.Hint("x", "stop/start"), chrome.Hint("r", "restart"), chrome.Hint("esc", "back"), chrome.Hint("q", "quit")}
		}
	default:
		switch m.tab {
		case tabContainers:
			hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("enter", "details"), chrome.Hint("l", "logs"),
				chrome.Hint("e", "shell"), chrome.Hint("/", "filter"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
		case tabImages:
			if m.layersFocus {
				hints = []string{chrome.Hint("↑↓", "scroll layers"), chrome.Hint("esc", "images"), chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
			} else {
				hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("enter", "layers"), chrome.Hint("tab", "next view"),
					chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
			}
		case tabVolumes:
			hints = []string{chrome.Hint("↑↓", "select"), chrome.Hint("r", "measure again"), chrome.Hint("tab", "next view"),
				chrome.Hint("?", "all keys"), chrome.Hint("q", "quit")}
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
	case m.tab == tabContainers && m.detail == nil && m.filter != "":
		right = style.S.Muted.Render("filter ") + style.FG(style.C.Yellow).Render(m.filter)
	case m.tab == tabEvents && m.detail == nil && m.eventsFilt != "":
		right = style.S.Muted.Render("filter ") + style.FG(style.C.Yellow).Render(m.eventsFilt)
	}
	return chrome.Footer(hints, right, m.w)
}

// viewDisconnected says why there is no engine and what would fix it.
func (m Model) viewDisconnected(w, h int) string {
	inner := widget.CardInner(w)
	body := []string{
		style.S.Big.Render("No Docker engine answered"),
		"",
	}
	for _, l := range format.Wrap("harbor talks to the Docker Engine API on a Unix socket. It tried these, in the order the docker command itself would:", inner) {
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
	for _, l := range format.Wrap("Start your engine (colima start, Docker Desktop, OrbStack, podman machine start), or point harbor at one with --host unix:///path/to/docker.sock or DOCKER_HOST. `harbor doctor` explains each step. harbor keeps trying every few seconds.", inner) {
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
