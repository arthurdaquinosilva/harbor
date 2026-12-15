package explain

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

// DefaultNetwork reports whether n is where containers go when they ask
// for no network: the one without names.
func DefaultNetwork(n docker.Network) bool { return n.Name == "bridge" || n.Name == "podman" }

// Network lists what being on n means for its containers, most important
// first.
func Network(n docker.Network, s *engine.Snapshot) []Finding {
	on := s.OnNetwork(n.Name)
	var out []Finding
	add := func(l Level, title, detail string) {
		out = append(out, Finding{Level: l, Title: title, Detail: detail})
	}
	machine := s.Info.Name
	if machine == "" {
		machine = "the engine's machine"
	}

	switch n.Driver {
	case "host":
		add(Info, "The machine's own network, not a separate one", "A container here (--network host) has no network namespace of its own: it listens directly on "+machine+"'s addresses, sees all of its interfaces, and -p means nothing.")
		return out
	case "null":
		add(Info, "No network", "A container here (--network none) has only its loopback interface: it reaches nothing, and nothing reaches it.")
		return out
	}

	if n.Internal {
		add(Good, "No way out", "It is internal: its containers reach each other, but not the internet, and a port published with -p is not reachable through it. What nobody outside should reach, such as a database, belongs on one.")
	}
	if DefaultNetwork(n) {
		add(Warn, "No names here: only IP addresses", "This is the default network, where containers go that ask for none, and it has no DNS. On a network of your own (docker network create, or any compose project) containers find each other by name.")
	} else {
		example := ""
		for _, c := range on {
			if e := c.Inspect.NetworkSettings.Networks[n.Name]; e.IPAddress != "" {
				example = ": " + c.Name() + " is " + e.IPAddress + " now, and may be another address after a restart, so use the name"
				break
			}
		}
		add(Good, "Its containers find each other by name", "The engine answers DNS for them"+example+". They reach every port of each other, published or not: -p is only for traffic from outside.")
	}

	// Ports open beyond the machine itself.
	if !n.Internal {
		var open []string
		for _, c := range on {
			for _, p := range c.Ports {
				if p.PublicPort != 0 && !strings.HasPrefix(p.IP, "127.") && p.IP != "::1" && !slices.Contains(open, c.Name()) {
					open = append(open, c.Name())
				}
			}
		}
		if len(open) > 0 {
			sort.Strings(open)
			add(Info, And(open)+" can be reached from other machines", "A port published without an address listens on every one the machine has. To keep it to yourself, name one: -p 127.0.0.1:8080:80.")
		}
	}

	var both []string
	others := map[string]bool{}
	for _, c := range on {
		if len(c.Inspect.NetworkSettings.Networks) < 2 {
			continue
		}
		both = append(both, c.Name())
		for o := range c.Inspect.NetworkSettings.Networks {
			if o != n.Name {
				others[o] = true
			}
		}
	}
	if len(both) > 0 && len(both) < len(on) {
		var names []string
		for o := range others {
			names = append(names, o)
		}
		sort.Strings(names)
		add(Info, "Only "+And(both)+" also reach "+And(names), "Networks keep containers apart: the rest here cannot reach what is only there.")
	}
	if len(on) == 0 {
		add(Info, "No container is on it", "It takes no disk, only a bridge on "+machine+" and a range of addresses.")
	}
	return out
}

// And joins names as a sentence does, naming at most four.
func And(names []string) string {
	switch n := len(names); {
	case n == 0:
		return ""
	case n == 1:
		return names[0]
	case n <= 4:
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	default:
		return strings.Join(names[:3], ", ") + fmt.Sprintf(" and %d more", n-3)
	}
}
