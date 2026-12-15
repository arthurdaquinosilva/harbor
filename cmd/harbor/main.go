// Command harbor is a terminal UI for Docker that explains what it shows.
package main

import (
	"sync/atomic"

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

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/record"
	"github.com/arthurdaquinosilva/harbor/internal/ui"
	"github.com/arthurdaquinosilva/tuikit/style"
)

var version = "dev"

const usageText = `harbor: a terminal UI for Docker that explains what it shows

usage:
  harbor [flags]                 watch the engine's containers, images, volumes and events
  harbor doctor [--host]         find the engine and explain each step
  harbor record [flags] FILE     record what the engine answers, without the UI
  harbor replay [--speed] FILE   play a recording back in the UI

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
	record   string        // --record FILE, or harbor record's FILE
	headless bool          // harbor record: no UI
	duration time.Duration // harbor record: stop after this long
	replay   string        // harbor replay's FILE
	speed    float64       // harbor replay --speed
	rewind   time.Duration // how much of the past [ and ] reach
}

const (
	defaultRewind = 30 * time.Minute
	rewindUsage   = "keep this much of the recent past, for [ and ] (`duration`; 0 = off)"
)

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
	if len(args) > 0 && (args[0] == "record" || args[0] == "replay") {
		return parseRecording(args, stderr)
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
	fs.DurationVar(&c.rewind, "rewind", defaultRewind, rewindUsage)
	fs.StringVar(&c.record, "record", "", "record what the engine answers to `file` while you watch")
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
	if c.rewind < 0 {
		fmt.Fprintln(stderr, "harbor: --rewind must not be negative")
		return c, errUsage
	}
	if c.demo && c.record != "" {
		fmt.Fprintln(stderr, "harbor: --record records a real engine, not --demo")
		return c, errUsage
	}
	return c, nil
}

// parseRecording reads harbor record's and harbor replay's command lines.
func parseRecording(args []string, stderr io.Writer) (config, error) {
	c := config{interval: 2 * time.Second, speed: 1}
	name := args[0]
	fs := flag.NewFlagSet("harbor "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	if name == "record" {
		fs.Usage = func() {
			fmt.Fprint(stderr, "usage: harbor record [flags] FILE\n\nrecords what the engine answers, every interval, until ctrl+c\n\nflags:\n")
			fs.PrintDefaults()
		}
		fs.StringVar(&c.host, "host", "", "engine `socket` (default: as the docker command would)")
		fs.DurationVar(&c.interval, "interval", 2*time.Second, "time between readings")
		fs.DurationVar(&c.duration, "duration", 0, "stop after this long, e.g. 10m (default: until interrupted)")
		fs.StringVar(&c.debug, "debug", "", "log every API request to `file`")
	} else {
		fs.Usage = func() {
			fmt.Fprint(stderr, "usage: harbor replay [flags] FILE\n\nplays a recording back in the UI: space pauses, + and - change the speed\n\nflags:\n")
			fs.PrintDefaults()
		}
		fs.Float64Var(&c.speed, "speed", 1, "recorded seconds per second")
		fs.StringVar(&c.theme, "theme", "", "colour `theme`: "+strings.Join(style.Names(), ", "))
		fs.DurationVar(&c.rewind, "rewind", defaultRewind, rewindUsage)
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return c, err
		}
		return c, errUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintf(stderr, "harbor %s needs one FILE (see harbor %s --help)\n", name, name)
		return c, errUsage
	}
	switch {
	case name == "record" && c.interval < 250*time.Millisecond:
		fmt.Fprintln(stderr, "harbor: --interval must be at least 250ms")
		return c, errUsage
	case name == "replay" && c.rewind < 0:
		fmt.Fprintln(stderr, "harbor: --rewind must not be negative")
		return c, errUsage
	case name == "replay" && (c.speed <= 0 || c.speed > 64):
		fmt.Fprintln(stderr, "harbor: --speed must be above 0 and at most 64")
		return c, errUsage
	}
	if name == "record" {
		c.record, c.headless = fs.Arg(0), true
	} else {
		c.replay = fs.Arg(0)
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
	case c.headless:
		return runRecord(c, stderr)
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

	// runCtx lasts as long as harbor runs: connect's own ctx ends with it.
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := ui.Options{Version: version, Interval: c.interval, Rewind: c.rewind}
	var rec *record.Writer
	var current atomic.Pointer[record.Recorder] // the engine being recorded
	if c.record != "" {
		w, err := record.Create(c.record, record.Header{Harbor: version, Interval: c.interval})
		if err != nil {
			fmt.Fprintln(stderr, "harbor:", err)
			return 2
		}
		defer w.Close()
		rec = w
	}
	var connected atomic.Pointer[engine.Live]
	defer func() { // an ssh of ours must not outlive harbor
		if l := connected.Load(); l != nil {
			l.Close()
		}
	}()
	connect := func(ctx context.Context) (engine.Source, []engine.Attempt) {
		ctx, cancel := context.WithTimeout(ctx, engine.ConnectTimeout(c.host))
		defer cancel()
		live, tries := engine.Connect(ctx, c.host)
		if live == nil {
			return nil, tries
		}
		if old := connected.Swap(live); old != nil {
			old.Close()
		}
		if logger != nil {
			logger.Printf("engine at %s (%s), API %s", live.Socket(), live.Origin, live.APIVersion())
			live.Trace = trace
		}
		if rec != nil {
			r := record.NewRecorder(live, rec)
			if current.Swap(r) == nil { // the first engine: start snapshots
				go snapshotEvery(runCtx, func() *record.Recorder { return current.Load() }, time.Minute)
			}
			return r, tries
		}
		return live, tries
	}
	switch {
	case c.replay != "":
		p, err := record.Open(c.replay)
		if err != nil {
			fmt.Fprintln(stderr, "harbor:", err)
			return 1
		}
		defer p.Close()
		p.SetSpeed(c.speed)
		opts.Source, opts.Replay, opts.Interval = p, p, p.Header().Interval
	case c.demo:
		opts.Source = engine.NewDemo(nil)
	default:
		for _, e := range docker.Candidates(c.host) {
			if docker.IsRemote(e.Socket) {
				fmt.Fprintf(stderr, "harbor: connecting to %s\n", e.Socket)
			}
		}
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
