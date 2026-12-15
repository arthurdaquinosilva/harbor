// Package explain says in plain words what happened to a container: why it
// exited, why it was killed or restarted, and what its numbers mean when
// they need attention. It reads only what the engine reports (inspect's
// State, the restart count, the event stream) and the sampled rates.
package explain

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// Level is how much a finding matters.
type Level int

// Levels, from calm to alarming.
const (
	Info Level = iota
	Good
	Warn
	Bad
)

// Finding is one thing worth knowing about a container.
type Finding struct {
	Level  Level
	Title  string // one short line
	Detail string // a paragraph: what happened and why
}

// signals are the Linux signal numbers a container's exit code may carry.
var signals = map[int]string{
	1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 5: "SIGTRAP", 6: "SIGABRT", 7: "SIGBUS",
	8: "SIGFPE", 9: "SIGKILL", 10: "SIGUSR1", 11: "SIGSEGV", 12: "SIGUSR2", 13: "SIGPIPE",
	14: "SIGALRM", 15: "SIGTERM",
}

// Signal names the signal an exit code above 128 encodes: shells and
// container runtimes report death by signal N as 128+N.
func Signal(code int) (string, bool) {
	if code <= 128 || code > 128+64 {
		return "", false
	}
	if s, ok := signals[code-128]; ok {
		return s, true
	}
	return "signal " + strconv.Itoa(code-128), true
}

// engineDown is the exit code the engine records for a container that was
// running when the engine itself went down.
const engineDown = 255

// ExitReason is an exit code's meaning in a few words.
func ExitReason(code int) string {
	switch code {
	case 0:
		return "success"
	case 1:
		return "application error"
	case 2:
		return "misused command"
	case 125:
		return "docker could not run it"
	case 126:
		return "command not executable"
	case 127:
		return "command not found"
	case 137:
		return "SIGKILL (out of memory or docker kill)"
	case 139:
		return "segmentation fault"
	case engineDown:
		return "likely stopped with the engine"
	}
	if sig, ok := Signal(code); ok {
		return sig
	}
	return "error"
}

// CPUFile and MemFile name the cgroup file that holds a container's CPU
// quota or memory limit, under cgroup v1 or v2 ("1" or "2", as the engine
// reports it; v2 when unknown).
func CPUFile(cgroupVersion string) string {
	if cgroupVersion == "1" {
		return "cpu.cfs_quota_us"
	}
	return "cpu.max"
}

// MemFile: see CPUFile.
func MemFile(cgroupVersion string) string {
	if cgroupVersion == "1" {
		return "memory.limit_in_bytes"
	}
	return "memory.max"
}

// Exit explains an exit code. oom is inspect's State.OOMKilled. For an
// OOM kill it names the cgroup v2 limit file; ExitOn names the one on the
// engine's machine.
func Exit(code int, oom bool, memLimit int64) Finding {
	return ExitOn(code, oom, memLimit, "2")
}

