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

## Layout

- `internal/docker`: the Engine API client (socket discovery, logs demultiplexing, exec over a hijacked connection,
  `ssh.go`: another machine's engine through the user's own ssh). Types hold only the fields harbor uses.
- `internal/config`: the settings file and the remembered session, as in pulse.
- `internal/engine`: Source (reads) and Sampler (rates), plus `Demo`, the made-up engine behind tests, screenshots
  and `--demo`. Keep Demo realistic: tests and docs/*.svg depend on it.
- `internal/explain`: exit codes, OOM, restarts, events into sentences. No UI code.
- `internal/plan`: what an operation would do, before it is done: the steps, what goes and stays, what it frees. No UI
  code, and no guesses: `make test-sandbox` compares its promises with a real engine.
- `internal/record`: recordings (the engine's answers, with times; env values redacted) and `Player`, which replays
  one as a Source, streaming it so memory does not grow with its length.
- `internal/ui`: views. `rewind.go` keeps past readings in memory; its timeline is tuikit's `chrome.Timeline`.
  `theme.go` says what each colour means; keep it true.

## Working here

- `make check` before committing; `make frames` to look at every view as text; `make screenshots` after visual
  changes, and look at them.
- `make fixtures` starts test containers (throttled, OOM loop, published port, disk traffic, failed run);
  `make live-frames` renders from the real engine. Real engines find bugs the demo cannot (multi-line commands,
  digests as tags): check both.
- Environment values are shown through `explain.MaskEnv`, and recorded only redacted, wherever they come from: inspect,
  an image's config, or its history (`ENV`, build arguments).
- A view's answer can arrive before the first reading (a remembered tab loads at startup): `m.snap` may be nil in
  message handlers. `TestStartInEveryView` covers each tab.
- A new flag goes in the man page and all three completions; a new key in `helpGroups` and the palette's `commands`.
- Podman answers 200 to what it ignores (`NanoCpus` in an update) and refuses stats for a stopped container: check the
  result, not the status. Engines take a memory limit below usage and the kernel kills: `UpdateLimits` looks first.
- Files: names come from the container's own `ls` when it runs and has one, otherwise from a bounded archive.
- An address the user chose on another machine never falls back to a local engine.
- Text from the engine (names, commands, logs, health output) goes through `sanitize` before it is drawn. Treat it
  as hostile; `make fuzz` runs the fuzz targets.
- Cards cut lines that are too long, so `frametest` cannot see text laid out wider than its card: compare
  `make frames` before and after a layout change, and test text widths directly (as `TestLearnTextFits` does).
- Linux runs (`make test-linux`, `test-podman`) set GOWORK=off: a local go.work points outside the container.
- Engines differ behind the same API (`Snapshot.Engine()`): test changes to stats or explanations with
  `make test-linux` and `make podman-fixtures test-podman` too, and `make cgroupv1-vm test-cgroupv1` for cgroup v1.
  Tested so far: Docker Engine 29 (colima, Linux), Docker 26 on cgroup v1 (lima, Ubuntu 20.04) and Podman 6.
  Docker Desktop and OrbStack only through socket discovery.
- Nothing is forced, and nothing goes that the preview did not list: no `force`, and no engine prune except the build
  cache's. Where an engine does not refuse by itself (Podman, networks in use), the client checks.
- A change to plans or operations: `make sandbox test-sandbox sandbox-clean`, then the same with `sandbox-podman`.
  That test empties its engine, so it refuses any not named harbor-sandbox. Never prune any other engine.
- `make soak` (after `make sandbox crowd`) for what harbor costs: 150 containers took 1% of a CPU.
- Name the cgroup file that exists on the engine's machine (`explain.CPUFile`, `MemFile`), not always v2's.
- Every view must fill every size in every theme (`frametest`), and mono must stay readable.
- A release: CONTRIBUTING.md, *Releasing*. Pushing a tag publishes it (`.github/workflows/release.yml`).
- Docker for testing: colima is installed; it only shares $HOME with its VM.
