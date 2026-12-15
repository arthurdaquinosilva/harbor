package ui

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

func TestNetworkMap(t *testing.T) {
	mono(t)
	m := press(demoModel(160, 48), "4").(Model)
	if n, _ := m.selectedNetwork(); n.Name != "shop_data" {
		t.Errorf("starts at %s, want the user's own networks first", n.Name)
	}
	frameHas(t, m, "no route", "also on shop_default", "No way out")
	m = press(m, "down").(Model)
	frameHas(t, m, "Map · shop_default", "gateway 172.18.0.1", "◀ ", "→ 80")
}

func TestRemoveNetworkFromTheUI(t *testing.T) {
	mono(t)
	m := press(demoModel(160, 48), "4", "d").(Model)
	frameHas(t, m, "Not while")
	if len(m.plan.p.Ops) != 0 {
		t.Error("a network in use can be removed")
	}
	m = press(m, "esc", "down", "down").(Model)
	if n, _ := m.selectedNetwork(); n.Name != "blog_default" {
		t.Fatalf("at %s", n.Name)
	}
	frameHas(t, press(m, "d"), "Nothing is lost")
}

func TestHostileNetworkNames(t *testing.T) {
	m := press(demoModel(160, 48), "4").(Model)
	m.nets = []docker.Network{{Name: "a\x1b[2Jb", Driver: "x\x1b]0;t\x07"}}
	m.ncur.Pos = 0
	if f := m.View(); strings.Contains(f, "\x1b[2J") || strings.Contains(f, "\x1b]0") {
		t.Error("an escape sequence got through")
	}
}

func TestSharedLayers(t *testing.T) {
	im := func(id string) docker.Image { return docker.Image{ID: id, RepoTags: []string{id + ":1"}} }
	m := Model{images: []docker.Image{im("a"), im("b"), im("c"), im("d")}, roots: map[string][]string{
		"a": {"1", "2", "3"}, "b": {"1", "2", "9"}, "c": {"1"}, "d": {"8", "2", "3"}}}
	if s := m.sharedLayers(im("a")); s.layers != 2 || !slices.Equal(s.with, []string{"b:1"}) || s.fewer != 1 {
		t.Errorf("a: %+v", s)
	}
	if s := m.sharedLayers(im("d")); s.layers != 0 {
		t.Errorf("d: %+v, want nothing: its bottom layer differs", s)
	}
}

func TestStepLayers(t *testing.T) {
	steps := []docker.HistoryItem{{CreatedBy: "FROM x", Size: 5}, {CreatedBy: "WORKDIR /app"}, {CreatedBy: "COPY a b", Size: 1}, {CreatedBy: "CMD x"}}
	for layers, want := range map[int][]int{2: {0, -1, 1, -1}, 3: {0, 1, 2, -1}, 4: nil, 0: nil} {
		if got := stepLayers(steps, layers); !slices.Equal(got, want) {
			t.Errorf("%d layers: %v, want %v", layers, got, want)
		}
	}
}

// The demo's steps and layers must agree, or the marks never show.
func TestDemoStepsMatchLayers(t *testing.T) {
	d := engine.NewDemo(nil)
	ims, _ := d.Images(context.Background())
	for _, im := range ims {
		j, err := d.InspectImage(context.Background(), im.ID)
		h, _ := d.History(context.Background(), im.ID)
		if err != nil || stepLayers(h, len(j.RootFS.Layers)) == nil {
			t.Errorf("%s: %d layers, %d steps, %v", im.Name(), len(j.RootFS.Layers), len(h), err)
		}
	}
}
