package plan

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

func state(t *testing.T, src engine.Source) State {
	t.Helper()
	ctx := context.Background()
	snap, err := engine.NewSampler(src, nil).Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	du, err := src.DiskUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	nets, err := src.Networks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return State{Snap: snap, Disk: &du, Networks: nets}
}

func find(t *testing.T, s State, name string) *engine.Container {
	t.Helper()
	for _, c := range s.Snap.Containers {
		if c.Name() == name {
			return c
		}
	}
	t.Fatalf("no container %s", name)
	return nil
}

func image(t *testing.T, s State, name string) docker.Image {
	t.Helper()
	for _, im := range s.Disk.Images {
		if im.Name() == name {
			return im
		}
	}
	t.Fatalf("no image %s", name)
	return docker.Image{}
}

func volume(t *testing.T, s State, name string) docker.Volume {
	t.Helper()
	v := s.volume(name)
	if v == nil {
		t.Fatalf("no volume %s", name)
	}
	return *v
}

func text(p Plan) string {
	var b strings.Builder
	for _, f := range p.Points {
		b.WriteString(f.Title + ". " + f.Detail + "\n")
	}
	return b.String()
}

func ops(p Plan) string {
	var out []string
	for _, o := range p.Ops {
		out = append(out, string(o.Verb)+" "+o.Name)
	}
	return strings.Join(out, ", ")
}

func has(t *testing.T, p Plan, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text(p), w) {
			t.Errorf("%s lacks %q:\n%s", p.Title, w, text(p))
		}
	}
}

func run(t *testing.T, src engine.Source, p Plan) (freed int64) {
	t.Helper()
	for _, op := range p.Ops {
		n, err := src.Do(context.Background(), op)
		if err != nil {
			t.Fatalf("%s: %s %s: %v", p.Title, op.Verb, op.Name, err)
		}
		freed += n
	}
	return freed
}

// diskTotal is what the engine keeps, to compare a plan's promise with.
func diskTotal(s State) int64 {
	n := s.Disk.LayersSize
	for _, c := range s.Disk.Containers {
		n += c.SizeRw
	}
	for _, v := range s.Disk.Volumes {
		n += v.UsageData.Size
	}
	for _, b := range s.Disk.BuildCache {
		n += b.Size
	}
	return n
}

func TestRemoveRunningContainer(t *testing.T) {
	s := state(t, engine.NewDemo(nil))
	p := RemoveContainer(s, find(t, s, "db"), false)
	if got := ops(p); got != "stop db, remove db" {
		t.Errorf("ops = %s", got)
	}
	has(t, p, "harbor stops it first", "pgdata stays", "api, importer, migrate and worker depend on it", "compose project shop")
	if p.Loses || p.Command != "docker stop db && docker rm db" {
		t.Errorf("loses %v, command %q", p.Loses, p.Command)
	}
	has(t, RemoveContainer(s, find(t, s, "web"), false), "localhost:8080 will stop answering")
}

func TestAnonymousVolumeIsAChoice(t *testing.T) {
	s := state(t, engine.NewDemo(nil))
	c := find(t, s, "cache")
	keep, drop := RemoveContainer(s, c, false), RemoveContainer(s, c, true)
	if keep.Loses || keep.Anon != 1 || !drop.Loses {
		t.Errorf("keep %+v drop %+v", keep, drop)
	}
	has(t, keep, "anonymous volume stays")
	has(t, drop, "deleted for good")
	if !strings.Contains(drop.Command, "docker rm -v cache") {
		t.Error(drop.Command)
	}
	a, _ := keep.Frees()
	b, _ := drop.Frees()
	if b-a != 21<<20 {
		t.Errorf("the volume adds %d bytes", b-a)
	}
}

