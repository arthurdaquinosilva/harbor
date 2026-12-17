package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/tuikit/chrome"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/layout"
	"github.com/arthurdaquinosilva/tuikit/style"
	"github.com/arthurdaquinosilva/tuikit/widget"
)

// volumes lists the volumes, largest first.

// Columns of the volumes table.
const (
	volName = iota
	volSize
	volBar
	volUsed
	volDriver
)

func (m Model) volumes() []docker.Volume {
	if m.du == nil {
		return nil
	}
	vs := append([]docker.Volume(nil), m.du.Volumes...)
	size := func(v docker.Volume) int64 {
		if v.UsageData == nil {
			return -1
		}
		return v.UsageData.Size
	}
	sort.SliceStable(vs, func(i, j int) bool {
		if size(vs[i]) != size(vs[j]) {
			return size(vs[i]) > size(vs[j])
		}
		return vs[i].Name < vs[j].Name
	})
	return vs
}

// diskH is the height of the disk usage card above the volume table.
const diskH = 8

func (m Model) volumesLayout(h int) (topH, tableH int) {
	if h >= diskH+layout.GapY+widget.CardChrome+3 {
		return diskH, h - diskH - layout.GapY
	}
	return 0, h
}

func (m Model) volumeRows() int {
	_, bh := m.bodySize()
	_, th := m.volumesLayout(bh)
	return widget.TableRows(th, 0)
}

func (m Model) viewVolumes(w, h int) string {
	switch {
	case m.duErr != nil:
		return widget.Card("Disk usage", "", []string{"", style.S.Muted.Render("could not read GET /system/df: " + m.duErr.Error())}, w, h, false)
	case m.du == nil:
		return chrome.Loading(logo, "measuring what Docker stores (GET /system/df walks every volume) …", w, h)
	}
	topH, tableH := m.volumesLayout(h)
	table := m.volumeTable(w, tableH)
	if topH == 0 {
		return table
	}
	if w >= 110 {
		ws := layout.Split(w, 0.55, 0.45)
		return layout.Stack(layout.Row(m.diskCard2(ws[0], topH), m.volumeCard(ws[1], topH)), table)
	}
	return layout.Stack(m.diskCard2(w, topH), table)
}

// diskCard2 shows what Docker keeps on the engine's disk, by kind.
func (m Model) diskCard2(w, h int) string {
	du := m.du
	inner := widget.CardInner(w)
	var images, containers, volumes, cache int64
	images = du.LayersSize
	for _, c := range du.Containers {
		containers += max(c.SizeRw, 0)
	}
	for _, v := range du.Volumes {
		if v.UsageData != nil && v.UsageData.Size > 0 {
			volumes += v.UsageData.Size
		}
	}
	for _, b := range du.BuildCache {
		cache += b.Size
	}
	total := images + containers + volumes + cache
	tot := float64(max(total, 1))
	segs := []widget.Segment{
		{Frac: float64(images) / tot, Color: colImages},
		{Frac: float64(containers) / tot, Color: colLayers},
		{Frac: float64(volumes) / tot, Color: colVolumes},
		{Frac: float64(cache) / tot, Color: colCache},
	}
	item := func(c styleColor, name string, v int64, w int) string {
		return layout.Fit(style.Dot(c)+" "+style.S.Muted.Render(layout.Fit(name, 14))+style.S.Subtle.Render(format.Bytes(uint64(v))), w)
	}
	half := (inner + 1) / 2
	body := []string{
		style.S.Big.Render(format.Bytes(uint64(total))) + style.S.Muted.Render("  on "+machine(m.snap.Info)+"'s disk"),
		widget.StackedBar(segs, inner),
		"",
		item(colImages, "Image layers", images, half) + item(colLayers, "Containers", containers, inner-half),
		item(colVolumes, "Volumes", volumes, half) + item(colCache, "Build cache", cache, inner-half),
	}
	info := style.S.Muted.Render("measured " + format.Ago(m.duTaken, m.clock()))
	if m.duBusy {
		info = style.S.Muted.Render("measuring…")
	}
	return widget.Card("Disk usage", info, body, w, h, false)
}

