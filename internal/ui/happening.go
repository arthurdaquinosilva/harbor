package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// levelMark is each level's glyph and colour, as in pulse. The glyphs
// differ, so the card reads the same without colour.
func levelMark(l explain.Level) (string, lipgloss.Color) {
	switch l {
	case explain.Bad:
		return "◆", style.C.Red
	case explain.Warn:
		return "▲", style.C.Yellow
	}
	return "●", levelColor(l)
}

// signLines lays out what is happening for a card w wide; starts are the
// lines where each sentence begins.
func (m Model) signLines(w int) (lines []string, starts []int) {
	inner := widget.CardInner(w)
	for _, g := range m.signs {
		mark, c := levelMark(g.Level)
		starts = append(starts, len(lines))
		for i, l := range format.Wrap(sanitize(g.Text), max(10, inner-2)) {
			lead := "  "
			if i == 0 {
				lead = style.FG(c).Render(mark) + " "
			}
			text := style.S.Subtle.Render(l)
			if g.Level == explain.Good {
				text = style.S.Muted.Render(l)
			}
			lines = append(lines, lead+text)
		}
	}
	return lines, starts
}

// happeningH is the height the card wants in a body h tall: a few lines
// on tall terminals, none on short ones, where the table needs the room.
func (m Model) happeningH(w, h int) int {
	limit := 0
	switch {
	case h >= 42:
		limit = 5
	case h >= 34:
		limit = 3
	case h >= 27:
		limit = 2
	}
	lines, _ := m.signLines(w)
	if limit == 0 || len(lines) == 0 {
		return 0
	}
	return widget.CardChrome + min(limit, len(lines))
}

func (m Model) happeningCard(w, h int) string {
	lines, starts := m.signLines(w)
	info := ""
	if body := widget.CardBody(h); len(lines) > body {
		lines = lines[:body]
		more := 0
		for _, s := range starts {
			if s >= body {
				more++
			}
		}
		if more > 0 {
			info = style.S.Muted.Render(fmt.Sprintf("+%d more", more)) + sep()
		}
	}
	info += style.S.Key.Render("w") + style.S.Muted.Render(" why")
	return widget.Card("What's happening", info, lines, w, h, false)
}

// topicTitles is the Learn topic behind each sign.
var topicTitles = map[explain.Topic]string{
	explain.TopicCrashLoop: "Restart policies and crash loops",
	explain.TopicExit:      "Exit codes",
	explain.TopicMemory:    "Memory: usage, cache and the OOM killer",
	explain.TopicCPU:       "CPU: cores, quotas and throttling",
	explain.TopicHealth:    "Health checks",
	explain.TopicVM:        "Why the numbers on a Mac describe a Linux VM",
}

const happeningTopic = "What's happening: how harbor reads the signs"

// whyTitle is the Learn topic for what is on screen.
func (m Model) whyTitle() string {
	about := func(id string) string {
		for _, g := range m.signs {
			if g.ID == id && topicTitles[g.Topic] != "" {
				return topicTitles[g.Topic]
			}
		}
		return ""
	}
	switch {
	case m.plan != nil || m.menu != nil:
		return "Removing things: what goes and what stays"
	case m.detail != nil && m.detail.mode == modeLogs:
		return "Logs and exec"
	case m.detail != nil && m.detail.mode == modeInside:
		return "Inside a container: processes, files and secrets"
	case m.detail != nil:
		if t := about(m.detail.id); t != "" {
			return t
		}
		return "A container is a process, not a VM"
	}
	switch m.tab {
	case tabContainers:
		if m.selectedProject() != nil {
			return "Compose projects"
		}
		if t := about(m.selID); t != "" {
			return t
		}
		for _, g := range m.signs {
			if t := topicTitles[g.Topic]; t != "" {
				return t
			}
		}
		return happeningTopic
	case tabImages:
		return "Image layers and overlayfs"
	case tabVolumes:
		return "Volumes and bind mounts"
	case tabNetworks:
		return "Networks: who can reach whom"
	case tabEvents:
		return "Restart policies and crash loops"
	}
	return ""
}

// why opens Learn at the topic for what is on screen; esc returns to it.
func (m *Model) why() {
	title := m.whyTitle()
	if title == "" {
		return
	}
	m.learning = true
	m.resizeLearn()
	m.learn.SetYOffset(max(0, learnLine(learnText(m.learn.Width), title)))
}

// learnLine is the line where a topic starts, or -1. A title may wrap in a
// narrow terminal, so its first words are enough.
func learnLine(content, title string) int {
	key := title[:min(len(title), 20)]
	for i, l := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimPrefix(ansi.Strip(l), "● "), key) {
			return i
		}
	}
	return -1
}
