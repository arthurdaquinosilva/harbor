package ui

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// Columns of the images table.
const (
	imName = iota
	imSize
	imBar
	imAge
	imUsed
)

func explainFirst(m Model, c *engine.Container) explain.Finding {
	if fs := explain.Container(c, m.containerEvents(c.ID), m.snap); len(fs) > 0 {
		return fs[0]
	}
	return explain.Finding{}
}

// imagesLayout places the image table and the layers card: side by side
// when wide, stacked otherwise.
func (m Model) imagesLayout(w, h int) (side bool, tableW, tableH, layersW, layersH int) {
	if w >= 140 {
		ws := layout.Split(w, 0.42, 0.58)
		return true, ws[0], h, ws[1], h
	}
	if h < 30 { // too short for both: one at a time
		return false, w, h, w, h
	}
	tableH = max(widget.CardChrome+3, min(len(m.images)+widget.CardChrome+1, h*2/5))
	return false, w, tableH, w, h - tableH - layout.GapY
}

func (m Model) imageRows() int {
	bw, bh := m.bodySize()
	_, _, th, _, _ := m.imagesLayout(bw, bh)
	return widget.TableRows(th, 0)
}

func (m Model) layerRows() int {
	bw, bh := m.bodySize()
	_, _, _, _, lh := m.imagesLayout(bw, bh)
	return max(0, widget.CardBody(lh)-m.layerHead()-1)
}

func (m Model) viewImages(w, h int) string {
	if m.imagesErr != nil {
		return widget.Card("Images", "", []string{"", style.S.Muted.Render("could not list images: " + m.imagesErr.Error())}, w, h, false)
	}
	if m.images == nil {
		return chrome.Loading(logo, "reading GET /images/json …", w, h)
	}
	side, tw, th, lw, lh := m.imagesLayout(w, h)
	table := m.imageTable(tw, th)
	layers := m.layersCard(lw, lh)
	switch {
	case side:
		return layout.Row(table, layers)
	case th == h && m.layersFocus:
		return layers
	case th == h:
		return table
	}
	return layout.Stack(table, layers)
}

func (m Model) imageTable(w, h int) string {
	var largest int64
	var total int64
	for _, im := range m.images {
		largest = max(largest, im.Size)
		total += im.Size
	}
	cols := []widget.Column{
		{ID: imName, Title: "IMAGE", Width: 16, Flex: true},
		{ID: imSize, Title: "SIZE ▼", Active: true, Width: 8, Right: true},
		{ID: imBar, Width: 10, Prio: 3},
		{ID: imAge, Title: "CREATED", Width: 9, Right: true, Prio: 2},
		{ID: imUsed, Title: "USED BY", Width: 7, Right: true, Prio: 4},
	}
	now := m.now()
	cell := func(i int, c widget.Column, sel bool) string {
		im := m.images[i]
		paint := func(s string, st func(...string) string) string {
			if sel {
				return s
			}
			return st(s)
		}
		switch c.ID {
		case imName:
			n := shortImage(im.Name())
			if strings.Contains(n, "<none>") {
				return paint(n, style.S.Muted.Render)
			}
			return paint(n, style.S.Text.Render)
		case imSize:
			return paint(format.BytesShort(uint64(im.Size)), style.S.Subtle.Render)
		case imBar:
			f := float64(im.Size) / float64(max(largest, 1))
			if sel {
				return widget.PlainBar(f, c.Width)
			}
			return widget.Bar(f, c.Width, colImages)
		case imAge:
			return paint(shortAgo(time.Unix(im.Created, 0), now), style.S.Muted.Render)
		case imUsed:
			if im.Containers <= 0 {
				return paint(dash, style.S.Faint.Render)
			}
			return paint(fmt.Sprint(im.Containers), style.S.Subtle.Render)
		}
		return ""
	}
	info := style.S.Subtle.Render(fmt.Sprint(len(m.images))) + style.S.Muted.Render(" images") + sep() +
		style.S.Muted.Render(format.Bytes(uint64(total))+" listed")
	t := widget.Table{Columns: cols, Rows: len(m.images), Cell: cell, Cursor: m.icur, Empty: "No images. docker pull alpine"}
	return t.Render("Images", info, w, h, !m.layersFocus)
}

// shortAgo is a compact age: "5h", "3d", "2mo".
func shortAgo(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	case d < 730*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(d.Hours()/24/30))
	}
	return fmt.Sprintf("%dy ago", int(d.Hours()/24/365))
}

