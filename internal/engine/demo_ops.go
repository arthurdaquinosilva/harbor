package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

// The demo's operations change it, and refuse what an engine refuses, so
// that everything harbor can do can be tried on it.

func conflict(format string, a ...any) error {
	return &docker.APIError{Status: 409, Message: fmt.Sprintf(format, a...)}
}

func notFound(format string, a ...any) error {
	return &docker.APIError{Status: 404, Message: fmt.Sprintf(format, a...)}
}

func (d *Demo) mounting(volume string) []string {
	var out []string
	for _, c := range d.conts {
		for _, m := range c.mounts {
			if m.Name == volume {
				out = append(out, c.name)
			}
		}
	}
	return out
}

// emit tells every event stream that something happened.
func (d *Demo) emit(typ, action, id, name string, attrs ...string) {
	now := d.now()
	e := docker.Event{Type: typ, Action: action, Time: now.Unix(), TimeNano: now.UnixNano()}
	e.Actor.ID = id
	e.Actor.Attributes = map[string]string{"name": name}
	for i := 0; i+1 < len(attrs); i += 2 {
		e.Actor.Attributes[attrs[i]] = attrs[i+1]
	}
	for _, s := range d.subs {
		select {
		case s <- e:
		default: // nobody is reading it
		}
	}
}

// Networks implements Source.
func (d *Demo) Networks(context.Context) ([]docker.Network, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.nets), nil
}

// Do implements Source.
func (d *Demo) Do(_ context.Context, op Op) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch op.Kind {
	case KindContainer:
		return 0, d.doContainer(op)
	case KindImage:
		i := slices.IndexFunc(d.images, func(im demoImage) bool { return im.name == op.ID || "sha256:"+imageID(im.name) == op.ID })
		if i < 0 {
			return 0, notFound("No such image: %s", op.ID)
		}
		for _, c := range d.conts {
			if c.image == d.images[i].name {
				return 0, conflict("conflict: unable to delete %s: container %s is using it", op.ID, c.name)
			}
		}
		d.images = slices.Delete(d.images, i, i+1)
		d.emit("image", "delete", op.ID, op.ID)
	case KindVolume:
		if used := d.mounting(op.ID); len(used) > 0 {
			return 0, conflict("remove %s: volume is in use - [%s]", op.ID, strings.Join(used, ", "))
		}
		n := len(d.vols)
		d.vols = slices.DeleteFunc(d.vols, func(v demoVolume) bool { return v.name == op.ID })
		if len(d.vols) == n {
			return 0, notFound("get %s: no such volume", op.ID)
		}
		d.emit("volume", "destroy", op.ID, op.ID)
	case KindNetwork:
		for _, n := range d.nets {
			if n.ID != op.ID {
				continue
			}
			for _, c := range d.conts {
				if c.project != "" && c.project == n.Labels[LabelProject] {
					return 0, conflict("error while removing network: network %s has active endpoints", n.Name)
				}
			}
			d.emit("network", "destroy", n.ID, n.Name)
		}
		d.nets = slices.DeleteFunc(d.nets, func(n docker.Network) bool { return n.ID == op.ID })
	case KindCache:
		freed := d.cache
		d.cache = 0
		return freed, nil
	}
	return 0, nil
}

func (d *Demo) doContainer(op Op) error {
	c := d.find(op.ID)
	if c == nil {
		return notFound("No such container: %s", op.ID)
	}
	id := c.id + strings.Repeat("0", 60)
	since := d.now().Sub(d.start) // created and finished count back from the demo's start
	stop := func(code int) {
		c.state, c.exit, c.oom, c.finished = "exited", code, false, -since
		d.emit("container", "die", id, c.name, "exitCode", fmt.Sprint(code), "image", c.image)
	}
	start := func() {
		c.state, c.exit, c.created = "running", 0, -since
		d.emit("container", "start", id, c.name, "image", c.image)
	}
	alive := c.state != "exited" && c.state != "created"
	switch op.Verb {
	case Start:
		if !alive {
			start()
		}
	case Stop:
		if alive {
			stop(143)
		}
	case Kill:
		if !alive {
			return conflict("cannot kill container: %s: container is not running", c.name)
		}
		d.emit("container", "kill", id, c.name, "signal", "9", "image", c.image)
		stop(137)
	case Restart:
		if alive {
			stop(143)
		}
		start()
		d.emit("container", "restart", id, c.name, "image", c.image)
	case Pause:
		c.state = "paused"
		d.emit("container", "pause", id, c.name, "image", c.image)
	case Update:
		if l := op.Limits; l.NanoCPUs > 0 {
			c.cpuLimit = float64(l.NanoCPUs) / 1e9
		}
		if l := op.Limits; l.Memory > 0 {
			c.memLimit = uint64(l.Memory)
		}
		d.emit("container", "update", id, c.name, "image", c.image)
	case Unpause:
		c.state = "running"
		d.emit("container", "unpause", id, c.name, "image", c.image)
	case Remove:
		if alive {
			return conflict("cannot remove container %q: container is running: stop the container before removing or force remove", c.name)
		}
		if op.AnonVolumes {
			for _, m := range c.mounts {
				if len(m.Name) == 64 {
					d.vols = slices.DeleteFunc(d.vols, func(v demoVolume) bool { return v.name == m.Name })
				}
			}
		}
		d.conts = slices.DeleteFunc(d.conts, func(o *demoContainer) bool { return o == c })
		d.emit("container", "destroy", id, c.name, "image", c.image)
	default:
		return fmt.Errorf("unknown action %q", op.Verb)
	}
	return nil
}

// Pull implements Source: every image exists, and comes in three layers.
func (d *Demo) Pull(ctx context.Context, ref string, progress func(docker.PullProgress)) error {
	if !strings.Contains(ref, ":") {
		ref += ":latest"
	}
	const total = 48 * mb
	for done := int64(0); done <= total; done += 8 * mb {
		progress(docker.PullProgress{Status: "Downloading", Done: done, Total: total, Layers: 3, LayersDone: int(done / (total / 3))})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !slices.ContainsFunc(d.images, func(im demoImage) bool { return im.name == ref }) {
		d.images = append(d.images, demoImage{ref, total, time.Minute, []docker.HistoryItem{
			step(total, "# made up by the demo for "+ref), step(0, "CMD [\"sh\"]"),
		}})
	}
	d.emit("image", "pull", ref, ref)
	return nil
}
