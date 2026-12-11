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
			"The details screen shows both PIDs of the main process: the one the engine's machine knows it by, and 1, the one it sees inside its own PID namespace. PID 1 is special: when it exits, the kernel kills everything else in the namespace, which is why a container lives exactly as long as its main process.",
		},
	},
	{
		Title:  "Why the numbers on a Mac describe a Linux VM",
		Source: "GET /info: Name, OperatingSystem, NCPU, MemTotal",
		Body: []string{
			"Containers need a Linux kernel, so on macOS (and Windows) the engine runs inside a small Linux virtual machine: colima and Docker Desktop use Apple's Virtualization framework, OrbStack its own. The header shows that machine, not your Mac: its name, its CPU count and its memory. A container with no memory limit may use all of the VM's memory, which is less than the Mac's, and the VM in turn is one process on the Mac using some of the Mac's RAM.",
			"The same goes for disk: volumes and image layers live on the VM's virtual disk (one large file on the Mac), and paths like /var/lib/docker/volumes are inside the VM. colima and Docker Desktop mount your home directory into the VM so that bind mounts of your files work.",
		},
	},
	{
		Title:  "CPU: cores, quotas and throttling",
		Source: "cgroup v2 cpu.stat (usage_usec, nr_periods, nr_throttled) and cpu.max",
		Body: []string{
			"The kernel counts the CPU time each cgroup's processes use, in nanoseconds. harbor reads that counter every interval and divides the difference by the time between readings: 0.5 means half of one CPU's time, 2 means two CPUs busy, and the CPU column shows the same as a percentage, where 100% is one full CPU, like docker stats.",
			"--cpus 0.5 does not pin a container to half a core. It sets a quota in cpu.max: 50 ms of CPU time in every 100 ms period, spent on any CPUs. A busy container uses its 50 ms early in the period, then every thread waits until the next period starts. The kernel counts those periods as throttled, and harbor shows the fraction: a container throttled in most periods is slower than it needs to be, and shows it as latency, not as high CPU.",
			"user is time running the program's own code, kernel time spent in system calls on its behalf (I/O, networking, memory faults).",
		},
	},
	{
		Title:  "Memory: usage, cache and the OOM killer",
		Source: "cgroup v2 memory.current, memory.stat (anon, file, inactive_file), memory.max",
		Body: []string{
			"A cgroup is charged for its processes' own memory (anon: heaps, stacks) and for the page cache of files they read and write. The cache is reclaimable, so harbor shows usage minus inactive file cache, as docker stats does. That is the number that matters against the limit.",
			"--memory 64m sets memory.max. When the cgroup reaches it, the kernel first reclaims cache; if that is not enough, the OOM killer chooses the process using the most memory in the cgroup and kills it with SIGKILL. If that process was the container's main process, the container exits with code 137 and inspect says OOMKilled. With a restart policy it starts again, often to repeat the same fate: a crash loop.",
			"Without a limit, the only ceiling is the machine's memory, and the OOM killer then chooses among every process on it.",
		},
	},
	{
		Title:  "Exit codes",
		Source: "GET /containers/{id}/json: State.ExitCode, State.OOMKilled",
		Body: []string{
			"0 means success, and any other number below 126 is the program's own way to say it failed (usually 1). Docker itself uses 125 (could not run the container), 126 (command not executable) and 127 (command not found).",
			"Above 128, the process was killed by a signal, and the signal's number is the code minus 128: 137 is SIGKILL (9), 143 is SIGTERM (15), 139 is SIGSEGV (11), a crash. 137 with OOMKilled true is the out-of-memory killer; 137 without it is docker kill, or docker stop after the process ignored SIGTERM for 10 seconds.",
		},
	},
	{
		Title:  "Restart policies and crash loops",
		Source: "HostConfig.RestartPolicy · RestartCount",
		Body: []string{
			"With --restart on-failure, always or unless-stopped, the daemon starts the container's main process again each time it exits (on-failure: only with a non-zero code). It waits 100 ms before the first restart and doubles the wait each time, up to a minute, so a container that fails immediately does not spin the CPU. Once a run lasts 10 seconds the wait resets.",
			"RestartCount counts restarts of this container since it was created. The restarting state is the wait between two runs: no process exists then, so it has no CPU or memory to show.",
		},
	},
	{
		Title:  "Image layers and overlayfs",
		Source: "GET /images/{id}/history · storage driver overlay2 / overlayfs",
		Body: []string{
			"An image is a stack of read-only layers, each the set of files one build step added, changed or deleted. RUN, COPY and ADD create layers; ENV, CMD, EXPOSE, LABEL and the like only change the image's configuration, so they add 0 B. Layers are shared: ten images built FROM the same base store it once.",
			"A running container gets one more, writable, layer on top, and the kernel's overlay filesystem merges them into one directory tree. Changing a file from a lower layer first copies it up into the writable layer (copy-on-write), which is why writing to large image files is slow and why databases belong on volumes. Deleting a file in a later layer only hides it: the bytes still ship in the earlier layer, so clean up in the same RUN that made the mess.",
			"<missing> in the history's ID column is normal: images pulled from a registry carry the history of their build steps, but not the intermediate images, which only ever existed on the machine that built them.",
		},
	},
	{
		Title:  "Volumes and bind mounts",
		Source: "GET /system/df · Mounts",
		Body: []string{
			"A named volume is a directory Docker creates and manages under /var/lib/docker/volumes on the engine's machine, mounted into containers at a path you choose. It bypasses the layered filesystem, so writes are as fast as the disk, and it outlives the containers that use it. A bind mount (-v /path:/path) mounts a directory of the host instead.",
			"Anonymous volumes, named by 64 hex digits, come from an image's VOLUME instruction when no volume is given for that path. They are left behind when a container is removed without -v, and are the usual unused volumes. Measuring every volume's size means walking its files, so harbor measures when you open the Volumes view, or when you press r.",
		},
	},
	{
		Title:  "Port publishing: -p 8080:80",
		Source: "HostConfig.PortBindings · iptables DNAT · docker-proxy",
		Body: []string{
			"A container has its own network namespace: its own interfaces, its own localhost, an address on a private bridge network (172.17.0.0/16 by default). Its server listening on port 80 is reachable from other containers on that network, but not from the host's network.",
			"-p 8080:80 asks Docker to forward the host's port 8080 to the container's port 80: it adds a NAT rule (iptables DNAT) that rewrites the destination of incoming packets, and starts docker-proxy for traffic from the host itself. On a Mac there is one more hop: the engine's VM gets the connection, and colima, Docker Desktop or OrbStack forward the Mac's localhost:8080 into the VM.",
			"EXPOSE in a Dockerfile publishes nothing. It documents which ports the image listens on; harbor shows such ports as exposed, not published.",
		},
	},
	{
		Title:  "Logs and exec",
		Source: "GET /containers/{id}/logs · POST /containers/{id}/exec",
		Body: []string{
			"Whatever a container's main process writes to stdout and stderr, the daemon stores (with the default json-file driver, in a file on the engine's machine) and serves back. Without a TTY the two streams travel multiplexed in one HTTP response: each chunk carries an 8-byte header saying which stream it belongs to and how long it is. harbor marks stderr lines in red. Logging to files inside the container bypasses all of this.",
			"docker exec starts a new process inside an existing container: it joins the container's namespaces and cgroup (setns(2)), so it sees the same files, network and process list. harbor asks the daemon to upgrade the HTTP connection to a raw byte stream and wires your terminal to it, which is exactly what docker exec -it does.",
		},
	},
	{
		Title:  "Where harbor's data comes from",
		Source: "Docker Engine API over a Unix socket",
		Body: []string{
			"The docker command is itself only a client: it sends HTTP requests to the Docker daemon over a Unix socket. harbor speaks the same API, so it works with any engine that serves it: Docker Engine, Docker Desktop, colima, OrbStack, Rancher Desktop and Podman's compatible socket. harbor doctor shows which socket it found, and why it chose it.",
			"Engines that serve the same API still differ. Podman's compatible API leaves the CPU throttling counters at zero and sends no memory breakdown, so harbor shows a Podman container pinned at its quota as \"at its limit\" rather than throttled, and its memory including page cache. Podman also restarts a crashing container immediately, with none of Docker's growing delay, and sends no out-of-memory events (inspect still says OOMKilled).",
			"Access to that socket is root access to the engine's machine: anyone who can talk to it can start a privileged container that mounts the host's filesystem. Treat it like a root password.",
		},
	},
}
