package explain

import (
	"strings"
	"testing"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

func TestExitCodes(t *testing.T) {
	for code, want := range map[int]string{
		0: "normally", 1: "failed", 127: "not found", 137: "SIGKILL", 143: "SIGTERM", 139: "segmentation", 130: "SIGINT", 42: "code 42", 135: "SIGBUS",
	} {
		if f := Exit(code, false, 0); !strings.Contains(f.Title, want) {
			t.Errorf("exit %d: %q lacks %q", code, f.Title, want)
		}
	}
	if f := Exit(137, true, 64<<20); !strings.Contains(f.Title, "out of memory") || !strings.Contains(f.Detail, "64.0 MiB") {
		t.Errorf("oom: %+v", f)
	}
}

func TestContainerFindings(t *testing.T) {
	j := &docker.ContainerJSON{RestartCount: 6}
	j.State = docker.State{Status: "restarting", Running: true, Restarting: true, OOMKilled: true, ExitCode: 137}
	j.HostConfig.Memory = 64 << 20
	j.HostConfig.RestartPolicy.Name = "on-failure"
	fs := Container(&engine.Container{Inspect: j}, nil, docker.Info{}, time.Now())
	if len(fs) < 2 || fs[0].Level != Bad || !strings.Contains(fs[0].Title, "Restarting: killed by the kernel") ||
		!strings.Contains(fs[1].Title, "Restarted 6 times") {
		t.Errorf("findings: %+v", fs)
	}

	run := &docker.ContainerJSON{}
	run.State = docker.State{Status: "running", Running: true, StartedAt: time.Now().Add(-time.Hour)}
	run.HostConfig.NanoCPUs = 5e8
	c := &engine.Container{Inspect: run, Primed: true, CPULimit: 0.5, Throttled: 0.9}
	fs = Container(c, nil, docker.Info{MemTotal: 8 << 30, Name: "colima"}, time.Now())
	if fs[0].Level != Warn || !strings.Contains(fs[0].Detail, "50ms of CPU time") || !strings.Contains(fs[1].Title, "No memory limit") {
		t.Errorf("throttled: %+v", fs)
	}
}

func TestEvent(t *testing.T) {
	e := docker.Event{Type: "container", Action: "die"}
	e.Actor.Attributes = map[string]string{"exitCode": "137", "name": "hog"}
	if s, l := Event(e); l != Bad || s != "exited 137: SIGKILL (out of memory or docker kill)" || Subject(e) != "hog" {
		t.Errorf("die 137: %q %v", s, l)
	}
	e = docker.Event{Type: "container", Action: "kill"}
	e.Actor.Attributes = map[string]string{"signal": "15"}
	if s, _ := Event(e); s != "sent SIGTERM" {
		t.Errorf("kill: %q", s)
	}
	e = docker.Event{Type: "container", Action: "health_status: unhealthy"}
	if s, l := Event(e); l != Bad || !strings.Contains(s, "unhealthy") {
		t.Errorf("health: %q", s)
	}
}

func TestEventInSeesOOM(t *testing.T) {
	mk := func(action string, ns int64, attrs map[string]string) docker.Event {
		e := docker.Event{Type: "container", Action: action, TimeNano: ns}
		e.Actor.ID, e.Actor.Attributes = "c1", attrs
		return e
	}
	oom := mk("oom", 1e9, nil)
	die := mk("die", 1e9+5e7, map[string]string{"exitCode": "137"})
	if s, _ := EventIn(die, []docker.Event{oom, die}); s != "exited 137: OOM-killed (out of memory)" {
		t.Errorf("with oom: %q", s)
	}
	late := mk("die", 9e9, map[string]string{"exitCode": "137"})
	if s, _ := EventIn(late, []docker.Event{oom, late}); !strings.Contains(s, "docker kill") {
		t.Errorf("oom 8 s earlier should not count: %q", s)
	}
}
