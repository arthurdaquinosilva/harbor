// Package ui is harbor's terminal interface, built on tuikit.
package ui

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/learn"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// The logo: "harbor" drawn two rows tall with half blocks, in the colours
// of the sea (pulse's runs blue to purple).
var logo = chrome.Logo{
	Rows: [2][]string{
		{"█ █", "▄▀█", "█▀█", "█▄▄", "█▀█", "█▀█"},
		{"█▀█", "█▀█", "█▀▄", "█▄█", "█▄█", "█▀▄"},
	},
	Colors: func() []lipgloss.Color { return []lipgloss.Color{style.C.Teal, style.C.Cyan, style.C.Blue} },
}

type tab int

const (
	tabContainers tab = iota
	tabImages
	tabVolumes
	tabEvents
	tabLearn
	numTabs
)

var tabs = []chrome.Tab{
	{Name: "Containers", Short: "Cont"},
	{Name: "Images", Short: "Img"},
	{Name: "Volumes", Short: "Vol"},
	{Name: "Events", Short: "Ev"},
	{Name: "Learn"},
}

// Options configure the UI.
type Options struct {
	Version  string
	Source   engine.Source // nil when no engine answered yet
	Interval time.Duration // between readings; 2 s when zero
	// Connect looks for an engine again; the UI calls it while it has none.
	Connect  func(ctx context.Context) (engine.Source, []engine.Attempt)
	Attempts []engine.Attempt // what the first search found
	Now      func() time.Time
}

// historyLen is how many readings each graph keeps: enough for the widest
// terminal.
const historyLen = 400

// history holds one container's recent readings, oldest first.
type history struct {
	cpu, mem, rx, tx, rd, wr *widget.Ring
}

func newHistory() *history {
	r := func() *widget.Ring { return widget.NewRing(historyLen) }
	return &history{r(), r(), r(), r(), r(), r()}
}

// Model is the Bubble Tea model.
type Model struct {
	w, h     int
	tab      tab
	help     bool
	version  string
	interval time.Duration
	clock    func() time.Time

	ctx    context.Context
	cancel context.CancelFunc

	src      engine.Source
	sampler  *engine.Sampler
	connect  func(ctx context.Context) (engine.Source, []engine.Attempt)
	attempts []engine.Attempt
	snap     *engine.Snapshot
	err      error // the last reading's error
	paused   bool
	hist     map[string]*history

	events     []docker.Event // newest last
	eventsCh   <-chan docker.Event
	eventsErr  error
	eventCur   widget.Cursor
	eventsFilt string

	// Containers tab.
	ccur     widget.Cursor
	selID    string
	filter   string
	sortBy   sortKey
	runOnly  bool
	rowIDs   []string // the visible rows, as last built
	detail   *detail
	question *question
	input    *input

	// Images tab.
	images      []docker.Image
	imagesErr   error
	icur        widget.Cursor
	layers      map[string][]docker.HistoryItem
	layersFocus bool
	lcur        widget.Cursor

	// Volumes tab.
	du      *docker.DiskUsage
	duErr   error
	duBusy  bool
	vcur    widget.Cursor
	duTaken time.Time

	learn viewport.Model

	status      string
	statusErr   bool
	statusUntil time.Time
}

// question is a pending confirmation.
type question struct {
	msg string
	yes func() tea.Cmd
}

// input is the footer's text field, for filters.
type input struct {
	label string
	text  string
	set   func(m *Model, s string)
}

type sortKey int

const (
	sortName sortKey = iota
	sortCPU
	sortMem
	numSorts
)

var sortNames = [...]string{"name", "CPU", "memory"}

// New returns the initial model.
func New(opts Options) Model {
	ctx, cancel := context.WithCancel(context.Background())
	m := Model{
		version: opts.Version, interval: opts.Interval, clock: opts.Now, ctx: ctx, cancel: cancel,
		connect: opts.Connect, attempts: opts.Attempts, hist: map[string]*history{},
		layers: map[string][]docker.HistoryItem{}, learn: viewport.New(0, 0),
	}
	if m.interval <= 0 {
		m.interval = 2 * time.Second
	}
	if m.clock == nil {
		m.clock = time.Now
	}
	if opts.Source != nil {
		m.setSource(opts.Source)
	}
	return m
}

