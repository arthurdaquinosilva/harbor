package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/arthurdaquinosilva/tuikit/ansisvg"
	"github.com/arthurdaquinosilva/tuikit/style"
)

// TestScreenshots writes docs/*.svg from the demo engine when
// HARBOR_SCREENSHOTS names a directory (make screenshots).
func TestScreenshots(t *testing.T) {
	dir := os.Getenv("HARBOR_SCREENSHOTS")
	if dir == "" {
		t.Skip("set HARBOR_SCREENSHOTS=dir to write screenshots")
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	style.Set("dark")
	shots := []struct{ file, title, keys string }{
		{"containers", "harbor: containers", "1 down down down down"},
		{"detail", "harbor: why a container keeps restarting", "1 end up up enter"},
		{"logs", "harbor: logs", "1 l"},
		{"project", "harbor: a compose project", "1 home"},
		{"plan", "harbor: what will this do?", "1 home d"},
		{"search", "harbor: searching a log", "1 l s c h e c k o u t enter N"},
		{"palette", "harbor: commands", "1 ctrl+p l o g"},
		{"inside", "harbor: inside a container", "1 n"},
		{"files", "harbor: a container's files", "1 b"},
		{"limits", "harbor: new limits", "1 u backspace backspace backspace backspace 1 g enter"},
		{"rewind", "harbor: rewind", "1 [ [ [ [ [ [ [ ["},
		{"images", "harbor: image layers", "2 down down"},
		{"volumes", "harbor: disk usage and volumes", "3"},
		{"networks", "harbor: who can reach whom", "4"},
		{"events", "harbor: events, explained", "5 down"},
		{"learn", "harbor: learn", "6"},
	}
	base := demoModel(150, 42)
	for _, sh := range shots {
		m := press(base, strings.Fields(sh.keys)...)
		svg := ansisvg.Render(m.View(), ansisvg.Options{Title: sh.title})
		path := filepath.Join(dir, sh.file+".svg")
		if err := os.WriteFile(path, []byte(svg), 0o644); err != nil {
			t.Fatal(err)
		}
		stop(m)
		t.Log("wrote", path)
	}
}
