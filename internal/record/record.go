// Package record saves what an engine answers, and plays it back as an
// engine.
//
// A recording is a gzip-compressed stream of JSON lines: a header, then one
// line per answer the engine gave harbor, with the time it gave it:
//
//	{"format":"harbor-recording","version":1,"harbor":"v0.1.0","started":"…","interval":2000000000,"endpoint":"…"}
//	{"t":1797021094123456789,"call":"containers","data":[…]}
//	{"t":1797021094131000000,"call":"stats","id":"3f2a…","data":{…}}
//	{"t":1797021095000000000,"call":"event","data":{…}}
//
// Answers are stored as the engine sent them (decoded and encoded again),
// so a replay feeds the same Sampler and explanations as a live engine
// does: rates come from the recorded counters and their read times, not
// from the replay's speed. The stream is flushed after every answer, so a
// recording cut short (harbor killed, the machine crashed, often the very
// thing being recorded) plays back up to its last whole line.
//
// Logs are not recorded: they can be large, and a replay says so. The
// values of containers' environment variables are not recorded either:
// they carry passwords and tokens, and recordings get shared.
package record

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

// Format identifies harbor recordings; Version changes when older readers
// could misread newer files.
const (
	Format  = "harbor-recording"
	Version = 1
)

// Header is a recording's first line.
type Header struct {
	Format   string        `json:"format"`
	Version  int           `json:"version"`
	Harbor   string        `json:"harbor"`
	Started  time.Time     `json:"started"`
	Interval time.Duration `json:"interval"` // between readings
	Endpoint string        `json:"endpoint"` // the engine's socket
}

// The calls a recording holds, one per Source method that reads.
const (
	callInfo       = "info"
	callVersion    = "version"
	callContainers = "containers"
	callStats      = "stats"
	callInspect    = "inspect"
	callEvent      = "event"
	callImages     = "images"
	callHistory    = "history"
	callImage      = "image"
	callNetworks   = "networks"
	callDiskUsage  = "df"
)

type entry struct {
	T    int64           `json:"t"` // Unix nanoseconds
	Call string          `json:"call"`
	ID   string          `json:"id,omitempty"`
	Data json.RawMessage `json:"data"`
}

// Writer appends answers to a recording file. It is safe for concurrent
// use: the Sampler asks for several containers' stats at once.
type Writer struct {
	mu  sync.Mutex
	f   *os.File
	gz  *gzip.Writer
	enc *json.Encoder
	n   int
	err error // the first write error: later writes are dropped
	now func() time.Time
}

// Create starts a recording at path, where there must be no file yet.
func Create(path string, h Header) (*Writer, error) {
	// For its owner only, and never over another recording: the incident
	// it holds cannot be recorded again.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	gz := gzip.NewWriter(f)
	w := &Writer{f: f, gz: gz, enc: json.NewEncoder(gz), now: time.Now}
	h.Format, h.Version = Format, Version
	if h.Started.IsZero() {
		h.Started = w.now()
	}
	w.mu.Lock()
	w.write(h)
	err = w.err
	w.mu.Unlock()
	if err != nil {
		f.Close()
		return nil, err
	}
	return w, nil
}

// add records one answer, now.
func (w *Writer) add(call, id string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	w.addRaw(call, id, data)
}

func (w *Writer) addRaw(call, id string, data []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return
	}
	w.write(entry{T: w.now().UnixNano(), Call: call, ID: id, Data: data})
	if w.err == nil {
		w.n++
	}
}

// write encodes v and flushes it to the file; w.mu is held.
func (w *Writer) write(v any) {
	if err := w.enc.Encode(v); err != nil {
		w.err = fmt.Errorf("recording: %w", err)
		return
	}
	if err := w.gz.Flush(); err != nil {
		w.err = fmt.Errorf("recording: %w", err)
	}
}

// SetClock stamps answers with now's time instead of the real one, as
// when recording the demo engine, whose clock is its own.
func (w *Writer) SetClock(now func() time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = now
}

// Count is how many answers are recorded.
func (w *Writer) Count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.n
}

// Err is the first error writing the file, if any.
func (w *Writer) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// Size is how large the file is so far.
func (w *Writer) Size() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	fi, err := w.f.Stat()
	if err != nil {
		return 0
	}
	return fi.Size()
}

// Close finishes the gzip stream and the file.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	err := w.gz.Close()
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	if w.err != nil {
		return w.err
	}
	return err
}

