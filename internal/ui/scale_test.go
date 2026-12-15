package ui

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

// many is a snapshot of n containers, in projects of ten.
func many(b *testing.B, n int) *engine.Snapshot {
	b.Helper()
	demo := engine.NewDemo(nil)
	sampler := engine.NewSampler(demo, nil)
	if _, err := sampler.Sample(context.Background()); err != nil {
		b.Fatal(err)
	}
	s, err := sampler.Sample(context.Background())
	if err != nil {
		b.Fatal(err)
	}
	out := *s
	out.Containers = nil
	for i := 0; i < n; i++ {
		c := *s.Containers[i%len(s.Containers)]
		c.ID = fmt.Sprintf("%064x", i)
		c.Names = []string{fmt.Sprintf("/c%d", i)}
		c.Labels = map[string]string{engine.LabelProject: fmt.Sprintf("p%d", i/10), engine.LabelService: fmt.Sprintf("s%d", i%10)}
		out.Containers = append(out.Containers, &c)
	}
	return &out
}

func BenchmarkFrame(b *testing.B) {
	for _, n := range []int{10, 200} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			m := New(Options{Version: "bench", Source: engine.NewDemo(nil)})
			mm, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 48})
			m = mm.(Model)
			s := many(b, n)
			b.ReportAllocs()
			for b.Loop() {
				m.apply(s)
				_ = m.View()
			}
		})
	}
}

// TestSoak watches the local engine for HARBOR_SOAK (a duration), drawing
// every reading, and reports what that costs (make soak).
func TestSoak(t *testing.T) {
	d, err := time.ParseDuration(os.Getenv("HARBOR_SOAK"))
	if err != nil {
		t.Skip("set HARBOR_SOAK=1m to measure harbor against the local engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), d+time.Minute)
	defer cancel()
	live, _ := engine.Connect(ctx, "")
	if live == nil {
		t.Fatal("no engine")
	}
	m := New(Options{Version: "soak", Source: live})
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 48})
	m = mm.(Model)
	cpu := func() time.Duration {
		var u syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
			t.Fatal(err)
		}
		return time.Duration(u.Utime.Nano() + u.Stime.Nano())
	}
	heap := func() uint64 {
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return ms.HeapAlloc
	}
	const interval = 2 * time.Second // harbor's own
	var slowest, total time.Duration
	var early uint64
	start, cpu0, n := time.Now(), cpu(), 0
	for ; time.Since(start) < d; n++ {
		t0 := time.Now()
		snap, err := m.sampler.Sample(ctx)
		if err != nil {
			t.Fatal(err)
		}
		took := time.Since(t0)
		total, slowest = total+took, max(slowest, took)
		m.apply(snap)
		_ = m.View()
		if n == 5 {
			early = heap()
		}
		time.Sleep(time.Until(t0.Add(interval)))
	}
	used, wall := cpu()-cpu0, time.Since(start)
	late := heap()
	t.Logf("%d containers, %d readings in %s", len(m.snap.Containers), n, wall.Round(time.Second))
	t.Logf("reading: %s on average, %s at most", (total / time.Duration(n)).Round(time.Millisecond), slowest.Round(time.Millisecond))
	t.Logf("harbor used %.1f%% of one CPU; heap %d KiB after 5 readings, %d KiB at the end; %d goroutines",
		100*used.Seconds()/wall.Seconds(), early>>10, late>>10, runtime.NumGoroutine())
	if slowest > interval {
		t.Errorf("a reading took longer than the %s between them", interval)
	}
	// Histories grow until they are full; past that, nothing should.
	if perContainer := (int64(late) - int64(early)) / int64(max(len(m.snap.Containers), 1)); perContainer > 64<<10 {
		t.Errorf("the heap grew %d KiB per container", perContainer>>10)
	}
}
