package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/plan"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// planView is the open "What will this do?" screen.
type planView struct {
	p plan.Plan
	// build works the plan out again when the sizes arrive or v is
	// pressed; ok is false when what it is about has gone.
	build func(s plan.State, anon bool) (p plan.Plan, ok bool)
	anon  bool
	// wait is set while the plan needs a fresh measurement before it may
	// run: what it removes depends on it.
	wait bool
	off  int
}

func (m Model) planState() plan.State {
	return plan.State{Snap: m.snap, Disk: m.du, Networks: m.nets}
}

// mayChange reports whether the source can be changed, and says why not.
func (m *Model) mayChange() bool {
	switch {
	case m.replay != nil:
		m.setStatus("this is a recording: nothing in it can be changed", true)
		return false
	case m.src == nil || m.snap == nil:
		return false
	case m.rewound():
		m.setStatus("this is the past: press esc to return to live first", true)
		return false
	case m.job != nil:
		m.setStatus("still working: "+m.job.title, true)
		return false
	}
	return true
}

// openPlan shows what an operation would do, and measures the disk again
// for it. A plan that needs the measurement waits for it.
func (m *Model) openPlan(needs bool, build func(plan.State, bool) (plan.Plan, bool)) tea.Cmd {
	if !m.mayChange() {
		return nil
	}
	p, ok := build(m.planState(), false)
	if !ok {
		return nil
	}
	m.menu = nil
	m.plan = &planView{p: p, build: build, wait: needs}
	if m.duBusy { // one is on its way already
		return nil
	}
	return m.loadDisk()
}

func (m *Model) openContainerPlan(c *engine.Container) tea.Cmd {
	if c == nil {
		return nil
	}
	id := c.ID
	return m.openPlan(false, func(s plan.State, anon bool) (plan.Plan, bool) {
		c := s.Snap.Find(id)
		if c == nil {
			return plan.Plan{}, false
		}
		return plan.RemoveContainer(s, c, anon), true
	})
}

func (m *Model) openProjectPlan(name string, make func(plan.State, *engine.Project) plan.Plan) tea.Cmd {
	return m.openPlan(true, func(s plan.State, _ bool) (plan.Plan, bool) {
		p := s.Snap.FindProject(name)
		if p == nil {
			return plan.Plan{}, false
		}
		return make(s, p), true
	})
}

func (m *Model) openImagePlan(im docker.Image) tea.Cmd {
	return m.openPlan(false, func(s plan.State, _ bool) (plan.Plan, bool) { return plan.RemoveImage(s, im), true })
}

func (m *Model) openVolumePlan(v docker.Volume) tea.Cmd {
	return m.openPlan(false, func(s plan.State, _ bool) (plan.Plan, bool) { return plan.RemoveVolume(s, v), true })
}

// replan works the open plan out again.
func (m *Model) replan() {
	pv := m.plan
	p, ok := pv.build(m.planState(), pv.anon)
	if !ok {
		m.plan = nil
		m.setStatus("it no longer exists", true)
		return
	}
	pv.p = p
}

func (pv *planView) runnable() bool { return !pv.wait && pv.p.Blocked == "" && len(pv.p.Ops) > 0 }

func (m Model) planKey(k string) (tea.Model, tea.Cmd) {
	pv := m.plan
	if d, ok := listMove(k, 10); ok {
		pv.off = max(0, min(pv.off+d, m.planOverflow()))
		return m, nil
	}
	switch k {
	case "v":
		if pv.p.Anon > 0 {
			pv.anon = !pv.anon
			m.replan()
		}
	case "enter", "y":
		// What cannot be undone takes a key of its own, not the one that
		// opened everything on the way here.
		want := "enter"
		if pv.p.Loses {
			want = "y"
		}
		switch {
		case !pv.runnable():
		case k != want:
			if want == "y" {
				m.setStatus("this deletes data for good: press y", true)
			}
		default:
			return m, m.startJob(pv.p)
		}
	}
	return m, nil
}

