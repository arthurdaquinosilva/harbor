package plan

import (
	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// What is what a prune removes.
type What int

// The prunes, in the order the menu offers them.
const (
	// Leftovers is stopped containers, networks nothing uses, untagged
	// images and the whole build cache, of which docker system prune
	// alone keeps the entries a later build could still use.
	Leftovers What = iota
	StoppedContainers
	DanglingImages
	UnusedImages
	AnonymousVolumes
	UnusedVolumes
	BuildCache
	NumPrunes
)

// Prune plans a prune. Everything it lists is unused as of s.
func Prune(s State, w What) Plan {
	p := Plan{Measured: s.Disk != nil}
	gone := map[string]bool{}
	switch w {
	case Leftovers:
		p.Title, p.Command, p.Done = "Prune leftovers", "docker system prune && docker builder prune -a", "pruned"
		p.stopped(s, gone)
		p.networks(s, gone)
		p.images(s, gone, false)
		p.cache(s)
	case StoppedContainers:
		p.Title, p.Command, p.Done = "Prune stopped containers", "docker container prune", "pruned stopped containers"
		p.stopped(s, gone)
	case DanglingImages:
		p.Title, p.Command, p.Done = "Prune untagged images", "docker image prune", "pruned untagged images"
		p.images(s, gone, false)
		p.keepCached(s)
	case UnusedImages:
		p.Title, p.Command, p.Done = "Prune unused images", "docker image prune -a", "pruned unused images"
		p.images(s, gone, true)
		p.keepCached(s)
	case AnonymousVolumes:
		p.Title, p.Command, p.Done = "Prune anonymous volumes", "docker volume prune", "pruned anonymous volumes"
		p.volumes(s, false)
	case UnusedVolumes:
		p.Title, p.Command, p.Done = "Prune unused volumes", "docker volume prune -a", "pruned unused volumes"
		p.volumes(s, true)
	case BuildCache:
		p.Title, p.Command, p.Done = "Prune the build cache", "docker builder prune -a", "pruned the build cache"
		p.cache(s)
	}
	if len(p.Ops) == 0 && p.Measured {
		p.Blocked = "nothing to prune"
		p.Points = nil
		p.say(explain.Good, "Nothing to prune", "Everything of this kind is in use, or there is none.")
	}
	return p
}

func (p *Plan) stopped(s State, gone map[string]bool) {
	var cs []*engine.Container
	var orphans int
	var its []Item
	for _, c := range s.Snap.Containers {
		if c.State != "exited" && c.State != "created" && c.State != "dead" {
			continue
		}
		cs = append(cs, c)
		gone[c.ID] = true
		p.Ops = append(p.Ops, removeOps(c, false)...)
		its = append(its, containerItem(s, c))
		av, _ := volumesOf(c)
		orphans += len(av)
	}
	if len(cs) == 0 {
		return
	}
	sortBySize(its)
	p.Items = append(p.Items, its...)
	p.say(explain.Info, count(len(cs), "stopped container goes", "stopped containers go"),
		"With the files written inside them, and their logs. Volumes stay.")
	failed := 0
	for _, c := range cs {
		if c.Inspect != nil && c.Inspect.State.ExitCode != 0 {
			failed++
		}
	}
	if failed > 0 {
		p.say(explain.Warn, count(failed, "of them failed", "of them failed"), "Read "+plural(failed, "its", "their")+" logs first if you still want to know why: they go too.")
	}
	if orphans > 0 {
		p.say(explain.Info, count(orphans, "anonymous volume is left", "anonymous volumes are left")+" unused", "Prune anonymous volumes afterwards to delete "+plural(orphans, "it", "them")+".")
	}
	byProject := map[string]int{}
	for _, c := range cs {
		if pr := engine.ProjectOf(c); pr != "" {
			byProject[pr]++
		}
	}
	if n := len(byProject); n > 0 {
		var ns []string
		for _, pr := range engine.Projects(cs) {
			ns = append(ns, pr.Name)
		}
		p.say(explain.Info, "Some belong to "+plural(n, "the compose project ", "compose projects ")+Names(ns), "docker compose up makes them again; docker compose start no longer can.")
	}
}

func (p *Plan) networks(s State, gone map[string]bool) {
	used := map[string]bool{}
	for _, c := range s.Snap.Containers {
		if gone[c.ID] || c.Inspect == nil {
			continue
		}
		for n := range c.Inspect.NetworkSettings.Networks {
			used[n] = true
		}
		used[c.Inspect.HostConfig.NetworkMode] = true
	}
	n := 0
	for _, net := range s.Networks {
		if net.Predefined() || used[net.Name] || net.Scope == "swarm" {
			continue
		}
		n++
		p.Ops = append(p.Ops, engine.Op{Verb: engine.Remove, Kind: engine.KindNetwork, ID: net.ID, Name: net.Name})
		p.Items = append(p.Items, Item{Kind: engine.KindNetwork, Name: net.Name, Note: net.Driver})
	}
	if n > 0 {
		p.say(explain.Info, count(n, "network no container uses goes", "networks no container uses go"), "They take no disk, only a bridge and an address range each.")
	}
}

func (p *Plan) images(s State, gone map[string]bool, all bool) {
	if s.Disk == nil {
		return
	}
	n, built := 0, 0
	var its []Item
	for _, im := range s.Disk.Images {
		tagged := len(imageTags(im)) > 0
		if (tagged && !all) || len(s.using(im, gone)) > 0 {
			continue
		}
		n++
		if tagged && len(im.RepoDigests) == 0 {
			built++
		}
		p.Ops = append(p.Ops, imageOps(im)...)
		it := Item{Kind: engine.KindImage, Name: im.Name(), Size: s.unique(im.ID)}
		if !tagged {
			it.Note = "untagged"
		}
		its = append(its, it)
	}
	if n == 0 {
		return
	}
	sortBySize(its)
	p.Items = append(p.Items, its...)
	if all {
		p.say(explain.Warn, count(n, "image no container uses goes", "images no container uses go"),
			"Those that came from a registry are pulled again when needed, which takes time and a network.")
		if built > 0 {
			p.say(explain.Warn, count(built, "of them was built here", "of them were built here"), "Only a Dockerfile and its build context can make "+plural(built, "it", "them")+" again.")
		}
		return
	}
	p.say(explain.Info, count(n, "untagged image goes", "untagged images go"),
		"A newer image took "+plural(n, "its name, or it was", "their names, or they were")+" built without one, and no container uses "+plural(n, "it", "them")+".")
}

func (p *Plan) volumes(s State, named bool) {
	if s.Disk == nil {
		return
	}
	var bytes int64
	var lost []string
	n := 0
	for _, v := range s.Disk.Volumes {
		if (!named && !Anonymous(v.Name)) || len(s.mounting(v.Name, nil)) > 0 {
			continue
		}
		n++
		it := s.volumeItem(v)
		p.Ops = append(p.Ops, volumeOp(v))
		p.Items = append(p.Items, it)
		if it.Lost {
			p.Loses = true
			bytes += max(it.Size, 0)
		}
	}
	sortBySize(p.Items)
	for _, it := range p.Items { // the largest first
		if it.Lost && it.Note != "anonymous" {
			lost = append(lost, it.Name)
		}
	}
	if n == 0 {
		return
	}
	if p.Loses {
		title := format.Bytes(uint64(bytes)) + " of data is deleted for good"
		detail := "A volume is the only copy of what containers stored in it: no image or Dockerfile can make it again."
		if len(lost) > 0 {
			detail = "That includes " + Names(lost) + ". " + detail
		}
		p.say(explain.Bad, title, detail)
	}
	p.say(explain.Info, count(n, "volume no container mounts goes", "volumes no container mounts go"),
		"Unused means no container exists that mounts it, not that nobody wants it: after docker compose down, a project's volumes are all unused.")
}

func (p *Plan) cache(s State) {
	if s.Disk == nil {
		return
	}
	size, n := CacheSize(s.Disk)
	if n == 0 {
		return
	}
	p.Ops = append(p.Ops, engine.Op{Verb: engine.Remove, Kind: engine.KindCache, Name: "the build cache"})
	p.Items = append(p.Items, Item{Kind: engine.KindCache, Name: count(n, "entry", "entries"), Size: size})
	p.say(explain.Info, "The next build of each image starts from nothing", "The cache holds the result of every build step, so an unchanged step is not run again. Images already built keep working.")
}

// CacheSize is what pruning the build cache would free, and its entries:
// those no build is using now.
func CacheSize(du *docker.DiskUsage) (size int64, n int) {
	for _, b := range du.BuildCache {
		if b.InUse {
			continue
		}
		n++
		if !b.Shared { // shared with an image, which keeps the layer
			size += b.Size
		}
	}
	return size, n
}
