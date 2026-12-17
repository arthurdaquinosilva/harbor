# Changelog

All notable changes to harbor. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
versions follow [Semantic Versioning](https://semver.org/); below v1, minor versions may break the recording format.

## [Unreleased]

## [0.3.1] - 2026-12-17

### Fixed
- A space separates a sorted column's title from its arrow: `CPU ▼`, `MEMORY ▼`, `SIZE ▼`. The MEMORY column is two
  cells wider, so its title is no longer cut when the containers are sorted by memory.

## [0.3.0] - 2026-12-16

### Added
- `--cards filled` (or `cards = "filled"` in the settings) draws each card on a background barely off the terminal's,
  instead of a border, as in the sibling tools. Bordered stays the default.

## [0.2.1] - 2026-12-16

### Fixed
- A container's views could be reached only by keys that nothing on screen named. The strip of views now shows them
  (`o overview · l logs · n inside · b files · i inspect`) where there is room, `tab` and `shift+tab` go to the next
  and previous view, and a click on a name opens it. A narrow card no longer loses its own information to the strip.

## [0.2.0] - 2026-12-15

### Added
- `harbor why NAME`: why a container died, keeps restarting or is slow, with its last events and log lines, without
  the UI. Without a name, what needs attention across all of them. Its exit status says whether something is wrong.
- Files (`b`): browse a container's files, read text, and save a file or a directory to your machine, whether or not it
  runs or has a shell.
- Limits (`u`): change a container's CPU and memory limits without restarting it, after a preview. A memory limit that
  would make the kernel kill it at once is refused.
- The live tests ran on a cgroup v1 kernel again, with limits and files. fish completions were run for the first time.

## [0.1.0] - 2026-12-15

The first version.

### Added
- Containers: every container's CPU (user and kernel), CPU quota and throttling, memory against its limit, network
  and disk I/O, ports and status, with live cards for the selected one.
- Details: configuration, limits, ports, mounts and PIDs; *What happened*, which explains exit codes, OOM kills,
  crash loops, throttling and health from the container's state and events; logs that follow and filter; the raw
  inspect JSON; a shell inside the container.
- Images with the bytes each layer adds and the Dockerfile step that made it; volumes and disk usage; the event
  stream, each event explained; a Learn view.
- *What's happening*: what needs attention, in a sentence each, worst first; `w` opens the Learn page behind it.
- Inside a container (`n`): its processes as a tree, the files it changed on top of its image, its health check's last
  results, and its environment, with values that look like secrets hidden until `v`.
- Networks: a map of who is on each, with addresses and published ports, and what that means.
- Images: which layers, and how many bytes, an image shares with others.
- Logs: `s` searches, with `n` and `N` between matches; `t` changes the timestamps, `S` saves to a file, `y` copies.
- `ctrl+p`: find a command, a container or a project by name.
- Engines on other machines: `ssh://user@host` in `--host`, `DOCKER_HOST` and docker contexts.
- A settings file (`harbor config --init`), the last session restored at startup, shell completions, crash reports.
- Rewind: `[` `]` step back through the last half hour, `{` `}` jump between the moments something went wrong.
- Removing containers, images, volumes and networks, and pruning, each after a preview of what goes, what stays and what it
  frees. Nothing is forced, and deleting data for good takes `y` instead of `enter`. Pulling images; killing.
- Compose projects: containers grouped under them, with totals and start order; stop, start, restart and take down a
  whole project; its logs merged by time. Logs go on when a container restarts.
- `harbor record`, `harbor --record` and `harbor replay`: save what the engine answers and play it back in the UI.
  Environment variable values and build arguments are redacted in recordings, which never replace an existing file.
- `harbor doctor`, `--debug`, `--demo`, `--host`, themes (dark, light, colorblind, mono).
- Engines: Docker Engine and Podman 6, whose differences harbor names: no throttling counters, no memory breakdown,
  restarts without back-off. harbor looks for the sockets of Docker Desktop, OrbStack and Rancher Desktop too, but has
  not been tested with them yet.
- Static binaries for macOS and Linux, a Homebrew formula, a man page.

### Security
- Text from the engine (names, commands, logs, health output) is stripped of terminal escape sequences, C1
  controls, invalid UTF-8 and bidirectional overrides before it is drawn.
- Log frames are read in pieces and lines over 64 KiB are split, so a misread or hostile log stream cannot make
  harbor allocate without bound.
