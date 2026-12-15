package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// previewMax is how much of a file is read to show it.
const previewMax = 256 << 10

// browser is the Files view of the open container: a directory, and over
// it, the file being read.
type browser struct {
	dir     string
	list    []docker.File // directories first
	partial bool
	cur     widget.Cursor
	err     error
	opening string // the path on its way, if any
	gen     int    // of the last request: answers to older ones are dropped
	file    *preview
}

// preview is the beginning of a file.
type preview struct {
	path   string
	size   int64
	lines  []string // nil for a binary file
	binary bool
	cut    bool
	off    int
}

type openedMsg struct {
	id     string
	gen    int
	dir    string
	list   docker.Dir
	choose string // the entry to select: the directory left for its parent
	file   *preview
	err    error
}

func (m *Model) openFiles() tea.Cmd {
	d := m.detail
	if d.files != nil {
		return nil // as it was left
	}
	d.files = &browser{}
	start := "/"
	if j := m.inspected(); j != nil && path.IsAbs(j.Config.WorkingDir) {
		start = path.Clean(j.Config.WorkingDir)
	}
	return m.openPath(start, "")
}

// openPath goes to a directory or shows a file, whichever p is in the end:
// links are followed.
func (m *Model) openPath(p, choose string) tea.Cmd {
	if m.rewound() {
		return nil
	}
	d := m.detail
	b := d.files
	b.gen++
	b.opening = p
	src, ctx, id, gen := m.src, m.ctx, d.id, b.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		msg := openedMsg{id: id, gen: gen, choose: choose}
		msg.dir, msg.list, msg.file, msg.err = readPath(ctx, src, id, p)
		return msg
	}
}

func readPath(ctx context.Context, src engine.Source, id, p string) (dir string, list docker.Dir, file *preview, err error) {
	p, f, err := follow(ctx, src, id, p)
	switch {
	case err != nil:
		return p, list, nil, err
	case f.Mode.IsDir():
		list, err = src.ListDir(ctx, id, p)
		return p, list, nil, err
	case !f.Mode.IsRegular():
		return p, list, nil, fmt.Errorf("%s is a %s: it has no contents to show", p, kindOf(f.Mode))
	}
	r, err := openFile(ctx, src, id, p)
	if err != nil {
		return p, list, nil, err
	}
	defer r.Close()
	body, err := io.ReadAll(io.LimitReader(r, previewMax))
	if err != nil {
		return p, list, nil, err
	}
	file = &preview{path: p, size: f.Size, cut: int64(len(body)) < f.Size}
	if file.binary = isBinary(body); !file.binary {
		text := strings.TrimSuffix(string(body), "\n")
		file.lines = strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	}
	return p, list, file, nil
}

// follow goes through links until something else.
func follow(ctx context.Context, src engine.Source, id, p string) (string, docker.File, error) {
	for range 10 {
		f, err := src.StatFile(ctx, id, p)
		if err != nil || f.Link == "" {
			return p, f, err
		}
		if path.IsAbs(f.Link) {
			p = path.Clean(f.Link)
		} else {
			p = path.Join(path.Dir(p), f.Link)
		}
	}
	return p, docker.File{}, errors.New("too many links, one leading to the next")
}

func openFile(ctx context.Context, src engine.Source, id, p string) (io.ReadCloser, error) {
	a, err := src.Archive(ctx, id, p)
	if err != nil {
		return nil, err
	}
	return docker.OpenArchived(a)
}

// isBinary guesses as grep does, and takes text in another encoding than
// UTF-8 for binary too.
func isBinary(b []byte) bool {
	if bytes.IndexByte(b, 0) >= 0 {
		return true
	}
	for i := 0; i < utf8.UTFMax && i < len(b); i++ { // the end may cut a character
		if utf8.Valid(b[:len(b)-i]) {
			return false
		}
	}
	return len(b) > 0
}

func kindOf(mode fs.FileMode) string {
	switch {
	case mode.IsDir():
		return "directory"
	case mode&fs.ModeSymlink != 0:
		return "link"
	case mode&fs.ModeNamedPipe != 0:
		return "pipe"
	case mode&fs.ModeSocket != 0:
		return "socket"
	case mode&fs.ModeDevice != 0:
		return "device"
	}
	return "file"
}

