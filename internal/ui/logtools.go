package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/tuikit/style"
)

// What the log view can do beyond following and filtering: find text
// without hiding what is around it, show when exactly, save, copy.

// logStamp is how much of a line's time the log shows.
type logStamp int

const (
	stampTime logStamp = iota
	stampFull
	stampNone
	numStamps
)

func (s logStamp) format(t time.Time) string {
	switch s {
	case stampFull:
		return t.Local().Format("2006-01-02 15:04:05.000")
	case stampTime:
		return t.Local().Format("15:04:05")
	}
	return ""
}

// logSearch is the text looked for in a log, and the line it is at.
type logSearch struct {
	text string
	re   *regexp.Regexp // text, in any case
	at   int64          // the seq of the line found last, or -1
}

// shownLog is the lines the log view goes through: those the filter lets
// by, and while rewound, those written by the moment shown.
func (m Model) shownLog() []logEntry {
	lines := m.detail.filtered()
	return lines[:m.logEnd(lines)]
}

// setSearch looks for s, from the newest line back.
func (m *Model) setSearch(s string) {
	d := m.detail
	if d == nil {
		return
	}
	if s == "" {
		d.search = nil
		return
	}
	d.search = &logSearch{text: s, re: regexp.MustCompile("(?i)" + regexp.QuoteMeta(s)), at: -1}
	m.findNext(-1)
}

// hits are the positions in lines that the search finds, and which of them
// it is at, or -1.
func (s *logSearch) hits(lines []logEntry) (at []int, cur int) {
	cur = -1
	for i, l := range lines {
		if s.re.MatchString(sanitize(l.Text)) {
			if l.seq == s.at {
				cur = len(at)
			}
			at = append(at, i)
		}
	}
	return at, cur
}

// findNext goes to the next match below (d = 1) or above (d = -1), going
// around at the ends, and brings it to the middle of the view.
func (m *Model) findNext(d int) {
	det := m.detail
	s := det.search
	lines := m.shownLog()
	hits, cur := s.hits(lines)
	if len(hits) == 0 {
		return
	}
	next := cur + d
	switch {
	case cur < 0:
		next = len(hits) - 1
	case next < 0:
		next = len(hits) - 1
		m.setStatus("no match above: on to the newest", false)
	case next >= len(hits):
		next = 0
		m.setStatus("no match below: on to the oldest", false)
	}
	i, rows := hits[next], m.logRows()
	s.at = lines[i].seq
	end := min(len(lines), max(rows, i+rows/2+1))
	det.logOff = len(det.filtered()) - end // counted from the newest line there is
	det.follow = false
}

// highlight marks what the search finds in a line; the line it is at
// stands out from the others.
func (s *logSearch) highlight(text string, current bool) string {
	mark := lipgloss.NewStyle().Foreground(style.C.Yellow).Underline(true)
	if current {
		mark = lipgloss.NewStyle().Foreground(style.C.Yellow).Bold(true).Reverse(true)
	}
	var b strings.Builder
	last := 0
	for _, r := range s.re.FindAllStringIndex(text, -1) {
		b.WriteString(style.S.Text.Render(text[last:r[0]]))
		b.WriteString(mark.Render(text[r[0]:r[1]]))
		last = r[1]
	}
	b.WriteString(style.S.Text.Render(text[last:]))
	return b.String()
}

// logToolKey handles the log view's own keys; ok is false for others.
func (m *Model) logToolKey(k string) (cmd tea.Cmd, ok bool) {
	d := m.detail
	switch k {
	case "s":
		text := ""
		if d.search != nil {
			text = d.search.text
		}
		m.input = &input{label: "search", text: text, set: func(m *Model, s string) { m.setSearch(s) }}
	case "n", "N":
		if d.search == nil {
			return nil, false // n is the Inside view
		}
		m.findNext(map[string]int{"n": 1, "N": -1}[k])
	case "t":
		m.stamp = (m.stamp + 1) % numStamps
	case "S":
		return m.askSaveLog(), true
	case "y":
		return m.copyLog(), true
	default:
		return nil, false
	}
	return nil, true
}

