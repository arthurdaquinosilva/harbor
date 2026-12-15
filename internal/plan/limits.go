package plan

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// minMemory is the least memory engines let a container have.
const minMemory = 6 << 20

// LimitsText writes a container's limits as ParseLimits reads them.
func LimitsText(c *engine.Container) string {
	if c.Inspect == nil {
		return ""
	}
	h := c.Inspect.HostConfig
	var out []string
	if l := h.CPULimit(); l > 0 {
		out = append(out, cores(l))
	}
	if h.Memory > 0 {
		out = append(out, memText(h.Memory))
	}
	return strings.Join(out, ", ")
}

// memText is bytes as --memory takes them: "512m", "2g".
func memText(n int64) string {
	for _, u := range []struct {
		size int64
		name string
	}{{1 << 30, "g"}, {1 << 20, "m"}, {1 << 10, "k"}} {
		if n >= u.size && n%u.size == 0 {
			return strconv.FormatInt(n/u.size, 10) + u.name
		}
	}
	return strconv.FormatInt(n, 10) + "b"
}

func cores(n float64) string {
	s := strconv.FormatFloat(n, 'f', -1, 64)
	if n == 1 {
		return s + " cpu"
	}
	return s + " cpus"
}

// ParseLimits reads limits as people write them: "1.5 cpus, 512m",
// "cpus=2 memory=1g", "512mb". A number with a unit is memory, one without
// is CPUs. What is not mentioned is 0.
func ParseLimits(s string) (cpus float64, memory int64, err error) {
	s = strings.ToLower(strings.NewReplacer(",", " ", "=", " ", ":", " ", "--", " ").Replace(s))
	about := ""
	for _, w := range strings.Fields(s) {
		switch w {
		case "cpu", "cpus":
			about = "cpu"
			continue
		case "mem", "memory":
			about = "memory"
			continue
		}
		num := strings.TrimRight(w, "abcdefghijklmnopqrstuvwxyz")
		unit := w[len(num):]
		n, perr := strconv.ParseFloat(num, 64)
		if perr != nil || n <= 0 || math.IsInf(n, 0) || math.IsNaN(n) {
			return 0, 0, fmt.Errorf("%q is not a limit: write it like 1.5 cpus, 512m", w)
		}
		var size float64
		switch strings.TrimSuffix(strings.TrimSuffix(unit, "b"), "i") {
		case "":
			switch {
			case unit == "b":
				size = 1
			case about == "memory":
				return 0, 0, fmt.Errorf("%s of what? Write memory with its unit, like 512m or 2g", w)
			}
		case "cpu", "cpus":
		case "k":
			size = 1 << 10
		case "m":
			size = 1 << 20
		case "g":
			size = 1 << 30
		case "t":
			size = 1 << 40
		default:
			return 0, 0, fmt.Errorf("%q is not a unit of memory: write it like 512m or 2g", unit)
		}
		about = ""
		switch {
		case size > 0 && n*size > 1<<60:
			return 0, 0, fmt.Errorf("%s is more memory than any machine has", w)
		case size > 0:
			memory = int64(n * size)
		default:
			cpus = n
		}
	}
	if cpus == 0 && memory == 0 {
		return 0, 0, errors.New("write the limits like 1.5 cpus, 512m")
	}
	return cpus, memory, nil
}

