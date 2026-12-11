// Command harbor is a terminal UI for Docker that explains what it shows.
package main

import (
	_ "github.com/arthurdaquinosilva/tuikit/termsetup" // first: see its doc

	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/ui"
	"github.com/arthurdaquinosilva/tuikit/style"
)

var version = "dev"

func usage() {
	fmt.Fprintf(os.Stderr, `harbor: a terminal UI for Docker that explains what it shows

usage:
  harbor [flags]          watch the engine's containers, images, volumes and events
  harbor doctor [--host]  find the engine and explain each step

flags:
`)
	flag.PrintDefaults()
}

func main() {
	flag.Usage = usage
	host := flag.String("host", "", "engine `socket`, e.g. unix:///var/run/docker.sock (default: as the docker command would)")
	demo := flag.Bool("demo", false, "show a made-up engine instead of a real one")
	interval := flag.Duration("interval", 2*time.Second, "time between readings")
	debug := flag.String("debug", "", "log every API request to `file`")
	theme := flag.String("theme", "", "colour `theme`: "+strings.Join(style.Names(), ", ")+" (default dark; mono under NO_COLOR)")
	showVersion := flag.Bool("version", false, "print the version and exit")

	args := os.Args[1:]
	if len(args) > 0 && args[0] == "doctor" {
		fs := flag.NewFlagSet("doctor", flag.ExitOnError)
		h := fs.String("host", "", "engine `socket`")
		fs.Parse(args[1:])
		os.Exit(doctor(*h))
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("harbor", version)
		return
	}
	if *interval < 250*time.Millisecond {
		fmt.Fprintln(os.Stderr, "harbor: --interval must be at least 250ms")
		os.Exit(2)
	}
	if err := style.Configure(*theme); err != nil {
		fmt.Fprintln(os.Stderr, "harbor:", err)
		os.Exit(2)
	}

	var logger *log.Logger
	if *debug != "" {
		f, err := os.OpenFile(*debug, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, "harbor:", err)
			os.Exit(2)
		}
		defer f.Close()
		logger = log.New(f, "", log.LstdFlags|log.Lmicroseconds)
	}

	opts := ui.Options{Version: version, Interval: *interval}
	connect := func(ctx context.Context) (engine.Source, []engine.Attempt) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		live, tries := engine.Connect(ctx, *host)
		if live == nil {
			return nil, tries
		}
		if logger != nil {
			logger.Printf("engine at %s (%s), API %s", live.Socket(), live.Origin, live.APIVersion())
			live.Trace = func(method, path string, status int, d time.Duration, err error) {
				if err != nil {
					logger.Printf("%s %s → %d in %v: %v", method, path, status, d.Round(time.Microsecond), err)
					return
				}
				logger.Printf("%s %s → %d in %v", method, path, status, d.Round(time.Microsecond))
			}
		}
		return live, tries
	}
	if *demo {
		opts.Source = engine.NewDemo(nil)
	} else {
		src, tries := connect(context.Background())
		opts.Attempts, opts.Connect = tries, connect
		if src != nil {
			opts.Source = src
		}
	}

	p := tea.NewProgram(ui.New(opts), tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "harbor:", err)
		os.Exit(1)
	}
}
