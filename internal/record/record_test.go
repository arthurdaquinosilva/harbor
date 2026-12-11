package record

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

// recordDemo records n readings of the demo engine, 2 s apart, with its
// events and a snapshot of images and disk usage, and returns the file
// and the CPU of each container at each reading as the live Sampler saw
// it.
func recordDemo(t *testing.T, n int) (string, []map[string]float64) {
	t.Helper()
	var nowNs atomic.Int64 // the recorder's event goroutine reads it too
	nowNs.Store(time.Unix(1_797_000_000, 0).UnixNano())
	clock := func() time.Time { return time.Unix(0, nowNs.Load()) }
	path := filepath.Join(t.TempDir(), "rec.harbor")
	w, err := Create(path, Header{Harbor: "vtest", Interval: 2 * time.Second, Endpoint: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	w.now = clock
	rec := NewRecorder(engine.NewDemo(clock), w)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evs, _ := rec.Events(ctx, clock().Add(-time.Hour))
	if err := rec.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	s := engine.NewSampler(rec, clock)
	var cpus []map[string]float64
	for range n {
		snap, err := s.Sample(ctx)
		if err != nil {
			t.Fatal(err)
		}
		cpu := map[string]float64{}
		for _, c := range snap.Containers {
			cpu[c.Name()] = c.CPU
		}
		cpus = append(cpus, cpu)
		for len(evs) > 0 { // let the recorder write what the demo sent
			<-evs
		}
		nowNs.Add(int64(2 * time.Second))
	}
	cancel()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return path, cpus
}

// stepClock makes p's real-time clock advance only when the test says.
func stepClock(p *Player) func(time.Duration) {
	var real atomic.Int64 // the events goroutine reads the clock too
	p.elapsed = func() time.Duration { return time.Duration(real.Load()) }
	p.mark = 0
	return func(d time.Duration) { real.Add(int64(d)) }
}

// A replay feeds the Sampler exactly what the engine answered, so it
// computes the same rates the live Sampler did.
func TestReplayGivesTheRecordedReadings(t *testing.T) {
	path, live := recordDemo(t, 6)
	p, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if h := p.Header(); h.Harbor != "vtest" || h.Interval != 2*time.Second || h.Endpoint != "demo" {
		t.Errorf("header: %+v", h)
	}
	if first, last := p.Span(); last.Sub(first) != 10*time.Second {
		t.Errorf("span %v to %v", first, last)
	}
	advance := stepClock(p)
	s := engine.NewSampler(p, p.Now)
	for i, want := range live {
		snap, err := s.Sample(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Containers) != len(want) {
			t.Fatalf("reading %d: %d containers, want %d", i, len(snap.Containers), len(want))
		}
		for _, c := range snap.Containers {
			if c.CPU != want[c.Name()] {
				t.Errorf("reading %d, %s: cpu %v, live %v", i, c.Name(), c.CPU, want[c.Name()])
			}
		}
		advance(2 * time.Second)
	}
	if !p.Ended() {
		t.Error("the replay has not ended after the last reading")
	}
	is, err := p.Images(context.Background())
	if err != nil || len(is) == 0 {
		t.Fatalf("images: %v, %v", is, err)
	}
	if h, err := p.History(context.Background(), is[0].ID); err != nil || len(h) == 0 {
		t.Errorf("history of %s: %v", is[0].ID, err)
	}
	if du, err := p.DiskUsage(context.Background()); err != nil || len(du.Images) == 0 {
		t.Errorf("disk usage: %v", err)
	}
	_, raw, err := p.Inspect(context.Background(), snap0ID(t, p))
	if err != nil || !strings.Contains(string(raw), `"State"`) {
		t.Errorf("inspect: %v, %.80s", err, raw)
	}
	if _, err := p.Logs(context.Background(), "x", docker.LogOptions{}); !errors.Is(err, ErrReplay) {
		t.Errorf("logs: %v", err)
	}
	if err := p.Action(context.Background(), "x", "stop"); !errors.Is(err, ErrReplay) {
		t.Errorf("action: %v", err)
	}
}

func snap0ID(t *testing.T, p *Player) string {
	cs, err := p.Containers(context.Background())
	if err != nil || len(cs) == 0 {
		t.Fatalf("containers: %v", err)
	}
	return cs[0].ID
}

func TestClock(t *testing.T) {
	path, _ := recordDemo(t, 6)
	p, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	advance := stepClock(p)
	first, last := p.Span()
	advance(time.Second)
	if got := p.Now().Sub(first); got != time.Second {
		t.Errorf("after 1 s: %v", got)
	}
	p.SetSpeed(4)
	advance(time.Second)
	if got := p.Now().Sub(first); got != 5*time.Second {
		t.Errorf("after 1 s more at ×4: %v", got)
	}
	p.SetPaused(true)
	advance(time.Hour)
	if got := p.Now().Sub(first); got != 5*time.Second || !p.Paused() {
		t.Errorf("paused: %v", got)
	}
	p.SetPaused(false)
	advance(time.Hour)
	if !p.Now().Equal(last) || !p.Ended() {
		t.Errorf("the clock went past the end: %v, last %v", p.Now(), last)
	}
}

// Events arrive when the replay's clock reaches them, from since on.
func TestReplayEvents(t *testing.T) {
	t0 := time.Unix(1_797_000_000, 0)
	path := filepath.Join(t.TempDir(), "events.harbor")
	w, err := Create(path, Header{Interval: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	at := t0
	w.now = func() time.Time { return at }
	ev := func(d time.Duration, action string) {
		at = t0.Add(d)
		e := docker.Event{Type: "container", Action: action, TimeNano: at.UnixNano()}
		w.add(callEvent, "", e)
	}
	ev(-time.Hour, "create") // from before the recording started
	at = t0
	w.add(callContainers, "", []docker.Container{})
	ev(time.Second, "start")
	ev(5*time.Second, "die")
	at = t0.Add(10 * time.Second)
	w.add(callContainers, "", []docker.Container{})
	w.Close()

	p, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	advance := stepClock(p)
	if first, _ := p.Span(); !first.Equal(t0) {
		t.Errorf("the clock starts at %v, not the first reading", first)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, _ := p.Events(ctx, t0.Add(-30*time.Minute))
	actions := func(es []docker.Event) (s []string) {
		for _, e := range es {
			s = append(s, e.Action)
		}
		return s
	}
	if got := actions(drain(ch)); len(got) != 0 {
		t.Errorf("at the start: %v (the create is older than since)", got)
	}
	advance(2 * time.Second)
	if got := actions(drain(ch)); strings.Join(got, " ") != "start" {
		t.Errorf("after 2 s: %v", got)
	}
	advance(10 * time.Second)
	if got := actions(drain(ch)); strings.Join(got, " ") != "die" {
		t.Errorf("after 12 s: %v", got)
	}
}

// drain collects what ch sends until it is quiet for 200 ms.
func drain(ch <-chan docker.Event) []docker.Event {
	var out []docker.Event
	for {
		select {
		case e := <-ch:
			out = append(out, e)
		case <-time.After(200 * time.Millisecond):
			return out
		}
	}
}

// A recording whose writer was killed plays back up to its last whole
// line.
func TestTruncatedRecording(t *testing.T) {
	path, _ := recordDemo(t, 6)
	whole, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	cut := filepath.Join(t.TempDir(), "cut.harbor")
	os.WriteFile(cut, b[:len(b)*2/3], 0o600)
	p, err := Open(cut)
	if err != nil {
		t.Fatal(err)
	}
	if _, last := p.Span(); !last.Before(whole.last) || p.first.IsZero() {
		t.Errorf("cut recording: last %v (whole %v)", last, whole.last)
	}
}

func TestNotARecording(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	os.WriteFile(plain, []byte("hello"), 0o600)
	gz := func(name, content string) string {
		path := filepath.Join(dir, name)
		f, _ := os.Create(path)
		w := gzip.NewWriter(f)
		w.Write([]byte(content))
		w.Close()
		f.Close()
		return path
	}
	for _, tc := range []struct{ path, want string }{
		{filepath.Join(dir, "missing"), "no such file"},
		{plain, "is not a harbor recording"},
		{gz("pulse", `{"format":"pulse-recording","version":1}`+"\n"), "is not a harbor recording"},
		{gz("newer", `{"format":"harbor-recording","version":9}`+"\n"), "recorded by a newer harbor"},
		{gz("empty", `{"format":"harbor-recording","version":1}`+"\n"), "holds no readings"},
	} {
		if _, err := Open(tc.path); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", filepath.Base(tc.path), err, tc.want)
		}
	}
}

// Recordings get shared: environment variable values, where secrets live,
// are not recorded, but the names are.
func TestRecordingRedactsEnvironment(t *testing.T) {
	raw := []byte(`{"Id":"abc","Name":"/db","Config":{"Image":"postgres:17","Env":["POSTGRES_PASSWORD=hunter2","PATH=/usr/bin","EMPTY="]},"State":{"Status":"running"}}`)
	red, err := redactEnv(raw)
	if err != nil {
		t.Fatal(err)
	}
	s := string(red)
	if strings.Contains(s, "hunter2") || strings.Contains(s, "/usr/bin") {
		t.Errorf("values kept: %s", s)
	}
	for _, want := range []string{`"POSTGRES_PASSWORD=(redacted)"`, `"PATH=(redacted)"`, `"Image":"postgres:17"`, `"Status":"running"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	if _, err := redactEnv([]byte(`{"Id":"x"}`)); err != nil {
		t.Errorf("no Config: %v", err)
	}

	// Through a recording of the demo engine, whose containers have env.
	path, _ := recordDemo(t, 2)
	b, _ := os.ReadFile(path)
	zr, err := gzip.NewReader(strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	all, _ := io.ReadAll(zr)
	if !strings.Contains(string(all), "=(redacted)") {
		t.Error("the demo recording holds no redacted environment")
	}
}

// A replay keeps the latest answer of each kind, not the recording: a
// long one replays in little memory.
func TestReplayMemoryDoesNotGrowWithLength(t *testing.T) {
	if testing.Short() {
		t.Skip("writes a large recording")
	}
	t0 := time.Unix(1_797_000_000, 0)
	path := filepath.Join(t.TempDir(), "long.harbor")
	w, err := Create(path, Header{Interval: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	at := t0
	w.SetClock(func() time.Time { return at })
	padding := strings.Repeat("x", 1400) // a stats answer's size
	const readings, containers = 3000, 10
	for i := range readings {
		at = t0.Add(time.Duration(i) * 2 * time.Second)
		w.add(callContainers, "", []docker.Container{{ID: "c"}})
		for c := range containers {
			w.add(callStats, fmt.Sprint(c), map[string]any{"read": at, "pad": padding})
		}
	}
	w.Close()
	raw := readings * containers * len(padding) // what keeping it all would take

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	p, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	advance := stepClock(p)
	for range 100 {
		advance(time.Duration(readings) * 2 * time.Second / 100)
		if _, err := p.Stats(context.Background(), "3"); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	grew := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	if grew > int64(raw)/10 {
		t.Errorf("the heap grew %d KiB replaying %d KiB of answers", grew>>10, raw>>10)
	}
	t.Logf("heap grew %d KiB for %d KiB of answers", grew>>10, raw>>10)
}
