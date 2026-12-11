// Package ui is harbor's terminal interface, built on tuikit.
package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/learn"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// The logo: "harbor" drawn two rows tall with half blocks.
var logo = chrome.Logo{Rows: [2][]string{
	{"█ █", "▄▀█", "█▀█", "█▄▄", "█▀█", "█▀█"},
	{"█▀█", "█▀█", "█▀▄", "█▄█", "█▄█", "█▀▄"},
}}

type tab int

const (
	tabContainers tab = iota
	tabImages
	tabVolumes
	tabLearn
	numTabs
)

var tabs = []chrome.Tab{
	{Name: "Containers", Short: "Cont"},
	{Name: "Images", Short: "Img"},
	{Name: "Volumes", Short: "Vol"},
	{Name: "Learn"},
}

var helpGroups = []chrome.Group{
	{Title: "General", Items: []chrome.Binding{
		{Keys: "1 2 3 4", Desc: "Containers · Images · Volumes · Learn"},
		{Keys: "tab", Desc: "next view"},
		{Keys: "? h", Desc: "toggle this help"},
		{Keys: "q ctrl+c", Desc: "quit"},
	}},
}

// Options configure the UI.
type Options struct {
	Version string
}

// Model is the Bubble Tea model.
type Model struct {
	w, h    int
	tab     tab
	help    bool
	version string
	learn   viewport.Model
}

// New returns the initial model.
func New(opts Options) Model {
	return Model{version: opts.Version, learn: viewport.New(0, 0)}
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		bw, bh := chrome.BodySize(m.w, m.h)
		m.learn.Width, m.learn.Height = widget.CardInner(bw), widget.CardBody(bh)
		m.learn.SetContent(learn.Render("What harbor shows, and where Docker keeps it.", topics, m.learn.Width))
	case tea.KeyMsg:
		switch k := msg.String(); k {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "?", "h":
			m.help = !m.help
		case "esc":
			m.help = false
		case "1", "2", "3", "4":
			m.tab, m.help = tab(k[0]-'1'), false
		case "tab":
			m.tab, m.help = (m.tab+1)%numTabs, false
		default:
			if m.tab == tabLearn {
				var cmd tea.Cmd
				m.learn, cmd = m.learn.Update(msg)
				return m, cmd
			}
		}
	case tea.MouseMsg:
		if msg.Action == tea.MouseActionPress && (msg.Y == chrome.TabRow || msg.Y == chrome.TabRow+1) {
			if i, ok := m.header().TabAt(msg.X, m.w); ok {
				m.tab, m.help = tab(i), false
			}
		}
	}
	return m, nil
}

func (m Model) header() chrome.Header {
	active := int(m.tab)
	if m.help {
		active = -1
	}
	state := style.FG(style.C.Yellow).Render("○") + style.S.Muted.Render(" not connected")
	return chrome.Header{Logo: logo, Tabs: tabs, Active: active, Status: []string{state}}
}

// View implements tea.Model.
func (m Model) View() string {
	bw, bh := chrome.BodySize(m.w, m.h)
	hints := []string{chrome.Hint("tab", "next view"), chrome.Hint("?", "help"), chrome.Hint("q", "quit")}
	var body string
	switch {
	case m.help:
		body = chrome.Help(style.S.Muted.Render("harbor "+m.version), helpGroups, nil, bw, bh)
		hints = []string{chrome.Hint("esc", "close")}
	case m.tab == tabLearn:
		body = widget.Card("Learn", style.S.Muted.Render(format.Percent(m.learn.ScrollPercent()*100)),
			strings.Split(m.learn.View(), "\n"), bw, bh, false)
	default:
		body = m.placeholder(bw, bh)
	}
	return chrome.Screen{Header: m.header(), Body: body, Footer: chrome.Footer(hints, "", m.w)}.Render(m.w, m.h)
}

// placeholder stands in for views not built yet.
func (m Model) placeholder(w, h int) string {
	body := []string{
		style.S.Big.Render("Coming next"),
		"",
		style.S.Subtle.Render("harbor will talk to the Docker Engine API on its Unix socket and show every"),
		style.S.Subtle.Render("container's CPU, memory against its limit, throttling, network and disk,"),
		style.S.Subtle.Render("with logs, exec, image layers, and why a container was killed or restarted."),
	}
	return widget.Card(tabs[m.tab].Name, "", body, w, h, true)
}
