package ui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

var helpGroups = []chrome.Group{
	{Title: "General", Items: []chrome.Binding{
		{Keys: "1 – 5", Desc: "Containers · Images · Volumes · Events · Learn"},
		{Keys: "tab", Desc: "next view"},
		{Keys: "space", Desc: "pause or resume readings (or a replay)"},
		{Keys: "+ -", Desc: "replay faster · slower"},
		{Keys: "? h", Desc: "toggle this help"},
		{Keys: "q ctrl+c", Desc: "quit"},
	}},
	{Title: "Containers", Items: []chrome.Binding{
		{Keys: "↑↓ j k", Desc: "select"},
		{Keys: "enter", Desc: "details: what happened, config, live usage"},
		{Keys: "l", Desc: "logs"},
		{Keys: "i", Desc: "inspect (the raw JSON)"},
		{Keys: "e", Desc: "open a shell inside (docker exec -it)"},
		{Keys: "/", Desc: "filter by name, image or ID"},
		{Keys: "s", Desc: "sort by name, CPU, memory"},
		{Keys: "a", Desc: "show all or only running"},
		{Keys: "x", Desc: "stop, or start a stopped one"},
		{Keys: "r", Desc: "restart"},
		{Keys: "p", Desc: "pause or resume"},
	}},
	{Title: "Container details", Items: []chrome.Binding{
		{Keys: "o l i", Desc: "overview · logs · inspect"},
		{Keys: "e", Desc: "shell"},
		{Keys: "esc", Desc: "back to the list"},
	}},
	{Title: "Logs", Items: []chrome.Binding{
		{Keys: "↑↓ pgup pgdn", Desc: "scroll (stops following)"},
		{Keys: "f G", Desc: "follow new lines"},
		{Keys: "g", Desc: "oldest line"},
		{Keys: "/", Desc: "show only lines containing text"},
	}},
	{Title: "Images", Items: []chrome.Binding{
		{Keys: "↑↓", Desc: "select an image"},
		{Keys: "enter →", Desc: "scroll its layers"},
		{Keys: "esc ←", Desc: "back to the images"},
	}},
	{Title: "Volumes and events", Items: []chrome.Binding{
		{Keys: "r", Desc: "measure volume sizes again"},
		{Keys: "enter", Desc: "open the event's container"},
		{Keys: "/", Desc: "filter events"},
	}},
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if k == "ctrl+c" {
		m.quit()
		return m, tea.Quit
	}
	if q := m.question; q != nil {
		m.question = nil
		if k == "y" || k == "Y" {
			return m, q.yes()
		}
		return m, nil
	}
	if in := m.input; in != nil {
		switch msg.Type {
		case tea.KeyEnter:
			m.input = nil
		case tea.KeyEsc:
			in.set(&m, "")
			m.input = nil
		case tea.KeyBackspace:
			if r := []rune(in.text); len(r) > 0 {
				in.text = string(r[:len(r)-1])
				in.set(&m, in.text)
			}
		case tea.KeyRunes, tea.KeySpace:
			in.text += string(msg.Runes)
			in.set(&m, in.text)
		}
		return m, nil
	}

	switch k {
	case "q":
		m.quit()
		return m, tea.Quit
	case "?", "h":
		m.help = !m.help
		return m, nil
	case "esc":
		switch {
		case m.help:
			m.help = false
		case m.detail != nil:
			m.closeDetail()
		case m.layersFocus:
			m.layersFocus = false
		case m.tab == tabContainers && m.filter != "":
			m.filter = ""
			m.rebuildRows()
		case m.tab == tabEvents && m.eventsFilt != "":
			m.eventsFilt = ""
		}
		return m, nil
	case "1", "2", "3", "4", "5":
		return m, m.switchTab(tab(k[0] - '1'))
	case "tab":
		return m, m.switchTab((m.tab + 1) % numTabs)
	case "shift+tab":
		return m, m.switchTab((m.tab + numTabs - 1) % numTabs)
	case " ":
		m.paused = !m.paused
		if m.replay != nil {
			m.replay.SetPaused(m.paused)
		}
		return m, nil
	case "+", "=":
		if m.replay != nil {
			m.setSpeed(1)
		}
		return m, nil
	case "-":
		if m.replay != nil {
			m.setSpeed(-1)
		}
		return m, nil
	}
	if m.help {
		return m, nil
	}
	if m.detail != nil {
		return m.detailKey(k)
	}
	switch m.tab {
	case tabContainers:
		return m.containersKey(k)
	case tabImages:
		return m.imagesKey(k)
	case tabVolumes:
		return m.volumesKey(k)
	case tabEvents:
		return m.eventsKey(k)
	case tabLearn:
		var cmd tea.Cmd
		m.learn, cmd = m.learn.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) quit() {
	if m.detail != nil {
		m.detail.stop()
	}
	m.cancel()
}

// listMove maps navigation keys to a movement within a list whose window
// is rows tall; ok is false for other keys.
func listMove(k string, rows int) (d int, ok bool) {
	switch k {
	case "up", "k":
		return -1, true
	case "down", "j":
		return 1, true
	case "pgup", "ctrl+b":
		return -max(1, rows-1), true
	case "pgdown", "ctrl+f":
		return max(1, rows-1), true
	case "home":
		return -1 << 30, true
	case "end":
		return 1 << 30, true
	}
	return 0, false
}

func (m Model) containersKey(k string) (tea.Model, tea.Cmd) {
	if d, ok := listMove(k, m.containerRows()); ok {
		m.moveContainer(d)
		return m, nil
	}
	c := m.selected()
	switch k {
	case "enter":
		return m, m.openDetail(c, modeOverview)
	case "l":
		return m, m.openDetail(c, modeLogs)
	case "i":
		return m, m.openDetail(c, modeInspect)
	case "e":
		return m, m.shell(c)
	case "/":
		m.input = &input{label: "filter", text: m.filter, set: func(m *Model, s string) { m.filter = s; m.rebuildRows() }}
	case "s":
		m.sortBy = (m.sortBy + 1) % numSorts
		m.rebuildRows()
		m.setStatus("sorted by "+sortNames[m.sortBy], false)
	case "a":
		m.runOnly = !m.runOnly
		m.rebuildRows()
	case "x":
		if c != nil {
			if c.Running() || c.State == "paused" || c.State == "restarting" {
				return m, m.act(c, "stop")
			}
			return m, m.act(c, "start")
		}
	case "r":
		return m, m.act(c, "restart")
	case "p":
		if c != nil && c.State == "paused" {
			return m, m.act(c, "unpause")
		}
		if c != nil && c.Running() {
			return m, m.act(c, "pause")
		}
	}
	return m, nil
}

func (m Model) imagesKey(k string) (tea.Model, tea.Cmd) {
	if m.layersFocus {
		if d, ok := listMove(k, m.layerRows()); ok {
			n := len(m.layers[m.imageID()])
			m.lcur.Offset = max(0, min(m.lcur.Offset+d, n-m.layerRows()))
			return m, nil
		}
		if k == "left" {
			m.layersFocus = false
		}
		return m, nil
	}
	if d, ok := listMove(k, m.imageRows()); ok {
		m.icur.Move(d, len(m.images), m.imageRows())
		m.lcur = widget.Cursor{}
		return m, m.loadLayers()
	}
	switch k {
	case "enter", "right":
		m.layersFocus = m.selectedImage() != nil
	}
	return m, nil
}

func (m Model) imageID() string {
	if im := m.selectedImage(); im != nil {
		return im.ID
	}
	return ""
}

func (m Model) volumesKey(k string) (tea.Model, tea.Cmd) {
	if d, ok := listMove(k, m.volumeRows()); ok {
		m.vcur.Move(d, len(m.volumes()), m.volumeRows())
		return m, nil
	}
	if k == "r" && m.src != nil && !m.duBusy {
		return m, m.loadDisk()
	}
	return m, nil
}

func (m Model) eventsKey(k string) (tea.Model, tea.Cmd) {
	evs := m.visibleEvents()
	if d, ok := listMove(k, m.eventRows()); ok {
		m.eventCur.Move(d, len(evs), m.eventRows())
		return m, nil
	}
	switch k {
	case "/":
		m.input = &input{label: "filter", text: m.eventsFilt, set: func(m *Model, s string) { m.eventsFilt = s; m.eventCur = widget.Cursor{} }}
	case "enter":
		if m.eventCur.Pos < len(evs) {
			e := evs[m.eventCur.Pos]
			if c := m.snap.Find(e.Actor.ID); c != nil && e.Type == "container" {
				m.tab, m.selID = tabContainers, c.ID
				m.rebuildRows()
				return m, m.openDetail(c, modeOverview)
			}
			m.setStatus("that container no longer exists", true)
		}
	}
	return m, nil
}

func (m Model) detailKey(k string) (tea.Model, tea.Cmd) {
	d := m.detail
	c := m.snap.Find(d.id)
	switch k {
	case "o":
		d.mode = modeOverview
		return m, nil
	case "l":
		return m, m.setMode(modeLogs)
	case "i":
		return m, m.setMode(modeInspect)
	case "e":
		return m, m.shell(c)
	case "x":
		if c != nil {
			if c.Running() || c.State == "paused" || c.State == "restarting" {
				return m, m.act(c, "stop")
			}
			return m, m.act(c, "start")
		}
	case "r":
		return m, m.act(c, "restart")
	case "p":
		if c != nil && c.State == "paused" {
			return m, m.act(c, "unpause")
		}
		if c != nil && c.Running() {
			return m, m.act(c, "pause")
		}
	}
	switch d.mode {
	case modeLogs:
		rows := m.logRows()
		if mv, ok := listMove(k, rows); ok {
			d.scrollLogs(-mv, rows)
			return m, nil
		}
		switch k {
		case "f", "G":
			d.follow, d.logOff = true, 0
		case "g":
			d.follow, d.logOff = false, len(d.filtered())
			d.scrollLogs(0, rows)
		case "/":
			m.input = &input{label: "filter", text: d.logFilter, set: func(m *Model, s string) {
				if m.detail != nil {
					m.detail.logFilter, m.detail.logOff, m.detail.follow = s, 0, true
				}
			}}
		}
	case modeInspect:
		rows := m.inspectRows()
		if mv, ok := listMove(k, rows); ok {
			d.inspOff = max(0, min(d.inspOff+mv, len(d.inspect)-rows))
		}
	}
	return m, nil
}

func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch {
	case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelUp:
		return m.handleKey(tea.KeyMsg{Type: tea.KeyUp})
	case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelDown:
		return m.handleKey(tea.KeyMsg{Type: tea.KeyDown})
	case msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft:
		return m, nil
	}
	if msg.Y == chrome.TabRow || msg.Y == chrome.TabRow+1 {
		if i, ok := m.header().TabAt(msg.X, m.w); ok {
			return m, m.switchTab(tab(i))
		}
		return m, nil
	}
	// Clicking a container's row selects it; clicking it again opens it.
	if m.tab == tabContainers && m.detail == nil && !m.help && m.snap != nil {
		first, rows := m.containerTableGeometry()
		if i := msg.Y - first; i >= 0 && i < rows && m.ccur.Offset+i < len(m.rowIDs) {
			id := m.rowIDs[m.ccur.Offset+i]
			if id == m.selID {
				return m, m.openDetail(m.snap.Find(id), modeOverview)
			}
			m.ccur.Pos, m.selID = m.ccur.Offset+i, id
		}
	}
	return m, nil
}

// shell opens an interactive shell in c, or explains why it cannot.
func (m *Model) shell(c *engine.Container) tea.Cmd {
	if c == nil {
		return nil
	}
	live, ok := m.src.(*engine.Live)
	switch {
	case !ok:
		m.setStatus("a shell needs a live engine, not the demo or a recording", true)
		return nil
	case !c.Running():
		m.setStatus(c.Name()+" is not running: start it first (x)", true)
		return nil
	}
	return tea.Exec(newShell(m.ctx, live, c.ID, c.Name()), func(err error) tea.Msg {
		if err != nil {
			return statusMsg{"shell: " + err.Error(), true}
		}
		return statusMsg{"left the shell in " + c.Name(), false}
	})
}