// ExitOn is Exit for a machine with the given cgroup version.
func ExitOn(code int, oom bool, memLimit int64, cgroupVersion string) Finding {
	if oom {
		limit := "its memory limit"
		if memLimit > 0 {
			limit = "its memory limit of " + format.Bytes(uint64(memLimit))
		}
		return Finding{Bad, "Killed by the kernel: out of memory (exit 137)",
			"The container used all of " + limit + " (the cgroup's " + MemFile(cgroupVersion) + "). When a cgroup is full and the kernel " +
				"cannot reclaim enough page cache, its OOM killer picks the process using the most memory and sends it " +
				"SIGKILL, which cannot be caught: 128 + 9 = exit code 137. Raise the limit (--memory) or find what grows."}
	}
	switch code {
	case 0:
		return Finding{Good, "Exited normally (exit 0)", "The main process finished and reported success. A container lives exactly as long as its main process (PID 1 inside it)."}
	case 1:
		return Finding{Bad, "The application failed (exit 1)", "Exit code 1 is a program's generic \"something went wrong\". The reason is usually in the last lines of its logs (press l)."}
	case 2:
		return Finding{Bad, "Misused command (exit 2)", "Exit code 2 usually means a shell builtin or program was called with bad arguments. Check the command and its logs."}
	case 125:
		return Finding{Bad, "Docker could not run it (exit 125)", "Exit code 125 comes from the runtime, not the application: the container could not be created or started, e.g. a bad flag or option."}
	case 126:
		return Finding{Bad, "Command not executable (exit 126)", "The command exists but could not be run: missing execute permission, or a script for another architecture or interpreter."}
	case 127:
		return Finding{Bad, "Command not found (exit 127)", "The image has no such executable in its PATH. Check the CMD/ENTRYPOINT and that the binary is in the image."}
	case engineDown:
		return Finding{Warn, "Most likely stopped with the engine (exit 255)", "When the engine comes back after its machine went down or it was killed, it did not see how the containers that were running ended, and records 255. " +
			"Those without a restart policy (--restart unless-stopped) then stay stopped. A program can also return 255 itself (ssh does): its logs tell."}
	}
	if sig, ok := Signal(code); ok {
		switch code - 128 {
		case 9:
			return Finding{Bad, "Killed with SIGKILL (exit 137), not out of memory",
				"Something sent SIGKILL, which cannot be caught: `docker kill`, or `docker stop` after the process ignored SIGTERM for its grace period (10 s by default). " +
					"OOMKilled is false, so this cgroup's limit was not the cause; the VM itself running out of memory can still kill processes this way."}
		case 15:
			return Finding{Info, "Stopped with SIGTERM (exit 143)", "SIGTERM is the polite request to stop that `docker stop` sends first. The process exited on receiving it, as it should."}
		case 2:
			return Finding{Info, "Interrupted with SIGINT (exit 130)", "SIGINT is what Ctrl+C sends. Some images also choose it as their STOPSIGNAL."}
		case 11:
			return Finding{Bad, "Crashed: segmentation fault (exit 139)", "SIGSEGV: the process touched memory it does not own. That is a bug in the program or a native library, often an image built for different libraries."}
		case 6:
			return Finding{Bad, "Aborted (exit 134)", "SIGABRT: the program stopped itself, usually a failed assertion or an unrecoverable error in a runtime such as the JVM or glibc."}
		}
		return Finding{Bad, fmt.Sprintf("Killed by %s (exit %d)", sig, code), fmt.Sprintf("Exit codes above 128 mean death by a signal: %d − 128 = %d, %s.", code, code-128, sig)}
	}
	return Finding{Bad, fmt.Sprintf("Exited with code %d", code), "A non-zero exit code is the application reporting failure; its meaning is the application's own. Its logs usually say why (press l)."}
}