// layersCard lists the selected image's build steps in Dockerfile order,
// with the bytes each one added.
func (m Model) layersCard(w, h int) string {
	im := m.selectedImage()
	if im == nil {
		return widget.Card("Layers", "", nil, w, h, false)
	}
	items, ok := m.layers[im.ID]
	if !ok {
		return widget.Card("Layers", "", []string{"", style.S.Muted.Render("reading GET /images/" + docker.ShortID(im.ID) + "/history …")}, w, h, m.layersFocus)
	}
	inner := widget.CardInner(w)
	steps := make([]docker.HistoryItem, len(items))
	for i, it := range items { // the API lists newest first
		steps[len(items)-1-i] = it
	}
	var sum, largest int64
	adding := 0
	for _, s := range steps {
		sum += s.Size
		largest = max(largest, s.Size)
		if s.Size > 0 {
			adding++
		}
	}
	head := style.S.Big.Render(format.Bytes(uint64(sum))) +
		style.S.Muted.Render(fmt.Sprintf("  in %d steps, %d of them adding files", len(steps), adding))
	body := []string{head}
	if l, ok := m.sharedLine(*im, steps); ok {
		body = append(body, l)
	}
	body = append(body, "")
	shared := m.sharedSteps(*im, steps)

	sizeW, barW := 9, min(12, inner/6)
	rows := max(0, widget.CardBody(h)-m.layerHead()-1)
	off := max(0, min(m.lcur.Offset, len(steps)-rows))
	for i, s := range steps[off:min(len(steps), off+rows)] {
		instr, rest := splitInstruction(s.CreatedBy)
		var size, bar string
		if s.Size == 0 {
			size = style.S.Faint.Render(layout.FitLeft("0 B", sizeW))
			bar = strings.Repeat(" ", barW)
		} else {
			size = style.S.Subtle.Render(layout.FitLeft(format.Bytes(uint64(s.Size)), sizeW))
			bar = widget.Bar(float64(s.Size)/float64(max(largest, 1)), barW, colLayers)
		}
		rest = sanitize(rest)
		text := style.S.Bold.Render(instr) + " " + style.S.Muted.Render(rest)
		if s.Size == 0 {
			text = style.S.Muted.Render(instr) + " " + style.S.Faint.Render(rest)
		}
		mark := " "
		if shared[off+i] {
			mark = style.FG(colImages).Render(sharedMark)
		}
		body = append(body, size+"  "+bar+" "+mark+" "+text)
	}
	var info string
	if len(steps) > rows && rows > 0 {
		info = style.S.Muted.Render(fmt.Sprintf("%d–%d of %d", off+1, min(len(steps), off+rows), len(steps))) + sep()
	}
	info += style.S.Muted.Render("oldest first")
	return widget.Card("Layers · "+shortImage(im.Name()), info, body, w, h, m.layersFocus)
}

var (
	shellPrefix = regexp.MustCompile(`^/bin/sh -c (#\(nop\)\s*)?`)
	buildkitTag = regexp.MustCompile(`\s*# buildkit$`)
	spaces      = regexp.MustCompile(`\s+`)
)

// splitInstruction recovers the Dockerfile instruction from a history
// entry's CreatedBy. The classic builder recorded "/bin/sh -c #(nop) ENV
// X=1" for metadata and "/bin/sh -c apt-get …" for RUN; BuildKit records
// "RUN /bin/sh -c …" and appends "# buildkit".
func splitInstruction(createdBy string) (instr, rest string) {
	s := strings.TrimSpace(createdBy)
	s = buildkitTag.ReplaceAllString(s, "")
	nop := strings.Contains(s, "#(nop)")
	if strings.HasPrefix(s, "/bin/sh -c ") {
		s = shellPrefix.ReplaceAllString(s, "")
		if !nop {
			s = "RUN " + s
		}
	}
	s = strings.Replace(s, "RUN /bin/sh -c ", "RUN ", 1)
	s = spaces.ReplaceAllString(s, " ")
	if strings.HasPrefix(s, "# ") || s == "" {
		return "FROM", "base image (" + strings.TrimPrefix(s, "# ") + ")"
	}
	word, rest, _ := strings.Cut(s, " ")
	if word == "ENV" || word == "ARG" {
		rest, _ = explain.MaskEnv(rest)
	}
	if strings.ToUpper(word) == word && len(word) >= 3 {
		return word, rest
	}
	return "RUN", s
}
