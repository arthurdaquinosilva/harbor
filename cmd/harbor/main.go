// Command harbor is a terminal UI for Docker that explains what it shows.
package main

import (
	_ "github.com/arthurdaquinosilva/tuikit/termsetup" // first: see its doc

	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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

const usageText = `harbor: a terminal UI for Docker that explains what it shows

usage:
  harbor [flags]          watch the engine's containers, images, volumes and events
  harbor doctor [--host]  find the engine and explain each step

flags:
`

// config is what the command line asks for.
type config struct {
	host     string
	demo     bool
	interval time.Duration
	debug    string
	theme    string
	version  bool
	doctor   bool
}

// errUsage is a mistake on the command line, already reported.
var errUsage = errors.New("usage")

// parseArgs reads the command line (without the program's name), writing
// usage and mistakes to stderr.
func parseArgs(args []string, stderr io.Writer) (config, error) {
	var c config
	if len(args) > 0 && args[0] == "doctor" {
		fs := flag.NewFlagSet("harbor doctor", flag.ContinueOnError)
		fs.SetOutput(stderr)
		fs.StringVar(&c.host, "host", "", "engine `socket`")
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return c, err
			}
			return c, errUsage
		}
		c.doctor = true
		return c, nil
	}
	fs := flag.NewFlagSet("harbor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usageText)
		fs.PrintDefaults()
	}
	fs.StringVar(&c.host, "host", "", "engine `socket`, e.g. unix:///var/run/docker.sock (default: as the docker command would)")
	fs.BoolVar(&c.demo, "demo", false, "show a made-up engine instead of a real one")
	fs.DurationVar(&c.interval, "interval", 2*time.Second, "time between readings")
	fs.StringVar(&c.debug, "debug", "", "log every API request to `file`")
	fs.StringVar(&c.theme, "theme", "", "colour `theme`: "+strings.Join(style.Names(), ", ")+" (default dark; mono under NO_COLOR)")
	fs.BoolVar(&c.version, "version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return c, err // asked for, not a mistake
		}
		return c, errUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "harbor: unexpected argument %q (see harbor --help)\n", fs.Arg(0))
		return c, errUsage
	}
	if c.interval < 250*time.Millisecond {
		fmt.Fprintln(stderr, "harbor: --interval must be at least 250ms")
		return c, errUsage
	}
	return c, nil
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// run is harbor, returning its exit status.
func run(args []string, stdout, stderr io.Writer) int {
	c, err := parseArgs(args, stderr)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return 0
	case err != nil:
		return 2
	case c.doctor:
		return doctor(c.host, stdout)
	case c.version:
		fmt.Fprintln(stdout, "harbor", version)
		return 0
	}
	if err := style.Configure(c.theme); err != nil {
		fmt.Fprintln(stderr, "harbor:", err)
		return 2
	}

	var trace func(method, path string, status int, d time.Duration, err error)
	var logger *log.Logger
	if c.debug != "" {
		f, err := os.OpenFile(c.debug, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			fmt.Fprintln(stderr, "harbor:", err)
			return 2
		}
		defer f.Close()
		logger = log.New(f, "", log.LstdFlags|log.Lmicroseconds)
		trace = tracer(logger)
	}

	opts := ui.Options{Version: version, Interval: c.interval}
	connect := func(ctx context.Context) (engine.Source, []engine.Attempt) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		live, tries := engine.Connect(ctx, c.host)
		if live == nil {
			return nil, tries
		}
		if logger != nil {
			logger.Printf("engine at %s (%s), API %s", live.Socket(), live.Origin, live.APIVersion())
			live.Trace = trace
		}
		return live, tries
	}
	if c.demo {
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
		fmt.Fprintln(stderr, "harbor:", err)
		return 1
	}
	return 0
}

// tracer logs each API request: method, path, status and duration, and
// the error when there is one.
func tracer(l *log.Logger) func(method, path string, status int, d time.Duration, err error) {
	return func(method, path string, status int, d time.Duration, err error) {
		if err != nil {
			l.Printf("%s %s → %d in %v: %v", method, path, status, d.Round(time.Microsecond), err)
			return
		}
		l.Printf("%s %s → %d in %v", method, path, status, d.Round(time.Microsecond))
	}
}