func (m *Model) setSource(src engine.Source) {
	m.src = src
	m.sampler = engine.NewSampler(src, m.clock)
}

// now is the time views measure ages against: the last reading's, so a
// frame shows one consistent moment.
func (m Model) now() time.Time {
	if m.snap != nil {
		return m.snap.Time
	}
	return m.clock()
}

// Messages.
type (
	snapMsg struct {
		snap *engine.Snapshot
		err  error
	}
	tickMsg    struct{}
	connectMsg struct {
		src      engine.Source
		attempts []engine.Attempt
	}
	eventsStartMsg struct{ ch <-chan docker.Event }
	eventsMsg      struct {
		events []docker.Event
		closed bool
	}
	logMsg struct {
		gen   int
		lines []docker.LogLine
		done  bool
		err   error
	}
	inspectMsg struct {
		id  string
		raw []byte
		err error
	}
	imagesMsg struct {
		images []docker.Image
		err    error
	}
	layersMsg struct {
		id    string
		items []docker.HistoryItem
		err   error
	}
	diskMsg struct {
		du  *docker.DiskUsage
		err error
	}
	actionMsg struct {
		what string
		err  error
	}
	statusMsg struct {
		text string
		err  bool
	}
)

// Init implements tea.Model.
func (m Model) Init() tea.Cmd {
	if m.src == nil {
		return m.retryCmd()
	}
	return tea.Batch(m.sampleCmd(), m.startEvents())
}

func (m Model) retryCmd() tea.Cmd {
	if m.connect == nil {
		return nil
	}
	ctx, connect := m.ctx, m.connect
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg {
		src, tries := connect(ctx)
		return connectMsg{src, tries}
	})
}

func (m Model) sampleCmd() tea.Cmd {
	s, ctx := m.sampler, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		snap, err := s.Sample(ctx)
		return snapMsg{snap, err}
	}
}

func (m Model) tickCmd() tea.Cmd {
	return tea.Tick(m.interval, func(time.Time) tea.Msg { return tickMsg{} })
}

// startEvents subscribes to the engine's events, starting an hour back so
// the Events tab and the explanations have some past to show.
func (m Model) startEvents() tea.Cmd {
	src, ctx, since := m.src, m.ctx, m.clock().Add(-time.Hour)
	return func() tea.Msg {
		ch, _ := src.Events(ctx, since)
		return eventsStartMsg{ch}
	}
}

func waitEvents(ch <-chan docker.Event) tea.Cmd {
	return func() tea.Msg {
		e, ok := <-ch
		if !ok {
			return eventsMsg{closed: true}
		}
		batch := []docker.Event{e}
		for len(batch) < 500 {
			select {
			case e, ok := <-ch:
				if !ok {
					return eventsMsg{events: batch, closed: true}
				}
				batch = append(batch, e)
			default:
				return eventsMsg{events: batch}
			}
		}
		return eventsMsg{events: batch}
	}
}

// maxEvents bounds the events kept in memory.
const maxEvents = 2000

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.resizeLearn()
		m.refreshDetailLayout()
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	case tea.MouseMsg:
		return m.handleMouse(msg)

	case connectMsg:
		m.attempts = msg.attempts
		if msg.src == nil {
			return m, m.retryCmd()
		}
		m.setSource(msg.src)
		return m, tea.Batch(m.sampleCmd(), m.startEvents())
	case tickMsg:
		if m.paused || m.sampler == nil {
			return m, m.tickCmd()
		}
		return m, m.sampleCmd()
	case snapMsg:
		m.err = msg.err
		if msg.err == nil {
			m.apply(msg.snap)
		}
		return m, m.tickCmd()

	case eventsStartMsg:
		m.eventsCh = msg.ch
		if msg.ch == nil {
			return m, nil
		}
		return m, waitEvents(msg.ch)
	case eventsMsg:
		m.addEvents(msg.events)
		if msg.closed {
			return m, nil
		}
		return m, waitEvents(m.eventsCh)

	case logMsg:
		if d := m.detail; d != nil && msg.gen == d.logGen {
			d.addLogs(msg.lines)
			if msg.done {
				d.logDone, d.logErr = true, msg.err
				return m, nil
			}
			return m, waitLogs(d.logCh, d.logGen)
		}
		return m, nil
	case inspectMsg:
		if d := m.detail; d != nil && d.id == msg.id {
			d.setInspect(msg.raw, msg.err)
		}
		return m, nil

	case imagesMsg:
		m.images, m.imagesErr = msg.images, msg.err
		sortImages(m.images)
		return m, m.loadLayers()
	case layersMsg:
		if msg.err == nil {
			m.layers[msg.id] = msg.items
		}
		return m, nil
	case diskMsg:
		m.duBusy = false
		m.du, m.duErr = msg.du, msg.err
		m.duTaken = m.clock()
		return m, nil

	case actionMsg:
		if msg.err != nil {
			m.setStatus(msg.what+": "+msg.err.Error(), true)
		} else {
			m.setStatus(msg.what, false)
		}
		if m.sampler == nil {
			return m, nil
		}
		return m, m.sampleCmd()
	case statusMsg:
		m.setStatus(msg.text, msg.err)
		return m, nil
	}
	return m, nil
}

