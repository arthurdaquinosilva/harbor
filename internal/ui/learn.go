package ui

import "github.com/arthurdaquinosilva/tuikit/learn"

// topics explain what harbor shows. Each names its exact source, so a
// curious reader can go and look.
var topics = []learn.Topic{
	{
		Title:  "A container is a process, not a VM",
		Source: "clone(2) namespaces · cgroups · overlayfs",
		Body: []string{
			"A container is ordinary processes that the kernel shows a private view of the system: their own PID numbers, hostname, network interfaces and mounts (namespaces), with limits on how much CPU and memory they may use (cgroups), on top of a filesystem stacked from read-only image layers plus one writable layer (overlayfs). There is no second kernel. That is why containers start in milliseconds, and why their processes also appear in the host's process list.",
		},
	},
	{
		Title:  "Where harbor's data comes from",
		Source: "Docker Engine API over /var/run/docker.sock",
		Body: []string{
			"The docker command is itself only a client: it sends HTTP requests to the Docker daemon over a Unix socket. harbor speaks the same API. On a Mac, the daemon runs inside a Linux virtual machine (Docker Desktop, colima, OrbStack), so the containers' resource numbers describe that VM, not your Mac.",
		},
	},
}
