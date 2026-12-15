package engine

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

// Container is one container as the UI shows it: its summary and
// configuration, and rates computed over the last interval.
type Container struct {
	docker.Container
	Inspect *docker.ContainerJSON // nil until inspected

	Sampled bool // stats were read this time (it is running)
	Primed  bool // there was an earlier reading, so rates are meaningful

	// CPU, in cores: 1.0 is one CPU busy for the whole interval.
	CPU, CPUUser, CPUSystem float64
	CPULimit                float64 // the cgroup's quota in cores, 0 when unlimited
	// Throttled is the fraction of CFS periods (100 ms each by default) in
	// which the container used up its quota and had to wait.
	Throttled     float64
	ThrottledTime float64 // seconds spent throttled per second
	ThrottledN    uint64  // periods throttled since the container started
	// ThrottleKnown is false when the engine does not report CFS periods
	// for a limited container (Podman's compatible API reports zeros).
	ThrottleKnown bool

	// Memory: Mem is what docker stats calls usage: the cgroup's charge
	// minus inactive page cache, which the kernel can drop at no cost.
	Mem, MemAnon, MemFile uint64
	MemLimit              uint64 // memory.max; the VM's memory when unlimited
	MemLimitSet           bool
	// MemCacheKnown is false when the engine sends no memory breakdown
	// (Podman): then Mem includes page cache the kernel could drop.
	MemCacheKnown bool

	RxBps, TxBps, ReadBps, WriteBps         float64
	RxTotal, TxTotal, ReadTotal, WriteTotal uint64
	Pids                                    uint64
}

// MemFrac is memory used as a fraction of the limit.
func (c *Container) MemFrac() float64 {
	if c.MemLimit == 0 {
		return 0
	}
	return float64(c.Mem) / float64(c.MemLimit)
}

// AtCPULimit reports whether the container uses (nearly) all of its CPU
// quota: it is then throttled whether or not the engine says so.
func (c *Container) AtCPULimit() bool { return c.CPULimit > 0 && c.CPU >= 0.95*c.CPULimit }

// CPUFrac is CPU used as a fraction of what the container may use: its
// quota, or every CPU of the engine's machine.
func (c *Container) CPUFrac(ncpu int) float64 {
	limit := c.CPULimit
	if limit <= 0 {
		limit = float64(max(ncpu, 1))
	}
	return c.CPU / limit
}

// Running reports whether the container's processes are running.
func (c *Container) Running() bool { return c.State == "running" }

// Snapshot is everything the Sampler knows after one reading.
type Snapshot struct {
	Time       time.Time
	Interval   time.Duration // since the previous reading
	Info       docker.Info
	Version    docker.Version
	Containers []*Container // sorted by name
}

// Engine names the engine: "Docker" or "Podman".
func (s *Snapshot) Engine() string { return s.Version.Engine() }

