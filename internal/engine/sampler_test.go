package engine

import (
	"context"
	"math"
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
	s.compute(c, reading{b, now.Add(time.Second)}, reading{a, now}, true)
	if c.Primed || c.CPU != 0 {
		t.Errorf("after reset: primed=%v cpu=%v", c.Primed, c.CPU)
	}
}

func TestMemUsedCgroupV1AndV2(t *testing.T) {
	if got := memUsed(100, map[string]uint64{"inactive_file": 30}); got != 70 {
		t.Errorf("v2: %d", got)
	}
	if got := memUsed(100, map[string]uint64{"total_inactive_file": 40}); got != 60 {
		t.Errorf("v1: %d", got)
	}
	if got := memUsed(10, map[string]uint64{"inactive_file": 30}); got != 0 {
		t.Errorf("underflow: %d", got)
	}
}
