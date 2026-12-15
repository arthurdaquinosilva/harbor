package explain

import (
	"fmt"
	"math/bits"
	"sort"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// Topic is what a sign is about, for the UI to open the Learn page on it.
type Topic string

// The topics signs point to.
const (
	TopicCrashLoop Topic = "crash loop"
	TopicExit      Topic = "exit"
	TopicMemory    Topic = "memory"
	TopicCPU       Topic = "cpu"
	TopicHealth    Topic = "health"
	TopicVM        Topic = "vm"
)

// Sign is one sentence about what is happening across all containers.
type Sign struct {
	Key   string // the same condition has the same key in every reading
	Level Level
	Text  string
	ID    string // the container it is about, if one
	Topic Topic
	// steady signs rest on state, not on a rate, so one reading is enough.
	steady bool
}

// recentExit is how long a failed run stays news.
const recentExit = 30 * time.Minute

// Signs reads one snapshot: what needs attention, the worst first.
func Signs(s *engine.Snapshot) []Sign {
	var out []Sign
	for _, c := range s.Containers {
		j := c.Inspect
		if j == nil {
			continue
		}
		st, n := j.State, c.Name()
		limit := ""
		if j.HostConfig.Memory > 0 {
			limit = " of its " + format.Bytes(uint64(j.HostConfig.Memory)) + " limit"
		}
		add := func(l Level, kind string, t Topic, steady bool, text string) {
			out = append(out, Sign{Key: kind + " " + c.ID, Level: l, Text: text, ID: c.ID, Topic: t, steady: steady})
		}
		recentStart := s.Time.Sub(st.StartedAt) < 2*time.Minute
		switch {
		case st.Dead:
			add(Bad, "dead", TopicExit, true, n+" is dead: the engine failed to stop or remove it cleanly. It can only be removed.")
		case (st.Restarting || st.Running && recentStart) && j.RestartCount >= 2:
			why := fmt.Sprintf("exit code %d, %s", st.ExitCode, ExitReason(st.ExitCode))
			topic := TopicCrashLoop
			if st.OOMKilled {
				why, topic = "the kernel kills it for using all"+limit, TopicMemory
				if limit == "" {
					why = "the kernel kills it for lack of memory"
				}
			}
			add(Bad, "loop", topic, true, fmt.Sprintf("%s keeps crashing: %d restarts so far (%s).", n, j.RestartCount, why))
			continue
		case !st.Running && !st.Restarting && failedExit(st.ExitCode, st.OOMKilled) && s.Time.Sub(st.FinishedAt) < recentExit:
			what := fmt.Sprintf("failed with exit code %d (%s)", st.ExitCode, ExitReason(st.ExitCode))
			topic := TopicExit
			if st.ExitCode == engineDown {
				what = "has been down since the engine itself went down (exit code 255, most likely)"
			}
			if st.OOMKilled {
				what, topic = "was killed for using all"+limit, TopicMemory
				if limit == "" {
					what = "was killed for lack of memory"
				}
			}
			add(Warn, "failed", topic, true, fmt.Sprintf("%s %s %s.", n, what, format.Ago(st.FinishedAt, s.Time)))
		}
		if h := st.Health; h != nil && h.Status == "unhealthy" && st.Running {
			add(Bad, "unhealthy", TopicHealth, true, fmt.Sprintf("%s is unhealthy: its check failed %d times in a row. Docker reports it and does nothing more.", n, h.FailingStreak))
		}
		if !st.Running || !c.Sampled {
			continue
		}
		if f := c.MemFrac(); c.MemLimitSet && f >= 0.9 {
			l := Warn
			if f >= 0.97 {
				l = Bad
			}
			add(l, "memory", TopicMemory, false, fmt.Sprintf("%s uses %.0f%%%s: the kernel kills it if it needs more.", n, f*100, limit))
		}
		if c.Primed && c.CPULimit > 0 {
			switch {
			case c.Throttled >= 0.25:
				add(Warn, "throttled", TopicCPU, false, fmt.Sprintf("%s is held back by its CPU limit: throttled in %.0f%% of periods, so it is slower than it could be.", n, c.Throttled*100))
			case !c.ThrottleKnown && c.AtCPULimit():
				add(Warn, "throttled", TopicCPU, false, n+" is held back by its CPU limit: it uses all of it.")
			}
		}
	}
	out = append(out, machineSigns(s)...)
	sortSigns(out)
	return out
}

// failedExit leaves out the codes of a container stopped on purpose:
// SIGTERM, SIGINT, and SIGKILL when the OOM killer did not send it.
func failedExit(code int, oom bool) bool {
	return oom || (code != 0 && code != 143 && code != 130 && code != 137)
}

// machineSigns are about the engine's machine as a whole.
func machineSigns(s *engine.Snapshot) []Sign {
	var out []Sign
	cpu, mem, _ := s.Totals()
	var topCPU, topMem *engine.Container
	for _, c := range s.Containers {
		if topCPU == nil || c.CPU > topCPU.CPU {
			topCPU = c
		}
		if topMem == nil || c.Mem > topMem.Mem {
			topMem = c
		}
	}
	if n := s.Info.NCPU; n > 0 && cpu >= 0.85*float64(n) {
		out = append(out, Sign{Key: "vm cpu", Level: Warn, Topic: TopicVM, ID: topCPU.ID,
			Text: fmt.Sprintf("Containers use %.0f%% of %s's %d CPUs; %s uses the most, %s.", cpu/float64(n)*100, machineName(s.Info), n, topCPU.Name(), trimFloat(round1(topCPU.CPU)))})
	}
	if t := s.Info.MemTotal; t > 0 && float64(mem) >= 0.85*float64(t) {
		out = append(out, Sign{Key: "vm memory", Level: Bad, Topic: TopicVM, ID: topMem.ID,
			Text: fmt.Sprintf("Containers use %s of %s's %s of memory; %s uses the most, %s. If it runs out, the kernel kills a process in any of them.",
				format.Bytes(mem), machineName(s.Info), format.Bytes(t), topMem.Name(), format.Bytes(topMem.Mem))})
	}
	return out
}

func round1(v float64) float64 { return float64(int(v*10+0.5)) / 10 }

// Calm is the sentence for when nothing needs attention.
func Calm(s *engine.Snapshot) Sign {
	cpu, mem, running := s.Totals()
	if running == 0 {
		return Sign{Key: "calm", Level: Good, Text: "Nothing is running."}
	}
	return Sign{Key: "calm", Level: Good, Text: fmt.Sprintf("All calm: %d running, using %s of %s's %d CPUs and %s of its %s of memory.",
		running, trimFloat(round1(cpu)), machineName(s.Info), s.Info.NCPU, format.Bytes(mem), format.Bytes(s.Info.MemTotal))}
}

func sortSigns(ss []Sign) {
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].Level > ss[j].Level })
}

