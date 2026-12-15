// Package ui is harbor's terminal interface, built on tuikit.
package ui

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/arthurdaquinosilva/harbor/internal/config"
	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/harbor/internal/plan"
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
	tabNetworks
	tabEvents
	tabLearn
	numTabs
)

var tabs = []chrome.Tab{
	{Name: "Containers", Short: "Cont"},
	{Name: "Images", Short: "Img"},
	{Name: "Volumes", Short: "Vol"},
	{Name: "Networks", Short: "Net"},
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
	// Replay controls the recording Source plays, when it is one; its
	// clock is the UI's.
	Replay Replay
	// Rewind is how much of the recent past to keep for [ and ]; 0 turns
	// rewind off.
	Rewind time.Duration
	// Session is how the last one was left, or the settings file says.
	Session config.State
}

// Replay controls a recording being played back (record.Player).
type Replay interface {
	Now() time.Time
	Speed() float64
	SetSpeed(float64)
	Paused() bool
	SetPaused(bool)
	Ended() bool
}

// replaySpeeds are the speeds + and - step through.
var replaySpeeds = []float64{0.25, 0.5, 1, 2, 4, 8, 16, 32, 64}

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
	first  tea.Cmd // what the view at startup needs read

	src      engine.Source
	sampler  *engine.Sampler
	replay   Replay // nil when the engine is live
	connect  func(ctx context.Context) (engine.Source, []engine.Attempt)
	attempts []engine.Attempt
	snap     *engine.Snapshot
	err      error // the last reading's error
	paused   bool
	hist     map[string]*history

	// The latest reading, which is what snap, signs and hist are unless
	// the screen shows the past.
	liveSnap  *engine.Snapshot
	liveSigns []explain.Sign
	liveHist  map[string]*history
	past      *past // nil when rewind is off
	at        int64 // the past reading shown, or -1

	events     []docker.Event // newest last
	eventsCh   <-chan docker.Event
	eventsErrc <-chan error
	eventsErr  error         // why the event stream stopped; nil while it runs
	eventsGen  int           // tells a stream's messages from an older one's
	eventsWait time.Duration // before the next reconnection
	lastEvent  int64         // TimeNano of the newest event, to resume from
	eventCur   widget.Cursor
	eventsFilt string

	// Containers tab.
	ccur     widget.Cursor
	selID    string
	filter   string
	sortBy   sortKey
	runOnly  bool
	rowIDs   []string // the visible rows, as last built
	rowList  []row
	grouped  bool            // containers under their compose project
	folded   map[string]bool // projects whose containers are hidden
	watch    explain.Watch
	signs    []explain.Sign // what the "What's happening" card says
	detail   *detail
	question *question
	input    *input
	plan     *planView
	menu     *menu
	job      *job
	pull     *pull
	palette  *palette
	stamp    logStamp

	// Images tab.
	images      []docker.Image
	imagesErr   error
	icur        widget.Cursor
	layers      map[string][]docker.HistoryItem
	layersFocus bool
	roots       map[string][]string // each image's layers, see loadRoots
	lcur        widget.Cursor

	// Volumes tab.
	du      *docker.DiskUsage
	duErr   error
	duBusy  bool
	vcur    widget.Cursor
	duTaken time.Time

	// Networks tab.
	nets     []docker.Network
	netsErr  error
	ncur     widget.Cursor
	mapFocus bool
	mapOff   int

	learn    viewport.Model
	learning bool // Learn is open over the current screen, by w
	helpOff  int

	status      string
	statusErr   bool
	statusUntil time.Time
}

// question is a pending confirmation.
type question struct {
	msg string
	yes func(m *Model) tea.Cmd
}