func (m *Model) takeOpened(msg openedMsg) {
	d := m.detail
	if d == nil || d.id != msg.id || d.files == nil || d.files.gen != msg.gen {
		return
	}
	b := d.files
	b.opening = ""
	if msg.err != nil {
		if b.dir == "" { // nothing to go back to
			b.dir, b.err = msg.dir, msg.err
		}
		m.setStatus(sanitize(msg.err.Error()), true)
		return
	}
	if msg.file != nil {
		b.file = msg.file
		return
	}
	b.file, b.err = nil, nil
	b.dir, b.list, b.partial, b.cur = msg.dir, msg.list.Files, msg.list.Partial, widget.Cursor{}
	sort.SliceStable(b.list, func(i, j int) bool { return b.list[i].Mode.IsDir() && !b.list[j].Mode.IsDir() })
	for i, f := range b.list {
		if f.Name == msg.choose {
			b.cur.Move(i, len(b.list), m.fileRows())
		}
	}
}

func (m Model) fileRows() int {
	_, bh := m.bodySize()
	return max(1, widget.TableRows(bh, 0))
}

func (b *browser) selected() *docker.File {
	if b.cur.Pos < len(b.list) {
		return &b.list[b.cur.Pos]
	}
	return nil
}

func (m Model) filesKey(k string) (tea.Model, tea.Cmd) {
	b := m.detail.files
	if b == nil {
		return m, nil
	}
	if m.rewound() {
		return m, nil
	}
	if f := b.file; f != nil {
		rows := widget.CardBody(m.detailHeight())
		if d, ok := listMove(k, rows); ok {
			f.off = max(0, min(f.off+d, len(f.lines)-rows))
			return m, nil
		}
		switch k {
		case "left", "backspace":
			b.file = nil
		case "S":
			return m, m.askSaveFile(f.path, false)
		}
		return m, nil
	}
	if d, ok := listMove(k, m.fileRows()); ok {
		b.cur.Move(d, len(b.list), m.fileRows())
		return m, nil
	}
	switch k {
	case "enter", "right":
		if f := b.selected(); f != nil {
			return m, m.openPath(path.Join(b.dir, f.Name), "")
		}
	case "left", "backspace":
		if b.dir != "/" && b.dir != "" {
			return m, m.openPath(path.Dir(b.dir), path.Base(b.dir))
		}
	case "S":
		if f := b.selected(); f != nil {
			return m, m.askSaveFile(path.Join(b.dir, f.Name), f.Mode.IsDir())
		}
	}
	return m, nil
}

// askSaveFile copies a file out of the container to this machine, or a
// directory as a tar archive.
func (m *Model) askSaveFile(p string, dir bool) tea.Cmd {
	name := strings.TrimLeft(cleanName(path.Base(p)), ".-")
	if name == "" {
		name = cleanName(m.detail.name)
	}
	if dir {
		name += ".tar"
	}
	src, ctx, id := m.src, m.ctx, m.detail.id
	m.input = &input{label: "save to", text: name, set: func(*Model, string) {}, done: func(m *Model, to string) tea.Cmd {
		if to = strings.TrimSpace(to); to == "" {
			return nil
		}
		m.setStatus("saving "+sanitize(p)+" …", false)
		return func() tea.Msg {
			full, n, err := saveFile(ctx, src, id, p, to)
			switch {
			case errors.Is(err, fs.ErrExist):
				return statusMsg{sanitize(to) + " exists: not saved, choose another name", true}
			case err != nil:
				return statusMsg{"not saved: " + sanitize(err.Error()), true}
			}
			return statusMsg{fmt.Sprintf("saved %s to %s", format.Bytes(uint64(n)), sanitize(full)), false}
		}
	}}
	return nil
}

func saveFile(ctx context.Context, src engine.Source, id, p, to string) (full string, n int64, err error) {
	p, f, err := follow(ctx, src, id, p)
	if err != nil {
		return "", 0, err
	}
	var r io.ReadCloser
	switch {
	case f.Mode.IsDir():
		r, err = src.Archive(ctx, id, p)
	case f.Mode.IsRegular():
		r, err = openFile(ctx, src, id, p)
	default:
		err = fmt.Errorf("%s is a %s", p, kindOf(f.Mode))
	}
	if err != nil {
		return "", 0, err
	}
	defer r.Close()
	return saveNew(to, r)
}

// saveNew writes a new file, for its owner only: what containers hold and
// log may be secret. It never overwrites, and leaves nothing when it
// fails.
func saveNew(to string, r io.Reader) (full string, n int64, err error) {
	if rest, ok := strings.CutPrefix(to, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", 0, err
		}
		to = filepath.Join(home, rest)
	}
	if full, err = filepath.Abs(to); err != nil {
		return "", 0, err
	}
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", 0, err
	}
	n, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(full) // ours: it was not there before
	}
	return full, n, err
}

