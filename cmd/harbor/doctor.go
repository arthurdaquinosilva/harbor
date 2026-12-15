package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// doctor explains how harbor finds the engine, step by step, and what it
// learns once connected. It returns the exit status.
func doctor(want docker.Choice, w io.Writer) int {
	fmt.Fprintln(w, "harbor doctor: looking for a Docker engine, as the docker command would")
	fmt.Fprintln(w)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second+engine.ConnectTimeout(want))
	defer cancel()
	if h := os.Getenv("DOCKER_HOST"); h != "" && want.Flag == "" {
		fmt.Fprintf(w, "  DOCKER_HOST is %s\n", h)
	}
	var client *docker.Client
	for _, c := range docker.Candidates(want) {
		fmt.Fprintf(w, "  %-58s %s\n", c.Socket, "("+c.Origin+")")
		if !strings.HasPrefix(c.Socket, "/") { // another machine's, or not an address
			cl, err := docker.Dial(ctx, c.Socket)
			if err != nil {
				fmt.Fprintln(w, "      ✗", err)
				continue
			}
			fmt.Fprintf(w, "      ✓ answers GET /_ping through ssh; speaking API v%s\n", cl.APIVersion())
			client = cl
			break
		}
		fi, err := os.Stat(c.Socket)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			fmt.Fprintln(w, "      ✗ no such socket")
			continue
		case err != nil:
			fmt.Fprintln(w, "      ✗", err)
			continue
		case fi.Mode()&fs.ModeSocket == 0:
			fmt.Fprintln(w, "      ✗ exists but is not a socket")
			continue
		}
		cl, err := docker.Dial(ctx, c.Socket)
		if err != nil {
			fmt.Fprintln(w, "      ✗ socket exists but nothing answers:", err)
			if errors.Is(err, fs.ErrPermission) {
				fmt.Fprintln(w, "        on Linux, add yourself to the docker group (and log in again), or use rootless Docker")
			} else {
				fmt.Fprintln(w, "        the engine may be stopped: colima start, open Docker Desktop, orbctl start, podman machine start")
			}
			continue
		}
		fmt.Fprintf(w, "      ✓ answers GET /_ping; speaking API v%s\n", cl.APIVersion())
		client = cl
		break
	}
	fmt.Fprintln(w)
	if client == nil {
		fmt.Fprintln(w, "No engine answered. Start one, or point harbor at it with --host unix:///path/to/docker.sock or --host ssh://user@host.")
		return 1
	}
	defer client.Close()
	info, err := client.Info(ctx)
	if err != nil {
		fmt.Fprintln(w, "GET /info failed:", err)
		return 1
	}
	v, _ := client.Version(ctx)
	fmt.Fprintf(w, "Engine     %s %s (%s), API v%s\n", v.Engine(), v.Version, v.Os+"/"+v.Arch, client.APIVersion())
	if v.Engine() == "Podman" {
		fmt.Fprintln(w, "           Podman's Docker-compatible API reports no CPU throttling and no memory breakdown:")
		fmt.Fprintln(w, "           harbor shows memory including page cache, and \"at its limit\" instead of throttled periods")
	}
	fmt.Fprintf(w, "Machine    %s: %s, kernel %s\n", info.Name, info.OperatingSystem, info.KernelVersion)
	fmt.Fprintf(w, "           %d CPUs, %s of memory: the numbers harbor shows are this machine's\n", info.NCPU, format.Bytes(info.MemTotal))
	fmt.Fprintf(w, "cgroups    v%s, driver %s", info.CgroupVersion, info.CgroupDriver)
	if info.CgroupVersion == "1" {
		fmt.Fprint(w, " (v1: memory and throttling figures are less precise)")
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Storage    %s in %s\n", info.Driver, info.DockerRootDir)
	fmt.Fprintf(w, "Contents   %d containers (%d running), %d images\n", info.Containers, info.ContainersRunning, info.Images)
	for _, warning := range info.Warnings {
		fmt.Fprintln(w, "Warning   ", warning)
	}
	if cs, err := client.Containers(ctx); err == nil {
		for _, c := range cs {
			if c.State != "running" {
				continue
			}
			start := time.Now()
			if _, err := client.Stats(ctx, c.ID); err != nil {
				fmt.Fprintf(w, "Stats      ✗ %s: %v\n", c.Name(), err)
			} else {
				fmt.Fprintf(w, "Stats      ✓ GET /containers/%s/stats answered in %v\n", c.Name(), time.Since(start).Round(time.Millisecond))
			}
			break
		}
	}
	return 0
}