// input is the footer's text field: a filter, which applies as it is
// typed, or with done, a question answered by enter.
type input struct {
	label string
	text  string
	set   func(m *Model, s string)
	done  func(m *Model, s string) tea.Cmd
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
		version: opts.Version, interval: opts.Interval, clock: opts.Now, ctx: ctx, cancel: cancel, replay: opts.Replay,
		connect: opts.Connect, attempts: opts.Attempts, hist: map[string]*history{},
		layers: map[string][]docker.HistoryItem{}, roots: map[string][]string{}, learn: viewport.New(0, 0), grouped: true, folded: map[string]bool{},
	}
	if m.interval <= 0 {
		m.interval = 2 * time.Second
	}
	m.liveHist, m.past, m.at = m.hist, newPast(opts.Rewind, m.interval), -1
	if m.clock == nil && m.replay != nil {
		m.clock = m.replay.Now
	}
	if m.clock == nil {
		m.clock = time.Now
	}
	if opts.Source != nil {
		m.setSource(opts.Source)
	}
	s := opts.Session
	m.tab = tab(max(0, slices.Index(config.Tabs, s.Tab)))
	m.sortBy = sortKey(max(0, slices.Index(config.Sorts, s.Sort)))
	m.runOnly, m.grouped = s.RunningOnly, !s.Ungrouped
	m.first = m.loadTab()
	return m
}

// Session is what to remember for the next run.
func (m Model) Session() config.State {
	return config.State{Tab: config.Tabs[m.tab], Sort: config.Sorts[m.sortBy], RunningOnly: m.runOnly, Ungrouped: !m.grouped}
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
	eventsStartMsg struct {
		ch   <-chan docker.Event
		errc <-chan error
		gen  int
	}
	eventsMsg struct {
		events []docker.Event
		closed bool
		err    error // why it closed
		gen    int
	}
	logMsg struct {
		gen   int
		items []logItem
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
		du   *docker.DiskUsage
		nets []docker.Network
		err  error
	}
	// resampleMsg is a reading taken between ticks, after a change.
	resampleMsg snapMsg
	statusMsg   struct {
		text string
		err  bool
	}
)

// Init implements tea.Model.
func (m Model) Init() tea.Cmd {
	if m.src == nil {
		return m.retryCmd()
	}
	return tea.Batch(m.sampleCmd(), m.startEvents(), m.first)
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

// resampleCmd reads the engine at once, to show what an operation did. It
// uses its own Sampler: the regular one may be in the middle of a reading.
func (m Model) resampleCmd() tea.Cmd {
	src, ctx, now := m.src, m.ctx, m.clock
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		snap, err := engine.NewSampler(src, now).Sample(ctx)
		return resampleMsg{snap, err}
	}
}

func (m Model) tickCmd() tea.Cmd {
	d := m.interval
	if m.replay != nil {
		// A reading per recorded reading, however fast the replay plays.
		d = max(100*time.Millisecond, time.Duration(float64(d)/m.replay.Speed()))
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return tickMsg{} })
}

// setSpeed steps the replay's speed up (d > 0) or down.
func (m *Model) setSpeed(d int) {
	cur := m.replay.Speed()
	i := 0
	for i < len(replaySpeeds)-1 && replaySpeeds[i] < cur {
		i++
	}
	i = max(0, min(len(replaySpeeds)-1, i+d))
	m.replay.SetSpeed(replaySpeeds[i])
	m.setStatus(fmt.Sprintf("replaying at ×%g", replaySpeeds[i]), false)
}

// startEvents subscribes to the engine's events: the last hour's at
// first, and on reconnecting, those since the newest one harbor has (the
// engine resolves since in seconds: addEvents drops the repeats).
func (m Model) startEvents() tea.Cmd {
	src, ctx, gen := m.src, m.ctx, m.eventsGen
	since := m.clock().Add(-time.Hour)
	if m.lastEvent != 0 {
		since = time.Unix(0, m.lastEvent)
	}
	return func() tea.Msg {
		ch, errc := src.Events(ctx, since)
		return eventsStartMsg{ch: ch, errc: errc, gen: gen}
	}
}

