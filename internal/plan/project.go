package plan

import (
	"slices"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/harbor/internal/explain"
)

// StopProject plans docker compose stop: each container before those it
// depends on.
func StopProject(s State, pr *engine.Project) Plan {
	p := Plan{Title: "Stop " + pr.Name, Command: "docker compose -p " + pr.Name + " stop", Done: "stopped " + pr.Name, Measured: true}
	order := pr.StartOrder()
	slices.Reverse(order)
	for _, c := range order {
		if !Alive(c) {
			continue
		}
		p.Ops = append(p.Ops, StopOps(c)...)
		p.Items = append(p.Items, Item{Kind: engine.KindContainer, Name: c.Name(), Note: c.State})
	}
	if len(p.Ops) == 0 {
		p.Blocked = "nothing in it is running"
	}
	p.stopPoints(pr, "Nothing is removed: the containers keep their files and start again as they were.")
	return p
}

func (p *Plan) stopPoints(pr *engine.Project, kept string) {
	p.say(explain.Info, "Dependents stop first", "In the reverse of the order its depends_on sets, so nothing loses a service it still needs. Each gets SIGTERM, then SIGKILL after its grace period.")
	if ports := published(pr.Containers); len(ports) > 0 {
		p.say(explain.Warn, Names(ports)+" will stop answering", "Its containers publish "+plural(len(ports), "this port", "these ports")+" on the engine's machine.")
	}
	if kept != "" {
		p.say(explain.Good, "It can be started again", kept)
	}
}

// StartProject plans docker compose start.
func StartProject(s State, pr *engine.Project) Plan {
	p := Plan{Title: "Start " + pr.Name, Command: "docker compose -p " + pr.Name + " start", Done: "started " + pr.Name, Measured: true}
	var healthy []string
	for _, c := range pr.StartOrder() {
		if Alive(c) || c.Labels[engine.LabelOneOff] == "True" {
			continue
		}
		p.Ops = append(p.Ops, startOp(c))
		p.Items = append(p.Items, Item{Kind: engine.KindContainer, Name: c.Name(), Note: c.State})
		for _, d := range engine.DependsOn(c) {
			if d.Condition == "service_healthy" && !slices.Contains(healthy, d.Service) {
				healthy = append(healthy, d.Service)
			}
		}
	}
	if len(p.Ops) == 0 {
		p.Blocked = "everything in it is running"
	}
	p.say(explain.Info, "Dependencies start first", "In the order its depends_on sets.")
	if len(healthy) > 0 {
		p.say(explain.Warn, "harbor does not wait for "+Names(healthy)+" to be healthy", "Compose would. A service that gives up when its dependency is not ready yet may exit, and need starting again.")
	}
	p.say(explain.Info, "The containers run as they were created", "Changes to the compose file since then need docker compose up.")
	return p
}

// RestartProject plans docker compose restart.
func RestartProject(s State, pr *engine.Project) Plan {
	p := Plan{Title: "Restart " + pr.Name, Command: "docker compose -p " + pr.Name + " restart", Done: "restarted " + pr.Name, Measured: true}
	for _, c := range pr.StartOrder() {
		if !Alive(c) {
			continue
		}
		p.Ops = append(p.Ops, engine.Op{Verb: engine.Restart, Kind: engine.KindContainer, ID: c.ID, Name: c.Name()})
		p.Items = append(p.Items, Item{Kind: engine.KindContainer, Name: c.Name(), Note: c.State})
	}
	if len(p.Ops) == 0 {
		p.Blocked = "nothing in it is running"
	}
	p.say(explain.Info, "One at a time, dependencies first", "Each stops and starts again before the next, so part of the project is down at any moment. Stopped containers stay stopped.")
	p.say(explain.Info, "The containers run as they were created", "Changes to the compose file since then need docker compose up.")
	return p
}

// DownProject plans docker compose down: containers and networks go,
// volumes and images stay.
func DownProject(s State, pr *engine.Project) Plan {
	p := Plan{Title: "Take " + pr.Name + " down", Command: "docker compose -p " + pr.Name + " down", Done: "took " + pr.Name + " down", Measured: s.Disk != nil}
	order := pr.StartOrder()
	slices.Reverse(order)
	running := 0
	named := map[string]bool{}
	var keep []string
	anon := 0
	for _, c := range order {
		if Alive(c) {
			running++
		}
		p.Ops = append(p.Ops, removeOps(c, false)...)
		p.Items = append(p.Items, containerItem(s, c))
		av, nv := volumesOf(c)
		anon += len(av)
		for _, v := range nv {
			if !named[v] {
				named[v] = true
				keep = append(keep, v)
			}
		}
	}
	for _, n := range s.Networks {
		if n.Labels[engine.LabelProject] == pr.Name {
			p.Ops = append(p.Ops, engine.Op{Verb: engine.Remove, Kind: engine.KindNetwork, ID: n.ID, Name: n.Name})
			p.Items = append(p.Items, Item{Kind: engine.KindNetwork, Name: n.Name, Note: n.Driver})
		}
	}
	title := count(len(order), "container goes", "containers go")
	if running > 0 {
		title += ", " + count(running, "of them running", "of them running")
	}
	p.say(explain.Warn, title,
		"With the files written inside them, and their logs.")
	if running > 0 {
		p.stopPoints(pr, "")
	}
	if len(keep) > 0 {
		slices.Sort(keep)
		p.say(explain.Good, Names(keep)+" "+plural(len(keep), "stays", "stay"), "Named volumes outlive the project: docker compose up mounts "+plural(len(keep), "it", "them")+" again with the data as it was.")
	}
	if anon > 0 {
		p.say(explain.Info, count(anon, "anonymous volume is left", "anonymous volumes are left")+" unused", "The next docker compose up makes new ones. Prune anonymous volumes to delete the old.")
	}
	if dir := pr.Dir(); dir != "" {
		p.say(explain.Info, "docker compose up makes it again", "From the compose file in "+dir+".")
	}
	return p
}
