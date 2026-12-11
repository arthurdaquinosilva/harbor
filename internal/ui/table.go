package ui

import (
	"fmt"
	"strings"

	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// column is one column of a table. The flex column takes the width left
// over; when space is short, columns with the highest prio go first.
type column struct {
	id    string
	title string
	w     int
	right bool
	prio  int // 0 never drops
	flex  bool
}

// colGap is the whitespace between columns.
const colGap = 2

// fitColumns drops columns until they fit in w, then widens the flex one.
func fitColumns(all []column, w int) []column {
	cols := append([]column(nil), all...)
	need := func() int {
		n := 0
		for i, c := range cols {
			if i > 0 {
				n += colGap
			}
			n += c.w
		}
		return n
	}
	for need() > w {
		worst := -1
		for i, c := range cols {
			if c.prio > 0 && (worst < 0 || c.prio > cols[worst].prio || (c.prio == cols[worst].prio && i > worst)) {
				worst = i
			}
		}
		if worst < 0 {
			break
		}
		cols = append(cols[:worst], cols[worst+1:]...)
	}
	if extra := w - need(); extra > 0 {
		for i := range cols {
			if cols[i].flex {
				cols[i].w += extra
				break
			}
		}
	}
	return cols
}

// cursor is the selection and scroll position of a list.
type cursor struct {
	pos, offset int
}

// move shifts the selection by d within n rows and keeps it visible in a
// window of rows.
func (c *cursor) move(d, n, rows int) {
	c.pos = max(0, min(n-1, c.pos+d))
	c.scroll(n, rows)
}

func (c *cursor) scroll(n, rows int) {
	if rows <= 0 {
		return
	}
	c.pos = max(0, min(n-1, c.pos))
	if c.pos < c.offset {
		c.offset = c.pos
	}
	if c.pos >= c.offset+rows {
		c.offset = c.pos - rows + 1
	}
	c.offset = max(0, min(c.offset, n-rows))
}

// tableSpec describes a table to draw in a card.
type tableSpec struct {
	title, info string
	cols        []column
	n           int // rows
	// cell renders row i's column c: plain text when sel (the selection
	// paints its own background), styled otherwise. The table fits it.
	cell    func(i int, c column, sel bool) string
	empty   string // shown when n is 0
	focused bool
}

// tableRows is how many rows a table in a card h tall shows.
func tableRows(h int) int { return max(0, widget.CardBody(h)-1) }

// drawTable renders t in a w×h card, scrolled to keep cur visible.
func drawTable(t tableSpec, cur cursor, w, h int) string {
	inner := widget.CardInner(w)
	cols := fitColumns(t.cols, inner)
	rows := tableRows(h)
	cur.scroll(t.n, rows)

	var head strings.Builder
	for i, c := range cols {
		if i > 0 {
			head.WriteString(strings.Repeat(" ", colGap))
		}
		head.WriteString(fitCell(c.title, c))
	}
	body := []string{style.S.Muted.Render(head.String())}
	for r := 0; r < rows && cur.offset+r < t.n; r++ {
		i := cur.offset + r
		sel := i == cur.pos
		var b strings.Builder
		for j, c := range cols {
			if j > 0 {
				b.WriteString(strings.Repeat(" ", colGap))
			}
			b.WriteString(fitCell(t.cell(i, c, sel), c))
		}
		line := b.String()
		if sel {
			line = style.Selected().Render(layout.Fit(line, inner))
		}
		body = append(body, line)
	}
	if t.n == 0 && t.empty != "" {
		body = append(body, "", style.S.Muted.Render(t.empty))
	}
	info := t.info
	if t.n > rows && rows > 0 {
		if info != "" {
			info += sep()
		}
		info += style.S.Muted.Render(fmt.Sprintf("%d–%d of %d", cur.offset+1, min(cur.offset+rows, t.n), t.n))
	}
	return widget.Card(t.title, info, body, w, h, t.focused)
}

func fitCell(s string, c column) string {
	if c.right {
		return layout.FitLeft(s, c.w)
	}
	return layout.Fit(s, c.w)
}

// sep is the faint dot between items of an info line.
func sep() string { return style.S.Faint.Render("  ·  ") }

// plainBar is a bar without colour, for a selected row.
func plainBar(frac float64, w int) string {
	n := int(widget.Clamp(frac, 0, 1)*float64(w) + 0.5)
	return strings.Repeat(style.BarFull, n) + strings.Repeat(" ", w-n)
}

const dash = "—"
