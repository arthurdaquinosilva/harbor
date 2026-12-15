package plan

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// TestSandbox runs every plan against a real engine and compares what each
// promised with what happened. It empties the engine, so it only runs on
// one whose machine is named harbor-sandbox: see make sandbox.
func TestSandbox(t *testing.T) {
	if os.Getenv("HARBOR_SANDBOX") == "" {
		t.Skip("run it with make test-sandbox")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	l, _ := engine.Connect(ctx, docker.Choice{})
	if l == nil {
		t.Fatal("no engine")
	}
	info, err := l.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "harbor-sandbox" {
		t.Fatalf("this test removes everything, and %q is not the sandbox", info.Name)
	}
	t.Logf("%s %s, storage %s", info.OperatingSystem, info.ServerVersion, info.Driver)

	state := func() State {
		t.Helper()
		snap, err := engine.NewSampler(l, nil).Sample(ctx)
		if err != nil {
			t.Fatal(err)
		}
		du, err := l.DiskUsage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		nets, err := l.Networks(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return State{Snap: snap, Disk: &du, Networks: nets}
	}
	used := func(s State) int64 {
		n := s.Disk.LayersSize
		for _, c := range s.Disk.Containers {
			n += c.SizeRw
		}
		for _, v := range s.Disk.Volumes {
			if v.UsageData != nil {
				n += max(v.UsageData.Size, 0)
			}
		}
		size, _ := CacheSize(s.Disk)
		return n + size
	}
	run := func(p Plan) State {
		t.Helper()
		if p.Blocked != "" {
			t.Errorf("%s: blocked: %s", p.Title, p.Blocked)
		}
		before := state()
		for _, op := range p.Ops {
			if _, err := l.Do(ctx, op); err != nil {
				t.Errorf("%s: %s %s: %v", p.Title, op.Verb, op.Name, err)
			}
		}
		after := state()
		if p.Removes() {
			n, b := p.Frees()
			freed := used(before) - used(after)
			t.Logf("%-34s promised %s, freed %s", p.Title, b.Of(format.Bytes(uint64(n))), format.Bytes(uint64(max(freed, 0))))
			slack := int64(1<<20) + n/10
			if (freed < n-slack && b != UpTo && b != About) || (freed > n+slack && b != AtLeast && b != About) {
				t.Errorf("%s: promised %d, freed %d", p.Title, n, freed)
			}
		}
		return after
	}
	project := func(s State) *engine.Project {
		t.Helper()
		p := s.Snap.FindProject("shop")
		if p == nil {
			t.Fatal("no project shop: run make sandbox again")
		}
		return p
	}
	running := func(s State, want int) {
		t.Helper()
		if _, _, n := project(s).Totals(); n != want {
			t.Errorf("%d of shop running, want %d", n, want)
		}
	}
	byName := func(s State, name string) *engine.Container {
		t.Helper()
		for _, c := range s.Snap.Containers {
			if c.Name() == name {
				return c
			}
		}
		t.Fatalf("no container %s", name)
		return nil
	}
	refused := func(what string, p Plan, op engine.Op) {
		t.Helper()
		if p.Blocked == "" {
			t.Errorf("%s in use: the plan is not blocked", what)
		}
		if _, err := l.Do(ctx, op); err == nil {
			t.Errorf("%s in use: the engine removed it", what)
		} else {
			t.Logf("%s in use: %v", what, err)
		}
	}

	s := state()
	running(s, 2) // the third is paused
	s = run(StopProject(s, project(s)))
	running(s, 0)
	s = run(StartProject(s, project(s)))
	running(s, 3)
	s = run(RestartProject(s, project(s)))
	running(s, 3)
	var order []string
	for _, c := range project(s).StartOrder() {
		order = append(order, strings.TrimSuffix(strings.TrimPrefix(c.Name(), "shop-"), "-1"))
	}
	if got := strings.Join(order, " "); got != "db api web" {
		t.Errorf("start order %s", got)
	}

	// What the plans say the engine refuses, it refuses.
	for _, im := range s.Disk.Images {
		if strings.HasSuffix(im.Name(), "sandbox/app:2") {
			refused("image", RemoveImage(s, im), engine.Op{Verb: engine.Remove, Kind: engine.KindImage, ID: im.Name()})
		}
	}
	for _, v := range s.Disk.Volumes {
		if v.Name == "shop_data" {
			refused("volume", RemoveVolume(s, v), volumeOp(v))
		}
	}
	for _, n := range s.Networks {
		if n.Name == "shop_default" {
			refused("network", RemoveNetwork(s, n), engine.Op{Verb: engine.Remove, Kind: engine.KindNetwork, ID: n.ID})
		}
	}
	if _, err := l.Do(ctx, engine.Op{Verb: engine.Remove, Kind: engine.KindContainer, ID: byName(s, "loner").ID}); err == nil {
		t.Error("the engine removed a running container")
	}

	volumes := len(s.Disk.Volumes)
	p := RemoveContainer(s, byName(s, "loner"), true)
	if p.Anon != 1 || !p.Loses {
		t.Errorf("loner: %d anonymous volumes, loses %v", p.Anon, p.Loses)
	}
	s = run(p)
	if n := len(s.Disk.Volumes); n != volumes-1 {
		t.Errorf("%d volumes after removing loner's, had %d", n, volumes)
	}

	s = run(DownProject(s, project(s)))
	if s.Snap.FindProject("shop") != nil {
		t.Error("shop is still there")
	}
	names := ""
	for _, v := range s.Disk.Volumes {
		names += v.Name + " "
	}
	for _, n := range s.Networks {
		names += n.Name + " "
	}
	if !strings.Contains(names, "shop_data") || strings.Contains(names, "shop_default") {
		t.Errorf("after down: %s", names)
	}

	for _, w := range []What{StoppedContainers, DanglingImages, AnonymousVolumes, UnusedVolumes, Leftovers, UnusedImages} {
		s = run(Prune(s, w))
		if p := Prune(s, w); p.Blocked == "" {
			t.Errorf("%s left %v", p.Title, p.Items)
		}
	}
	if n := len(s.Snap.Containers) + len(s.Disk.Images) + len(s.Disk.Volumes); n != 0 {
		t.Errorf("%d things left", n)
	}

	var last docker.PullProgress
	if err := l.Pull(ctx, "alpine:3.23", func(p docker.PullProgress) { last = p }); err != nil {
		t.Error(err)
	}
	if last.Layers == 0 || last.LayersDone != last.Layers {
		t.Errorf("progress ended at %+v", last)
	}
	if err := l.Pull(ctx, "alpine:no-such-tag", nil); err == nil {
		t.Error("pulled a tag that does not exist")
	} else {
		t.Logf("pull: %v", err)
	}
}
