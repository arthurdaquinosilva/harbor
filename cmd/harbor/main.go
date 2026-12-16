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
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/config"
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
  harbor why [NAME]              say what is wrong, with a container or with any, without the UI
  harbor record [flags] FILE     record what the engine answers, without the UI
  harbor replay [--speed] FILE   play a recording back in the UI
  harbor config [--init]         show where settings live, or create the file
  harbor completion SHELL        print a completion script: bash, zsh or fish

flags:
`

// options are what the command line asks for, and then, where it says
// nothing, the settings file.
type options struct {
	engine   docker.Choice
	demo     bool
	interval time.Duration
	debug    string
	theme    string
	cards    string
	version  bool
	doctor   bool
	why      bool          // harbor why
	name     string        // harbor why's NAME
	record   string        // --record FILE, or harbor record's FILE
	headless bool          // harbor record: no UI
	duration time.Duration // harbor record: stop after this long
	replay   string        // harbor replay's FILE
	speed    float64       // harbor replay --speed
	rewind   time.Duration // how much of the past [ and ] reach
	tab      string
	noMouse  bool
	noState  bool

	config     string // the settings file
	settings   bool   // harbor config
	init       bool   // harbor config --init
	completion string // harbor completion SHELL

	given map[string]bool // the flags on the command line
	file  config.Config   // the settings file's content
}

const (
	defaultRewind = 30 * time.Minute
	configUsage   = "settings `file`"
	cardsUsage    = "card `style`: bordered, or filled (a background instead of a border)"
	rewindUsage   = "keep this much of the recent past, for [ and ] (`duration`; 0 = off)"
)

// errUsage is a mistake on the command line, already reported.
var errUsage = errors.New("usage")

// parseArgs reads the command line (without the program's name), writing
// usage and mistakes to stderr.
func parseArgs(args []string, stderr io.Writer) (options, error) {
	var c options
	if len(args) > 0 && args[0] == "completion" {
		c.completion = strings.Join(args[1:], " ")
		if len(args) == 1 {
			c.completion = "?" // runCompletion says how
		}
		return c, nil
	}
	if len(args) > 0 && args[0] == "config" {
		fs := flag.NewFlagSet("harbor config", flag.ContinueOnError)
		fs.SetOutput(stderr)
		fs.StringVar(&c.config, "config", config.Path(), configUsage)
		fs.BoolVar(&c.init, "init", false, "create the settings file, with every setting explained")
		c.settings = true
		return c, parseFlags(fs, args[1:], &c)
	}
	if len(args) > 0 && args[0] == "doctor" {
		fs := flag.NewFlagSet("harbor doctor", flag.ContinueOnError)
		fs.SetOutput(stderr)
		fs.StringVar(&c.config, "config", config.Path(), configUsage)
		fs.StringVar(&c.engine.Flag, "host", "", "engine `socket`")
		c.doctor = true
		return c, parseFlags(fs, args[1:], &c)
	}
	if len(args) > 0 && args[0] == "why" {
		fs := flag.NewFlagSet("harbor why", flag.ContinueOnError)
		fs.SetOutput(stderr)
		fs.Usage = func() {
			fmt.Fprint(stderr, "usage: harbor why [flags] [NAME]\n\nsays why the container NAME died, restarts or is slow; without NAME, what needs attention\n"+
				"exits 0 when nothing is wrong, 1 when something is, 2 when it cannot tell\n\nflags:\n")
			fs.PrintDefaults()
		}
		fs.StringVar(&c.config, "config", config.Path(), configUsage)
		fs.StringVar(&c.engine.Flag, "host", "", "engine `socket`")
		fs.BoolVar(&c.demo, "demo", false, "ask about the made-up engine's containers")
		c.why = true
		if err := parseFlags(fs, args[1:], &c); err != nil {
			return c, err
		}
		if fs.NArg() > 1 {
			fmt.Fprintln(stderr, "harbor why takes one NAME, after the flags (see harbor why --help)")
			return c, errUsage
		}
		c.name = fs.Arg(0)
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
	fs.StringVar(&c.engine.Flag, "host", "", "engine `socket`, e.g. unix:///var/run/docker.sock or ssh://user@host (default: as the docker command would)")
	fs.BoolVar(&c.demo, "demo", false, "show a made-up engine instead of a real one")
	fs.DurationVar(&c.interval, "interval", 2*time.Second, "time between readings")
	fs.StringVar(&c.debug, "debug", "", "log every API request to `file`")
	fs.StringVar(&c.theme, "theme", "", "colour `theme`: "+strings.Join(style.Names(), ", ")+" (default dark; mono under NO_COLOR)")
	fs.StringVar(&c.cards, "cards", "", cardsUsage)
	fs.BoolVar(&c.version, "version", false, "print the version and exit")
	fs.DurationVar(&c.rewind, "rewind", defaultRewind, rewindUsage)
	fs.StringVar(&c.record, "record", "", "record what the engine answers to `file` while you watch")
	fs.StringVar(&c.tab, "tab", "", "`view` at startup: "+strings.Join(config.Tabs, ", "))
	fs.StringVar(&c.config, "config", config.Path(), configUsage)
	fs.BoolVar(&c.noMouse, "no-mouse", false, "leave the mouse to the terminal")
	fs.BoolVar(&c.noState, "no-state", false, "neither restore nor save the session")
	if err := parseFlags(fs, args, &c); err != nil {
		return c, err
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
	if c.tab != "" && !slices.Contains(config.Tabs, c.tab) {
		fmt.Fprintf(stderr, "harbor: --tab %q is not one of %s\n", c.tab, strings.Join(config.Tabs, ", "))
		return c, errUsage
	}
	if c.demo && c.record != "" {
		fmt.Fprintln(stderr, "harbor: --record records a real engine, not --demo")
		return c, errUsage
	}
	return c, nil
}

// parseRecording reads harbor record's and harbor replay's command lines.
func parseRecording(args []string, stderr io.Writer) (options, error) {
	c := options{interval: 2 * time.Second, speed: 1}
	name := args[0]
	fs := flag.NewFlagSet("harbor "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	if name == "record" {
		fs.Usage = func() {
			fmt.Fprint(stderr, "usage: harbor record [flags] FILE\n\nrecords what the engine answers, every interval, until ctrl+c\n\nflags:\n")
			fs.PrintDefaults()
		}
		fs.StringVar(&c.engine.Flag, "host", "", "engine `socket` (default: as the docker command would)")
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
		fs.StringVar(&c.cards, "cards", "", cardsUsage)
		fs.DurationVar(&c.rewind, "rewind", defaultRewind, rewindUsage)
		fs.BoolVar(&c.noMouse, "no-mouse", false, "leave the mouse to the terminal")
	}
	fs.StringVar(&c.config, "config", config.Path(), configUsage)
	if err := parseFlags(fs, args[1:], &c); err != nil {
		return c, err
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

// parseFlags parses args and notes which flags they gave.
func parseFlags(fs *flag.FlagSet, args []string, c *options) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err // asked for, not a mistake
		}
		return errUsage
	}
	c.given = map[string]bool{}
	fs.Visit(func(f *flag.Flag) { c.given[f.Name] = true })
	return nil
}

// settle fills in from the settings file what the command line left out.
func (c *options) settle() error {
	if c.given["config"] {
		if _, err := os.Stat(c.config); err != nil { // asked for: it must be there
			return err
		}
	}
	f, err := config.Load(c.config)
	if err != nil {
		return err
	}
	c.file = f
	c.engine.Config = f.Host
	if f.Interval > 0 && !c.given["interval"] {
		c.interval = f.Interval
	}
	if f.Rewind != nil && !c.given["rewind"] {
		c.rewind = *f.Rewind
	}
	if !c.given["theme"] && os.Getenv("NO_COLOR") == "" {
		c.theme = f.Theme
	}
	if !c.given["cards"] {
		c.cards = f.Cards
	}
	if f.Mouse != nil && !*f.Mouse {
		c.noMouse = true
	}
	return nil
}

// session says how the UI starts: as it was left, unless the settings file
// or the command line says otherwise.
func (c *options) session() config.State {
	var st config.State
	if c.remembers() {
		st, _ = config.LoadState(config.StatePath())
	}
	f := c.file
	if f.Tab != "" {
		st.Tab = f.Tab
	}
	if c.tab != "" {
		st.Tab = c.tab
	}
	if f.Sort != "" {
		st.Sort = f.Sort
	}
	if f.RunningOnly != nil {
		st.RunningOnly = *f.RunningOnly
	}
	if f.Group != nil {
		st.Ungrouped = !*f.Group
	}
	return st
}

// remembers reports whether the session is restored and saved. The demo's
// and a recording's are not the user's.
func (c *options) remembers() bool {
	return !c.noState && c.file.ShouldRemember() && !c.demo && c.replay == ""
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
	case c.version:
		fmt.Fprintln(stdout, "harbor", version)
		return 0
	case c.completion != "":
		return runCompletion(c.completion, stdout, stderr)
	case c.settings:
		return runConfig(c, stdout, stderr)
	}
	if err := c.settle(); err != nil {
		fmt.Fprintln(stderr, "harbor:", err)
		return 2
	}
	switch {
	case c.doctor:
		return doctor(c.engine, stdout)
	case c.why:
		return runWhy(c, stdout, stderr)
	case c.headless:
		return runRecord(c, stderr)
	}
	if err := style.SetCards(c.cards); err != nil {
		fmt.Fprintln(stderr, "harbor:", err)
		return 2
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
	opts := ui.Options{Version: version, Interval: c.interval, Rewind: c.rewind, Session: c.session()}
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
		ctx, cancel := context.WithTimeout(ctx, engine.ConnectTimeout(c.engine))
		defer cancel()
		live, tries := engine.Connect(ctx, c.engine)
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
		for _, e := range docker.Candidates(c.engine) {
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

	progOpts := []tea.ProgramOption{tea.WithAltScreen()}
	if !c.noMouse {
		progOpts = append(progOpts, tea.WithMouseCellMotion())
	}
	var report string
	prog := tea.NewProgram(guarded{ui.New(opts), &report}, progOpts...)
	hup := make(chan os.Signal, 1) // the terminal was closed: end as q does
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	go func() {
		<-hup
		prog.Quit()
	}()
	last, err := prog.Run()
	if err != nil {
		fmt.Fprintln(stderr, "harbor:", err)
		if report != "" {
			fmt.Fprintf(stderr, "harbor crashed. What led to it is in %s: please attach it to a bug report, after a look at what it says.\n", report)
		}
		return 1
	}
	if g, ok := last.(guarded); ok && c.remembers() {
		if err := config.SaveState(config.StatePath(), g.Session()); err != nil {
			fmt.Fprintln(stderr, "harbor: the session was not saved:", err)
		}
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
