package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/tuikit/format"
)

// doctor explains how harbor finds the engine, step by step, and what it
// learns once connected. It returns the exit status.
func doctor(host string) int {
	fmt.Println("harbor doctor: looking for a Docker engine, as the docker command would")
	fmt.Println()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if h := os.Getenv("DOCKER_HOST"); h != "" && host == "" {
		fmt.Printf("  DOCKER_HOST is %s\n", h)
	}
	var client *docker.Client
	for _, c := range docker.Candidates(host) {
		fmt.Printf("  %-58s %s\n", c.Socket, "("+c.Origin+")")
		fi, err := os.Stat(c.Socket)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			fmt.Println("      ✗ no such socket")
			continue
		case err != nil:
			fmt.Println("      ✗", err)
			continue
		case fi.Mode()&fs.ModeSocket == 0:
			fmt.Println("      ✗ exists but is not a socket")
			continue
		}
		cl, err := docker.Dial(ctx, c.Socket)
		if err != nil {
			fmt.Println("      ✗ socket exists but nothing answers:", err)
			if errors.Is(err, fs.ErrPermission) {
				fmt.Println("        on Linux, add yourself to the docker group (and log in again), or use rootless Docker")
			} else {
				fmt.Println("        the engine may be stopped: colima start, open Docker Desktop, orbctl start, podman machine start")
			}
			continue
		}
		fmt.Printf("      ✓ answers GET /_ping; speaking API v%s\n", cl.APIVersion())
		client = cl
		break
	}
	fmt.Println()
	if client == nil {
		fmt.Println("No engine answered. Start one, or point harbor at it with --host unix:///path/to/docker.sock.")
		return 1
	}
	info, err := client.Info(ctx)
	if err != nil {
		fmt.Println("GET /info failed:", err)
		return 1
	}
	v, _ := client.Version(ctx)
	fmt.Printf("Engine     %s %s (%s), API v%s\n", v.Engine(), v.Version, v.Os+"/"+v.Arch, client.APIVersion())
	if v.Engine() == "Podman" {
		fmt.Println("           Podman's Docker-compatible API reports no CPU throttling and no memory breakdown:")
		fmt.Println("           harbor shows memory including page cache, and \"at its limit\" instead of throttled periods")
	}
	fmt.Printf("Machine    %s: %s, kernel %s\n", info.Name, info.OperatingSystem, info.KernelVersion)
	fmt.Printf("           %d CPUs, %s of memory: the numbers harbor shows are this machine's\n", info.NCPU, format.Bytes(info.MemTotal))
	fmt.Printf("cgroups    v%s, driver %s", info.CgroupVersion, info.CgroupDriver)
	if info.CgroupVersion == "1" {
		fmt.Print(" (v1: memory and throttling figures are less precise)")
	}
	fmt.Println()
	fmt.Printf("Storage    %s in %s\n", info.Driver, info.DockerRootDir)
	fmt.Printf("Contents   %d containers (%d running), %d images\n", info.Containers, info.ContainersRunning, info.Images)
	for _, w := range info.Warnings {
		fmt.Println("Warning   ", w)
	}
	if cs, err := client.Containers(ctx); err == nil {
		for _, c := range cs {
			if c.State != "running" {
				continue
			}
			start := time.Now()
			if _, err := client.Stats(ctx, c.ID); err != nil {
				fmt.Printf("Stats      ✗ %s: %v\n", c.Name(), err)
			} else {
				fmt.Printf("Stats      ✓ GET /containers/%s/stats answered in %v\n", c.Name(), time.Since(start).Round(time.Millisecond))
			}
			break
		}
	}
	return 0
}
