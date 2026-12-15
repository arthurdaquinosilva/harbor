package plan

import (
	"strings"
	"testing"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

func TestParseLimits(t *testing.T) {
	for in, want := range map[string]struct {
		cpus float64
		mem  int64
	}{
		"1.5 cpus, 512m":       {1.5, 512 << 20},
		"cpus=2 memory=1g":     {2, 1 << 30},
		"--cpus 2 --memory 1g": {2, 1 << 30},
		"512MiB":               {0, 512 << 20},
		"0.5":                  {0.5, 0},
		"2cpus 1.5GB":          {2, 3 << 29},
		"memory: 1000000b":     {0, 1000000},
	} {
		cpus, mem, err := ParseLimits(in)
		if err != nil || cpus != want.cpus || mem != want.mem {
			t.Errorf("%q: %v, %d, %v", in, cpus, mem, err)
		}
	}
	for _, in := range []string{"", "lots", "0", "-1", "memory 512", "5 parsecs", "5x", "nan", "inf", "1e300g", "cpus"} {
		if cpus, mem, err := ParseLimits(in); err == nil {
			t.Errorf("%q is taken as %v, %d", in, cpus, mem)
		}
	}
}

func said(p Plan) string {
	var b strings.Builder
	for _, f := range p.Points {
		b.WriteString(f.Title + ": " + f.Detail + "\n")
	}
	return b.String()
}

func TestUpdateLimits(t *testing.T) {
	s := state(t, engine.NewDemo(nil))
	api := find(t, s, "api") // 2 CPUs, 512 MiB, uses 212 MiB

	p := UpdateLimits(s, api, 1, 1<<30)
	if p.Blocked != "" || len(p.Ops) != 1 || p.Ops[0].Limits != (docker.Limits{NanoCPUs: 1e9, Memory: 1 << 30, MemorySwap: 2 << 30}) {
		t.Errorf("%+v", p)
	}
	if p.Command != "docker update --cpus 1 --memory 1g --memory-swap 2g api" {
		t.Error(p.Command)
	}
	for _, want := range []string{"CPU: from 2 cpus to 1 cpu", "100ms of CPU time in every 100ms", "Memory: from 512 MiB to 1.00 GiB", "keeps running", "compose file"} {
		if !strings.Contains(said(p), want) {
			t.Errorf("does not say %q:\n%s", want, said(p))
		}
	}

	for _, tc := range []struct {
		what    string
		cpus    float64
		mem     int64
		blocked string
	}{
		{"what would kill it", 0, 100 << 20, "uses more"},
		{"the same limits", 2, 512 << 20, "already"},
		{"more CPUs than there are", 64, 0, "CPU"},
		{"next to no memory", 0, 1 << 20, "too little"},
	} {
		if p := UpdateLimits(s, api, tc.cpus, tc.mem); !strings.Contains(p.Blocked, tc.blocked) || len(p.Ops) > 0 {
			t.Errorf("%s: blocked %q, %d ops", tc.what, p.Blocked, len(p.Ops))
		}
	}
	// What is unchanged is not sent.
	if p := UpdateLimits(s, api, 2, 1<<30); p.Ops[0].Limits.NanoCPUs != 0 {
		t.Error("sends the CPU limit it has")
	}
	// A container made with --cpu-quota refuses --cpus.
	api.Inspect.HostConfig.NanoCPUs, api.Inspect.HostConfig.CPUQuota, api.Inspect.HostConfig.CPUPeriod = 0, 25000, 50000
	if l := UpdateLimits(s, api, 2, 0).Ops[0].Limits; l != (docker.Limits{CPUQuota: 100000, CPUPeriod: 50000}) {
		t.Errorf("%+v", l)
	}
}

func TestSwapFollowsMemory(t *testing.T) {
	const m = 1 << 20
	for _, tc := range []struct{ mem, swap, now, want int64 }{
		{0, 0, 100 * m, 200 * m},
		{50 * m, 100 * m, 100 * m, 200 * m},
		{50 * m, 50 * m, 100 * m, 100 * m},
		{50 * m, 60 * m, 100 * m, 110 * m},
		{50 * m, -1, 100 * m, -1},
	} {
		if got := swapFor(docker.HostConfig{Memory: tc.mem, MemorySwap: tc.swap}, tc.now); got != tc.want {
			t.Errorf("%+v: %d", tc, got)
		}
	}
}