// apply takes in a new reading.
func (m *Model) apply(s *engine.Snapshot) {
	m.snap = s
	seen := map[string]bool{}
	for _, c := range s.Containers {
		seen[c.ID] = true
		if !c.Primed {
			continue
		}
		h := m.hist[c.ID]
		if h == nil {
			h = newHistory()
			m.hist[c.ID] = h
		}
		h.cpu.Push(c.CPUFrac(s.Info.NCPU))
		h.mem.Push(c.MemFrac())
		h.rx.Push(c.RxBps)
		h.tx.Push(c.TxBps)
		h.rd.Push(c.ReadBps)
		h.wr.Push(c.WriteBps)
	}
	for id := range m.hist {
		if !seen[id] {
			delete(m.hist, id)
		}
	}
	m.rebuildRows()
}

func (m *Model) addEvents(es []docker.Event) {
	for _, e := range es {
		if e.Type == "container" && m.sampler != nil {
			switch strings.SplitN(e.Action, ":", 2)[0] {
			case "start", "die", "oom", "restart", "update", "pause", "unpause", "health_status", "rename":
				m.sampler.Invalidate(e.Actor.ID)
			}
		}
	}
	m.events = append(m.events, es...)
	sort.SliceStable(m.events, func(i, j int) bool { return m.events[i].TimeNano < m.events[j].TimeNano })
	if over := len(m.events) - maxEvents; over > 0 {
		m.events = m.events[over:]
	}
}

// containerEvents returns the recent events about one container, oldest
// first.
func (m Model) containerEvents(id string) []docker.Event {
	var out []docker.Event
	for _, e := range m.events {
		if e.Type == "container" && e.Actor.ID == id {
			out = append(out, e)
		}
	}
	return out
}

func (m *Model) setStatus(s string, isErr bool) {
	m.status, m.statusErr, m.statusUntil = s, isErr, m.clock().Add(4*time.Second)
}

func (m *Model) resizeLearn() {
	bw, bh := chrome.BodySize(m.w, m.h)
	m.learn.Width, m.learn.Height = max(0, widget.CardInner(bw)), max(0, widget.CardBody(bh))
	// Below chrome's minimum size the frame says the terminal is too
	// small, but the text is laid out anyway: give it room to wrap.
	m.learn.SetContent(learn.Render("What harbor shows, where Docker keeps it, and why the numbers behave as they do.", topics, max(m.learn.Width, chrome.MinWidth)))
}

func (m *Model) switchTab(t tab) tea.Cmd {
	m.tab, m.help, m.detail, m.layersFocus = t, false, nil, false
	switch t {
	case tabImages:
		if m.src != nil {
			return m.loadImages()
		}
	case tabVolumes:
		if m.src != nil && m.du == nil && !m.duBusy {
			return m.loadDisk()
		}
	}
	return nil
}

func (m Model) loadImages() tea.Cmd {
	src, ctx := m.src, m.ctx
	return func() tea.Msg {
		is, err := src.Images(ctx)
		return imagesMsg{is, err}
	}
}