// Recorder is a Source that records every answer of the Source it wraps.
type Recorder struct {
	engine.Source
	w *Writer
}

// NewRecorder records src's answers to w.
func NewRecorder(src engine.Source, w *Writer) *Recorder { return &Recorder{Source: src, w: w} }

// Unwrap is the Source being recorded.
func (r *Recorder) Unwrap() engine.Source { return r.Source }

// Info implements engine.Source.
func (r *Recorder) Info(ctx context.Context) (docker.Info, error) {
	v, err := r.Source.Info(ctx)
	if err == nil {
		r.w.add(callInfo, "", v)
	}
	return v, err
}

// Version implements engine.Source.
func (r *Recorder) Version(ctx context.Context) (docker.Version, error) {
	v, err := r.Source.Version(ctx)
	if err == nil {
		r.w.add(callVersion, "", v)
	}
	return v, err
}

// Containers implements engine.Source.
func (r *Recorder) Containers(ctx context.Context) ([]docker.Container, error) {
	v, err := r.Source.Containers(ctx)
	if err == nil {
		r.w.add(callContainers, "", v)
	}
	return v, err
}

// Stats implements engine.Source.
func (r *Recorder) Stats(ctx context.Context, id string) (docker.Stats, error) {
	v, err := r.Source.Stats(ctx, id)
	if err == nil {
		r.w.add(callStats, id, v)
	}
	return v, err
}

// Inspect implements engine.Source. The raw answer is recorded, for the
// inspect view, with the values of environment variables redacted.
func (r *Recorder) Inspect(ctx context.Context, id string) (docker.ContainerJSON, []byte, error) {
	v, raw, err := r.Source.Inspect(ctx, id)
	if err == nil {
		if red, rerr := redactEnv(raw); rerr == nil {
			r.w.addRaw(callInspect, id, red)
		}
	}
	return v, raw, err
}

// Redacted replaces each environment variable's value in a recording.
const Redacted = "(redacted)"

// redactEnv replaces the values in Config.Env of an inspect answer:
// environment variables carry passwords and tokens, and a recording is
// meant to be shared. Names stay, as they say what is configured.
func redactEnv(raw []byte) ([]byte, error) {
	var j map[string]json.RawMessage
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, err
	}
	var cfg map[string]json.RawMessage
	if c, ok := j["Config"]; !ok || json.Unmarshal(c, &cfg) != nil {
		return raw, nil
	}
	var env []string
	if e, ok := cfg["Env"]; !ok || json.Unmarshal(e, &env) != nil {
		return raw, nil
	}
	for i, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		env[i] = name + "=" + Redacted
	}
	var err error
	if cfg["Env"], err = json.Marshal(env); err != nil {
		return nil, err
	}
	if j["Config"], err = json.Marshal(cfg); err != nil {
		return nil, err
	}
	return json.Marshal(j)
}