// Find returns the container with id, or nil.
func (s *Snapshot) Find(id string) *Container {
	if s == nil {
		return nil
	}
	for _, c := range s.Containers {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// OnNetwork lists the containers on a network, sorted by name, stopped
// ones included: they return to it when they start. Before the first
// reading, when s is nil, there are none.
func (s *Snapshot) OnNetwork(name string) []*Container {
	if s == nil {
		return nil
	}
	var out []*Container
	for _, c := range s.Containers {
		if c.Inspect == nil {
			continue
		}
		if _, ok := c.Inspect.NetworkSettings.Networks[name]; ok {
			out = append(out, c)
		}
	}
	return out
}

// Totals sums the running containers' usage.
func (s *Snapshot) Totals() (cpu float64, mem uint64, running int) {
	for _, c := range s.Containers {
		if c.Running() {
			running++
		}
		cpu += c.CPU
		mem += c.Mem
	}
	return
}

// Sampler reads a Source and computes rates between readings. Sample must
// not be called concurrently with itself.
type Sampler struct {
	src     Source
	now     func() time.Time
	prev    map[string]reading
	info    docker.Info
	version docker.Version
	nInfo   int

	mu      sync.Mutex
	inspect map[string]*docker.ContainerJSON
	state   map[string]string // the State each cached inspect was taken in
}

type reading struct {
	stats  docker.Stats
	at     time.Time
	before *reading // the reading before, for when the same one comes again
}

// trim keeps a reading without the chain of readings before it: one step
// back is all a repeat needs.
func trim(r *reading) *reading {
	if r == nil || r.before == nil {
		return r
	}
	c := *r
	c.before = nil
	return &c
}

// NewSampler returns a Sampler over src. now is the clock (time.Now
// outside tests).
func NewSampler(src Source, now func() time.Time) *Sampler {
	if now == nil {
		now = time.Now
	}
	return &Sampler{src: src, now: now, prev: map[string]reading{},
		inspect: map[string]*docker.ContainerJSON{}, state: map[string]string{}}
}

// Invalidate drops the cached inspect of a container, so the next Sample
// reads it again: call it when an event says the container changed.
func (s *Sampler) Invalidate(id string) {
	s.mu.Lock()
	delete(s.inspect, id)
	s.mu.Unlock()
}

// InvalidateAll drops every cached inspect, as after a gap in the events
// that would have invalidated them one by one.
func (s *Sampler) InvalidateAll() {
	s.mu.Lock()
	clear(s.inspect)
	s.mu.Unlock()
}

// statsWorkers bounds concurrent stats requests: each one makes the daemon
// read a cgroup's files, and a host with 200 containers should not get 200
// requests at once.
const statsWorkers = 8

// Sample reads the engine once.
func (s *Sampler) Sample(ctx context.Context) (*Snapshot, error) {
	now := s.now()
	if s.nInfo%15 == 0 { // the machine rarely changes: refresh now and then
		info, err := s.src.Info(ctx)
		if err != nil {
			return nil, err
		}
		s.info = info
		s.version, _ = s.src.Version(ctx) // only names the engine: fine to lack
	}
	s.nInfo++
	list, err := s.src.Containers(ctx)
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{Time: now, Info: s.info, Version: s.version}
	cs := make([]*Container, len(list))
	for i := range list {
		cs[i] = &Container{Container: list[i]}
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, statsWorkers)
	stats := make([]*docker.Stats, len(cs))
	for i, c := range cs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			c.Inspect = s.inspected(ctx, c)
			if c.State == "running" || c.State == "paused" {
				if st, err := s.src.Stats(ctx, c.ID); err == nil {
					stats[i] = &st
				}
			}
		}()
	}
	wg.Wait()

	next := make(map[string]reading, len(cs))
	for i, c := range cs {
		if stats[i] == nil {
			continue
		}
		cur := reading{stats: *stats[i], at: now}
		prev, ok := s.prev[c.ID]
		if ok && !cur.stats.Read.IsZero() && cur.stats.Read.Equal(prev.stats.Read) {
			// The same reading again (a replay between two recorded
			// ones): keep the rates it gave, rather than zero ones.
			cur = prev
			if prev.before != nil {
				prev = *prev.before
			} else {
				ok = false
			}
		} else if ok {
			before := prev
			cur.before = &before
		}
		cur.before = trim(cur.before)
		next[c.ID] = cur
		s.compute(c, cur, prev, ok)
		if ok && snap.Interval == 0 {
			snap.Interval = cur.at.Sub(prev.at)
		}
	}
	s.prev = next

	sort.Slice(cs, func(i, j int) bool { return cs[i].Name() < cs[j].Name() })
	snap.Containers = cs
	return snap, nil
}

// inspected returns the container's inspect, reading it when it is not
// cached or the container's state changed since.
func (s *Sampler) inspected(ctx context.Context, c *Container) *docker.ContainerJSON {
	s.mu.Lock()
	j, ok := s.inspect[c.ID]
	same := s.state[c.ID] == c.State
	s.mu.Unlock()
	if ok && same {
		return j
	}
	got, _, err := s.src.Inspect(ctx, c.ID)
	if err != nil {
		return j // keep the old one, if any
	}
	s.mu.Lock()
	s.inspect[c.ID], s.state[c.ID] = &got, c.State
	s.mu.Unlock()
	return &got
}

