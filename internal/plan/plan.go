// Package plan works out what an operation would do before it runs: what
// goes, what stays, how much disk it frees, what else notices, and what
// the engine would refuse. It has no UI code and changes nothing; the UI
// shows a Plan and, if the user agrees, runs its Ops.
//
// A Plan names everything it removes. Pruning removes the things listed,
// one by one, rather than asking the engine to prune: the engine would
// take whatever is unused at that later moment, which may be more than
// was shown.
package plan

import (
	"fmt"
	"sort"
	"strings"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// State is what plans are worked out from.
type State struct {
	Snap     *engine.Snapshot
	Disk     *docker.DiskUsage // nil until measured
	Networks []docker.Network
}

// Item is one thing a plan acts on.
type Item struct {
	Kind engine.Kind
	Name string
	Size int64  // bytes it frees; -1 when unknown
	Note string // what it is: "exited 2h ago", "anonymous"
	// Lost marks data that nothing can make again: a volume's contents.
	Lost bool
}

// Plan is what an operation would do.
type Plan struct {
	Title   string // "Remove db"
	Command string // the docker command that does the same
	Done    string // what to say afterwards: "removed db"
	Ops     []engine.Op
	Items   []Item
	// Measured is false while the sizes are not known yet.
	Measured bool
	Points   []explain.Finding
	Blocked  string // why it cannot run; Ops is then empty
	cached   int64  // bytes the build cache may keep, see keepCached
	// Loses is set when it destroys data that nothing can make again.
	Loses bool
	// Anon is how many anonymous volumes the container to remove has:
	// whether they go too is the user's choice.
	Anon int
}

// Bound says how sure a plan is of what it frees.
type Bound int

// The bounds.
const (
	Exactly Bound = iota
	AtLeast       // some sizes are unknown, or images share layers among themselves
	UpTo          // the build cache may keep some of it
	About         // both
)

// Of puts the bound in front of a size: "up to 20 MiB".
func (b Bound) Of(size string) string {
	return [...]string{"", "at least ", "up to ", "about "}[b] + size
}

// Frees sums what the items free, and says how sure that is.
func (p Plan) Frees() (n int64, b Bound) {
	images, more := 0, false
	for _, it := range p.Items {
		if it.Size < 0 {
			more = true
			continue
		}
		n += it.Size
		if it.Kind == engine.KindImage && !it.Lost {
			images++
		}
	}
	more = more || images > 1
	switch {
	case more && p.cached > 0:
		return n, About
	case more:
		return n, AtLeast
	case p.cached > 0:
		return n, UpTo
	}
	return n, Exactly
}

// keepCached notes that the build cache may hold on to layers of the
// images the plan removes. The engine says which entries of the cache are
// shared, but not with what, so this is only ever a possibility.
func (p *Plan) keepCached(s State) {
	var images, shared int64
	if s.Disk == nil {
		return
	}
	for _, it := range p.Items {
		if it.Kind == engine.KindImage {
			images += max(it.Size, 0)
		}
	}
	for _, b := range s.Disk.BuildCache {
		if b.Shared {
			shared += b.Size
		}
	}
	if p.cached = min(images, shared); p.cached > 0 {
		p.say(explain.Info, "The build cache may keep some of it", "Layers built on this engine are in its build cache too, and stay on disk until that is pruned as well.")
	}
}

// Removes reports whether it deletes anything, rather than only starting
// or stopping.
func (p Plan) Removes() bool {
	for _, o := range p.Ops {
		if o.Verb == engine.Remove {
			return true
		}
	}
	return false
}

func (p *Plan) say(l explain.Level, title, detail string) {
	p.Points = append(p.Points, explain.Finding{Level: l, Title: title, Detail: detail})
}

// Names joins names for a sentence: "a", "a and b", "a, b and 3 more".
func Names(ns []string) string {
	switch n := len(ns); {
	case n == 0:
		return ""
	case n == 1:
		return ns[0]
	case n <= 4:
		return strings.Join(ns[:n-1], ", ") + " and " + ns[n-1]
	default:
		return fmt.Sprintf("%s and %d more", strings.Join(ns[:3], ", "), n-3)
	}
}

func names(cs []*engine.Container) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name()
	}
	return out
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Alive reports whether a container has to be stopped before it can be
// removed.
func Alive(c *engine.Container) bool {
	return c.State == "running" || c.State == "restarting" || c.State == "paused"
}

func (s State) writable(id string) int64 {
	if s.Disk == nil {
		return -1
	}
	for _, c := range s.Disk.Containers {
		if c.ID == id {
			return c.SizeRw
		}
	}
	return 0
}