// detailHeight is the height of a card that fills the detail view.
func (m Model) detailHeight() int { _, h := m.bodySize(); return h }

func (m Model) viewFiles(w, h int) string {
	d := m.detail
	b := d.files
	inner := widget.CardInner(w)
	title := sanitize(d.name) + " files"
	strip := ""
	if w >= 110 {
		strip = modeStrip(modeFiles)
	}
	if m.rewound() {
		return widget.Card(title, strip, append([]string{""}, muted("Files are read live, and are not kept for rewind. Press esc to return to live.", inner)...), w, h, true)
	}
	info := func(parts ...string) string {
		var out []string
		for _, p := range append(parts, strip) {
			if p != "" {
				out = append(out, p)
			}
		}
		return strings.Join(out, sep())
	}
	opening := ""
	if b.opening != "" {
		opening = style.S.Muted.Render("opening " + format.Truncate(sanitize(b.opening), 30) + " …")
	}
	if f := b.file; f != nil {
		size := style.S.Muted.Render(format.Bytes(uint64(f.size)))
		title = sanitize(d.name) + " " + format.Truncate(sanitize(f.path), max(10, w/2))
		if f.binary {
			return widget.Card(title, info(opening, size), append([]string{""}, muted("This is not text. Press S to save it to a file here.", inner)...), w, h, true)
		}
		numW := len(fmt.Sprint(len(f.lines)))
		var lines []string
		for i, l := range f.lines[min(f.off, len(f.lines)):] {
			if i >= widget.CardBody(h) {
				break
			}
			lines = append(lines, style.S.Faint.Render(layout.FitLeft(fmt.Sprint(f.off+i+1), numW))+"  "+style.S.Text.Render(sanitize(l)))
		}
		part := ""
		if rows := widget.CardBody(h); len(f.lines) > rows {
			part = style.S.Muted.Render(fmt.Sprintf("%d–%d of %d", f.off+1, min(f.off+rows, len(f.lines)), len(f.lines)))
		}
		if f.cut {
			size = style.S.Muted.Render("the first " + format.Bytes(previewMax) + " of " + format.Bytes(uint64(f.size)))
		}
		return widget.Card(title, info(opening, part, size), lines, w, h, true)
	}
	switch {
	case b.err != nil:
		return widget.Card(title, strip, append([]string{""}, whyNot(b.err, inner)...), w, h, true)
	case b.dir == "":
		return widget.Card(title, strip, append([]string{""}, muted("reading "+sanitize(b.opening)+" …", inner)...), w, h, true)
	}
	count := style.S.Muted.Render(fmt.Sprintf("%d %s", len(b.list), plural(len(b.list), "entry", "entries")))
	if b.partial {
		count = style.FG(style.C.Yellow).Render("not all: it is too large to read")
	}
	const (
		colName = iota
		colSize
		colMode
		colTime
	)
	t := widget.Table{
		Columns: []widget.Column{
			{ID: colName, Title: "NAME", Width: 24, Flex: true},
			{ID: colSize, Title: "SIZE", Width: 10, Right: true, Prio: 1},
			{ID: colMode, Title: "MODE", Width: 11, Prio: 3},
			{ID: colTime, Title: "MODIFIED", Width: 17, Prio: 2},
		},
		Rows:   len(b.list),
		Cursor: b.cur,
		Empty:  "This directory is empty.",
		Cell: func(i int, c widget.Column, sel bool) string {
			f := b.list[i]
			text, st := "", style.S.Muted
			switch c.ID {
			case colName:
				text, st = sanitize(f.Name), style.S.Text
				switch {
				case f.Mode.IsDir():
					text, st = text+"/", style.S.Key
				case f.Link != "":
					if !sel {
						return style.FG(style.C.Purple).Render(text) + style.S.Muted.Render(" → "+sanitize(f.Link))
					}
					text += " → " + sanitize(f.Link)
				}
			case colSize:
				if f.Known && f.Mode.IsRegular() {
					text, st = format.Bytes(uint64(f.Size)), style.S.Subtle
				}
			case colMode:
				if f.Known {
					text = f.Mode.Perm().String()
					if f.Mode.IsDir() {
						text = "d" + text[1:]
					}
				}
			case colTime:
				if f.Known && !f.Modified.IsZero() {
					text = f.Modified.Local().Format("2006-01-02 15:04")
				}
			}
			if sel {
				return text
			}
			return st.Render(text)
		},
	}
	return t.Render(sanitize(d.name)+" "+format.Truncate(sanitize(b.dir), max(10, w/2)), info(opening, count), w, h, true)
}