// compute fills c's rates from two readings of its counters.
func (s *Sampler) compute(c *Container, cur, prev reading, primed bool) {
	st := cur.stats
	c.Sampled = true
	ms := st.MemoryStats
	c.Mem = memUsed(ms.Usage, ms.Stats)
	c.MemAnon = first(ms.Stats, "anon", "total_rss", "rss")
	c.MemFile = first(ms.Stats, "file", "total_cache", "cache")
	c.MemLimit = ms.Limit
	if c.Inspect != nil {
		c.CPULimit = c.Inspect.HostConfig.CPULimit()
		c.MemLimitSet = c.Inspect.HostConfig.Memory > 0
	}
	if !c.MemLimitSet && s.info.MemTotal > 0 && (c.MemLimit == 0 || c.MemLimit > s.info.MemTotal) {
		c.MemLimit = s.info.MemTotal
	}
	c.MemCacheKnown = len(ms.Stats) > 0
	c.Pids = st.PidsStats.Current
	c.ThrottledN = st.CPUStats.ThrottlingData.ThrottledPeriods
	c.ThrottleKnown = st.CPUStats.ThrottlingData.Periods > 0
	c.RxTotal, c.TxTotal = netTotals(st)
	c.ReadTotal, c.WriteTotal = blkTotals(st)
	if !primed {
		return
	}
	// The daemon timestamps each reading; its clock measures the interval
	// the counters actually cover, which our clock only approximates.
	dt := st.Read.Sub(prev.stats.Read).Seconds()
	if st.Read.IsZero() || prev.stats.Read.IsZero() || dt <= 0 {
		dt = cur.at.Sub(prev.at).Seconds()
	}
	if dt <= 0 {
		return
	}
	p := prev.stats
	// A container that restarted has a new cgroup whose counters start
	// from zero again: a counter going down means "no rate this time".
	cu, pu := st.CPUStats.CPUUsage, p.CPUStats.CPUUsage
	if cu.TotalUsage < pu.TotalUsage {
		return
	}
	c.Primed = true
	c.CPU = rate(cu.TotalUsage, pu.TotalUsage, dt) / 1e9
	c.CPUUser = rate(cu.UsageInUsermode, pu.UsageInUsermode, dt) / 1e9
	c.CPUSystem = rate(cu.UsageInKernelmode, pu.UsageInKernelmode, dt) / 1e9
	ct, pt := st.CPUStats.ThrottlingData, p.CPUStats.ThrottlingData
	if ct.Periods > pt.Periods {
		c.Throttled = float64(sub(ct.ThrottledPeriods, pt.ThrottledPeriods)) / float64(ct.Periods-pt.Periods)
	}
	c.ThrottledTime = rate(ct.ThrottledTime, pt.ThrottledTime, dt) / 1e9
	prx, ptx := netTotals(p)
	prd, pwr := blkTotals(p)
	c.RxBps, c.TxBps = rate(c.RxTotal, prx, dt), rate(c.TxTotal, ptx, dt)
	c.ReadBps, c.WriteBps = rate(c.ReadTotal, prd, dt), rate(c.WriteTotal, pwr, dt)
}

// memUsed is the cgroup's memory charge minus its inactive file cache, as
// the docker CLI computes it. The keys differ between cgroup v2
// (inactive_file) and v1 (total_inactive_file).
func memUsed(usage uint64, stats map[string]uint64) uint64 {
	return sub(usage, first(stats, "inactive_file", "total_inactive_file"))
}

func first(m map[string]uint64, keys ...string) uint64 {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return 0
}

func netTotals(s docker.Stats) (rx, tx uint64) {
	for _, n := range s.Networks {
		rx += n.RxBytes
		tx += n.TxBytes
	}
	return
}

// blkTotals sums bytes read and written across devices. cgroup v2 reports
// lower-case ops ("read"), v1 capitalised ones ("Read").
func blkTotals(s docker.Stats) (rd, wr uint64) {
	for _, e := range s.BlkioStats.IOServiceBytesRecursive {
		switch e.Op {
		case "read", "Read":
			rd += e.Value
		case "write", "Write":
			wr += e.Value
		}
	}
	return
}

func sub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

func rate(cur, prev uint64, dt float64) float64 { return float64(sub(cur, prev)) / dt }
