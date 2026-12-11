# harbor

A terminal UI for Docker, sibling of pulse (../pulse), built on tuikit (../tuikit). It must look and behave like
pulse: follow tuikit's DESIGN.md, and put shared UI changes in tuikit, not here.

## Goal

What harbor should do, as agreed when it was planned (2026-12-11):

- Per-container CPU, memory against its limit, CPU throttling, network and disk, live, in pulse's card style.
- Logs that follow and filter, exec into a shell, inspect.
- Image layers: the size each layer adds and the Dockerfile instruction that made it.
- Explain events: why a container was OOM-killed or restarted.
- A Learn view: namespaces, cgroups, overlayfs, port publishing (-p 8080:80), and why numbers on a Mac describe the
  Linux VM, not the Mac.
- Talk to the Docker Engine API over its Unix socket (works with Docker Desktop, colima, OrbStack, Podman).

pulse already has cgroup parsing (internal/linux/cgroup.go), a Source/Sampler split (sources read cumulative
counters, the sampler does the math), record/replay, `doctor` and `--debug`: reuse those ideas, and move code to
tuikit or a shared module if both apps need it.

## Working here

- `make check` before committing; `make frames` to look at every view as text.
- Every view must fill every size in every theme (`frametest`), and mono must stay readable.
- Docker for testing: colima is installed; it only shares $HOME with its VM.
- tuikit is private: the Makefile sets GOPRIVATE.
