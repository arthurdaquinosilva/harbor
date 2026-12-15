package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// scope is where a palette command's key works.
type scope int

const (
	anywhere    scope = iota
	inView            // in the list of its tab
	onContainer       // on the open container, or the selected one
	inLogs            // in the open container's log
)

// command is one thing the palette can do: press key in its place.
type command struct {
	name string
	keys string // as shown, the key that does it directly
	in   scope
	tab  tab
	key  string // what is pressed
	open string // the ID of the container or project to go to, instead
}

var commands = []command{
	{name: "Details: what happened, configuration, usage", keys: "enter", in: onContainer, key: "o"},
	{name: "Logs", keys: "l", in: onContainer, key: "l"},
	{name: "Search the logs", keys: "l s", in: inLogs, key: "s"},
	{name: "Filter the logs", keys: "l /", in: inLogs, key: "/"},
	{name: "Save the logs to a file", keys: "l S", in: inLogs, key: "S"},
	{name: "Copy the log lines on screen", keys: "l y", in: inLogs, key: "y"},
	{name: "Log timestamps: time, date and milliseconds, none", keys: "l t", in: inLogs, key: "t"},
	{name: "Inside: processes, changed files, health, environment", keys: "n", in: onContainer, key: "n"},
	{name: "Browse the container's files", keys: "b", in: onContainer, key: "b"},
	{name: "Inspect (the raw JSON)", keys: "i", in: onContainer, key: "i"},
	{name: "Shell in the container", keys: "e", in: onContainer, key: "e"},
	{name: "Stop or start the container", keys: "x", in: onContainer, key: "x"},
	{name: "Restart the container", keys: "r", in: onContainer, key: "r"},
	{name: "Pause or resume the container", keys: "p", in: onContainer, key: "p"},
	{name: "Kill the container", keys: "K", in: onContainer, key: "K"},
	{name: "Change the container's CPU and memory limits", keys: "u", in: onContainer, key: "u"},
	{name: "Remove the container, after a preview", keys: "d", in: onContainer, key: "d"},
	{name: "Filter containers", keys: "/", in: inView, tab: tabContainers, key: "/"},
	{name: "Sort containers by name, CPU, memory", keys: "s", in: inView, tab: tabContainers, key: "s"},
	{name: "Show all containers or only running ones", keys: "a", in: inView, tab: tabContainers, key: "a"},
	{name: "Group by compose project, or not", keys: "c", in: inView, tab: tabContainers, key: "c"},
	{name: "Prune: what nothing uses", keys: "P", in: inView, tab: tabContainers, key: "P"},
	{name: "Pull an image", keys: "p", in: inView, tab: tabImages, key: "p"},
	{name: "Measure volume sizes again", keys: "r", in: inView, tab: tabVolumes, key: "r"},
	{name: "Filter events", keys: "/", in: inView, tab: tabEvents, key: "/"},
	{name: "Go to Containers", keys: "1", key: "1"},
	{name: "Go to Images", keys: "2", key: "2"},
	{name: "Go to Volumes", keys: "3", key: "3"},
	{name: "Go to Networks", keys: "4", key: "4"},
	{name: "Go to Events", keys: "5", key: "5"},
	{name: "Go to Learn", keys: "6", key: "6"},
	{name: "Why: the Learn page about this screen", keys: "w", key: "w"},
	{name: "Rewind: one reading back", keys: "[", key: "["},
	{name: "Rewind to when something last happened", keys: "{", key: "{"},
	{name: "Pause or resume readings", keys: "space", key: " "},
	{name: "All keys", keys: "?", key: "?"},
	{name: "Quit", keys: "q", key: "q"},
}

type palette struct {
	text string
	cur  widget.Cursor
}

// matches are the commands and the containers whose name holds every word
// typed, in any order, or whose key is what was typed.
func (m Model) matches() []command {
	words := strings.Fields(strings.ToLower(m.palette.text))
	all := commands
	if m.snap != nil && len(words) > 0 { // names only once asked for: there may be hundreds
		all = append([]command(nil), commands...)
		for _, p := range engine.Projects(m.snap.Containers) {
			all = append(all, command{name: sanitize(p.Name), keys: "project", open: projectRow(p.Name)})
		}
		for _, c := range m.snap.Containers {
			all = append(all, command{name: sanitize(c.Name()), keys: "container", open: c.ID})
		}
	}
	var out, exact []command
	for _, c := range all {
		name, ok := strings.ToLower(c.name), true
		for _, w := range words {
			ok = ok && strings.Contains(name, w)
		}
		switch {
		case m.palette.text != "" && (c.keys == m.palette.text || name == strings.Join(words, " ")):
			exact = append(exact, c)
		case ok:
			out = append(out, c)
		}
	}
	return append(exact, out...)
}