func (s State) volume(name string) *docker.Volume {
	if s.Disk == nil {
		return nil
	}
	for i := range s.Disk.Volumes {
		if s.Disk.Volumes[i].Name == name {
			return &s.Disk.Volumes[i]
		}
	}
	return nil
}

func volumeSize(v *docker.Volume) int64 {
	if v == nil || v.UsageData == nil {
		return -1
	}
	return v.UsageData.Size
}

// Anonymous reports whether a volume's name is one docker made up: 64
// hexadecimal digits.
func Anonymous(name string) bool {
	return len(name) == 64 && strings.Trim(name, "0123456789abcdef") == ""
}

// mounting are the containers that mount a volume, leaving out gone ones.
func (s State) mounting(volume string, gone map[string]bool) []*engine.Container {
	var out []*engine.Container
	for _, c := range s.Snap.Containers {
		if gone[c.ID] {
			continue
		}
		for _, m := range c.Mounts {
			if m.Type == "volume" && m.Name == volume {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// using are the containers made from an image, leaving out gone ones.
func (s State) using(im docker.Image, gone map[string]bool) []*engine.Container {
	var out []*engine.Container
	for _, c := range s.Snap.Containers {
		if !gone[c.ID] && c.ImageID == im.ID {
			out = append(out, c)
		}
	}
	return out
}

// StopOps stops a container. A paused one is resumed first: frozen
// processes cannot act on SIGTERM, and would only be killed.
func StopOps(c *engine.Container) []engine.Op {
	stop := engine.Op{Verb: engine.Stop, Kind: engine.KindContainer, ID: c.ID, Name: c.Name()}
	if c.State == "paused" {
		return []engine.Op{{Verb: engine.Unpause, Kind: engine.KindContainer, ID: c.ID, Name: c.Name()}, stop}
	}
	return []engine.Op{stop}
}

func startOp(c *engine.Container) engine.Op {
	return engine.Op{Verb: engine.Start, Kind: engine.KindContainer, ID: c.ID, Name: c.Name()}
}

func autoRemove(c *engine.Container) bool { return c.Inspect != nil && c.Inspect.HostConfig.AutoRemove }

// removeOps stops a container if need be, then removes it. One made with
// --rm is removed by the engine as soon as it stops.
func removeOps(c *engine.Container, anon bool) []engine.Op {
	var ops []engine.Op
	if Alive(c) {
		ops = StopOps(c)
		if autoRemove(c) {
			return ops
		}
	}
	return append(ops, engine.Op{Verb: engine.Remove, Kind: engine.KindContainer, ID: c.ID, Name: c.Name(), AnonVolumes: anon})
}

func containerItem(s State, c *engine.Container) Item {
	note := c.State
	if c.State == "exited" {
		note = strings.ToLower(c.Status)
	}
	return Item{Kind: engine.KindContainer, Name: c.Name(), Size: s.writable(c.ID), Note: note}
}

// volumesOf splits a container's volumes into those docker made for it
// without a name and the named ones.
func volumesOf(c *engine.Container) (anon, named []string) {
	for _, m := range c.Mounts {
		switch {
		case m.Type != "volume":
		case Anonymous(m.Name):
			anon = append(anon, m.Name)
		default:
			named = append(named, m.Name)
		}
	}
	return anon, named
}

func published(cs []*engine.Container) []string {
	var out []string
	seen := map[uint16]bool{}
	for _, c := range cs {
		if c.State != "running" {
			continue
		}
		for _, p := range c.Ports {
			if p.PublicPort != 0 && !seen[p.PublicPort] {
				seen[p.PublicPort] = true
				out = append(out, fmt.Sprintf("localhost:%d", p.PublicPort))
			}
		}
	}
	return out
}

// RemoveContainer plans docker rm, stopping the container first if it
// runs. With anon its anonymous volumes go too (docker rm -v).
func RemoveContainer(s State, c *engine.Container, anon bool) Plan {
	p := Plan{Title: "Remove " + c.Name(), Done: "removed " + c.Name(), Measured: s.Disk != nil, Ops: removeOps(c, anon)}
	av, named := volumesOf(c)
	p.Anon = len(av)
	p.Command = "docker rm "
	if anon && len(av) > 0 {
		p.Command += "-v "
	}
	p.Command += c.Name()
	if Alive(c) {
		p.Command = "docker stop " + c.Name() + " && " + p.Command
		p.say(explain.Warn, "It is "+c.State+": harbor stops it first",
			"The main process gets SIGTERM, then SIGKILL if it has not exited within its grace period (10 seconds unless the container says otherwise).")
		if ports := published([]*engine.Container{c}); len(ports) > 0 {
			p.say(explain.Warn, Names(ports)+" will stop answering", "The container publishes "+plural(len(ports), "this port", "these ports")+" on the engine's machine.")
		}
	}
	p.Items = []Item{containerItem(s, c)}

	size := ""
	if n := s.writable(c.ID); n > 0 {
		size = " (" + format.Bytes(uint64(n)) + ")"
	}
	p.say(explain.Info, "What it wrote outside its volumes goes"+size,
		"Every container has a writable layer on top of its image. Removing the container deletes that layer, and its logs.")

	if autoRemove(c) {
		p.say(explain.Info, "It was started with --rm", "The engine removes it, with its anonymous volumes, as soon as it stops.")
		anon = true
	}
	if len(av) > 0 {
		one := plural(len(av), "volume", "volumes")
		if anon {
			for _, v := range av {
				p.Items = append(p.Items, Item{Kind: engine.KindVolume, Name: v[:12], Size: volumeSize(s.volume(v)), Note: "anonymous", Lost: true})
			}
			p.Loses = true
			p.say(explain.Bad, "Its "+count(len(av), "anonymous volume is", "anonymous volumes are")+" deleted for good",
				"The image declares a VOLUME, so docker made one for this container. What the container stored in it cannot be recovered.")
		} else {
			p.say(explain.Warn, "Its "+count(len(av), "anonymous volume stays", "anonymous volumes stay")+", used by nothing",
				"docker rm leaves the "+one+" behind, and a new container gets new ones, so they only take up disk. Press v to delete the "+one+" too.")
		}
	}
	if len(named) > 0 {
		p.say(explain.Good, Names(named)+" "+plural(len(named), "stays", "stay"), "Named volumes outlive containers: a new container that mounts "+plural(len(named), "it", "them")+" finds the data as it was.")
	}
	if proj := s.Snap.FindProject(engine.ProjectOf(c)); proj != nil {
		if deps := proj.Dependents(c); len(deps) > 0 {
			p.say(explain.Warn, Names(names(deps))+" "+plural(len(deps), "depends", "depend")+" on it",
				"The compose file of "+proj.Name+" says so (depends_on). Nothing stops "+plural(len(deps), "it: it has", "them: they have")+" to do without.")
		}
		p.say(explain.Info, "docker compose up makes it again", "It belongs to the compose project "+proj.Name+".")
	}
	return p
}

// containerd reports whether the engine keeps images in containerd's
// store, where every image has a digest, pulled or not.
func containerd(i docker.Info) bool { return i.Driver == "overlayfs" }

func imageTags(im docker.Image) []string {
	var out []string
	for _, t := range im.RepoTags {
		if t != "<none>:<none>" && !strings.Contains(t, "@") {
			out = append(out, t)
		}
	}
	return out
}

// imageOps removes every tag, and the image with the last one: the engine
// refuses to remove a tagged image by its ID when it has several tags.
func imageOps(im docker.Image) []engine.Op {
	tags := imageTags(im)
	if len(tags) == 0 {
		return []engine.Op{{Verb: engine.Remove, Kind: engine.KindImage, ID: im.ID, Name: im.Name()}}
	}
	ops := make([]engine.Op, len(tags))
	for i, t := range tags {
		ops[i] = engine.Op{Verb: engine.Remove, Kind: engine.KindImage, ID: t, Name: t}
	}
	return ops
}

// unique is what removing an image alone frees: the layers no other image
// has.
func (s State) unique(id string) int64 {
	if s.Disk == nil {
		return -1
	}
	for _, im := range s.Disk.Images {
		if im.ID == id {
			if im.SharedSize < 0 {
				return -1
			}
			return max(0, im.Size-im.SharedSize)
		}
	}
	return -1
}

// RemoveImage plans docker rmi.
func RemoveImage(s State, im docker.Image) Plan {
	name := im.Name()
	p := Plan{Title: "Remove image " + name, Done: "removed " + name, Measured: s.Disk != nil, Ops: imageOps(im)}
	tags := imageTags(im)
	p.Command = "docker rmi " + strings.Join(tags, " ")
	if len(tags) == 0 {
		p.Command = "docker rmi " + docker.ShortID(im.ID)
	}
	free := s.unique(im.ID)
	p.Items = []Item{{Kind: engine.KindImage, Name: name, Size: free}}

	if used := s.using(im, nil); len(used) > 0 {
		p.Ops = nil
		p.Blocked = Names(names(used)) + " " + plural(len(used), "was", "were") + " made from it"
		p.say(explain.Bad, "The engine will refuse: "+p.Blocked,
			"A container's filesystem is its image's layers with a writable one on top, so the image has to stay while the container exists, even a stopped one. Remove "+plural(len(used), "the container", "the containers")+" first.")
		return p
	}
	if len(tags) > 1 {
		p.say(explain.Warn, "It has "+count(len(tags), "name", "names")+", and loses them all", Names(tags)+" are the same image.")
	}
	if free >= 0 && im.Size-free > 0 {
		p.say(explain.Info, format.Bytes(uint64(im.Size-free))+" of its "+format.Bytes(uint64(im.Size))+" stays",
			"Other images are built on the same layers, and a layer is deleted with the last image that has it.")
	}
	p.keepCached(s)
	switch {
	case len(im.RepoDigests) == 0:
		p.say(explain.Warn, "It was built here, not pulled", "The engine knows no registry that has it: to get it back you need its Dockerfile and build context.")
	case containerd(s.Snap.Info):
		p.say(explain.Info, "If it came from a registry, docker pull brings it back", "If it was built here, only its Dockerfile and build context can make it again. This engine's image store does not record which.")
	default:
		p.say(explain.Good, "docker pull brings it back", "It came from a registry. A tag may have moved since, so the same name can bring a newer image.")
	}
	return p
}

func (s State) volumeItem(v docker.Volume) Item {
	it := Item{Kind: engine.KindVolume, Name: v.Name, Size: volumeSize(&v), Lost: true}
	if Anonymous(v.Name) {
		it.Name, it.Note = v.Name[:12]+"…", "anonymous"
	} else if pr := v.Labels[engine.LabelProject]; pr != "" {
		it.Note = "of " + pr
	}
	if it.Size == 0 {
		it.Lost = false
	}
	return it
}

func volumeOp(v docker.Volume) engine.Op {
	return engine.Op{Verb: engine.Remove, Kind: engine.KindVolume, ID: v.Name, Name: v.Name}
}

// RemoveVolume plans docker volume rm.
func RemoveVolume(s State, v docker.Volume) Plan {
	it := s.volumeItem(v)
	p := Plan{Title: "Remove volume " + it.Name, Command: "docker volume rm " + v.Name, Done: "removed volume " + it.Name,
		Measured: s.Disk != nil, Ops: []engine.Op{volumeOp(v)}, Items: []Item{it}, Loses: it.Lost}
	if used := s.mounting(v.Name, nil); len(used) > 0 {
		p.Ops, p.Loses = nil, false
		p.Blocked = Names(names(used)) + " " + plural(len(used), "mounts", "mount") + " it"
		p.say(explain.Bad, "The engine will refuse: "+p.Blocked, "A volume stays while any container, even a stopped one, mounts it.")
		return p
	}
	if it.Size == 0 {
		p.say(explain.Good, "It is empty", "No files are lost.")
	} else {
		p.say(explain.Bad, "Its data is deleted for good", "A volume is the only copy of what containers stored in it: no image or Dockerfile can make it again. "+
			"To keep a copy first: docker run --rm -v "+v.Name+":/v -v \"$PWD\":/out alpine tar czf /out/volume.tgz -C /v .")
	}
	if v.Driver != "" && v.Driver != "local" {
		p.say(explain.Warn, "It is kept by the "+v.Driver+" driver", "What removing it deletes is up to that driver.")
	}
	if pr := v.Labels[engine.LabelProject]; pr != "" {
		p.say(explain.Info, "It belongs to the compose project "+pr, "docker compose up makes a new, empty one.")
	}
	return p
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func sortBySize(its []Item) {
	sort.SliceStable(its, func(i, j int) bool { return its[i].Size > its[j].Size })
}

// RemoveNetwork plans docker network rm.
func RemoveNetwork(s State, n docker.Network) Plan {
	p := Plan{Title: "Remove network " + n.Name, Command: "docker network rm " + n.Name, Done: "removed network " + n.Name, Measured: true,
		Ops:   []engine.Op{{Verb: engine.Remove, Kind: engine.KindNetwork, ID: n.ID, Name: n.Name}},
		Items: []Item{{Kind: engine.KindNetwork, Name: n.Name, Note: n.Driver}}}
	if n.Predefined() {
		p.Ops, p.Blocked = nil, "the engine made it itself"
		p.say(explain.Bad, "It cannot be removed", "The engine makes "+n.Name+" itself, and needs it.")
		return p
	}
	if on := s.Snap.OnNetwork(n.Name); len(on) > 0 {
		p.Ops = nil
		p.Blocked = Names(names(on)) + " " + plural(len(on), "is", "are") + " on it"
		p.say(explain.Bad, "Not while "+p.Blocked, "A container whose network is gone cannot start again, so harbor leaves it while any container, even a stopped one, is on it. docker network disconnect takes one off.")
		return p
	}
	p.say(explain.Good, "Nothing is lost", "No container is on it. It is only a bridge and a range of addresses: no files.")
	if pr := n.Labels[engine.LabelProject]; pr != "" {
		p.say(explain.Info, "It belongs to the compose project "+pr, "docker compose up makes it again.")
	}
	return p
}
