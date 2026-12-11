# harbor

A terminal UI for Docker that explains what it shows: every container's CPU, memory against its limit, throttling,
network and disk, with logs, exec, image layers, and why a container was killed or restarted.

Early work: the frame, tabs, help and Learn view are in place; the Docker views come next. harbor shares its look
with [pulse](https://github.com/arthurdaquinosilva/pulse) through
[tuikit](https://github.com/arthurdaquinosilva/tuikit).

```sh
make run      # build and start
make check    # gofmt, vet, tests
```

tuikit is a private module for now: you need read access to it (the Makefile sets `GOPRIVATE`).