// planLayout places the explanation and the list of what it acts on.
func planLayout(w, h, items int) (side bool, textW, textH, listW, listH int) {
	if items == 0 { // the explanation is all there is
		return false, w, h, w, 0
	}
	if w >= 110 {
		ws := layout.Split(w, 0.58, 0.42)
		return true, ws[0], h, ws[1], h
	}
	listH = min(items+widget.CardChrome, max(h/3, widget.CardChrome+2))
	return false, w, h - listH - layout.GapY, w, listH
}

func (m Model) planTexts(textW, listW int) (text, list []string) {
	p := m.plan.p
	inner := widget.CardInner(textW)
	n, bound := p.Frees()
	removes := p.Removes()
	var head string
	switch {
	case p.Blocked != "" || !removes:
		head = style.S.Big.Render(format.Truncate(sanitize(p.Title), inner))
	case !p.Measured && m.duErr != nil:
		head = style.S.Big.Render(format.Truncate(sanitize(p.Title), inner))
	case !p.Measured:
		head = style.S.Muted.Render("measuring what it would free…")
	case n == 0 && bound != plan.AtLeast:
		head = style.S.Big.Render("Frees nothing") + style.S.Muted.Render("  on "+machine(m.snap.Info)+"'s disk")
	case n == 0:
		head = style.S.Muted.Render("The engine does not say how much this frees")
	default:
		size := bound.Of(format.Bytes(uint64(n)))
		head = style.S.Muted.Render("Frees ") + style.S.Big.Render(size) + style.S.Muted.Render("  on "+machine(m.snap.Info)+"'s disk")
	}
	text = append([]string{head, ""}, m.findingLines(p.Points, min(inner, 110))...) // longer lines are hard to read

	inner = widget.CardInner(listW)
	const sizeW = 9
	for _, it := range p.Items {
		size := strings.Repeat(" ", sizeW)
		switch {
		case !removes:
			size = ""
		case it.Size > 0:
			size = style.S.Subtle.Render(layout.FitLeft(format.Bytes(uint64(it.Size)), sizeW))
		case it.Size < 0:
			size = style.S.Faint.Render(layout.FitLeft("?", sizeW))
		}
		mark := style.FG(kindColor(it.Kind)).Render("●")
		if it.Lost {
			mark = style.FG(style.C.Red).Render("✗")
		}
		note := string(it.Kind)
		if it.Note != "" {
			note += ", " + it.Note
		}
		l := mark + " " + style.S.Text.Render(sanitize(it.Name)) + style.S.Muted.Render("  "+sanitize(note))
		list = append(list, layout.Spread(layout.Fit(l, max(0, inner-layout.Width(size)-1)), size, inner))
	}
	return text, list
}

func kindColor(k engine.Kind) styleColor {
	switch k {
	case engine.KindContainer:
		return colLayers
	case engine.KindImage:
		return colImages
	case engine.KindVolume:
		return colVolumes
	case engine.KindCache:
		return colCache
	}
	return style.C.Muted
}

// planOverflow is how far the longer of the two cards scrolls.
func (m Model) planOverflow() int {
	bw, bh := m.bodySize()
	_, tw, th, lw, lh := planLayout(bw, bh, len(m.plan.p.Items))
	text, list := m.planTexts(tw, lw)
	return max(0, len(text)-widget.CardBody(th), len(list)-max(0, widget.CardBody(lh)))
}

// scrolled is the part of lines a card h tall shows from off, and, when
// they do not all fit, which part that is.
func scrolled(lines []string, off, h int) ([]string, string) {
	rows := widget.CardBody(h)
	if len(lines) <= rows || rows <= 0 {
		return lines, ""
	}
	off = max(0, min(off, len(lines)-rows))
	return lines[off : off+rows], style.S.Muted.Render(fmt.Sprintf("%d–%d of %d", off+1, off+rows, len(lines)))
}