// UpdateLimits plans docker update: new CPU and memory limits for c. 0
// leaves one as it is.
func UpdateLimits(s State, c *engine.Container, cpus float64, memory int64) Plan {
	p := Plan{Title: "Change the limits of " + c.Name(), Done: "changed the limits of " + c.Name(), Measured: true}
	block := func(why, title, detail string) Plan {
		p.Ops, p.Blocked = nil, why
		p.say(explain.Bad, title, detail)
		return p
	}
	if c.Inspect == nil {
		return block("not inspected yet", "Not yet", "harbor has not read the container's configuration yet.")
	}
	h, info := c.Inspect.HostConfig, s.Snap.Info
	var lim docker.Limits
	cmd := "docker update"

	if had := h.CPULimit(); cpus > 0 && math.Abs(cpus-had) > 1e-9 {
		if cpus < 0.01 || info.NCPU > 0 && cpus > float64(info.NCPU) {
			return block("not a possible CPU limit", fmt.Sprintf("It cannot have %s", cores(cpus)),
				fmt.Sprintf("The engine's machine has %d CPUs. A limit is from 0.01 up to all of them.", info.NCPU))
		}
		period := h.CPUPeriod
		if period == 0 {
			period = 100_000
		}
		switch quota := int64(math.Round(cpus * float64(period))); {
		case s.Snap.Engine() == "Podman": // it answers OK to NanoCPUs, and ignores it
			lim.CPUQuota, lim.CPUPeriod = quota, period
			cmd += " --cpus " + strconv.FormatFloat(cpus, 'f', -1, 64)
		case h.CPUQuota > 0 && h.NanoCPUs == 0: // made with --cpu-quota: the engine refuses --cpus
			lim.CPUQuota, lim.CPUPeriod = quota, period
			cmd += fmt.Sprintf(" --cpu-period %d --cpu-quota %d", lim.CPUPeriod, lim.CPUQuota)
		default:
			period = 100_000
			lim.NanoCPUs = int64(math.Round(cpus * 1e9))
			cmd += " --cpus " + strconv.FormatFloat(cpus, 'f', -1, 64)
		}
		from := "none"
		if had > 0 {
			from = cores(had)
		}
		every := time.Duration(period) * time.Microsecond
		detail := fmt.Sprintf("The kernel gives it %s of CPU time in every %s, over all its threads, and makes it wait for the next %s when that is used up.",
			time.Duration(float64(every)*cpus).Round(time.Microsecond), every, every)
		level := explain.Good
		if Alive(c) && c.Primed && c.CPU >= 0.95*cpus {
			level = explain.Warn
			detail += fmt.Sprintf(" It uses %.2f CPUs now, so it will be throttled: the same work takes longer.", c.CPU)
		}
		p.say(level, "CPU: from "+from+" to "+cores(cpus), detail)
	}

	if memory > 0 && memory != h.Memory {
		size := format.Bytes(uint64(memory))
		switch {
		case memory < minMemory:
			return block("too little memory", "It cannot have "+size, "Engines give a container at least 6 MiB.")
		case Alive(c) && c.Mem >= uint64(memory):
			return block("it uses more than that now", fmt.Sprintf("It uses %s now: a limit of %s would kill it", format.Bytes(c.Mem), size),
				"The engine would accept the limit, and the kernel, finding the container above it, would kill its process at once (OOM, exit code 137). Stop it first to give it less.")
		}
		lim.Memory, lim.MemorySwap = memory, swapFor(h, memory)
		cmd += " --memory " + memText(memory) + " --memory-swap "
		if lim.MemorySwap < 0 {
			cmd += "-1"
		} else {
			cmd += memText(lim.MemorySwap)
		}
		from := "none"
		if h.Memory > 0 {
			from = format.Bytes(uint64(h.Memory))
		}
		level, detail := explain.Good, "If it needs more than this, and the kernel cannot reclaim enough page cache, the kernel kills its largest process (OOM)."
		if Alive(c) && c.Mem > 0 {
			frac := float64(c.Mem) / float64(memory)
			detail = fmt.Sprintf("It uses %s now, %.0f%% of that. ", format.Bytes(c.Mem), frac*100) + detail
			if frac >= 0.8 {
				level = explain.Warn
			}
		}
		if info.MemTotal > 0 && uint64(memory) > info.MemTotal {
			level = explain.Warn
			detail += fmt.Sprintf(" The engine's machine only has %s, so this limits nothing: the machine runs out first.", format.Bytes(info.MemTotal))
		}
		p.say(level, "Memory: from "+from+" to "+size, detail)
		switch swap := lim.MemorySwap; {
		case swap < 0:
		case swap == memory:
			p.say(explain.Info, "No swap, as before", "Memory and swap together have the same limit as memory alone.")
		default:
			p.say(explain.Info, "Swap: up to "+format.Bytes(uint64(swap-memory))+" more", "Engines limit memory and swap together, and refuse to move one past the other, so harbor moves both. It only matters on a machine that has swap.")
		}
	}

	if lim == (docker.Limits{}) {
		return block("these are its limits already", "Nothing would change", "Its limits are "+LimitsText(c)+" already.")
	}
	p.Command = cmd + " " + c.Name()
	p.Ops = []engine.Op{{Verb: engine.Update, Kind: engine.KindContainer, ID: c.ID, Name: c.Name(), Limits: lim}}

	if Alive(c) {
		p.say(explain.Good, "It keeps running", "The engine writes the new limits to its cgroup ("+limitFiles(lim, info.CgroupVersion)+"); nothing restarts. Programs that size themselves from the limit when they start, "+
			"such as a JVM's heap, only notice after a restart (r).")
	} else {
		detail := "It is not running: the engine keeps the limits for when it starts."
		if s.Snap.Engine() == "Podman" {
			detail += " Until then Podman goes on showing the old ones, here too."
		}
		p.say(explain.Info, "From its next start", detail)
	}
	if pr := engine.ProjectOf(c); pr != "" {
		p.say(explain.Warn, "Compose does not know", "The limits last as long as this container. When docker compose makes it again, it gets those of "+pr+"'s compose file (deploy.resources.limits, or cpus and mem_limit): change them there too.")
	} else {
		p.say(explain.Info, "They last as long as this container", "A container made anew with docker run gets the limits of that command.")
	}
	if h.CPULimit() > 0 || h.Memory > 0 || lim.Memory > 0 {
		p.say(explain.Info, "A limit can be changed, not taken away", "The API has no way to remove one: for that, make the container again without it.")
	}
	return p
}

func limitFiles(l docker.Limits, cgroup string) string {
	var fs []string
	if l.NanoCPUs > 0 || l.CPUQuota > 0 {
		fs = append(fs, explain.CPUFile(cgroup))
	}
	if l.Memory > 0 {
		fs = append(fs, explain.MemFile(cgroup))
	}
	return strings.Join(fs, " and ")
}

// swapFor is the limit on memory and swap together that goes with a new
// memory limit: as much swap as before in proportion, which for Docker's
// default is as much again as memory.
func swapFor(h docker.HostConfig, memory int64) int64 {
	switch {
	case h.MemorySwap < 0:
		return -1
	case h.Memory <= 0 || h.MemorySwap <= 0 || h.MemorySwap == 2*h.Memory:
		return 2 * memory
	case h.MemorySwap <= h.Memory:
		return memory
	}
	return memory + (h.MemorySwap - h.Memory)
}