// Watch smooths Signs over readings: one that rests on a rate must show in
// two of the last three before it is told, so a spike does not flash a
// warning, and it stays through a single dip.
type Watch struct {
	seen map[string]uint8 // the last three readings, newest in bit 0
	last map[string]Sign
}

// Update takes a reading and returns what to say, the worst first; never
// nothing.
func (w *Watch) Update(s *engine.Snapshot) []Sign {
	if w.seen == nil {
		w.seen, w.last = map[string]uint8{}, map[string]Sign{}
	}
	now := Signs(s)
	active := map[string]bool{}
	var out []Sign
	for _, g := range now {
		active[g.Key] = true
		w.seen[g.Key] = w.seen[g.Key]<<1&0b111 | 1
		if g.steady || ones(w.seen[g.Key]) >= 2 {
			out = append(out, g)
		}
		w.last[g.Key] = g
	}
	var held []string
	for k := range w.last {
		if active[k] {
			continue
		}
		w.seen[k] = w.seen[k] << 1 & 0b111
		switch {
		case w.last[k].steady || w.seen[k] == 0 || s.Find(w.last[k].ID) == nil:
			delete(w.seen, k)
			delete(w.last, k)
		case ones(w.seen[k]) >= 2:
			held = append(held, k)
		}
	}
	sort.Strings(held)
	for _, k := range held {
		out = append(out, w.last[k])
	}
	sortSigns(out)
	if len(out) == 0 {
		return []Sign{Calm(s)}
	}
	return out
}

func ones(b uint8) int { return bits.OnesCount8(b) }