func (m Model) viewPlan(w, h int) string {
	p := m.plan.p
	side, tw, th, lw, lh := planLayout(w, h, len(p.Items))
	text, list := m.planTexts(tw, lw)
	text, part := scrolled(text, m.plan.off, th)
	info := style.S.Key.Render(format.Truncate(sanitize(p.Command), max(0, tw-30)))
	if part != "" {
		info = part + sep() + style.S.Key.Render(format.Truncate(sanitize(p.Command), max(0, tw-46)))
	}
	title := "What will this do?"
	a := widget.Card(title, info, text, tw, th, true)
	if len(p.Items) == 0 {
		return widget.Card(title, info, text, w, h, true)
	}
	listTitle := "What goes"
	switch {
	case p.Blocked != "":
		listTitle = "What would go"
	case !p.Removes():
		listTitle = "In this order"
	}
	list, part = scrolled(list, m.plan.off, lh)
	b := widget.Card(listTitle, part, list, lw, lh, false)
	if side {
		return layout.Row(a, b)
	}
	return layout.Stack(a, b)
}

func (m Model) planHints() []string {
	pv := m.plan
	var hints []string
	switch {
	case pv.p.Blocked != "":
	case pv.wait && m.duErr != nil:
		hints = append(hints, style.S.Muted.Render("could not measure"))
	case pv.wait:
		hints = append(hints, style.S.Muted.Render("measuring…"))
	case pv.p.Loses:
		hints = append(hints, chrome.Hint("y", "delete for good"))
	default:
		hints = append(hints, chrome.Hint("enter", "do it"))
	}
	if pv.p.Anon > 0 {
		what := "delete its anonymous volumes too"
		if pv.anon {
			what = "keep its anonymous volumes"
		}
		hints = append(hints, chrome.Hint("v", what))
	}
	if m.planOverflow() > 0 {
		hints = append(hints, chrome.Hint("↑↓", "scroll"))
	}
	return append(hints, chrome.Hint("esc", "cancel"), chrome.Hint("q", "quit"))
}

// ------------------------------------------------------------------ jobs ---

// job runs a plan's operations one after the other.
type job struct {
	title, done string
	ops         []engine.Op
	i           int
	freed       int64 // as the plan worked out, and as the engine says
	bound       plan.Bound
	errs        []error
}

type jobMsg struct {
	freed int64
	err   error
}

func (m *Model) startJob(p plan.Plan) tea.Cmd {
	if !m.mayChange() || len(p.Ops) == 0 {
		return nil
	}
	j := &job{title: p.Title, done: p.Done, ops: p.Ops}
	if p.Measured && p.Removes() {
		j.freed, j.bound = p.Frees()
	}
	m.job, m.plan = j, nil
	return m.jobStep()
}

func (m Model) jobStep() tea.Cmd {
	src, ctx, op := m.src, m.ctx, m.job.ops[m.job.i]
	return func() tea.Msg {
		// Generous: stopping waits for the container's own grace period.
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		freed, err := src.Do(ctx, op)
		var api *docker.APIError
		if op.Verb == engine.Remove && errors.As(err, &api) && api.Status == 404 {
			err = nil // already gone
		}
		if err != nil {
			err = fmt.Errorf("%s %s: %w", op.Verb, op.Name, err)
		}
		return jobMsg{freed, err}
	}
}

func (m *Model) jobDone(msg jobMsg) tea.Cmd {
	j := m.job
	if j == nil {
		return nil
	}
	if msg.err != nil {
		j.errs = append(j.errs, msg.err)
	}
	if j.i++; j.i < len(j.ops) {
		return m.jobStep()
	}
	m.job = nil
	switch n := len(j.errs); {
	case n == 1 && len(j.ops) == 1:
		m.setStatus(sanitize(j.errs[0].Error()), true)
	case n > 0:
		m.setStatus(sanitize(fmt.Sprintf("%d of %d steps failed: %v", n, len(j.ops), j.errs[0])), true)
	default:
		s := j.done
		if j.freed > 0 {
			s += ", freed " + j.bound.Of(format.Bytes(uint64(j.freed)))
		}
		m.setStatus(sanitize(s), false)
	}
	m.statusUntil = m.clock().Add(8 * time.Second) // it may have taken a while: leave time to see it
	cmds := []tea.Cmd{m.loadImages(), m.loadNets()}
	if m.sampler != nil {
		m.sampler.InvalidateAll()
		cmds = append(cmds, m.resampleCmd())
	}
	if m.du != nil && !m.duBusy {
		cmds = append(cmds, m.loadDisk())
	}
	return tea.Batch(cmds...)
}

