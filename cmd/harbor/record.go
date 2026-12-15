package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/record"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// runRecord runs harbor record: it reads the engine every interval, as the
// UI would, and saves every answer, until interrupted or --duration has
// passed. It returns the exit status.
func runRecord(c options, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if c.duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.duration)
		defer cancel()
	}
	cctx, cancel := context.WithTimeout(ctx, engine.ConnectTimeout(c.engine))
	live, tries := engine.Connect(cctx, c.engine)
	cancel()
	if live == nil {
		fmt.Fprintln(stderr, "harbor: no engine answered:")
		for _, t := range tries {
			fmt.Fprintf(stderr, "  %s (%s): %v\n", t.Socket, t.Origin, t.Err)
		}
		fmt.Fprintln(stderr, "harbor doctor explains each step")
		return 1
	}
	defer live.Close()
	if c.debug != "" {
		f, err := os.OpenFile(c.debug, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			fmt.Fprintln(stderr, "harbor:", err)
			return 2
		}
		defer f.Close()
		live.Trace = tracer(log.New(f, "", log.LstdFlags|log.Lmicroseconds))
	}
	w, err := record.Create(c.record, record.Header{Harbor: version, Interval: c.interval, Endpoint: live.Socket()})
	if err != nil {
		fmt.Fprintln(stderr, "harbor:", err)
		return 2
	}
	n, err := recordFrom(ctx, record.NewRecorder(live, w), c.interval, func(n int) {
		fmt.Fprintf(stderr, "\r\x1b[Krecording %s: %d readings, %s", c.record, n, format.Bytes(uint64(w.Size())))
	})
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	fmt.Fprintf(stderr, "\r\x1b[Kharbor: recorded %d readings to %s (%s); harbor replay %s plays them\n",
		n, c.record, format.Bytes(uint64(fileSize(c.record))), c.record)
	if err != nil {
		fmt.Fprintln(stderr, "harbor:", err)
		return 1
	}
	return 0
}

// recordFrom reads src every interval until ctx ends, with its events and,
// every minute, its images and disk usage. progress is called after each
// reading. It returns how many readings it took.
func recordFrom(ctx context.Context, src *record.Recorder, interval time.Duration, progress func(int)) (int, error) {
	evs, _ := src.Events(ctx, time.Now().Add(-time.Hour))
	go func() {
		for range evs { // the recorder saves them as they pass
		}
	}()
	go snapshotEvery(ctx, func() *record.Recorder { return src }, time.Minute)
	s := engine.NewSampler(src, time.Now)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	n := 0
	for {
		if _, err := s.Sample(ctx); err == nil {
			n++
			progress(n)
		} else if ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "\r\x1b[Kharbor: reading failed, retrying: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return n, nil
		case <-tick.C:
		}
	}
}

// snapshotEvery records images, their layers and disk usage now and then
// every d, until ctx ends: they change rarely and cost more to read. r
// gives the recorder of the engine harbor is connected to.
func snapshotEvery(ctx context.Context, r func() *record.Recorder, d time.Duration) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		r().Snapshot(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}