// plainLine is a log line as text, for a file or the clipboard. It is
// sanitized as on the screen, but keeps its tabs: escape sequences in a
// file would act on whatever terminal it is later printed in.
func (m Model) plainLine(l logEntry, when string) string {
	var b strings.Builder
	if when != "" {
		b.WriteString(when + " ")
	}
	if m.detail.proj != "" {
		b.WriteString(m.serviceName(l.from) + " | ")
	}
	for i, p := range strings.Split(l.Text, "\t") {
		if i > 0 {
			b.WriteByte('\t')
		}
		b.WriteString(sanitize(p))
	}
	return b.String()
}

func (m *Model) askSaveLog() tea.Cmd {
	lines := m.shownLog()
	if len(lines) == 0 {
		m.setStatus("there is nothing to save yet", true)
		return nil
	}
	m.input = &input{label: "save to",
		text: logFileName(m.detail.name, m.clock()),
		set:  func(*Model, string) {},
		done: func(m *Model, path string) tea.Cmd {
			if path = strings.TrimSpace(path); path == "" || m.detail == nil {
				return nil
			}
			var b strings.Builder
			for _, l := range lines {
				b.WriteString(m.plainLine(l, l.Time.UTC().Format(time.RFC3339Nano)) + "\n")
			}
			return func() tea.Msg {
				full, err := saveLog(path, b.String())
				switch {
				case errors.Is(err, fs.ErrExist):
					return statusMsg{sanitize(path) + " exists: not saved, choose another name", true}
				case err != nil:
					return statusMsg{"not saved: " + err.Error(), true}
				}
				return statusMsg{"saved to " + sanitize(full), false}
			}
		}}
	return nil
}

// logFileName suggests a name with nothing in it a shell or a file system
// would take for something else: container names are the engine's.
func logFileName(name string, now time.Time) string {
	clean := strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || (r >= '0' && r <= '9') || (r|0x20 >= 'a' && r|0x20 <= 'z') {
			return r
		}
		return '-'
	}, name)
	return strings.TrimLeft(clean, ".-") + now.Format("-20060102-150405") + ".log"
}

// saveLog writes a new file, for its owner only: logs hold what programs
// let slip. It never overwrites.
func saveLog(path, text string) (full string, err error) {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, rest)
	}
	if full, err = filepath.Abs(path); err != nil {
		return "", err
	}
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	w := bufio.NewWriter(f)
	_, err = w.WriteString(text)
	if err == nil {
		err = w.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return full, err
}

// copyLog puts the lines on the screen on the clipboard.
func (m *Model) copyLog() tea.Cmd {
	lines := m.logWindow()
	if len(lines) == 0 {
		m.setStatus("there is nothing to copy yet", true)
		return nil
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(m.plainLine(l, m.stamp.format(l.Time)) + "\n")
	}
	text := b.String()
	return func() tea.Msg {
		if err := copyText(text); err != nil {
			return statusMsg{err.Error(), true}
		}
		return statusMsg{fmt.Sprintf("copied the %d lines on screen", len(lines)), false}
	}
}

// copyText puts text on the system clipboard. Tests replace it.
var copyText = func(text string) error {
	tools := [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}}
	if runtime.GOOS == "darwin" {
		tools = [][]string{{"pbcopy"}}
	}
	for _, t := range tools {
		if _, err := exec.LookPath(t[0]); err != nil {
			continue
		}
		cmd := exec.Command(t[0], t[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if cmd.Run() == nil {
			return nil
		}
	}
	return errors.New("no clipboard tool found (pbcopy, wl-copy, xclip or xsel)")
}

// logWindow is the lines on the screen.
func (m Model) logWindow() []logEntry {
	lines := m.detail.filtered()
	end := len(lines) - m.detail.logOff
	if m.detail.follow {
		end = m.logEnd(lines)
	}
	end = max(0, end)
	return lines[max(0, end-m.logRows()):end]
}

// gutter marks what a container wrote to stderr.
func gutter(l logEntry) string {
	if l.Stream == docker.Stderr {
		return style.FG(style.C.Red).Render("▌")
	}
	return " "
}
