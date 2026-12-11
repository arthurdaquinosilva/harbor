# harbor

A terminal UI for Docker that explains what it shows: every container's CPU, memory against its limit, CPU
throttling, network and disk, live; logs that follow and filter; a shell inside any container; image layers with the
Dockerfile step that made each one; and, when a container dies or keeps restarting, why.

![Containers](docs/containers.svg)

harbor shares its look with [pulse](https://github.com/arthurdaquinosilva/pulse) through
[tuikit](https://github.com/arthurdaquinosilva/tuikit).

```sh
make run          # build and start; finds your engine as the docker command would
harbor --demo     # a made-up engine, to look around without Docker
harbor doctor     # how harbor finds the engine, step by step
```

tuikit is a private module for now: you need read access to it (the Makefile sets `GOPRIVATE`).

## What it shows

| View           | What you see                                                                                              |
|----------------|-----------------------------------------------------------------------------------------------------------|
| **Containers** | Every container with CPU, memory against its limit, network and disk I/O, ports and status. The selected one gets live cards: CPU (with throttling), memory, network, disk. |
| **Details**    | `enter`: its configuration (limits, ports, mounts, PIDs inside and out) and *What happened*: the meaning of its exit code, OOM kills, crash loops, throttling, health, with its recent events. `l` logs (follow, filter, stderr marked), `i` the raw inspect JSON, `e` a shell. |
| **Images**     | Images by size; for the selected one, its build steps in Dockerfile order with the bytes each layer adds.  |
| **Volumes**    | What Docker stores on the engine's disk (image layers, containers, volumes, build cache) and which containers mount each volume. |
| **Events**     | The engine's event stream, each event explained.                                                          |
| **Learn**      | Namespaces, cgroups, quotas and throttling, the OOM killer, exit codes, restart back-off, overlayfs, port publishing, and why the numbers on a Mac describe a Linux VM. |

![Why a container keeps restarting](docs/detail.svg)

## Recording

A crash loop at 3 a.m. or a CPU spike during a deploy is gone by the time you look. Record it, and replay it later
or on another machine:

```sh
harbor record --duration 30m incident.harbor   # without the UI, until ctrl+c or 30 minutes
harbor --record incident.harbor                # while you watch
harbor replay incident.harbor                  # space pauses, + and - change the speed
```

A recording keeps what the engine answered, with the time it answered (containers, stats, inspect, events, images,
disk usage), gzip-compressed: about 10 MB an hour for a dozen containers at the default interval. A replay feeds the
same views and explanations as a live engine, at the recorded times. Logs are not recorded, and a replay cannot start
or stop anything. A recording cut short (harbor killed, the machine crashed) plays back up to its last answer.

## How it works

The `docker` command is only a client of the Docker Engine API, which the daemon serves over a Unix socket. harbor
speaks that API directly (`internal/docker`, no Docker SDK), so it works with Docker Engine, Docker Desktop, colima,
OrbStack, Rancher Desktop and Podman's compatible socket. It looks for the socket where the docker command would:
`--host`, `DOCKER_HOST`, the current `docker context`, then each engine's default path.

As in pulse, reading and computing are separate: a Source reads cumulative counters (the cgroup's CPU nanoseconds,
bytes sent, bytes written), and the Sampler (`internal/engine`) divides the differences between two readings by the
time between them. Memory is the cgroup's usage minus inactive page cache, as `docker stats` computes it. Throttling
is the fraction of CFS periods in which the container ran out of quota. `internal/explain` turns exit codes, the
OOM flag, restart counts and events into sentences.

Engines serving the same API still differ: Podman reports no CPU throttling and no memory breakdown, and restarts
crashing containers without Docker's back-off. Older Linux hosts use cgroup v1, whose files have other names
(`cpu.cfs_quota_us` for `cpu.max`). harbor names the engine in its header and words its explanations for it.

On a Mac, the engine runs in a Linux VM: the CPU count, memory and disk harbor shows are the VM's, not the Mac's. The
Learn view explains why.

## Developing

```sh
make check          # gofmt, vet, tests: every screen at every size in every theme
make race           # tests with the race detector
make fuzz           # fuzz the log reader, sanitize and the other parsers
make test-linux     # the suite on Linux, then live tests against the engine's default socket
make podman-fixtures test-podman  # live tests against Podman's Docker-compatible API
make cgroupv1-vm test-cgroupv1    # live tests on a cgroup v1 kernel, in a lima VM
make frames         # print every screen as text, from the demo engine
make screenshots    # regenerate docs/*.svg from the demo engine
make fixtures       # start test containers: throttled, OOM-looping, published port, disk traffic, failed
make live-frames    # print frames rendered from your real engine
make fixtures-clean # remove the test containers
make install        # the binary and man page under /usr/local (PREFIX=…)
make dist           # static binaries for Linux and macOS, amd64 and arm64
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for how the code is laid out, and [SECURITY.md](SECURITY.md) for what harbor
treats as hostile.

`harbor --debug FILE` logs every API request with its status and duration.