// A container made with --rm is gone once it stops: removing it too would
// fail.
func TestAutoRemove(t *testing.T) {
	s := state(t, engine.NewDemo(nil))
	c := find(t, s, "web")
	c.Inspect.HostConfig.AutoRemove = true
	if got := ops(RemoveContainer(s, c, false)); got != "stop web" {
		t.Errorf("ops = %s", got)
	}
}

func TestImages(t *testing.T) {
	s := state(t, engine.NewDemo(nil))
	p := RemoveImage(s, image(t, s, "nginx:1.29"))
	if p.Blocked == "" || len(p.Ops) != 0 {
		t.Errorf("an image in use is not blocked: %+v", p)
	}
	has(t, p, "web was made from it")

	// Two tags: both go, by name; the engine refuses the ID.
	im := image(t, s, "<none> "+docker.ShortID(imageWithoutName(s)))
	im.RepoTags = []string{"a:1", "b:2"}
	if got := ops(RemoveImage(s, im)); got != "remove a:1, remove b:2" {
		t.Errorf("ops = %s", got)
	}
	im.RepoDigests = nil
	has(t, RemoveImage(s, im), "built here", "2 names")
}

func imageWithoutName(s State) string {
	for _, im := range s.Disk.Images {
		if len(im.RepoTags) == 0 {
			return im.ID
		}
	}
	return ""
}

func TestVolumes(t *testing.T) {
	s := state(t, engine.NewDemo(nil))
	if p := RemoveVolume(s, volume(t, s, "pgdata")); p.Blocked != "db mounts it" || p.Loses || len(p.Ops) != 0 {
		t.Errorf("pgdata: %+v", p)
	}
	p := RemoveVolume(s, volume(t, s, "uploads"))
	if !p.Loses || len(p.Ops) != 1 {
		t.Errorf("uploads: %+v", p)
	}
	has(t, p, "deleted for good", "tar czf")
	for _, v := range s.Disk.Volumes {
		if Anonymous(v.Name) && v.UsageData.Size == 0 {
			if p := RemoveVolume(s, v); p.Loses {
				t.Error("an empty volume loses nothing")
			}
		}
	}
}

// A layer that is in the build cache too stays there when its image goes.
func TestBuildCacheMayKeepLayers(t *testing.T) {
	s := state(t, engine.NewDemo(nil))
	if _, b := Prune(s, DanglingImages).Frees(); b != Exactly {
		t.Errorf("nothing shared: %q", b.Of(""))
	}
	du := *s.Disk
	du.BuildCache = slices.Clone(du.BuildCache)
	for i := range du.BuildCache {
		du.BuildCache[i].Shared = true
	}
	s.Disk = &du
	if _, b := Prune(s, DanglingImages).Frees(); b != UpTo {
		t.Errorf("shared with the cache: %q", b.Of(""))
	}
	if _, b := Prune(s, Leftovers).Frees(); b != Exactly {
		t.Errorf("the cache goes too: %q", b.Of(""))
	}
}

// Every prune runs on the demo, which refuses what an engine would, frees
// what it said, and leaves nothing to prune.
func TestPrunesDoWhatTheySay(t *testing.T) {
	for w := Leftovers; w < NumPrunes; w++ {
		demo := engine.NewDemo(nil)
		s := state(t, demo)
		p := Prune(s, w)
		if p.Blocked != "" {
			t.Errorf("%s: %s", p.Title, p.Blocked)
			continue
		}
		said, b := p.Frees()
		run(t, demo, p)
		after := state(t, demo)
		got := diskTotal(s) - diskTotal(after)
		if got < said || (got != said && b != AtLeast) {
			t.Errorf("%s said %q %d, freed %d", p.Title, b.Of(""), said, got)
		}
		if again := Prune(after, w); again.Blocked == "" {
			t.Errorf("%s: left %v", p.Title, again.Items)
		}
		if lost := w == AnonymousVolumes || w == UnusedVolumes; p.Loses != lost && w != AnonymousVolumes {
			t.Errorf("%s: Loses = %v", p.Title, p.Loses)
		}
	}
}