// Container lists what is worth knowing about c, most important first.
// events are the container's recent events, oldest first; s is the reading
// c comes from, for the engine and its machine.
func Container(c *engine.Container, events []docker.Event, s *engine.Snapshot) []Finding {
	info, now, eng := s.Info, s.Time, s.Engine()
	var fs []Finding
	j := c.Inspect
	if j == nil {
		return []Finding{{Info, "Not inspected yet", "harbor reads each container's configuration once and again when it changes."}}
	}
	st := j.State
	policy := j.HostConfig.RestartPolicy.Name
	switch {
	case st.Restarting:
		ex := ExitOn(st.ExitCode, st.OOMKilled, j.HostConfig.Memory, info.CgroupVersion)
		fs = append(fs, Finding{Bad, "Restarting: " + lowerFirst(ex.Title), ex.Detail})
	case st.Dead:
		fs = append(fs, Finding{Bad, "Dead", "The daemon failed to remove or stop this container cleanly, often because a mount was busy. It can only be removed."})
	case st.Paused:
		fs = append(fs, Finding{Info, "Paused", "Its processes are frozen by the cgroup freezer: they use no CPU but keep their memory, and resume exactly where they were (docker unpause)."})
	case st.Status == "created":
		fs = append(fs, Finding{Info, "Created, never started", "The container's filesystem and configuration exist, but its process has not been started (docker start)."})
	case !st.Running:
		fs = append(fs, ExitOn(st.ExitCode, st.OOMKilled, j.HostConfig.Memory, info.CgroupVersion))
		if st.Error != "" {
			fs = append(fs, Finding{Bad, "The runtime reported an error", st.Error})
		}
	case st.OOMKilled && j.RestartCount > 0:
		fs = append(fs, Finding{Bad, "Its last run was killed: out of memory", ExitOn(137, true, j.HostConfig.Memory, info.CgroupVersion).Detail})
	}

	if j.RestartCount > 0 {
		fs = append(fs, Finding{Warn, fmt.Sprintf("Restarted %d %s by its restart policy (%s)", j.RestartCount, plural(j.RestartCount, "time", "times"), policyName(policy)),
			RestartDetail(eng)})
	}
	if h := st.Health; h != nil && h.Status == "unhealthy" {
		d := fmt.Sprintf("Its HEALTHCHECK command has failed %d times in a row.", h.FailingStreak)
		if n := len(h.Log); n > 0 {
			if out := strings.TrimSpace(h.Log[n-1].Output); out != "" {
				d += " Last output: " + format.Truncate(out, 200)
			}
		}
		fs = append(fs, Finding{Bad, "Unhealthy", d + " Docker only reports health; orchestrators such as Swarm act on it."})
	}

	if st.Running && c.Primed {
		if !c.ThrottleKnown && c.AtCPULimit() {
			fs = append(fs, Finding{Warn, "At its CPU limit",
				fmt.Sprintf("It uses all of its %s-CPU quota, so the kernel makes it wait for the next 100 ms period whenever the quota runs out: it is throttled. "+
					"%s does not report how often (its stats leave the throttling counters at zero), but a container pinned at its limit is slower than it could be. Raise --cpus if the work is meant to be busy.",
					trimFloat(c.CPULimit), eng)})
		}
		if c.Throttled >= 0.2 && c.CPULimit > 0 {
			fs = append(fs, Finding{Warn, fmt.Sprintf("CPU-throttled in %.0f%% of periods", c.Throttled*100),
				fmt.Sprintf("Its limit of %s %s is a quota: %s of CPU time per 100 ms period. When the quota is used up, every thread waits for the next period, "+
					"which shows up as latency rather than as high CPU. Raise --cpus if the work is meant to be busy.",
					trimFloat(c.CPULimit), plural2(c.CPULimit, "CPU", "CPUs"), (time.Duration(c.CPULimit*100) * time.Millisecond).String())})
		}
		if c.MemLimitSet && c.MemFrac() >= 0.9 {
			fs = append(fs, Finding{Warn, fmt.Sprintf("Memory at %.0f%% of its limit", c.MemFrac()*100),
				"The kernel will first reclaim page cache, then kill the largest process (OOM) if the cgroup still needs more than " + MemFile(info.CgroupVersion) + " allows."})
		}
	}
	if st.Running && !st.Restarting && j.HostConfig.Memory == 0 && info.MemTotal > 0 {
		fs = append(fs, Finding{Info, "No memory limit", fmt.Sprintf("It may use all %s of the engine's machine (%s), sharing it with every other container.", format.Bytes(info.MemTotal), machineName(info))})
	}

	if n := count(events, "oom"); n > 0 && !st.OOMKilled {
		fs = append(fs, Finding{Warn, fmt.Sprintf("%d out-of-memory %s recently", n, plural(n, "event", "events")),
			"The kernel's OOM killer acted inside this cgroup, but the main process survived: it killed a child process instead."})
	}
	if len(fs) == 0 && st.Running {
		fs = append(fs, Finding{Good, "Running normally", "Up " + format.Uptime(now.Sub(st.StartedAt)) + ", no restarts, within its limits."})
	}
	return fs
}

