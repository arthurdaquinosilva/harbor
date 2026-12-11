# Contributing to harbor

Thanks for helping. harbor aims to be correct, clear and to explain what it shows, so changes are judged on those.

## Getting started

```sh
make run              # build and start; finds your engine as the docker command would
make check            # gofmt + vet + tests: run before every commit
```

Go 1.26 or newer (go.mod asks for the 1.27.5 toolchain, which go fetches). The UI kit,
[tuikit](https://github.com/arthurdaquinosilva/tuikit), is a private module for now: you need read access, and Go
must fetch it directly rather than through the public proxy. The Makefile sets this up; for plain `go` commands, run
`go env -w GOPRIVATE=github.com/arthurdaquinosilva/*` once. To change harbor and tuikit together, check tuikit out
next to harbor and run `go work init . ../tuikit` (go.work is not committed).

You need a container engine for the live tests: colima, Docker Desktop, OrbStack or Podman.

## How the code is laid out

- `internal/docker`: the Engine API client. Types hold only the fields harbor uses.
- `internal/engine`: `Source` (reads) and `Sampler` (computes rates from cumulative counters), plus `Demo`, the
  made-up engine behind tests, screenshots and `--demo`.
- `internal/explain`: exit codes, OOM kills, restarts and events into sentences. No UI code.
- `internal/record`: recordings, and the `Player` that replays one as a `Source`.
- `internal/ui`: the views, built from tuikit. `theme.go` says what each colour means.

## Making a change

- **Engines differ behind the same API.** Test a change to stats or explanations against Docker (`make fixtures
  live-frames`, `make test-linux`) and Podman (`make podman-fixtures test-podman`), and say what differs in the
  explanation (`Snapshot.Engine()`), not only in the code.
- **Text from the engine** goes through `sanitize` before it is drawn. Assume it is hostile; `make fuzz` exercises
  the parsers.
- **UI.** Follow tuikit's DESIGN.md. Every view must fill every terminal from 70×20 to 220×60 in every theme
  (`frametest`); mono must stay readable. Look at the result with `make frames` and `make screenshots`. A change
  to a shared component belongs in tuikit.
- **Demo.** Keep `engine.Demo` realistic: tests and the screenshots depend on it.
- **Flags** go in `docs/harbor.1`; a test checks it.
- **Recordings** are a file format: a change that older harbors would misread bumps `record.Version`, with a
  changelog entry.

## Before you open a pull request

`make check race` pass, the live tests pass on at least one engine, the changelog says what changed for users, and
the screenshots are regenerated if a view changed.