func waitEvents(ch <-chan docker.Event, errc <-chan error, gen int) tea.Cmd {
	return func() tea.Msg {
		closed := func(batch []docker.Event) tea.Msg {
			var err error
			select {
			case err = <-errc:
			default:
			}
			if err == nil {
				err = docker.ErrStreamEnded
			}
			return eventsMsg{events: batch, closed: true, err: err, gen: gen}
		}
		e, ok := <-ch
		if !ok {
			return closed(nil)
		}
		batch := []docker.Event{e}
		for len(batch) < 500 {
			select {
			case e, ok := <-ch:
				if !ok {
					return closed(batch)
				}
				batch = append(batch, e)
			default:
				return eventsMsg{events: batch, gen: gen}
			}
		}
		return eventsMsg{events: batch, gen: gen}
	}
}

// Reconnecting to the event stream waits eventsWaitMin, doubling after
// each failure up to eventsWaitMax.
const (
	eventsWaitMin = time.Second
	eventsWaitMax = 30 * time.Second
)

type eventsRetryMsg struct{ gen int }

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
		m.eventsGen++ // a new engine: forget the old one's stream
		m.eventsErr, m.eventsWait = nil, 0
		return m, tea.Batch(m.sampleCmd(), m.startEvents(), m.loadTab())
	case tickMsg:
		if m.paused || m.sampler == nil {
			return m, m.tickCmd()
		}
		return m, tea.Batch(m.sampleCmd(), m.readInside())
	case insideMsg:
		m.takeInside(msg)
		return m, nil
	case openedMsg:
		m.takeOpened(msg)
	case filesMsg:
		m.takeFiles(msg)
		return m, nil
	case imageEnvMsg:
		if d := m.detail; d != nil && d.id == msg.id && d.inside != nil {
			d.inside.imageEnv = msg.env
		}
		return m, nil
	case snapMsg:
		m.err = msg.err
		if msg.err == nil {
			m.apply(msg.snap)
		}
		return m, m.tickCmd()

	case resampleMsg:
		if msg.err == nil && m.liveSnap != nil && !msg.snap.Time.Before(m.liveSnap.Time) {
			m.adopt(msg.snap)
		}
		return m, nil

	case eventsStartMsg:
		if msg.gen != m.eventsGen || msg.ch == nil {
			return m, nil
		}
		m.eventsCh, m.eventsErrc = msg.ch, msg.errc
		return m, waitEvents(msg.ch, msg.errc, msg.gen)
	case eventsMsg:
		if msg.gen != m.eventsGen {
			return m, nil
		}
		if len(msg.events) > 0 {
			if m.eventsErr != nil && m.sampler != nil {
				// Back after a gap: what harbor knew about each container
				// may be stale.
				m.sampler.InvalidateAll()
			}
			m.eventsErr, m.eventsWait = nil, 0
		}
		m.addEvents(msg.events)
		resume := m.resumeLogs(msg.events)
		if m.tab == tabNetworks && slices.ContainsFunc(msg.events, func(e docker.Event) bool { return e.Type == "network" }) {
			resume = tea.Batch(resume, m.loadNets())
		}
		if msg.closed {
			m.eventsErr = msg.err
			m.eventsWait = min(max(2*m.eventsWait, eventsWaitMin), eventsWaitMax)
			gen := m.eventsGen
			return m, tea.Batch(resume, tea.Tick(m.eventsWait, func(time.Time) tea.Msg { return eventsRetryMsg{gen} }))
		}
		return m, tea.Batch(resume, waitEvents(m.eventsCh, m.eventsErrc, msg.gen))
	case eventsRetryMsg:
		if msg.gen != m.eventsGen || m.src == nil {
			return m, nil
		}
		return m, m.startEvents()

	case logMsg:
		if d := m.detail; d != nil && msg.gen == d.logGen {
			m.addLogs(msg.items)
			return m, waitLogs(d.logCtx, d.logCh, d.logGen)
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
		return m, tea.Batch(m.loadLayers(), m.loadRoots())
	case rootsMsg:
		for id, ls := range msg {
			m.roots[id] = ls
		}
		return m, nil
	case netsMsg:
		if m.netsErr = msg.err; msg.err == nil {
			m.nets = msg.nets
		}
		m.ncur.Move(0, len(m.nets), m.networkRows())
		m.mapOff = min(m.mapOff, m.mapOverflow())
		return m, nil
	case layersMsg:
		if msg.err == nil {
			m.layers[msg.id] = msg.items
		}
		return m, nil
	case diskMsg:
		m.duBusy = false
		m.duErr = msg.err
		if msg.err == nil {
			m.du, m.duTaken = msg.du, m.clock()
			if msg.nets != nil {
				m.nets = msg.nets
			}
			if m.plan != nil {
				m.plan.wait = false
				m.replan()
			}
		}
		return m, nil

	case jobMsg:
		return m, m.jobDone(msg)
	case pullMsg:
		return m, m.pullProgress(msg)
	case statusMsg:
		m.setStatus(msg.text, msg.err)
		return m, nil
	}
	return m, nil
}