// loadLayers reads the selected image's history unless it is cached.
func (m Model) loadLayers() tea.Cmd {
	im := m.selectedImage()
	if im == nil || m.src == nil {
		return nil
	}
	if _, ok := m.layers[im.ID]; ok {
		return nil
	}
	src, ctx, id := m.src, m.ctx, im.ID
	return func() tea.Msg {
		h, err := src.History(ctx, id)
		return layersMsg{id, h, err}
	}
}

func (m *Model) loadDisk() tea.Cmd {
	m.duBusy = true
	src, ctx := m.src, m.ctx
	return func() tea.Msg {
		du, err := src.DiskUsage(ctx)
		if err != nil {
			return diskMsg{nil, err}
		}
		return diskMsg{&du, nil}
	}
}

func sortImages(is []docker.Image) {
	sort.SliceStable(is, func(i, j int) bool {
		if is[i].Size != is[j].Size {
			return is[i].Size > is[j].Size
		}
		return is[i].Name() < is[j].Name()
	})
}

func (m Model) selectedImage() *docker.Image {
	if m.icur.Pos < len(m.images) {
		return &m.images[m.icur.Pos]
	}
	return nil
}

// ------------------------------------------------------------ containers ---

// rebuildRows recomputes the visible containers, keeping the selection on
// the same container.
func (m *Model) rebuildRows() {
	if m.snap == nil {
		return
	}
	var list []*engine.Container
	f := strings.ToLower(m.filter)
	for _, c := range m.snap.Containers {
		if m.runOnly && !c.Running() {
			continue
		}
		if f != "" && !strings.Contains(strings.ToLower(c.Name()), f) && !strings.Contains(strings.ToLower(c.Image), f) &&
			!strings.HasPrefix(c.ID, f) {
			continue
		}
		list = append(list, c)
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		// Running containers first, then by the chosen key.
		if a.Running() != b.Running() {
			return a.Running()
		}
		switch m.sortBy {
		case sortCPU:
			if a.CPU != b.CPU {
				return a.CPU > b.CPU
			}
		case sortMem:
			if a.Mem != b.Mem {
				return a.Mem > b.Mem
			}
		}
		return a.Name() < b.Name()
	})
	m.rowIDs = m.rowIDs[:0]
	for _, c := range list {
		m.rowIDs = append(m.rowIDs, c.ID)
	}
	m.ccur.Pos = 0
	for i, id := range m.rowIDs {
		if id == m.selID {
			m.ccur.Pos = i
		}
	}
	if len(m.rowIDs) > 0 {
		m.selID = m.rowIDs[m.ccur.Pos]
	}
	m.ccur.Scroll(len(m.rowIDs), m.containerRows())
}

func (m Model) rows() []*engine.Container {
	out := make([]*engine.Container, 0, len(m.rowIDs))
	for _, id := range m.rowIDs {
		if c := m.snap.Find(id); c != nil {
			out = append(out, c)
		}
	}
	return out
}

func (m Model) selected() *engine.Container {
	if m.snap == nil {
		return nil
	}
	return m.snap.Find(m.selID)
}

func (m *Model) moveContainer(d int) {
	m.ccur.Move(d, len(m.rowIDs), m.containerRows())
	if m.ccur.Pos < len(m.rowIDs) {
		m.selID = m.rowIDs[m.ccur.Pos]
	}
}

// act runs a lifecycle action on c, asking first unless it is harmless
// (start, pause, resume).
func (m *Model) act(c *engine.Container, action string) tea.Cmd {
	if c == nil || m.src == nil {
		return nil
	}
	src, ctx, id, name := m.src, m.ctx, c.ID, c.Name()
	verbs := map[string]string{"start": "Start", "stop": "Stop", "restart": "Restart", "pause": "Pause", "unpause": "Resume", "kill": "Kill"}
	done := map[string]string{"start": "started", "stop": "stopped", "restart": "restarted", "pause": "paused", "unpause": "resumed", "kill": "killed"}
	run := func() tea.Cmd {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			return actionMsg{name + " " + done[action], src.Action(ctx, id, action)}
		}
	}
	if action == "start" || action == "unpause" || action == "pause" {
		return run()
	}
	m.question = &question{msg: verbs[action] + " " + name + "?", yes: run}
	return nil
}
