package explain

import (
	"strings"
	"testing"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

var fleetNow = time.Unix(1_797_000_000, 0)

func up(name string, change func(*engine.Container)) *engine.Container {
	c := &engine.Container{Container: docker.Container{ID: name, Names: []string{"/" + name}, State: "running"},
		Inspect: &docker.ContainerJSON{}, Sampled: true, Primed: true, ThrottleKnown: true, CPU: 0.1, Mem: 100 << 20, MemLimit: 8 << 30}
	c.Inspect.State = docker.State{Running: true, StartedAt: fleetNow.Add(-time.Hour)}
	if change != nil {
		change(c)
	}
	return c
}

func fleet(cs ...*engine.Container) *engine.Snapshot {
	return &engine.Snapshot{Time: fleetNow, Containers: cs, Info: docker.Info{Name: "vm", NCPU: 4, MemTotal: 8 << 30}}
}

func TestSigns(t *testing.T) {
	stopped := func(code int, ago time.Duration) func(*engine.Container) {
		return func(c *engine.Container) {
			c.Sampled, c.State = false, "exited"
			c.Inspect.State = docker.State{ExitCode: code, FinishedAt: fleetNow.Add(-ago)}
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*engine.Container)
		want   string // "" for no sign
		level  Level
	}{
		{"well", nil, "", 0},
		{"looping", func(c *engine.Container) {
			c.Inspect.State = docker.State{Restarting: true, Running: true, OOMKilled: true, ExitCode: 137}
			c.Inspect.RestartCount, c.Inspect.HostConfig.Memory = 14, 64<<20
		}, "looping keeps crashing: 14 restarts so far (the kernel kills it for using all of its 64.0 MiB limit).", Bad},
		{"recovered", func(c *engine.Container) { c.Inspect.RestartCount = 14 }, "", 0},
		{"failed", stopped(1, time.Minute), "failed failed with exit code 1", Warn},
		{"left", stopped(255, time.Minute), "left has been down since the engine itself went down (exit code 255, most likely) 1m ago.", Warn},
		{"old", stopped(1, 2*time.Hour), "", 0},
		{"stopped", stopped(143, time.Minute), "", 0},
		{"killed", stopped(137, time.Minute), "", 0},
		{"sick", func(c *engine.Container) {
			c.Inspect.State.Health = &docker.Health{Status: "unhealthy", FailingStreak: 5}
		}, "its check failed 5 times", Bad},
		{"full", func(c *engine.Container) {
			c.MemLimitSet, c.MemLimit, c.Mem, c.Inspect.HostConfig.Memory = true, 100<<20, 92<<20, 100<<20
		}, "full uses 92% of its 100 MiB limit", Warn},
		{"slow", func(c *engine.Container) { c.CPULimit, c.Throttled = 0.5, 0.9 }, "throttled in 90% of periods", Warn},
		{"podman", func(c *engine.Container) { c.CPULimit, c.CPU, c.ThrottleKnown = 0.5, 0.5, false }, "it uses all of it", Warn},
		{"hot", func(c *engine.Container) { c.CPU = 3.8 }, "95% of vm's 4 CPUs; hot uses the most, 3.8", Warn},
		{"big", func(c *engine.Container) { c.Mem = 7 << 30 }, "big uses the most", Bad},
	} {
		got := Signs(fleet(up(tc.name, tc.change)))
		if tc.want == "" {
			if len(got) != 0 {
				t.Errorf("%s: %+v", tc.name, got)
			}
			continue
		}
		if len(got) != 1 || !strings.Contains(got[0].Text, tc.want) || got[0].Level != tc.level || got[0].Topic == "" {
			t.Errorf("%s: got %+v, want %q", tc.name, got, tc.want)
		}
	}
}

func TestWatch(t *testing.T) {
	slow := fleet(up("a", func(c *engine.Container) { c.CPULimit, c.Throttled = 0.5, 0.9 }))
	calm := fleet(up("a", nil))
	said := func(g []Sign) bool { return g[0].Key != "calm" }
	var w Watch
	for i, step := range []struct {
		s    *engine.Snapshot
		want bool
	}{
		{slow, false}, {calm, false}, {calm, false}, // a spike says nothing
		{slow, false}, {slow, true}, {calm, true}, {slow, true}, // a dip does not hide it
		{calm, false}, {calm, false}, {calm, false},
	} {
		if got := w.Update(step.s); said(got) != step.want {
			t.Errorf("step %d: %+v", i, got)
		}
	}
	if len(w.last) != 0 || len(w.seen) != 0 {
		t.Errorf("remembers %v %v", w.last, w.seen)
	}

	// State needs no second opinion, and goes as soon as it ends.
	sick := fleet(up("b", func(c *engine.Container) { c.Inspect.State.Health = &docker.Health{Status: "unhealthy"} }))
	if !said(w.Update(sick)) || said(w.Update(fleet(up("b", nil)))) {
		t.Error("unhealthy")
	}
	if got := w.Update(fleet()); got[0].Text != "Nothing is running." {
		t.Errorf("%+v", got)
	}
}