func TestUnusedVolumesNamesTheData(t *testing.T) {
	s := state(t, engine.NewDemo(nil))
	p := Prune(s, UnusedVolumes)
	has(t, p, "uploads and redis-data", "650 MiB of data")
	if strings.Contains(ops(p), "pgdata") {
		t.Error("pgdata is mounted")
	}
	if p := Prune(s, AnonymousVolumes); strings.Contains(ops(p), "uploads") {
		t.Error("a named volume among the anonymous ones")
	}
}

func TestPruneWaitsForSizes(t *testing.T) {
	s := state(t, engine.NewDemo(nil))
	s.Disk = nil
	for w := Leftovers; w < NumPrunes; w++ {
		if p := Prune(s, w); p.Measured || p.Blocked != "" {
			t.Errorf("%s: %+v", p.Title, p)
		}
	}
}

func TestProject(t *testing.T) {
	demo := engine.NewDemo(nil)
	s := state(t, demo)
	pr := s.Snap.FindProject("shop")
	if pr == nil || len(pr.Containers) != 7 {
		t.Fatalf("shop = %+v", pr)
	}
	before := func(p Plan, a, b string) {
		t.Helper()
		got := ops(p)
		i, j := strings.Index(got, a), strings.Index(got, b)
		if i < 0 || j < 0 || i > j {
			t.Errorf("%s: want %q before %q in %s", p.Title, a, b, got)
		}
	}
	stop := StopProject(s, pr)
	before(stop, "stop web", "stop api")
	before(stop, "stop api", "stop db")
	has(t, stop, "localhost:3000 and localhost:8080")
	run(t, demo, stop)

	s = state(t, demo)
	pr = s.Snap.FindProject("shop")
	if p := StopProject(s, pr); p.Blocked == "" {
		t.Error("nothing is left to stop")
	}
	start := StartProject(s, pr)
	before(start, "start db", "start api")
	before(start, "start api", "start web")
	has(t, start, "does not wait for")
	run(t, demo, start)

	s = state(t, demo)
	down := DownProject(s, s.Snap.FindProject("shop"))
	before(down, "stop db", "remove db")
	before(down, "remove db", "remove shop_default")
	has(t, down, "pgdata stays", "/home/me/shop")
	run(t, demo, down)
	s = state(t, demo)
	if s.Snap.FindProject("shop") != nil || s.volume("pgdata") == nil {
		t.Error("down should remove the containers and keep the volumes")
	}
}

// A cycle in depends_on, which compose refuses but a label may hold, must
// not hang.
func TestStartOrderCycle(t *testing.T) {
	mk := func(name, dep string) *engine.Container {
		return &engine.Container{Container: docker.Container{ID: name, Names: []string{"/" + name},
			Labels: map[string]string{engine.LabelProject: "p", engine.LabelService: name, engine.LabelDependsOn: dep}}}
	}
	done := make(chan int)
	go func() {
		p := engine.Project{Containers: []*engine.Container{mk("a", "b:service_started:false"), mk("b", "a"), mk("c", "c,,:")}}
		done <- len(p.StartOrder())
	}()
	select {
	case n := <-done:
		if n != 3 {
			t.Errorf("%d containers", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hung")
	}
}

func TestRemoveNetwork(t *testing.T) {
	src := engine.NewDemo(nil)
	s := state(t, src)
	for _, n := range s.Networks {
		p := RemoveNetwork(s, n)
		switch n.Name {
		case "bridge", "host", "none", "shop_default", "shop_data":
			if p.Blocked == "" || len(p.Ops) != 0 {
				t.Errorf("%s: can be removed", n.Name)
			}
		default:
			has(t, p, "Nothing is lost", "compose project blog")
			run(t, src, p)
			for _, left := range state(t, src).Networks {
				if left.ID == n.ID {
					t.Errorf("%s is still there", n.Name)
				}
			}
		}
	}
}
