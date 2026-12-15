# Contributing to harbor

Thanks for helping. harbor aims to be correct, clear and to explain what it shows, so changes are judged on those.

## Getting started

```sh
make run              # build and start; finds your engine as the docker command would
make check            # gofmt + vet + tests: run before every commit
```

Go 1.26 or newer (go.mod asks for the 1.27.5 toolchain, which go fetches). The UI kit is
[tuikit](https://github.com/arthurdaquinosilva/tuikit). To change harbor and tuikit together, check tuikit out next to
harbor and run `go work init . ../tuikit` (go.work is not committed).

You need a container engine for the live tests: colima, Docker Desktop, OrbStack or Podman.

## How the code is laid out

- `internal/docker`: the Engine API client. Types hold only the fields harbor uses.
- `internal/engine`: `Source` (reads) and `Sampler` (computes rates from cumulative counters), plus `Demo`, the
  made-up engine behind tests, screenshots and `--demo`.
- `internal/explain`: exit codes, OOM kills, restarts and events into sentences. No UI code.
- `internal/plan`: what an operation would do, before it is done. `make sandbox test-sandbox` compares it with a real
  engine; `sandbox-podman` does with Podman.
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

## Releasing

1. Run `make check race`, the live tests and `make screenshots`. In CHANGELOG.md, move what is under *Unreleased* to
   `## [X.Y.Z] - date`. Commit, push, and wait for CI to pass.
2. `git tag -a vX.Y.Z -m "harbor vX.Y.Z" && git push origin vX.Y.Z`. The release workflow tests and builds that tag, and
   publishes the binaries with that changelog section as the notes. It publishes nothing if a step fails.
3. Once the release is there, `make tap` with the tag checked out: it points the Homebrew formula at the release and
   pushes it. It needs `gh`, logged in, and write access to the tap.
