package ui

import (
	"fmt"
	"slices"
	"sync"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/format"
	"github.com/arthurdaquinosilva/tuikit/style"
)

// rootsMsg brings the layers (diff IDs, the bottom one first) of images.
type rootsMsg map[string][]string

// loadRoots reads the layers of the images harbor has not seen yet, to
// tell which of them images share. An image's layers never change.
func (m Model) loadRoots() tea.Cmd {
	var ids []string
	for _, im := range m.images {
		if _, ok := m.roots[im.ID]; !ok {
			ids = append(ids, im.ID)
		}
	}
	if len(ids) == 0 || m.src == nil {
		return nil
	}
	src, ctx := m.src, m.ctx
	return func() tea.Msg {
		out := rootsMsg{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for _, id := range ids {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; wg.Done() }()
				if j, err := src.InspectImage(ctx, id); err == nil {
					mu.Lock()
					out[id] = j.RootFS.Layers
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		return out
	}
}

// sharing is what an image has in common with the others.
type sharing struct {
	layers int      // its bottom layers that some other image has too
	with   []string // the images that have all of those
	fewer  int      // how many more images have only some of them
}

// sharedLayers compares im with every other image. A layer is only the
// same on disk when all those under it are too, so what two images share
// is always the bottom of both.
func (m Model) sharedLayers(im docker.Image) sharing {
	mine := m.roots[im.ID]
	type other struct {
		name string
		n    int
	}
	var all []other
	var s sharing
	for _, o := range m.images {
		if o.ID == im.ID {
			continue
		}
		n := 0
		for theirs := m.roots[o.ID]; n < len(mine) && n < len(theirs) && mine[n] == theirs[n]; {
			n++
		}
		if n > 0 {
			all = append(all, other{shortImage(o.Name()), n})
			s.layers = max(s.layers, n)
		}
	}
	slices.SortStableFunc(all, func(a, b other) int { return b.n - a.n })
	for _, o := range all {
		if o.n == s.layers {
			s.with = append(s.with, o.name)
		} else {
			s.fewer++
		}
	}
	return s
}

// makesLayer are the instructions that can add a layer; the rest only
// change the image's configuration.
var makesLayer = map[string]bool{"FROM": true, "RUN": true, "COPY": true, "ADD": true, "WORKDIR": true}

// stepLayers tells which layer each build step (the oldest first) made,
// or -1. The history does not say, so it takes the steps that added bytes,
// or else those that could have made a layer, when there are as many as
// there are layers; otherwise it returns nil.
func stepLayers(steps []docker.HistoryItem, layers int) []int {
	for _, made := range []func(docker.HistoryItem) bool{
		func(s docker.HistoryItem) bool { return s.Size > 0 },
		func(s docker.HistoryItem) bool { i, _ := splitInstruction(s.CreatedBy); return makesLayer[i] },
	} {
		out, n := make([]int, len(steps)), 0
		for i, s := range steps {
			out[i] = -1
			if made(s) {
				out[i] = n
				n++
			}
		}
		if n == layers && n > 0 {
			return out
		}
	}
	return nil
}

// sharedLine says what of an image is also in others, for above its
// steps; ok is false until the images' layers are known.
func (m Model) sharedLine(im docker.Image, steps []docker.HistoryItem) (line string, ok bool) {
	mine, known := m.roots[im.ID]
	if !known || len(mine) == 0 {
		return "", false
	}
	s := m.sharedLayers(im)
	if s.layers == 0 {
		return style.S.Muted.Render("no other image has any of its layers"), true
	}
	with, only := explain.And(s.with), ""
	if s.fewer > 0 {
		with += fmt.Sprintf(", part of it with %d more", s.fewer)
	}
	what := fmt.Sprintf("its first %d layers", s.layers)
	if s.layers == 1 {
		what = "its first layer"
	}
	if at := stepLayers(steps, len(mine)); at != nil {
		var bytes, own int64
		for i, st := range steps {
			if at[i] >= 0 && at[i] < s.layers {
				bytes += st.Size
			} else {
				own += st.Size
			}
		}
		what = format.Bytes(uint64(bytes))
		only = format.Bytes(uint64(own)) + " only here · "
	}
	return style.S.Muted.Render(only) + style.FG(colImages).Render(sharedMark) + style.S.Subtle.Render(" "+what) + style.S.Muted.Render(" shared with "+sanitize(with)), true
}

// sharedMark stands before a layer that other images have too.
const sharedMark = "≡"

// sharedSteps marks the steps whose layers other images have too.
func (m Model) sharedSteps(im docker.Image, steps []docker.HistoryItem) []bool {
	out := make([]bool, len(steps))
	n := m.sharedLayers(im).layers
	for i, l := range stepLayers(steps, len(m.roots[im.ID])) {
		out[i] = l >= 0 && l < n
	}
	return out
}

// layerHead is how many lines stand above the steps in the layers card.
func (m Model) layerHead() int {
	im := m.selectedImage()
	if im == nil {
		return 2
	}
	if _, ok := m.sharedLine(*im, nil); ok {
		return 3
	}
	return 2
}
