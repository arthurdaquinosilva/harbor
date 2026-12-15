# harbor

A terminal UI for Docker that explains what it shows: every container's CPU, memory against its limit, CPU
throttling, network and disk, live; logs that follow and filter; a shell inside any container; image layers with the
Dockerfile step that made each one; and, when a container dies or keeps restarting, why. Before it removes anything,
it shows what goes, what stays, and how much disk that frees.

![Containers](docs/containers.svg)

harbor shares its look with [pulse](https://github.com/arthurdaquinosilva/pulse) through
[tuikit](https://github.com/arthurdaquinosilva/tuikit).

```sh
harbor            # finds your engine as the docker command would
harbor --demo     # a made-up engine, to look around without Docker
harbor why api    # why a container died, restarts or is slow, without the UI
harbor doctor     # how harbor finds the engine, step by step
harbor --host ssh://user@server   # another machine's engine
```

## Installing

With Homebrew, on macOS or Linux:

```sh
brew tap arthurdaquinosilva/tap
brew trust arthurdaquinosilva/tap     # Homebrew 7 asks before loading a third-party tap
brew install harbor
```

Or download a binary from the [releases](https://github.com/arthurdaquinosilva/harbor/releases) (static, for macOS and
Linux on Intel and ARM; `SHA256SUMS` lists their checksums).

From source, with Go 1.21 or newer, which downloads the toolchain harbor asks for by itself. Build as yourself, then
install with sudo, which only copies files:

```sh
make && sudo make install         # /usr/local/bin/harbor and its man page
make install PREFIX=~/.local      # or without sudo, if ~/.local/bin is on your PATH
```

### Engines

| Engine                                        | Tested                                                          |
|-----------------------------------------------|-----------------------------------------------------------------|
| Docker Engine 29 (Linux, and colima on a Mac) | Yes                                                             |
| Docker Engine 26 on cgroup v1 (Ubuntu 20.04)  | Yes                                                             |
| Podman 6                                      | Yes                                                             |
| Docker Desktop, OrbStack, Rancher Desktop     | Not yet: harbor looks for their sockets, and they serve the same API |

If yours does not work, `harbor doctor` says what harbor tried; please open an issue with what it prints.

## What it shows

| View           | What you see                                                                                              |
|----------------|-----------------------------------------------------------------------------------------------------------|
| **Containers** | Every container with CPU, memory against its limit, network and disk I/O, ports and status, under their compose project. *What's happening* says in a sentence each what needs attention, and `w` explains it. The selected container gets live cards: CPU (with throttling), memory, network, disk; a project, its totals and start order. |
| **Details**    | `enter`: its configuration (limits, ports, mounts, PIDs inside and out) and *What happened*: the meaning of its exit code, OOM kills, crash loops, throttling, health, with its recent events. `l` logs (follow, filter, stderr marked), `n` what is inside, `i` the raw inspect JSON, `e` a shell. |
| **Images**     | Images by size; for the selected one, its build steps in Dockerfile order with the bytes each layer adds, and which of them other images share. |
| **Volumes**    | What Docker stores on the engine's disk (image layers, containers, volumes, build cache) and which containers mount each volume. |
| **Networks**   | A map of each network: its containers, their addresses, the ports that reach them from outside, and which are on other networks too. And what that means: who can reach whom, and by what name. |
| **Events**     | The engine's event stream, each event explained.                                                          |
| **Learn**      | Namespaces, cgroups, quotas and throttling, the OOM killer, exit codes, restart back-off, overlayfs, networks, port publishing, and why the numbers on a Mac describe a Linux VM. |

![Why a container keeps restarting](docs/detail.svg)

`ctrl+p` finds any command by name, and any container or project: type `logs save`, or part of a container's name.

![The command palette](docs/palette.svg)

## Logs

`l` follows a container's log, or on a project's line, all of its containers' merged by time. `/` keeps only the lines
with some text; `s` searches instead, keeping what is around each match, and `n` and `N` go from one to the next. `t`
changes the timestamps, `S` saves the lines to a new file, and `y` copies the ones on screen. harbor holds the newest
5000 lines, which is what these work on.

![Searching a log](docs/search.svg)

## Looking inside

`n` opens a container up, without a shell and whether or not its image has `ps`:

![Inside a container](docs/inside.svg)

- **Processes**, as a tree, with the CPU and memory of each.
- **Changed files**: what it wrote on top of its image, outside its volumes, which is what removing it would delete.
- **Health check**: the command, and its last results with what it printed.
- **Environment**: what was set when it was created, apart from what its image sets. Values that look like secrets are
  hidden, here and in `i`, until you press `v`. harbor goes by names (`…_PASSWORD`, `…_TOKEN`) and passwords in URLs,
  so a secret under a plain name is shown.

![Networks](docs/networks.svg)

## Files

`b` browses a container's files, starting in its working directory: `enter` opens a directory or shows a text file, `←`
goes up, and `S` saves a file to your machine, or a directory as a tar. It works for stopped containers and for images
without a shell. Where the container has an `ls`, harbor runs it for the names; otherwise it reads the directory as an
archive, and says so when that is too large to list in full.

![A container's files](docs/files.svg)

## Changing things

`d` removes what is selected, `P` prunes what nothing uses, `p` in Images pulls, and `x`, `r`, `p` and `K` stop, start,
restart, pause and kill containers. On a compose project's line, `x` stops, starts, restarts or takes down all of it,
in the order its `depends_on` sets, and `l` merges its logs by time.

![What removing would do](docs/plan.svg)

A removal first answers *What will this do?*: each thing that goes with its size, what stays, the ports that stop
answering, the services that depend on it, and the docker command that does the same. Then:

- **Nothing is ever forced.** harbor removes exactly what it listed, one by one. Where something came into use since
  you looked, that step is refused and nothing is lost.
- **Deleting data for good takes another key**, `y` instead of `enter`: a volume is the only copy of what is in it.
- **Sizes are as sure as the engine lets them be**: "at least" when images share layers with each other, "up to" when
  the build cache may keep some. `make test-sandbox` compares each promise with what a real engine then freed.

### Limits

`u` changes a running container's CPU and memory limits: write them like `1.5 cpus, 1g`. The preview says what that
means for what it uses now, and nothing restarts. Engines accept a memory limit below what a container is using, and the
kernel then kills it on the spot; harbor refuses to ask for that.

![New limits](docs/limits.svg)

## Why, without the UI

```sh
harbor why api      # why it died, restarts or is slow, with its last events and log lines
harbor why          # what needs attention across all containers
```

It exits 0 when nothing is wrong, 1 when something is and 2 when it cannot tell, so a script can ask too.

## Rewind

Something happened and you looked too late? `[` and `]` step back and forward through the last half hour, and `{` and
`}` jump between the moments something went wrong. Containers, graphs, *What's happening*, events and logs all show
that moment; `esc` returns to now.

![Rewind](docs/rewind.svg)

`--rewind` changes how much is kept.

## Recording

A crash loop at 3 a.m. or a CPU spike during a deploy is gone by the time you look. Record it, and replay it later
or on another machine:

```sh
harbor record --duration 30m incident.harbor   # without the UI, until ctrl+c or 30 minutes
harbor --record incident.harbor                # while you watch
harbor replay incident.harbor                  # space pauses, + and - change the speed
```

A recording keeps what the engine answered, with the time it answered (containers, stats, inspect, events, images,
networks, disk usage), gzip-compressed: about 10 MB an hour for a dozen containers at the default interval. A replay feeds the
same views and explanations as a live engine, at the recorded times. Logs, processes and changed files are not recorded, and a replay cannot start
or stop anything. A recording cut short (harbor killed, the machine crashed) plays back up to its last answer.

## Engines on other machines

`--host ssh://user@server` (or `DOCKER_HOST`, or a docker context with such an address) watches another machine's
engine. harbor runs your own `ssh` once and carries everything over that connection, so `~/.ssh/config`, your keys and
known hosts apply, and the other machine needs nothing but its engine. ssh cannot ask questions inside harbor: use a
key, in `ssh-agent` if it has a passphrase, and connect once by hand to accept the host's key. For an engine whose
socket is elsewhere, add its path: `ssh://user@server/run/podman/podman.sock`.

When the engine you chose is on another machine and does not answer, harbor says so, and does not look for one on yours.

## Settings

```sh
harbor config --init                 # ~/.config/harbor/config.toml, with every setting explained
eval "$(harbor completion bash)"     # in ~/.bashrc; also zsh and fish
```

harbor starts in the view, sort and grouping you left it with, unless the settings file or a flag says otherwise
(`--no-state` ignores both the last session and this one). If it ever crashes, it leaves a report under
`~/.local/state/harbor` and says where; nothing is sent anywhere.

## How it works

The `docker` command is only a client of the Docker Engine API, which the daemon serves over a Unix socket. harbor
speaks that API directly (`internal/docker`, no Docker SDK), which Podman and the desktop engines serve too. It looks for the socket where the docker command would:
`--host`, `DOCKER_HOST`, the current `docker context`, then each engine's default path.

As in pulse, reading and computing are separate: a Source reads cumulative counters (the cgroup's CPU nanoseconds,
bytes sent, bytes written), and the Sampler (`internal/engine`) divides the differences between two readings by the
time between them. Memory is the cgroup's usage minus inactive page cache, as `docker stats` computes it. Throttling
is the fraction of CFS periods in which the container ran out of quota. `internal/explain` turns exit codes, the
OOM flag, restart counts and events into sentences.

Engines serving the same API still differ: Podman reports no CPU throttling and no memory breakdown, and restarts
crashing containers without Docker's back-off. Older Linux hosts use cgroup v1, whose files have other names
(`cpu.cfs_quota_us` for `cpu.max`). harbor names the engine in its header and words its explanations for it.

harbor is light: watching 150 containers takes about 1% of one CPU and 5 MB of heap, and rewind at
most 40 MB more (`make soak`).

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
make sandbox test-sandbox   # every removal and prune, against a Docker engine of its own in a container
make sandbox-podman test-sandbox  # the same against Podman (make sandbox-clean in between)
make crowd soak     # what harbor costs while it watches 150 containers in the sandbox
make bench          # how long a frame takes
make frames         # print every screen as text, from the demo engine
make screenshots    # regenerate docs/*.svg from the demo engine
make fixtures       # start test containers: throttled, OOM-looping, published port, disk traffic, failed
make live-frames    # print frames rendered from your real engine
make fixtures-clean # remove the test containers
make dist           # static binaries for Linux and macOS, amd64 and arm64, and SHA256SUMS
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for how the code is laid out, and [SECURITY.md](SECURITY.md) for what harbor
treats as hostile.

`harbor --debug FILE` logs every API request with its status and duration.
