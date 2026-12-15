package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/config"
	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

// logModel is the api container's log, holding n lines: every tenth says
// "Error", and each has a tab and an escape sequence.
func logModel(t *testing.T, n int) Model {
	t.Helper()
	mono(t)
	m := press(demoModel(120, 36), "1", "l").(Model)
	m.detail.stop()
	m.detail.logs, m.detail.logSeq, m.detail.sources = nil, 0, m.detail.sources[:1]
	addLines(&m, 0, n)
	return m
}

func addLines(m *Model, from, n int) {
	var items []logItem
	for i := from; i < from+n; i++ {
		word := "fine"
		if i%10 == 0 {
			word = "Error"
		}
		items = append(items, logItem{from: m.detail.sources[0], line: docker.LogLine{Stream: 1, Time: t0.Add(time.Duration(i) * time.Second),
			Text: fmt.Sprintf("line\t%d %s\x1b[2J", i, word)}})
	}
	m.addLogs(items)
}

func TestLogSearch(t *testing.T) {
	m := logModel(t, 100)
	m = press(m, "s", "e", "r", "r", "enter").(Model)
	frameHas(t, m, "err 10 of 10", "90 Error", "89 fine") // and what is around it
	m = press(m, "N", "N").(Model)
	frameHas(t, m, "err 8 of 10", "70 Error")

	// New lines, and the oldest going, leave it where it is.
	before := m.logWindow()[0].seq
	addLines(&m, 100, maxLogLines-50)
	if at := m.logWindow()[0].seq; at != before {
		t.Errorf("the view moved from line %d to %d", before, at)
	}
	m = press(m, "n").(Model)
	if l := m.detail.search.at; l != 81 { // seq counts from 1
		t.Errorf("next is line %d", l)
	}
	m.detail.search.at = -1 // gone with the oldest lines: start from the newest
	m = press(m, "n").(Model)
	if l := m.detail.search.at; l != int64(maxLogLines+50-9) {
		t.Errorf("from the newest: line %d", l)
	}
	m = press(m, "n").(Model)
	if !strings.Contains(m.status, "oldest") {
		t.Errorf("going around says %q", m.status)
	}
	m = press(m, "esc").(Model)
	if m.detail == nil || m.detail.search != nil {
		t.Error("esc should end the search, and only that")
	}
	m = press(m, "s", "z", "z", "enter", "n").(Model)
	frameHas(t, m, "zz not found")
	if m = press(m, "esc", "n").(Model); m.detail.mode != modeInside {
		t.Error("without a search, n is the Inside view")
	}
}

// A filtered log that is not followed must stay put when lines come that
// the filter hides.
func TestFilteredLogStaysPut(t *testing.T) {
	m := logModel(t, 1000)
	m = press(m, "/", "E", "r", "r", "enter", "up", "up").(Model)
	before := m.logWindow()[0].seq
	addLines(&m, 1000, 100)
	if at := m.logWindow()[0].seq; at != before {
		t.Errorf("the view moved from line %d to %d", before, at)
	}
}

