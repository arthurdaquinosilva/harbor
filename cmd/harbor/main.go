// Command harbor is a terminal UI for Docker that explains what it shows.
package main

import (
	_ "github.com/arthurdaquinosilva/tuikit/termsetup" // first: see its doc

	"flag"
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/ui"
	"github.com/arthurdaquinosilva/tuikit/style"
)

var version = "dev"

func main() {
	theme := flag.String("theme", "", "colour `theme`: "+strings.Join(style.Names(), ", ")+" (default dark; mono under NO_COLOR)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("harbor", version)
		return
	}
	if err := style.Configure(*theme); err != nil {
		fmt.Fprintln(os.Stderr, "harbor:", err)
		os.Exit(2)
	}
	p := tea.NewProgram(ui.New(ui.Options{Version: version}), tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "harbor:", err)
		os.Exit(1)
	}
}
