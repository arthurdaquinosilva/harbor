package engine

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestSamplerRates(t *testing.T) {
	clk := &clock{time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}
	demo := NewDemo(clk.now)
	s := NewSampler(demo, clk.now)
	ctx := context.Background()
	first, err := s.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if w := first.Find("d4f8" + zeros); w == nil || w.Primed || !w.Sampled {
		t.Fatalf("first reading: worker = %+v", w)
	}
	clk.t = clk.t.Add(2 * time.Second)
	snap, err := s.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Interval != 2*time.Second {
		t.Errorf("interval = %v", snap.Interval)
	}
	w := snap.Find("d4f8" + zeros)
	if !w.Primed || !near(w.CPU, 0.5, 0.01) || w.CPULimit != 0.5 {
		t.Errorf("worker cpu %.3f of %.2f", w.CPU, w.CPULimit)
	}
	if !near(w.Throttled, 0.93, 0.05) {
		t.Errorf("worker throttled %.2f", w.Throttled)
	}
	if !near(w.CPUSystem/w.CPU, 0.04, 0.01) {
		t.Errorf("system share %.3f", w.CPUSystem/w.CPU)
	}
	if !w.MemLimitSet || w.MemLimit != 256<<20 || w.Mem < 90<<20 || w.Mem > 100<<20 {
		t.Errorf("worker mem %d of %d", w.Mem>>20, w.MemLimit>>20)
	}
	// No limit: the limit shown is the machine's memory.
	if c := snap.Find("e2a6" + zeros); c.MemLimitSet || c.MemLimit != 8<<30 {
		t.Errorf("cache limit %d set=%v", c.MemLimit, c.MemLimitSet)
	}
	db := snap.Find("b7d2" + zeros)
	if db.WriteBps < 1e6 || db.RxBps < 1e5 {
		t.Errorf("db io: write %.0f rx %.0f", db.WriteBps, db.RxBps)
	}
	if ex := snap.Find("a8c4" + zeros); ex.Sampled || ex.Inspect == nil || ex.Inspect.State.ExitCode != 0 {
		t.Errorf("exited container: %+v", ex)
	}
}

const zeros = "000000000000000000000000000000000000000000000000000000000000"

// A restarted container's counters start again from zero: no rate, not a
// huge negative one.
func TestSamplerCounterReset(t *testing.T) {
	var s Sampler
	c := &Container{}
	var a, b docker.Stats
	a.CPUStats.CPUUsage.TotalUsage = 5e9
	b.CPUStats.CPUUsage.TotalUsage = 1e8
	now := time.Now()
	s.compute(c, reading{stats: b, at: now.Add(time.Second)}, reading{stats: a, at: now}, true)
	if c.Primed || c.CPU != 0 {
		t.Errorf("after reset: primed=%v cpu=%v", c.Primed, c.CPU)
	}
}

func TestMemUsedCgroupV1AndV2(t *testing.T) {
	used := func(usage uint64, cache string, n uint64) uint64 {
		var s docker.Stats
		s.MemoryStats.Usage, s.MemoryStats.Stats = usage, map[string]uint64{cache: n}
		return s.MemUsed()
	}
	if got := used(100, "inactive_file", 30); got != 70 {
		t.Errorf("v2: %d", got)
	}
	if got := used(100, "total_inactive_file", 40); got != 60 {
		t.Errorf("v1: %d", got)
	}
	if got := used(10, "inactive_file", 30); got != 0 {
		t.Errorf("underflow: %d", got)
	}
}

// A stats answer from a cgroup v1 host: capitalised block I/O ops, which
// also include Sync and Total (counting the same bytes again), and the
// memory breakdown under total_* keys. harbor has no v1 host to test
// against live, so this is the shape Docker documents for v1.
func TestCgroupV1Stats(t *testing.T) {
	b, err := os.ReadFile("testdata/stats-cgroup-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var cur docker.Stats
	if err := json.Unmarshal(b, &cur); err != nil {
		t.Fatal(err)
	}
	prev := cur
	prev.Read = cur.Read.Add(-2 * time.Second)
	prev.CPUStats.CPUUsage.TotalUsage -= 1e9
	prev.CPUStats.ThrottlingData.Periods -= 20
	prev.CPUStats.ThrottlingData.ThrottledPeriods -= 15
	prev.BlkioStats.IOServiceBytesRecursive = nil

	var s Sampler
	c := &Container{}
	now := time.Now()
	s.compute(c, reading{stats: cur, at: now}, reading{stats: prev, at: now.Add(-2 * time.Second)}, true)
	if c.Mem != 80<<20 || !c.MemCacheKnown || c.MemAnon != 70<<20 {
		t.Errorf("memory: used %d MiB, anon %d MiB, cache known %v", c.Mem>>20, c.MemAnon>>20, c.MemCacheKnown)
	}
	if c.WriteTotal != 2<<20 || c.ReadTotal != 4096 {
		t.Errorf("block I/O counted Sync or Total: read %d, write %d", c.ReadTotal, c.WriteTotal)
	}
	if !near(c.CPU, 0.5, 1e-9) || !near(c.Throttled, 0.75, 1e-9) || !c.ThrottleKnown {
		t.Errorf("cpu %.2f, throttled %.2f", c.CPU, c.Throttled)
	}
}

// The same stats answer twice in a row (a replay sampling between two
// recorded readings) keeps the rates it gave, rather than showing zero.
func TestRepeatedReadingKeepsRates(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	src := &repeatSource{Demo: NewDemo(func() time.Time { return now })}
	s := NewSampler(src, func() time.Time { return now })
	var cpu []float64
	for i := range 4 {
		src.freeze = i == 2 // the third sample sees the second's answer again
		snap, err := s.Sample(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range snap.Containers {
			if c.Name() == "api" {
				cpu = append(cpu, c.CPU)
			}
		}
		now = now.Add(2 * time.Second)
	}
	if cpu[1] == 0 || cpu[2] != cpu[1] || cpu[3] == 0 {
		t.Errorf("cpu over four samples: %v", cpu)
	}
}

// repeatSource answers Stats with its last answer while frozen.
type repeatSource struct {
	*Demo
	freeze bool
	mu     sync.Mutex // the Sampler asks for stats concurrently
	last   map[string]docker.Stats
}

func (r *repeatSource) Stats(ctx context.Context, id string) (docker.Stats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		r.last = map[string]docker.Stats{}
	}
	if st, ok := r.last[id]; ok && r.freeze {
		return st, nil
	}
	st, err := r.Demo.Stats(ctx, id)
	r.last[id] = st
	return st, err
}
