package ui

import (
	"maps"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

var helpGroups = []chrome.Group{
	{Title: "General", Items: []chrome.Binding{
		{Keys: "1 – 6", Desc: "Containers · Images · Volumes · Networks · Events · Learn"},
		{Keys: "tab", Desc: "next view"},
		{Keys: "ctrl+p", Desc: "find a command or a container by name"},
		{Keys: "w", Desc: "why: the Learn page about what is on screen"},
		{Keys: "P", Desc: "prune: what nothing uses, and what it would free"},
		{Keys: "space", Desc: "pause or resume readings (or a replay)"},
		{Keys: "[ ]", Desc: "rewind: one reading back · forward (esc: live)"},
		{Keys: "{ }", Desc: "rewind: the moment before · after something happened"},
		{Keys: "+ -", Desc: "replay faster · slower"},
		{Keys: "? h", Desc: "toggle this help"},
		{Keys: "q ctrl+c", Desc: "quit"},
	}},
	{Title: "Containers", Items: []chrome.Binding{
		{Keys: "↑↓ j k", Desc: "select"},
		{Keys: "enter", Desc: "details: what happened, config, live usage"},
		{Keys: "l", Desc: "logs"},
		{Keys: "n", Desc: "inside: processes, changed files, health, environment"},
		{Keys: "b", Desc: "browse its files, without a shell"},
		{Keys: "i", Desc: "inspect (the raw JSON)"},
		{Keys: "e", Desc: "open a shell inside (docker exec -it)"},
		{Keys: "x", Desc: "stop, or start a stopped one"},
		{Keys: "r", Desc: "restart"},
		{Keys: "p", Desc: "pause or resume"},
		{Keys: "K", Desc: "kill (SIGKILL)"},
		{Keys: "u", Desc: "change the CPU and memory limits, after a preview"},
		{Keys: "d", Desc: "remove, after showing what goes and what stays"},
		{Keys: "/", Desc: "filter by name, image or ID"},
		{Keys: "s", Desc: "sort by name, CPU, memory"},
		{Keys: "a", Desc: "show all or only running"},
		{Keys: "c", Desc: "group by compose project, or not"},
	}},
	{Title: "On a compose project's line", Items: []chrome.Binding{
		{Keys: "enter", Desc: "fold or unfold it"},
		{Keys: "x", Desc: "stop, start, restart or take down the project"},
		{Keys: "l", Desc: "every container's logs, merged by time"},
		{Keys: "r d", Desc: "restart · take down"},
	}},
	{Title: "Container details", Items: []chrome.Binding{
		{Keys: "o l n b i", Desc: "overview · logs · inside · files · inspect"},
		{Keys: "tab", Desc: "the next of those views (shift+tab: the one before)"},
		{Keys: "enter ←", Desc: "files: open · go up"},
		{Keys: "S", Desc: "files: save here, a directory as a tar"},
		{Keys: "← →", Desc: "inside: the part that scrolls"},
		{Keys: "v", Desc: "inside and inspect: show or hide secrets"},
		{Keys: "e", Desc: "shell"},
		{Keys: "esc", Desc: "back to the list"},
	}},
	{Title: "Logs", Items: []chrome.Binding{
		{Keys: "↑↓ pgup pgdn", Desc: "scroll (stops following)"},
		{Keys: "f G", Desc: "follow new lines"},
		{Keys: "g", Desc: "oldest line"},
		{Keys: "/", Desc: "show only lines containing text"},
		{Keys: "s", Desc: "search: keep every line, go to the matches"},
		{Keys: "n N", Desc: "next match below · above, while searching"},
		{Keys: "t", Desc: "timestamps: time, date and milliseconds, none"},
		{Keys: "S", Desc: "save the lines to a file"},
		{Keys: "y", Desc: "copy the lines on screen"},
	}},
	{Title: "Images", Items: []chrome.Binding{
		{Keys: "↑↓", Desc: "select an image"},
		{Keys: "enter →", Desc: "scroll its layers"},
		{Keys: "p", Desc: "pull an image, or the selected one again"},
		{Keys: "d", Desc: "remove, after showing what goes and what stays"},
	}},
	{Title: "Volumes, networks and events", Items: []chrome.Binding{
		{Keys: "d", Desc: "remove the volume or network, after showing what goes"},
		{Keys: "enter →", Desc: "scroll the network's map"},
		{Keys: "r", Desc: "measure volume sizes again"},
		{Keys: "enter", Desc: "open the event's container"},
		{Keys: "/", Desc: "filter events"},
	}},
	{Title: "What will this do?", Items: []chrome.Binding{
		{Keys: "enter", Desc: "do it"},
		{Keys: "y", Desc: "do it, when it deletes data for good"},
		{Keys: "v", Desc: "delete the container's anonymous volumes too"},
		{Keys: "esc", Desc: "cancel: nothing has changed"},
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
			return m, q.yes(&m)
		}
		return m, nil
	}
	if in := m.input; in != nil {
		switch msg.Type {
		case tea.KeyEnter:
			m.input = nil
			if in.done != nil {
				return m, in.done(&m, in.text)
			}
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

	if m.palette != nil {
		return m.paletteKey(msg)
	}
	if k == "ctrl+p" {
		m.palette = &palette{}
		return m, nil
	}

	switch k {
	case "q":
		m.quit()
		return m, tea.Quit
	case "?", "h":
		m.help, m.helpOff = !m.help, 0
		return m, nil
	case "w":
		if !m.help && !m.learning && m.snap != nil {
			m.why()
		}
		return m, nil
	case "esc":
		switch {
		case m.help:
			m.help = false
		case m.learning:
			m.learning = false
		case m.menu != nil:
			m.menu = nil
		case m.plan != nil:
			m.plan = nil
		case m.rewound():
			m.goLive()
		case m.detail != nil && m.detail.mode == modeLogs && m.detail.search != nil:
			m.detail.search = nil
		case m.detail != nil && m.detail.mode == modeFiles && m.detail.files != nil && m.detail.files.file != nil:
			m.detail.files.file = nil
		case m.detail != nil:
			m.closeDetail()
		case m.layersFocus:
			m.layersFocus = false
		case m.mapFocus:
			m.mapFocus = false
		case m.tab == tabContainers && m.filter != "":
			m.filter = ""
			m.rebuildRows()
		case m.tab == tabEvents && m.eventsFilt != "":
			m.eventsFilt = ""
		}
		return m, nil
	case "1", "2", "3", "4", "5", "6":
		return m, m.switchTab(tab(k[0] - '1'))
	case "tab", "shift+tab":
		if d := m.detail; d != nil && d.proj == "" && !m.help && !m.learning && m.menu == nil && m.plan == nil && m.snap != nil {
			if k == "tab" {
				return m, m.nextMode(1)
			}
			return m, m.nextMode(-1)
		}
		if k == "tab" {
			return m, m.switchTab((m.tab + 1) % numTabs)
		}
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
		bw, bh := m.bodySize()
		rows := widget.CardBody(bh)
		if d, ok := listMove(k, rows); ok {
			m.helpOff = max(0, min(m.helpOff+d, len(chrome.HelpLines(helpGroups, helpNote, bw))-rows))
		}
		return m, nil
	}
	if m.learning || m.tab == tabLearn {
		var cmd tea.Cmd
		m.learn, cmd = m.learn.Update(msg)
		return m, cmd
	}
	switch {
	case m.menu != nil:
		return m.menuKey(k)
	case m.plan != nil:
		return m.planKey(k)
	case m.src == nil || m.snap == nil:
		return m, nil
	case k == "[":
		m.step(-1)
		return m, nil
	case k == "]":
		m.step(1)
		return m, nil
	case k == "{":
		m.jump(-1)
		return m, nil
	case k == "}":
		m.jump(1)
		return m, nil
	case m.detail != nil:
		return m.detailKey(k)
	case k == "P" && m.tab != tabEvents:
		return m, m.openPruneMenu()
	}
	switch m.tab {
	case tabContainers:
		return m.containersKey(k)
	case tabImages:
		return m.imagesKey(k)
	case tabVolumes:
		return m.volumesKey(k)
	case tabNetworks:
		return m.networksKey(k)
	case tabEvents:
		return m.eventsKey(k)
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
	switch k {
	case "/", "s", "a", "c":
	default:
		if p := m.selectedProject(); p != nil {
			return m.projectKey(p, k)
		}
	}
	c := m.selected()
	switch k {
	case "c":
		m.grouped = !m.grouped
		m.rebuildRows()
	case "d":
		return m, m.openContainerPlan(c)
	case "K":
		return m, m.kill(c)
	case "u":
		return m, m.askLimits(c)
	case "enter":
		return m, m.openDetail(c, modeOverview)
	case "l":
		return m, m.openDetail(c, modeLogs)
	case "n":
		return m, m.openDetail(c, modeInside)
	case "b":
		return m, m.openDetail(c, modeFiles)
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
		return m, m.toggle(c)
	case "r":
		return m, m.act(c, engine.Restart)
	case "p":
		return m, m.pauseToggle(c)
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
	case "d":
		if im := m.selectedImage(); im != nil {
			return m, m.openImagePlan(*im)
		}
	case "p":
		return m, m.askPull()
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
	switch k {
	case "r":
		if !m.duBusy {
			return m, m.loadDisk()
		}
	case "d":
		if vs := m.volumes(); m.vcur.Pos < len(vs) {
			return m, m.openVolumePlan(vs[m.vcur.Pos])
		}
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
				m.unfold(engine.ProjectOf(c))
				m.rebuildRows()
				return m, m.openDetail(c, modeOverview)
			}
			m.setStatus("that container no longer exists", true)
		}
	}
	return m, nil
}

// unfold shows a project's containers.
func (m *Model) unfold(project string) {
	m.folded = maps.Clone(m.folded) // Update works on a copy of the model: leave the original's alone
	delete(m.folded, project)
}

func (m Model) detailKey(k string) (tea.Model, tea.Cmd) {
	d := m.detail
	c := m.snap.Find(d.id)
	if d.mode == modeLogs {
		if cmd, ok := m.logToolKey(k); ok {
			return m, cmd
		}
	}
	if d.proj != "" { // a project's merged logs: no container to act on
		switch k {
		case "o", "l", "n", "i", "e", "v", "x", "r", "p", "d", "K", "u", "b":
			return m, nil
		}
	}
	switch k {
	case "d":
		return m, m.openContainerPlan(c)
	case "K":
		return m, m.kill(c)
	case "u":
		return m, m.askLimits(c)
	case "o":
		d.mode = modeOverview
		return m, nil
	case "l":
		return m, m.setMode(modeLogs)
	case "n":
		return m, m.setMode(modeInside)
	case "v":
		if d.mode == modeInside || d.mode == modeInspect {
			d.reveal = !d.reveal
		}
		return m, nil
	case "b":
		return m, m.setMode(modeFiles)
	case "i":
		return m, m.setMode(modeInspect)
	case "e":
		return m, m.shell(c)
	case "x":
		return m, m.toggle(c)
	case "r":
		return m, m.act(c, engine.Restart)
	case "p":
		return m, m.pauseToggle(c)
	}
	switch d.mode {
	case modeLogs:
		rows := m.logRows()
		if mv, ok := listMove(k, rows); ok {
			if lines := d.filtered(); d.follow && m.rewound() {
				d.logOff = len(lines) - m.logEnd(lines) // scroll from what is shown
			}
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
	case modeInside:
		return m.insideKey(k)
	case modeFiles:
		return m.filesKey(k)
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
	case m.rewound() && m.timelineShown() && msg.Y == m.h-1 && msg.Button == tea.MouseButtonLeft &&
		(msg.Action == tea.MouseActionPress || msg.Action == tea.MouseActionMotion):
		m.timelineClick(msg.X)
		return m, nil
	case msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft:
		return m, nil
	}
	if msg.Y == chrome.TabRow || msg.Y == chrome.TabRow+1 {
		if i, ok := m.header().TabAt(msg.X, m.w); ok {
			return m, m.switchTab(tab(i))
		}
		return m, nil
	}
	if m.plan != nil || m.menu != nil || m.learning || m.palette != nil {
		return m, nil
	}
	if d := m.detail; d != nil && d.proj == "" && !m.help && m.snap != nil {
		if lines := strings.Split(m.View(), "\n"); msg.Y < len(lines) {
			if mode, ok := modeAt(lines[msg.Y], msg.X); ok {
				return m, m.setMode(mode)
			}
		}
	}
	// Clicking a container's row selects it; clicking it again opens it.
	if m.tab == tabContainers && m.detail == nil && !m.help && m.snap != nil {
		first, rows := m.containerTableGeometry()
		if i := msg.Y - first; i >= 0 && i < rows && m.ccur.Offset+i < len(m.rowIDs) {
			id := m.rowIDs[m.ccur.Offset+i]
			if id == m.selID {
				return m.containersKey("enter")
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
	live, ok := engine.LiveOf(m.src)
	switch {
	case m.rewound():
		m.setStatus("this is the past: press esc to return to live first", true)
		return nil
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
