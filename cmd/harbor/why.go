package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/harbor/internal/ui"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// The exit statuses of harbor why.
const (
	whyFine   = 0 // nothing is wrong
	whyWrong  = 1 // something is
	whyNoIdea = 2 // harbor could not tell: no engine, no such container
)

const (
	whyPast  = time.Hour // how far back it looks at events
	whyLines = 10        // of the log's end
	whyWidth = 100
)

// why prints what the UI's What happened says about the container called
// name, with its last events and log lines; without a name, what needs
// attention across all containers. It returns the exit status.
func why(ctx context.Context, src engine.Source, name string, gap time.Duration, w io.Writer) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sam := engine.NewSampler(src, nil)
	// The stream sends the past first, and has the time between the two
	// readings a rate needs to do so.
	evc, _ := src.Events(ctx, time.Now().Add(-whyPast))
	s, err := sam.Sample(ctx)
	if err == nil {
		select {
		case <-time.After(gap):
		case <-ctx.Done():
		}
		s, err = sam.Sample(ctx)
	}
	if err != nil {
		fmt.Fprintln(w, "harbor:", ui.Sanitize(err.Error()))
		return whyNoIdea
	}
	if name == "" {
		signs := explain.Signs(s)
		status := whyFine
		if len(signs) == 0 {
			signs = append(signs, explain.Calm(s))
		}
		for _, g := range signs {
			say(w, g.Level, g.Text)
			if g.Level == explain.Bad {
				status = whyWrong
			}
		}
		return status
	}

	c, err := findContainer(s, name)
	if err != nil {
		fmt.Fprintln(w, "harbor:", err)
		return whyNoIdea
	}
	var events []docker.Event
	for more := true; more; {
		select {
		case e, ok := <-evc:
			if more = ok; ok && e.Type == "container" && e.Actor.ID == c.ID && !strings.HasPrefix(e.Action, "exec_") {
				events = append(events, e)
			}
		default:
			more = false
		}
	}

	fmt.Fprintf(w, "%s  %s  %s\n", ui.Sanitize(c.Name()), ui.Sanitize(c.Image), ui.Sanitize(c.Status))
	status := whyFine
	for _, f := range explain.Container(c, events, s) {
		fmt.Fprintln(w)
		say(w, f.Level, f.Title)
		detail := strings.ReplaceAll(f.Detail, " (press l)", "")
		for _, l := range format.Wrap(ui.Sanitize(detail), whyWidth-2) {
			fmt.Fprintln(w, "  "+l)
		}
		if f.Level == explain.Bad {
			status = whyWrong
		}
	}
	if n := len(events); n > 0 {
		fmt.Fprintf(w, "\nLast events\n")
		for _, e := range events[max(0, n-whyLines):] {
			text, _ := explain.EventIn(e, events)
			fmt.Fprintf(w, "  %s  %s\n", e.When().Local().Format("15:04:05"), ui.Sanitize(text))
		}
	}
	if lines := lastLines(ctx, src, c); len(lines) > 0 {
		fmt.Fprintf(w, "\nLast log lines\n")
		for _, l := range lines {
			fmt.Fprintf(w, "  %s  %s\n", l.Time.Local().Format("15:04:05"), ui.Sanitize(l.Text))
		}
	}
	return status
}

// say prints a line with the mark its level has in the UI.
func say(w io.Writer, l explain.Level, text string) {
	mark := map[explain.Level]string{explain.Bad: "◆", explain.Warn: "▲"}[l]
	if mark == "" {
		mark = "●"
	}
	for i, t := range format.Wrap(ui.Sanitize(text), whyWidth-2) {
		if i > 0 {
			mark = " "
		}
		fmt.Fprintln(w, mark+" "+t)
	}
}

// findContainer finds a container by its name or the start of its ID, as
// the docker command does.
func findContainer(s *engine.Snapshot, name string) (*engine.Container, error) {
	var found []*engine.Container
	for _, c := range s.Containers {
		if c.Name() == name {
			return c, nil
		}
		if strings.HasPrefix(c.ID, name) {
			found = append(found, c)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return nil, fmt.Errorf("no container is called %q, running or stopped (docker ps -a lists them)", name)
	}
	return nil, fmt.Errorf("%d containers' IDs start with %q: type more of it", len(found), name)
}

func lastLines(ctx context.Context, src engine.Source, c *engine.Container) []docker.LogLine {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, err := src.Logs(ctx, c.ID, docker.LogOptions{Tail: whyLines, TTY: c.Inspect != nil && c.Inspect.Config.Tty})
	if err != nil {
		return nil
	}
	defer r.Close()
	var out []docker.LogLine
	for len(out) < whyLines {
		l, err := r.Next()
		if err != nil {
			break
		}
		out = append(out, l)
	}
	return out
}

// runWhy connects and answers.
func runWhy(c options, stdout, stderr io.Writer) int {
	if c.demo {
		return why(context.Background(), engine.NewDemo(nil), c.name, time.Second, stdout)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second+engine.ConnectTimeout(c.engine))
	defer cancel()
	live, tries := engine.Connect(ctx, c.engine)
	if live == nil {
		err := errors.New("no engine found")
		if len(tries) > 0 {
			err = tries[0].Err
		}
		fmt.Fprintf(stderr, "harbor: %v (harbor doctor explains each step)\n", err)
		return whyNoIdea
	}
	defer live.Close()
	return why(ctx, live, c.name, time.Second, stdout)
}