// Events implements engine.Source.
func (r *Recorder) Events(ctx context.Context, since time.Time) (<-chan docker.Event, <-chan error) {
	in, errc := r.Source.Events(ctx, since)
	out := make(chan docker.Event, cap(in))
	go func() {
		defer close(out)
		for e := range in {
			r.w.add(callEvent, "", e)
			select {
			case out <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, errc
}

// Images implements engine.Source.
func (r *Recorder) Images(ctx context.Context) ([]docker.Image, error) {
	v, err := r.Source.Images(ctx)
	if err == nil {
		r.w.add(callImages, "", v)
	}
	return v, err
}

// History implements engine.Source. The values that build steps set are
// redacted.
func (r *Recorder) History(ctx context.Context, id string) ([]docker.HistoryItem, error) {
	v, err := r.Source.History(ctx, id)
	if err == nil {
		red := slices.Clone(v)
		for i := range red {
			red[i].CreatedBy = redactStep(red[i].CreatedBy)
		}
		r.w.add(callHistory, id, red)
	}
	return v, err
}

var (
	envStep = regexp.MustCompile(`(?s)^((?:/bin/sh -c #\(nop\)\s+)?(?:ENV|ARG)\s+[^=\s]+=).*$`)
	// RUN |2 TOKEN=abc VERSION=1 /bin/sh -c make: the build arguments a
	// step ran with. Nothing marks where a value ends but the shell.
	buildArgs = regexp.MustCompile(`(?s)^((?:RUN )?\|\d+ ).*?(/bin/sh -c .*)?$`)
)

// redactStep takes the values out of a build step: those ENV and ARG set,
// all of them after the first name, as values may hold spaces, and those
// of the build arguments a RUN step ran with.
func redactStep(s string) string {
	if m := envStep.FindStringSubmatch(s); m != nil {
		return m[1] + Redacted
	}
	if m := buildArgs.FindStringSubmatch(s); m != nil {
		return strings.TrimSpace(m[1] + Redacted + " " + m[2])
	}
	return s
}

// InspectImage implements engine.Source. Like a container's, the values of
// an image's environment variables are redacted.
func (r *Recorder) InspectImage(ctx context.Context, id string) (docker.ImageJSON, error) {
	v, err := r.Source.InspectImage(ctx, id)
	if err == nil {
		red := v
		red.Config.Env = make([]string, len(v.Config.Env))
		for i, kv := range v.Config.Env {
			name, _, _ := strings.Cut(kv, "=")
			red.Config.Env[i] = name + "=" + Redacted
		}
		r.w.add(callImage, id, red)
	}
	return v, err
}

// Networks implements engine.Source.
func (r *Recorder) Networks(ctx context.Context) ([]docker.Network, error) {
	v, err := r.Source.Networks(ctx)
	if err == nil {
		r.w.add(callNetworks, "", v)
	}
	return v, err
}

// DiskUsage implements engine.Source.
func (r *Recorder) DiskUsage(ctx context.Context) (docker.DiskUsage, error) {
	v, err := r.Source.DiskUsage(ctx)
	if err == nil {
		r.w.add(callDiskUsage, "", v)
	}
	return v, err
}

// Snapshot records what the views beyond the containers show: images,
// each image's layers, networks, and disk usage. The Sampler records the rest as it
// reads.
func (r *Recorder) Snapshot(ctx context.Context) error {
	is, err := r.Images(ctx)
	if err != nil {
		return err
	}
	for _, im := range is {
		if _, err := r.History(ctx, im.ID); err != nil && ctx.Err() != nil {
			return err
		}
		if _, err := r.InspectImage(ctx, im.ID); err != nil && ctx.Err() != nil {
			return err
		}
	}
	if _, err := r.Networks(ctx); err != nil && ctx.Err() != nil {
		return err
	}
	_, err = r.DiskUsage(ctx)
	return err
}

// ------------------------------------------------------------ playback ---

// timed is one recorded answer.
type timed struct {
	t    int64
	data json.RawMessage
}

// key names a series of answers: a call, and the container or image it is
// about.
type key struct{ call, id string }

// entries reads a recording's header, then hands each answer to each,
// until the end of the file or the first damaged line (a recording cut
// short). each returns false to stop early.
func entries(path string, each func(entry) bool) (Header, error) {
	var h Header
	f, err := os.Open(path)
	if err != nil {
		return h, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return h, fmt.Errorf("%s is not a harbor recording: %w", path, err)
	}
	defer gz.Close()
	dec := json.NewDecoder(gz)
	if err := dec.Decode(&h); err != nil || h.Format != Format {
		return h, fmt.Errorf("%s is not a harbor recording", path)
	}
	if h.Version > Version {
		return h, fmt.Errorf("%s was recorded by a newer harbor (format %d); upgrade to replay it", path, h.Version)
	}
	for {
		var e entry
		err := dec.Decode(&e)
		var syn *json.SyntaxError
		switch {
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &syn):
			return h, nil // the end, or cut off mid-line: keep what came before
		case err != nil:
			return h, fmt.Errorf("reading %s: %w", path, err)
		}
		if !each(e) {
			return h, nil
		}
	}
}

// Player is a Source that answers as the recorded engine did at the time
// its clock shows. The clock starts at the recording's first reading (the
// events of the hour before come with it) and runs at Speed until it
// reaches the last answer.
//
// A replay only moves forward, so the Player reads the file as its clock
// advances and keeps only the latest answer of each kind: memory does not
// grow with the recording's length. It keeps the events, and the first
// answer of each kind recorded once or rarely (images, layers, disk usage,
// inspect), for a view opened before the clock reaches them.
type Player struct {
	header  Header
	path    string
	events  []docker.Event // oldest first
	early   map[key]timed  // the first answer of each kind
	first   time.Time
	last    time.Time
	elapsed func() time.Duration // real time, for the clock; time.Since by default

	mu     sync.Mutex
	at     time.Time     // the replay time at mark
	mark   time.Duration // the real time at which at was set
	speed  float64
	paused bool

	read   sync.Mutex    // guards what follows: the file, read forward
	stream chan entry    // the answers in order, from a goroutine reading the file
	stop   chan struct{} // closes the stream
	next   *entry        // the first answer not yet due
	latest map[key]timed // the latest answer of each kind that is due
}

// Open reads a recording's span and events, and readies it to play.
func Open(path string) (*Player, error) {
	p := &Player{path: path, early: map[key]timed{}, latest: map[key]timed{}, speed: 1}
	h, err := entries(path, func(e entry) bool {
		t := time.Unix(0, e.T)
		switch e.Call {
		case callEvent:
			var ev docker.Event
			if json.Unmarshal(e.Data, &ev) == nil {
				p.events = append(p.events, ev)
			}
		case callContainers:
			if p.first.IsZero() || t.Before(p.first) {
				p.first = t // the clock starts at the first reading
			}
		case callStats:
		default:
			if k := (key{e.Call, e.ID}); p.early[k].data == nil {
				p.early[k] = timed{e.T, e.Data}
			}
		}
		if t.After(p.last) {
			p.last = t
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	p.header = h
	if p.first.IsZero() {
		return nil, fmt.Errorf("%s holds no readings: it was stopped before the first", path)
	}
	start := time.Now()
	p.elapsed = func() time.Duration { return time.Since(start) }
	p.at = p.first
	p.stream, p.stop = make(chan entry, 256), make(chan struct{})
	go func() {
		defer close(p.stream)
		entries(path, func(e entry) bool {
			select {
			case p.stream <- e:
				return true
			case <-p.stop:
				return false
			}
		})
	}()
	return p, nil
}

// Close stops reading the file.
func (p *Player) Close() error {
	p.read.Lock()
	defer p.read.Unlock()
	select {
	case <-p.stop:
	default:
		close(p.stop)
	}
	return nil
}

// Header returns the recording's header.
func (p *Player) Header() Header { return p.header }

// Span is the time from the first answer to the last.
func (p *Player) Span() (first, last time.Time) { return p.first, p.last }

// Now is the replay's clock: the recorded time being played.
func (p *Player) Now() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nowLocked()
}

func (p *Player) nowLocked() time.Time {
	if p.paused {
		return p.at
	}
	t := p.at.Add(time.Duration(float64(p.elapsed()-p.mark) * p.speed))
	if t.After(p.last) {
		return p.last
	}
	return t
}

// Ended reports whether the clock has reached the last answer.
func (p *Player) Ended() bool { return !p.Now().Before(p.last) }

// Speed is how many recorded seconds play per real second.
func (p *Player) Speed() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.speed
}

// SetSpeed changes the speed from now on.
func (p *Player) SetSpeed(s float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.at, p.mark = p.nowLocked(), p.elapsed()
	p.speed = s
}

// Paused reports whether the clock is stopped.
func (p *Player) Paused() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.paused
}

// SetPaused stops or restarts the clock.
func (p *Player) SetPaused(paused bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.at, p.mark = p.nowLocked(), p.elapsed()
	p.paused = paused
}

// errNotRecorded is the answer for something the recording does not hold.
var errNotRecorded = &docker.APIError{Status: 404, Message: "not in the recording"}

// answer decodes into v the answer to k at the replay's time: the latest
// at or before it, or, when early is true and there is none yet, the
// first one recorded (for what was recorded once, shortly after the
// start).
func (p *Player) answer(k key, early bool, v any) error {
	now := p.Now().UnixNano()
	p.read.Lock()
	for {
		if p.next == nil {
			e, ok := <-p.stream
			if !ok {
				break
			}
			p.next = &e
		}
		if p.next.T > now {
			break
		}
		if p.next.Call != callEvent { // events have their own list
			p.latest[key{p.next.Call, p.next.ID}] = timed{p.next.T, p.next.Data}
		}
		p.next = nil
	}
	a, ok := p.latest[k]
	p.read.Unlock()
	if !ok && early {
		a, ok = p.early[k]
	}
	if !ok {
		return errNotRecorded
	}
	return json.Unmarshal(a.data, v)
}

// Info implements engine.Source.
func (p *Player) Info(context.Context) (docker.Info, error) {
	var v docker.Info
	return v, p.answer(key{callInfo, ""}, true, &v)
}

// Version implements engine.Source.
func (p *Player) Version(context.Context) (docker.Version, error) {
	var v docker.Version
	return v, p.answer(key{callVersion, ""}, true, &v)
}

// Containers implements engine.Source.
func (p *Player) Containers(context.Context) ([]docker.Container, error) {
	var v []docker.Container
	return v, p.answer(key{callContainers, ""}, true, &v)
}

// Stats implements engine.Source.
func (p *Player) Stats(_ context.Context, id string) (docker.Stats, error) {
	var v docker.Stats
	return v, p.answer(key{callStats, id}, false, &v)
}

// Inspect implements engine.Source.
func (p *Player) Inspect(_ context.Context, id string) (docker.ContainerJSON, []byte, error) {
	var v docker.ContainerJSON
	var raw json.RawMessage
	if err := p.answer(key{callInspect, id}, true, &raw); err != nil {
		return v, nil, err
	}
	return v, raw, json.Unmarshal(raw, &v)
}

// Images implements engine.Source.
func (p *Player) Images(context.Context) ([]docker.Image, error) {
	var v []docker.Image
	return v, p.answer(key{callImages, ""}, true, &v)
}

// History implements engine.Source.
func (p *Player) History(_ context.Context, id string) ([]docker.HistoryItem, error) {
	var v []docker.HistoryItem
	return v, p.answer(key{callHistory, id}, true, &v)
}

// DiskUsage implements engine.Source.
func (p *Player) DiskUsage(context.Context) (docker.DiskUsage, error) {
	var v docker.DiskUsage
	return v, p.answer(key{callDiskUsage, ""}, true, &v)
}

// Events implements engine.Source: the recorded events since since, each
// sent when the replay's clock reaches it.
func (p *Player) Events(ctx context.Context, since time.Time) (<-chan docker.Event, <-chan error) {
	out := make(chan docker.Event, 256)
	errc := make(chan error, 1)
	go func() {
		defer close(out)
		i := 0
		for i < len(p.events) && p.events[i].When().Before(since) {
			i++
		}
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			now := p.Now()
			for i < len(p.events) && !p.events[i].When().After(now) {
				select {
				case out <- p.events[i]:
				case <-ctx.Done():
					return
				}
				i++
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, errc
}

// ErrReplay is the answer to what only a live engine can do.
var ErrReplay = errors.New("this is a recording: logs, the inside of containers and actions need a live engine")

// Logs implements engine.Source: logs are not recorded.
func (p *Player) Logs(context.Context, string, docker.LogOptions) (engine.LogStream, error) {
	return nil, ErrReplay
}

// Top implements engine.Source: processes are not recorded.
func (p *Player) Top(context.Context, string) (docker.Processes, error) {
	return docker.Processes{}, ErrReplay
}

// Changes implements engine.Source: changed files are not recorded.
func (p *Player) Changes(context.Context, string) (docker.Writable, error) {
	return docker.Writable{}, ErrReplay
}

// StatFile implements engine.Source: files are not recorded.
func (p *Player) StatFile(context.Context, string, string) (docker.File, error) {
	return docker.File{}, ErrReplay
}

// ListDir implements engine.Source: files are not recorded.
func (p *Player) ListDir(context.Context, string, string) (docker.Dir, error) {
	return docker.Dir{}, ErrReplay
}

// Archive implements engine.Source: files are not recorded.
func (p *Player) Archive(context.Context, string, string) (io.ReadCloser, error) {
	return nil, ErrReplay
}

// InspectImage implements engine.Source.
func (p *Player) InspectImage(_ context.Context, id string) (docker.ImageJSON, error) {
	var v docker.ImageJSON
	return v, p.answer(key{callImage, id}, true, &v)
}

// Networks implements engine.Source.
func (p *Player) Networks(context.Context) ([]docker.Network, error) {
	var v []docker.Network
	return v, p.answer(key{callNetworks, ""}, true, &v)
}

// Do implements engine.Source: a recording cannot be changed.
func (p *Player) Do(context.Context, engine.Op) (int64, error) { return 0, ErrReplay }

// Pull implements engine.Source: a recording cannot be changed.
func (p *Player) Pull(context.Context, string, func(docker.PullProgress)) error { return ErrReplay }

// Endpoint implements engine.Source.
func (p *Player) Endpoint() string { return "recording " + p.path }