// jobText is the running job for the footer.
func (j *job) text() string {
	op := j.ops[j.i]
	s := fmt.Sprintf("%s %s…", gerund(op.Verb), sanitize(shortVolume(op.Name)))
	if len(j.ops) > 1 {
		s = fmt.Sprintf("%d/%d  %s", j.i+1, len(j.ops), s)
	}
	return s
}

func gerund(v engine.Verb) string {
	switch v {
	case engine.Stop:
		return "stopping"
	case engine.Remove:
		return "removing"
	case engine.Pause:
		return "pausing"
	case engine.Update:
		return "changing the limits of"
	case engine.Unpause:
		return "resuming"
	}
	return string(v) + "ing"
}

// ------------------------------------------------------------------ menus ---

// menu is an open widget.Menu. Its items are built each time they are
// drawn, so they follow the engine.
type menu struct {
	title string
	build func(m *Model) []menuItem
	sel   int
}

type menuItem struct {
	widget.MenuItem
	run func(m *Model) tea.Cmd
}

func (m *Model) openMenu(mn *menu) tea.Cmd {
	if !m.mayChange() {
		return nil
	}
	m.menu = mn
	if items := mn.build(m); len(items) > 0 && items[0].Disabled != "" {
		mn.move(items, 1)
	}
	return nil
}

// move selects the next item that can be chosen, if there is one.
func (mn *menu) move(items []menuItem, d int) {
	for i := mn.sel + d; i >= 0 && i < len(items); i += d {
		if items[i].Disabled == "" {
			mn.sel = i
			return
		}
	}
}

func (m Model) menuKey(k string) (tea.Model, tea.Cmd) {
	mn := m.menu
	items := mn.build(&m)
	choose := func(i int) (tea.Model, tea.Cmd) {
		if i >= len(items) {
			return m, nil
		}
		if why := items[i].Disabled; why != "" {
			m.setStatus(why, true)
			return m, nil
		}
		m.menu = nil
		return m, items[i].run(&m)
	}
	switch k {
	case "up", "k":
		mn.move(items, -1)
		return m, nil
	case "down", "j":
		mn.move(items, 1)
		return m, nil
	case "enter":
		return choose(mn.sel)
	}
	for i, it := range items {
		if it.Key == k {
			return choose(i)
		}
	}
	return m, nil
}

func (m Model) viewMenu(w, h int) string {
	items := m.menu.build(&m)
	wi := make([]widget.MenuItem, len(items))
	for i, it := range items {
		wi[i] = it.MenuItem
	}
	return widget.Menu(sanitize(m.menu.title), "", wi, m.menu.sel, w, h)
}

// pruneMenu offers each kind of thing nothing uses, with what it frees.
func (m *Model) openPruneMenu() tea.Cmd {
	cmd := m.openMenu(&menu{title: "Prune: remove what nothing uses", build: func(m *Model) []menuItem {
		var out []menuItem
		st := m.planState()
		for i, k := range []string{"l", "c", "t", "i", "a", "v", "b"} {
			w := plan.What(i)
			p := plan.Prune(st, w)
			it := menuItem{run: func(m *Model) tea.Cmd {
				return m.openPlan(true, func(s plan.State, _ bool) (plan.Plan, bool) { return plan.Prune(s, w), true })
			}}
			it.Key, it.Danger, it.Disabled = k, p.Loses, p.Blocked
			it.Label = [...]string{"Leftovers: stopped containers, unused networks, untagged images, build cache", "Stopped containers", "Untagged images", "Every unused image",
				"Anonymous volumes", "Every unused volume, named ones too", "Build cache"}[i]
			frees := "measuring…"
			if n, bound := p.Frees(); p.Measured {
				frees = "frees " + bound.Of(format.Bytes(uint64(n)))
				if n == 0 && bound == plan.AtLeast {
					frees = "the engine does not say how much"
				}
			}
			it.Desc = frees + " · " + p.Command
			out = append(out, it)
		}
		return out
	}})
	if m.menu == nil || m.duBusy {
		return cmd
	}
	return m.loadDisk()
}

