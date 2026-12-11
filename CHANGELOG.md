# Changelog

All notable changes to harbor. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
versions follow [Semantic Versioning](https://semver.org/); below v1, minor versions may break the recording format.

## [Unreleased]

The first version.

### Added
- Containers: every container's CPU (user and kernel), CPU quota and throttling, memory against its limit, network
  and disk I/O, ports and status, with live cards for the selected one.
- Details: configuration, limits, ports, mounts and PIDs; *What happened*, which explains exit codes, OOM kills,
  crash loops, throttling and health from the container's state and events; logs that follow and filter; the raw
  inspect JSON; a shell inside the container.
- Images with the bytes each layer adds and the Dockerfile step that made it; volumes and disk usage; the event
  stream, each event explained; a Learn view.
- `harbor record`, `harbor --record` and `harbor replay`: save what the engine answers and play it back in the UI.
  Environment variable values are redacted in recordings.
- `harbor doctor`, `--debug`, `--demo`, `--host`, themes (dark, light, colorblind, mono).
- Engines: Docker Engine (tested on colima and Linux, and on a cgroup v1 kernel) and Podman 6 (tested), whose differences harbor names: no
  throttling counters, no memory breakdown, restarts without back-off. Docker Desktop, OrbStack and Rancher Desktop
  through socket discovery.
- A man page, `make install`, `make dist`.

### Security
- Text from the engine (names, commands, logs, health output) is stripped of terminal escape sequences, C1
  controls, invalid UTF-8 and bidirectional overrides before it is drawn.
- Log frames are read in pieces and lines over 64 KiB are split, so a misread or hostile log stream cannot make
  harbor allocate without bound.