// mountedBy lists which containers mount a volume, and where.
func (m Model) mountedBy(name string) []string {
	var out []string
	for _, c := range m.snap.Containers {
		for _, mt := range c.Mounts {
			if mt.Type == "volume" && mt.Name == name {
				out = append(out, c.Name()+":"+mt.Destination)
			}
		}
	}
	return out
}

func (m Model) volumeCard(w, h int) string {
	vs := m.volumes()
	if m.vcur.Pos >= len(vs) {
		return widget.Card("Volume", "", nil, w, h, false)
	}
	v := vs[m.vcur.Pos]
	kv := func(label, value string) string { return style.S.Muted.Render(layout.Fit(label, 12)) + value }
	used := m.mountedBy(v.Name)
	usedS := style.S.Muted.Render("no container")
	if len(used) > 0 {
		usedS = style.S.Text.Render(strings.Join(used, ", "))
	}
	body := []string{
		kv("Mounted by", usedS),
		kv("Lives at", style.S.Subtle.Render(v.Mountpoint)),
		kv("", style.S.Muted.Render("on "+machine(m.snap.Info)+", the engine's machine")),
		kv("Driver", style.S.Subtle.Render(v.Driver)),
	}
	if p := v.Labels["com.docker.compose.project"]; p != "" {
		body = append(body, kv("Compose", style.S.Subtle.Render(p)))
	}
	return widget.Card("Volume · "+shortVolume(v.Name), "", body, w, h, false)
}

// shortVolume abbreviates anonymous volumes' 64-hex names.
func shortVolume(n string) string {
	if len(n) == 64 && strings.Trim(n, "0123456789abcdef") == "" {
		return n[:12] + "…"
	}
	return n
}

func (m Model) volumeTable(w, h int) string {
	vs := m.volumes()
	var largest int64
	for _, v := range vs {
		if v.UsageData != nil {
			largest = max(largest, v.UsageData.Size)
		}
	}
	cols := []widget.Column{
		{ID: volName, Title: "VOLUME", Width: 16, Flex: true},
		{ID: volSize, Title: "SIZE ▼", Active: true, Width: 8, Right: true},
		{ID: volBar, Width: 10, Prio: 3},
		{ID: volUsed, Title: "MOUNTED BY", Width: 22, Prio: 2},
		{ID: volDriver, Title: "DRIVER", Width: 6, Prio: 4},
	}
	cell := func(i int, c widget.Column, sel bool) string {
		v := vs[i]
		paint := func(s string, st func(...string) string) string {
			if sel {
				return s
			}
			return st(s)
		}
		switch c.ID {
		case volName:
			if shortVolume(v.Name) != v.Name {
				return paint(shortVolume(v.Name)+" (anonymous)", style.S.Muted.Render)
			}
			return paint(v.Name, style.S.Text.Render)
		case volSize:
			if v.UsageData == nil || v.UsageData.Size < 0 {
				return paint(dash, style.S.Faint.Render)
			}
			return paint(format.BytesShort(uint64(v.UsageData.Size)), style.S.Subtle.Render)
		case volBar:
			if v.UsageData == nil || v.UsageData.Size <= 0 {
				return ""
			}
			f := float64(v.UsageData.Size) / float64(max(largest, 1))
			if sel {
				return widget.PlainBar(f, c.Width)
			}
			return widget.Bar(f, c.Width, colVolumes)
		case volUsed:
			used := m.mountedBy(v.Name)
			if len(used) == 0 {
				return paint("unused", style.S.Faint.Render)
			}
			return paint(strings.Join(used, ", "), style.S.Muted.Render)
		case volDriver:
			return paint(v.Driver, style.S.Muted.Render)
		}
		return ""
	}
	unused := 0
	for _, v := range vs {
		if len(m.mountedBy(v.Name)) == 0 {
			unused++
		}
	}
	info := style.S.Subtle.Render(fmt.Sprint(len(vs))) + style.S.Muted.Render(" volumes")
	if unused > 0 {
		info += sep() + style.S.Muted.Render(fmt.Sprintf("%d unused", unused))
	}
	t := widget.Table{Columns: cols, Rows: len(vs), Cell: cell, Cursor: m.vcur, Empty: "No volumes. docker volume create data"}
	return t.Render("Volumes", info, w, h, true)
}