// ------------------------------------------------------------------ pulls ---

// pull is an image being downloaded.
type pull struct {
	ref    string
	p      docker.PullProgress
	ch     chan docker.PullProgress
	errc   chan error
	cancel context.CancelFunc
}

type pullMsg struct {
	p    docker.PullProgress
	done bool
	err  error
}

func (m *Model) startPull(ref string) tea.Cmd {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	pl := &pull{ref: ref, ch: make(chan docker.PullProgress, 1), errc: make(chan error, 1), cancel: cancel}
	m.pull = pl
	src := m.src
	go func() {
		pl.errc <- src.Pull(ctx, ref, func(p docker.PullProgress) {
			select { // keep only the latest: a pull reports far more often than frames are drawn
			case <-pl.ch:
			default:
			}
			pl.ch <- p
		})
	}()
	return pl.wait()
}

func (pl *pull) wait() tea.Cmd {
	return func() tea.Msg {
		select {
		case p := <-pl.ch:
			return pullMsg{p: p}
		case err := <-pl.errc:
			return pullMsg{done: true, err: err}
		}
	}
}

func (m *Model) pullProgress(msg pullMsg) tea.Cmd {
	pl := m.pull
	if pl == nil {
		return nil
	}
	if !msg.done {
		pl.p = msg.p
		return pl.wait()
	}
	pl.cancel()
	m.pull = nil
	switch {
	case errors.Is(msg.err, context.Canceled):
		m.setStatus("stopped pulling "+sanitize(pl.ref), false)
	case msg.err != nil:
		m.setStatus(sanitize("pull "+pl.ref+": "+msg.err.Error()), true)
		m.statusUntil = m.clock().Add(10 * time.Second)
	default:
		m.setStatus("pulled "+sanitize(pl.ref), false)
	}
	return m.loadImages()
}

func (pl *pull) text() string {
	s := "pulling " + sanitize(format.Truncate(pl.ref, 30))
	if p := pl.p; p.Total > 0 {
		s += fmt.Sprintf("  %s of %s", format.Bytes(uint64(p.Done)), format.Bytes(uint64(p.Total)))
	} else if p.Layers > 0 {
		s += fmt.Sprintf("  %d of %d layers", p.LayersDone, p.Layers)
	}
	return s
}

func (m *Model) askPull() tea.Cmd {
	if m.replay != nil {
		m.setStatus("this is a recording: nothing in it can be changed", true)
		return nil
	}
	if pl := m.pull; pl != nil {
		m.question = &question{msg: "Stop pulling " + sanitize(pl.ref) + "?", yes: func(*Model) tea.Cmd { pl.cancel(); return nil }}
		return nil
	}
	text := ""
	if im := m.selectedImage(); im != nil && !strings.Contains(im.Name(), "<none>") && !strings.Contains(im.Name(), "@") {
		text = im.Name()
	}
	m.input = &input{label: "Pull image", text: text, set: func(*Model, string) {}, done: func(m *Model, s string) tea.Cmd { return m.startPull(s) }}
	return nil
}

// askLimits asks for new limits for c, then shows what they would do.
func (m *Model) askLimits(c *engine.Container) tea.Cmd {
	if c == nil || !m.mayChange() {
		return nil
	}
	id := c.ID
	m.input = &input{label: "Limits for " + sanitize(c.Name()), text: plan.LimitsText(c), set: func(*Model, string) {}, done: func(m *Model, s string) tea.Cmd {
		cpus, mem, err := plan.ParseLimits(s)
		if err != nil {
			m.setStatus(sanitize(err.Error()), true)
			return nil
		}
		build := func(s plan.State, _ bool) (plan.Plan, bool) {
			c := s.Snap.Find(id)
			if c == nil {
				return plan.Plan{}, false
			}
			return plan.UpdateLimits(s, c, cpus, mem), true
		}
		if p, ok := build(m.planState(), false); ok && m.mayChange() {
			m.plan = &planView{p: p, build: build}
		}
		return nil
	}}
	return nil
}