// apply takes in a new reading. It goes on the screen unless that shows
// the past.
func (m *Model) apply(s *engine.Snapshot) {
	m.liveSnap = s
	pushReading(m.liveHist, s)
	m.liveSigns = m.watch.Update(s)
	if m.past != nil {
		m.past.add(s, m.liveSigns)
	}
	if m.rewound() {
		if m.at < m.past.first { // the moment shown is no longer remembered
			m.showPast(m.past.first)
		}
		return
	}
	m.snap, m.signs = s, m.liveSigns
	m.rebuildRows()
}

// pushReading adds a reading to each container's graphs, and drops those
// of containers that are gone. Live readings and rewind both go through
// here, so a past graph is the one that was on screen then.
func pushReading(hist map[string]*history, s *engine.Snapshot) {
	seen := map[string]bool{}
	for _, c := range s.Containers {
		seen[c.ID] = true
		if !c.Primed {
			continue
		}
		h := hist[c.ID]
		if h == nil {
			h = newHistory()
			hist[c.ID] = h
		}
		h.cpu.Push(c.CPUFrac(s.Info.NCPU))
		h.mem.Push(c.MemFrac())
		h.rx.Push(c.RxBps)
		h.tx.Push(c.TxBps)
		h.rd.Push(c.ReadBps)
		h.wr.Push(c.WriteBps)
	}
	for id := range hist {
		if !seen[id] {
			delete(hist, id)
		}
	}
}

// adopt shows a reading taken between ticks: the containers there are and
// their states, with the rates of the last regular one.
func (m *Model) adopt(s *engine.Snapshot) {
	for _, c := range s.Containers {
		old := m.liveSnap.Find(c.ID)
		if old == nil || !c.Sampled || !old.Primed {
			continue
		}
		base, insp, state := c.Container, c.Inspect, *old
		state.Container, state.Inspect = base, insp
		*c = state
	}
	m.liveSnap = s
	if m.rewound() {
		return
	}
	m.snap = s
	if d := m.detail; d != nil && d.proj == "" && s.Find(d.id) == nil {
		m.closeDetail()
	}
	m.rebuildRows()
}

