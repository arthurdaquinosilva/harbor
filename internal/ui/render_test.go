package ui

import (
	"fmt"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"

	"github.com/arthurdaquinosilva/tuikit/frametest"
	"github.com/arthurdaquinosilva/tuikit/style"
)

func press(m tea.Model, key string) tea.Model {
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	return m
}

// Every view must fill every terminal size exactly, in every theme.
func TestFramesFitTerminal(t *testing.T) {
	for _, theme := range style.Names() {
		frametest.WithTheme(t, theme, termenv.TrueColor)
		for _, sz := range frametest.Sizes {
			var m tea.Model = New(Options{Version: "test"})
			m, _ = m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			for _, key := range []string{"1", "2", "3", "4", "?"} {
				frame := press(m, key).View()
				frametest.Check(t, fmt.Sprintf("%s/%dx%d/%s", theme, sz[0], sz[1], key), frame, sz[0], sz[1])
				if theme == "mono" {
					frametest.NoColour(t, key, frame)
				}
			}
		}
	}
}

func TestTabClicks(t *testing.T) {
	m := New(Options{})
	m.w = 120
	for i, sp := range m.header().Layout(120) {
		got, _ := m.Update(tea.MouseMsg{X: sp.X, Y: 2, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		if got.(Model).tab != tab(i) {
			t.Errorf("clicking %q selected tab %d", sp.Label, got.(Model).tab)
		}
	}
}