func TestSaveLog(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	m := logModel(t, 30)
	m = press(m, "/", "E", "r", "r", "enter", "S").(Model)
	name := m.input.text
	if !strings.HasPrefix(name, "api-") || !strings.HasSuffix(name, ".log") {
		t.Errorf("suggests %q", name)
	}
	m = press(m, "enter").(Model)
	if m.statusErr || !strings.Contains(m.status, "saved to ") {
		t.Fatalf("status %q", m.status)
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	want := t0.UTC().Format(time.RFC3339Nano) + " line\t0 Error\n"
	if s := string(b); !strings.HasPrefix(s, want) || strings.Count(s, "\n") != 3 || strings.Contains(s, "\x1b") {
		t.Errorf("saved %q", s)
	}
	if fi, _ := os.Stat(name); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	m = press(m, "S").(Model)
	m.input.text = name
	if m = press(m, "enter").(Model); !m.statusErr || !strings.Contains(m.status, "not saved") {
		t.Errorf("overwrote the file: %q", m.status)
	}
	if got := logFileName("../x y;rm", t0); strings.ContainsAny(got, "/ ;") || strings.HasPrefix(got, ".") {
		t.Errorf("file name %q", got)
	}
}

func TestCopyLog(t *testing.T) {
	m := logModel(t, 100)
	var got string
	old := copyText
	copyText = func(s string) error { got = s; return nil }
	defer func() { copyText = old }()
	m = press(m, "t", "t", "y").(Model) // no timestamps
	if n := strings.Count(got, "\n"); n != m.logRows() || !strings.HasSuffix(got, "line\t99 fine\n") || !strings.HasPrefix(got, "line\t") {
		t.Errorf("copied %d lines: %q", n, got)
	}
	if !strings.Contains(m.status, "copied") {
		t.Errorf("status %q", m.status)
	}
}

func TestPalette(t *testing.T) {
	mono(t)
	base := press(demoModel(120, 36), "1").(Model)
	run := func(text string, from Model) Model {
		keys := append([]string{"ctrl+p"}, strings.Split(text, "")...)
		return press(from, append(keys, "enter")...).(Model)
	}
	if m := run("networks", base); m.tab != tabNetworks || m.palette != nil {
		t.Errorf("networks: tab %d", m.tab)
	}
	m := run("search logs", base)
	if m.detail == nil || m.detail.mode != modeLogs || m.input == nil || m.input.label != "search" {
		t.Error("search logs: not searching the log")
	}
	stop(press(m, "esc"))
	if m := run("inside", press(base, "5").(Model)); m.detail == nil || m.detail.mode != modeInside {
		t.Error("from another tab: no Inside view")
	}
	if m := run("worker", base); m.detail == nil || m.detail.name != "worker" {
		t.Error("a container's name should open it")
	}
	if m := run("shop", base); m.selectedProject() == nil || m.selectedProject().Name != "shop" {
		t.Error("a project's name should select it")
	}
	// What the list hides is still found.
	hidden := base
	hidden.runOnly, hidden.filter = true, "db"
	if m := run("report", hidden); m.detail == nil || m.detail.name != "report" || m.selID != m.detail.id {
		t.Error("a stopped container was not found")
	}
	if m := press(base, "ctrl+p", "q").(Model); m.palette == nil || m.palette.text != "q" {
		t.Error("typing q should not quit")
	}
	if m := press(base, "ctrl+p", "esc").(Model); m.palette != nil {
		t.Error("esc should close it")
	}
	if m := press(base, "ctrl+p", "down", "down").(Model); m.palette.cur.Pos != 2 {
		t.Errorf("at %d", m.palette.cur.Pos)
	}
}

// Every command must reach something: its key is one its place handles.
func TestPaletteCommandsWork(t *testing.T) {
	old := copyText
	copyText = func(string) error { return nil }
	defer func() { copyText = old }()
	for _, c := range commands {
		base := press(demoModel(120, 36), "1", "down").(Model)
		next, cmd := base.do(c)
		m := next.(Model)
		if cmd == nil && m.View() == base.View() && c.key != "1" {
			t.Errorf("%s: nothing happens", c.name)
		}
		stop(m)
	}
}

func TestSessionRoundTrip(t *testing.T) {
	want := config.State{Tab: "networks", Sort: "memory", RunningOnly: true, Ungrouped: true}
	if got := New(Options{Session: want}).Session(); got != want {
		t.Errorf("%+v", got)
	}
	if got := New(Options{}).Session(); got != (config.State{Tab: "containers", Sort: "name"}) {
		t.Errorf("at first: %+v", got)
	}
	if len(config.Tabs) != int(numTabs) || len(config.Sorts) != int(numSorts) {
		t.Error("the settings file's tabs and sorts are not the UI's")
	}
}

// A remembered view is read along with the first snapshot: its answer may
// come before it.
func TestStartInEveryView(t *testing.T) {
	for _, tb := range config.Tabs {
		for _, viewFirst := range []bool{true, false} {
			m := New(Options{Source: engine.NewDemo(nil), Session: config.State{Tab: tb}})
			var tm tea.Model = m
			tm, _ = tm.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
			order := []tea.Cmd{m.sampleCmd(), m.first}
			if viewFirst {
				order = []tea.Cmd{m.first, m.sampleCmd()}
			}
			for _, cmd := range order {
				if cmd != nil {
					tm = run(tm, cmd)
				}
				_ = tm.View()
			}
			if m := tm.(Model); m.Session().Tab != tb || m.snap == nil {
				t.Errorf("%s: starts in %s", tb, m.Session().Tab)
			}
			if f := tm.View(); strings.Contains(f, "reading GET") {
				t.Errorf("%s: still waiting:\n%s", tb, f)
			}
		}
	}
}