func (m *Model) addEvents(es []docker.Event) {
	es = m.newEvents(es)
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

// newEvents drops events harbor already has: a resumed stream repeats
// those of the second it resumes from.
func (m *Model) newEvents(es []docker.Event) []docker.Event {
	out := es[:0:0]
	for _, e := range es {
		if e.Action == "top" { // harbor itself asking, every reading
			continue
		}
		if e.TimeNano < m.lastEvent || (e.TimeNano == m.lastEvent && m.hasEvent(e)) {
			continue
		}
		out = append(out, e)
	}
	for _, e := range out {
		m.lastEvent = max(m.lastEvent, e.TimeNano)
	}
	return out
}

// hasEvent reports whether e is among the newest events harbor has.
func (m *Model) hasEvent(e docker.Event) bool {
	for i := len(m.events) - 1; i >= 0 && m.events[i].TimeNano >= e.TimeNano; i-- {
		if o := m.events[i]; o.TimeNano == e.TimeNano && o.Action == e.Action && o.Actor.ID == e.Actor.ID {
			return true
		}
	}
	return false
}

// containerEvents returns the recent events about one container, oldest
// first.
func (m Model) containerEvents(id string) []docker.Event {
	var out []docker.Event
	for _, e := range m.shownEvents() {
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
	m.learn.SetContent(learnText(m.learn.Width))
}

// learnText is the Learn view's text for a viewport w wide.
func learnText(w int) string { return learn.Render(learnIntro, topics, w) }

const learnIntro = "What harbor shows, where Docker keeps it, and why the numbers behave as they do."

func (m *Model) switchTab(t tab) tea.Cmd {
	m.closeDetail()
	if !t.hasPast() && t != tabLearn {
		m.goLive()
	}
	m.tab, m.help, m.layersFocus, m.mapFocus, m.plan, m.menu, m.learning = t, false, false, false, nil, nil, false
	m.palette = nil
	return m.loadTab()
}

// loadTab reads what the open tab shows and harbor does not have.
func (m *Model) loadTab() tea.Cmd {
	switch m.tab {
	case tabImages:
		if m.src != nil {
			return m.loadImages()
		}
	case tabNetworks:
		if m.src != nil {
			return m.loadNets()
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
		nets, _ := src.Networks(ctx) // a recording has none: plans are not made from it
		du, err := src.DiskUsage(ctx)
		if err != nil {
			return diskMsg{nil, nil, err}
		}
		return diskMsg{&du, nets, nil}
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
	m.rowList = m.groupRows(list)
	m.rowIDs = make([]string, len(m.rowList))
	m.ccur.Pos = -1
	first := 0 // a container, whose live cards say more than a project's line
	for i, r := range m.rowList {
		m.rowIDs[i] = r.id()
		if r.id() == m.selID {
			m.ccur.Pos = i
		}
		if r.c != nil && (first == 0 && m.rowList[0].proj != nil) {
			first = i
		}
	}
	if m.ccur.Pos < 0 {
		m.ccur.Pos = first
	}
	if len(m.rowIDs) > 0 {
		m.selID = m.rowIDs[m.ccur.Pos]
	}
	m.ccur.Scroll(len(m.rowIDs), m.containerRows())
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
func (m *Model) act(c *engine.Container, v engine.Verb) tea.Cmd {
	if c == nil || !m.mayChange() {
		return nil
	}
	name := sanitize(c.Name())
	verbs := map[engine.Verb]string{engine.Stop: "Stop " + name + "?", engine.Restart: "Restart " + name + "?",
		engine.Kill: "Kill " + name + "? SIGKILL gives it no chance to finish writing"}
	done := map[engine.Verb]string{engine.Start: "started", engine.Stop: "stopped", engine.Restart: "restarted", engine.Pause: "paused",
		engine.Unpause: "resumed", engine.Kill: "killed"}
	p := plan.Plan{Title: string(v) + " " + name, Done: name + " " + done[v],
		Ops: []engine.Op{{Verb: v, Kind: engine.KindContainer, ID: c.ID, Name: c.Name()}}}
	if v == engine.Stop {
		p.Ops = plan.StopOps(c)
	}
	if q := verbs[v]; q != "" {
		m.question = &question{msg: q, yes: func(m *Model) tea.Cmd { return m.startJob(p) }}
		return nil
	}
	return m.startJob(p)
}

// toggle stops a container, or starts a stopped one.
func (m *Model) toggle(c *engine.Container) tea.Cmd {
	if c == nil {
		return nil
	}
	if plan.Alive(c) {
		return m.act(c, engine.Stop)
	}
	return m.act(c, engine.Start)
}

func (m *Model) pauseToggle(c *engine.Container) tea.Cmd {
	switch {
	case c != nil && c.State == "paused":
		return m.act(c, engine.Unpause)
	case c != nil && c.Running():
		return m.act(c, engine.Pause)
	}
	return nil
}

func (m *Model) kill(c *engine.Container) tea.Cmd {
	if c != nil && !plan.Alive(c) {
		m.setStatus(sanitize(c.Name())+" is not running", true)
		return nil
	}
	return m.act(c, engine.Kill)
}