func (m Model) paletteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := *m.palette // a copy: the model's is shared with its older copies
	m.palette = &p
	list := m.matches()
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlP:
		m.palette = nil
	case tea.KeyUp, tea.KeyCtrlK:
		p.cur.Move(-1, len(list), m.paletteRows())
	case tea.KeyDown, tea.KeyCtrlJ:
		p.cur.Move(1, len(list), m.paletteRows())
	case tea.KeyPgUp:
		p.cur.Move(-m.paletteRows(), len(list), m.paletteRows())
	case tea.KeyPgDown:
		p.cur.Move(m.paletteRows(), len(list), m.paletteRows())
	case tea.KeyEnter:
		m.palette = nil
		if p.cur.Pos < len(list) {
			return m.do(list[p.cur.Pos])
		}
	case tea.KeyBackspace:
		if r := []rune(p.text); len(r) > 0 {
			p.text, p.cur = string(r[:len(r)-1]), widget.Cursor{}
		}
	case tea.KeyRunes, tea.KeySpace:
		p.text, p.cur = p.text+string(msg.Runes), widget.Cursor{}
	}
	return m, nil
}

// do carries out c, as pressing its key where it works would.
func (m Model) do(c command) (tea.Model, tea.Cmd) {
	m.help, m.learning, m.plan, m.menu = false, false, nil, nil
	var cmds []tea.Cmd
	if c.open != "" {
		return m, m.goTo(c.open)
	}
	if c.in == onContainer || c.in == inLogs {
		if m.detail != nil && m.detail.proj != "" && c.in == onContainer {
			m.closeDetail()
		}
		if m.detail == nil && m.tab != tabContainers {
			cmds = append(cmds, m.switchTab(tabContainers))
		}
		if m.detail == nil && c.key == "o" {
			c.key = "enter"
		}
	}
	if c.in == inView && (m.tab != c.tab || m.detail != nil) {
		cmds = append(cmds, m.switchTab(c.tab))
	}
	press := func(k string) {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		if k == "enter" {
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		}
		next, cmd := m.handleKey(msg)
		m = next.(Model)
		cmds = append(cmds, cmd)
	}
	if c.in == inLogs && (m.detail == nil || m.detail.mode != modeLogs) {
		press("l")
		if m.detail == nil { // nothing is selected
			return m, tea.Batch(cmds...)
		}
	}
	press(c.key)
	return m, tea.Batch(cmds...)
}

// goTo selects a container and opens it, or selects a project, whatever
// the list hides.
func (m *Model) goTo(id string) tea.Cmd {
	cmd := m.switchTab(tabContainers)
	m.filter, m.selID = "", id
	c := m.snap.Find(id)
	if c != nil && !c.Running() {
		m.runOnly = false
	}
	if c == nil {
		m.runOnly, m.grouped = false, true // a project's line
	}
	if c != nil {
		m.unfold(engine.ProjectOf(c))
	}
	m.rebuildRows()
	if c == nil {
		return cmd
	}
	return tea.Batch(cmd, m.openDetail(c, modeOverview))
}

func (m Model) viewPalette(w, h int) string {
	list := m.matches()
	t := widget.Table{
		Columns: []widget.Column{
			{ID: 0, Title: "COMMAND", Width: 20, Flex: true},
			{ID: 1, Title: "KEY", Width: 9, Right: true, Prio: 1},
		},
		Rows:   len(list),
		Cursor: m.palette.cur,
		Empty:  "No command or container has those words.",
		Above:  []string{style.S.Key.Render("› ") + style.S.Text.Render(sanitize(m.palette.text)) + style.FG(style.C.Accent).Render("▏"), ""},
		Cell: func(i int, c widget.Column, sel bool) string {
			c0 := list[i]
			switch {
			case c.ID == 1 && sel:
				return c0.keys
			case c.ID == 1 && c0.open != "":
				return style.S.Muted.Render(c0.keys)
			case c.ID == 1:
				return style.S.Key.Render(c0.keys)
			case sel:
				return c0.name
			}
			return style.S.Text.Render(c0.name)
		},
	}
	return t.Render("Commands", style.S.Muted.Render("type a command or a container's name"), w, h, true)
}

// paletteRows is how many commands the palette shows at once.
func (m Model) paletteRows() int {
	_, bh := chrome.BodySize(m.w, m.h)
	return max(1, widget.TableRows(bh, 2))
}