// RestartDetail explains how eng restarts a container whose policy says so.
func RestartDetail(eng string) string {
	if eng == "Podman" {
		return "Each time the main process exits, Podman starts it again in the same container, immediately: unlike Docker it does not wait between attempts, " +
			"so a container that fails at once restarts several times a second. A count that keeps rising is a crash loop: the reason is in the exit code above and the logs."
	}
	return "Each time the main process exits, the daemon starts it again in the same container. It waits 100 ms before the first restart and doubles the delay each time, up to a minute; " +
		"the delay resets once the container stays up for 10 s. A count that keeps rising is a crash loop: the reason is in the exit code above and the logs."
}

// Event describes one event in a short line, and how much it matters.
func Event(e docker.Event) (string, Level) {
	a := e.Actor.Attributes
	switch e.Type {
	case "container":
		action, _, _ := strings.Cut(e.Action, ":")
		switch action {
		case "die":
			code, _ := strconv.Atoi(a["exitCode"])
			return fmt.Sprintf("exited %d: %s", code, ExitReason(code)), Exit(code, false, 0).Level
		case "oom":
			return "out of memory: the kernel killed a process", Bad
		case "kill":
			sig := a["signal"]
			if n, err := strconv.Atoi(sig); err == nil {
				if s, ok := signals[n]; ok {
					sig = s
				}
			}
			return "sent " + sig, Warn
		case "start":
			return "started", Good
		case "init":
			return "prepared to start", Info
		case "restart":
			return "restarted", Warn
		case "stop":
			return "stopped", Info
		case "create":
			return "created from " + a["image"], Info
		case "destroy":
			return "removed", Info
		case "update":
			return "limits changed", Info
		case "pause", "unpause":
			return action + "d", Info
		case "health_status":
			st := strings.TrimSpace(strings.TrimPrefix(e.Action, "health_status:"))
			if st == "unhealthy" {
				return "healthcheck: unhealthy", Bad
			}
			return "healthcheck: " + st, Good
		case "exec_create", "exec_start", "exec_die":
			return strings.ReplaceAll(action, "_", " "), Info
		}
	case "image":
		return e.Action + " " + a["name"], Info
	case "volume":
		return e.Action, Info
	case "network":
		return e.Action + " " + a["name"], Info
	}
	return e.Action, Info
}

// EventIn describes e knowing the events around it, all oldest first: a
// container dying with 137 just after an oom event was killed for memory,
// not by docker kill.
func EventIn(e docker.Event, all []docker.Event) (string, Level) {
	if e.Type == "container" && e.Action == "die" && e.Actor.Attributes["exitCode"] == "137" {
		for i := len(all) - 1; i >= 0; i-- {
			o := all[i]
			if o.TimeNano > e.TimeNano {
				continue
			}
			if e.TimeNano-o.TimeNano > int64(2*time.Second) {
				break
			}
			if o.Actor.ID == e.Actor.ID && o.Action == "oom" {
				return "exited 137: OOM-killed (out of memory)", Bad
			}
		}
	}
	return Event(e)
}

// Subject names what an event is about.
func Subject(e docker.Event) string {
	if n := e.Actor.Attributes["name"]; n != "" {
		return n
	}
	return docker.ShortID(e.Actor.ID)
}

func count(es []docker.Event, action string) int {
	n := 0
	for _, e := range es {
		if e.Action == action {
			n++
		}
	}
	return n
}

func policyName(p string) string {
	if p == "" {
		return "no"
	}
	return p
}

func machineName(i docker.Info) string {
	if i.Name != "" && i.OperatingSystem != "" {
		return i.Name + ", " + i.OperatingSystem
	}
	return i.Name + i.OperatingSystem
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func plural2(v float64, one, many string) string {
	if v == 1 {
		return one
	}
	return many
}

func trimFloat(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
