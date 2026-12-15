package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

// Demo is a made-up engine for tests, screenshots and `harbor --demo`: a
// handful of containers whose counters follow smooth curves of the clock,
// one of them caught in an out-of-memory restart loop.
type Demo struct {
	now   func() time.Time
	start time.Time

	mu     sync.Mutex // guards what follows: Do and Pull change it
	conts  []*demoContainer
	images []demoImage
	vols   []demoVolume
	nets   []docker.Network
	cache  int64
	subs   []chan docker.Event
}

type demoVolume struct {
	name   string
	size   int64
	labels map[string]string
}

type demoContainer struct {
	id, name, image, cmd string
	state                string
	ports                []docker.Port
	mounts               []docker.MountPoint
	cpu, cpuAmp, period  float64 // cores: base, swing, seconds per swing
	cpuLimit             float64
	sysFrac              float64 // share of CPU time in the kernel
	mem, memLimit        uint64
	memGrow              float64 // bytes per second, for the leaking one
	rx, tx, rd, wr       float64 // bytes per second
	exit                 int
	oom                  bool
	restarts             int
	policy               string
	created, finished    time.Duration // before the demo's start
	health               string
	logs                 []string
	project              string
	dependsOn            string
}

// NewDemo returns a demo engine whose clock is now (time.Now outside tests).
func NewDemo(now func() time.Time) *Demo {
	if now == nil {
		now = time.Now
	}
	d := &Demo{now: now, start: now(), images: append([]demoImage(nil), demoImages...), cache: 2310 * mb}
	mib := uint64(1 << 20)
	d.conts = []*demoContainer{
		{id: "a1c3", name: "api", image: "shop/api:1.4.2", cmd: "node server.js", state: "running",
			ports: []docker.Port{{IP: "0.0.0.0", PrivatePort: 3000, PublicPort: 3000, Type: "tcp"}},
			cpu:   0.42, cpuAmp: 0.30, period: 23, cpuLimit: 2, sysFrac: 0.18, mem: 212 * mib, memLimit: 512 * mib,
			rx: 310e3, tx: 1.4e6, rd: 0, wr: 12e3, policy: "unless-stopped", created: 5 * time.Hour, health: "healthy",
			logs: []string{"server listening on :3000", "GET /api/cart 200 12ms", "GET /api/products?page=2 200 31ms", "POST /api/checkout 201 88ms", "GET /healthz 200 1ms"}},
		{id: "b7d2", name: "db", image: "postgres:17", cmd: "docker-entrypoint.sh postgres", state: "running",
			ports:  []docker.Port{{PrivatePort: 5432, Type: "tcp"}},
			mounts: []docker.MountPoint{{Type: "volume", Name: "pgdata", Source: "/var/lib/docker/volumes/pgdata/_data", Destination: "/var/lib/postgresql/data", RW: true}},
			cpu:    0.21, cpuAmp: 0.15, period: 31, sysFrac: 0.35, mem: 418 * mib, memLimit: 1024 * mib,
			rx: 900e3, tx: 260e3, rd: 2.1e6, wr: 5.8e6, policy: "unless-stopped", created: 5 * time.Hour,
			logs: []string{"database system is ready to accept connections", "checkpoint starting: time", "checkpoint complete: wrote 1843 buffers (11.2%)", "automatic vacuum of table \"shop.public.orders\""}},
		{id: "c9e1", name: "web", image: "nginx:1.29", cmd: "nginx -g 'daemon off;'", state: "running",
			ports: []docker.Port{{IP: "0.0.0.0", PrivatePort: 80, PublicPort: 8080, Type: "tcp"}, {IP: "::", PrivatePort: 80, PublicPort: 8080, Type: "tcp"}},
			cpu:   0.03, cpuAmp: 0.02, period: 11, sysFrac: 0.5, mem: 23 * mib, memLimit: 128 * mib,
			rx: 1.6e6, tx: 480e3, policy: "always", created: 5 * time.Hour,
			logs: []string{`172.18.0.1 - - "GET / HTTP/1.1" 200 896`, `172.18.0.1 - - "GET /assets/app.js HTTP/1.1" 200 48213`, `172.18.0.1 - - "GET /favicon.ico HTTP/1.1" 404 153`}},
		{id: "d4f8", name: "worker", image: "shop/worker:1.4.2", cmd: "python -m worker", state: "running",
			cpu: 0.50, cpuAmp: 0, period: 1, cpuLimit: 0.5, sysFrac: 0.04, mem: 96 * mib, memLimit: 256 * mib,
			rx: 40e3, tx: 22e3, wr: 300e3, policy: "on-failure", created: 3 * time.Hour,
			logs: []string{"resizing image 4031.jpg", "resizing image 4032.jpg", "batch 812 done in 9.8s", "resizing image 4033.jpg"}},
		{id: "e2a6", name: "cache", image: "redis:8", cmd: "redis-server", state: "running",
			ports:  []docker.Port{{PrivatePort: 6379, Type: "tcp"}},
			mounts: []docker.MountPoint{{Type: "volume", Name: demoAnon, Source: "/var/lib/docker/volumes/" + demoAnon + "/_data", Destination: "/data", RW: true}},
			cpu:    0.06, cpuAmp: 0.04, period: 7, sysFrac: 0.3, mem: 61 * mib,
			rx: 220e3, tx: 310e3, policy: "unless-stopped", created: 5 * time.Hour,
			logs: []string{"Ready to accept connections tcp", "DB saved on disk", "100 changes in 300 seconds. Saving..."}},
		{id: "f5b0", name: "importer", image: "shop/importer:0.9", cmd: "python import.py", state: "restarting",
			mem: 64 * mib, memLimit: 64 * mib, memGrow: 9 * float64(mib), cpu: 0.9, period: 1, sysFrac: 0.1,
			exit: 137, oom: true, restarts: 14, policy: "on-failure", created: 40 * time.Minute,
			logs: []string{"loading catalog.csv (2.1 GB)", "parsed 100000 rows", "parsed 200000 rows", "parsed 300000 rows"}},
		{id: "a8c4", name: "migrate", image: "shop/api:1.4.2", cmd: "node migrate.js", state: "exited", exit: 0,
			created: 5 * time.Hour, finished: 5*time.Hour - 40*time.Second,
			logs: []string{"applying 0042_orders_index.sql", "applying 0043_cart_ttl.sql", "migrations complete"}},
		{id: "b3e9", name: "report", image: "shop/report:2.0", cmd: "python report.py", state: "exited", exit: 1,
			created: 2 * time.Hour, finished: 2*time.Hour - 3*time.Second,
			logs: []string{"connecting to db:5432", "Traceback (most recent call last):", "  File \"/app/report.py\", line 12, in <module>", "KeyError: 'REPORT_BUCKET'"}},
	}
	deps := map[string]string{
		"api":      "db:service_healthy:false,cache:service_started:false,migrate:service_completed_successfully:false",
		"web":      "api:service_healthy:false",
		"worker":   "db:service_healthy:false,cache:service_started:false",
		"migrate":  "db:service_healthy:false",
		"importer": "db:service_healthy:false",
	}
	for _, c := range d.conts {
		if c.name != "report" { // run by hand, outside the project
			c.project, c.dependsOn = "shop", deps[c.name]
		}
	}
	shop := map[string]string{LabelProject: "shop"}
	d.vols = []demoVolume{
		{"pgdata", 1374 * mb, shop},
		{"redis-data", 38 * mb, shop},
		{"uploads", 612 * mb, shop},
		{demoAnon, 21 * mb, nil},
		{"3f9a1c0d2b7e4a51b0c6e8d9f2a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5", 0, nil},
	}
	net := func(id, name, driver, subnet, gateway string, labels map[string]string) docker.Network {
		n := docker.Network{ID: id, Name: name, Driver: driver, Scope: "local", Labels: labels}
		if subnet != "" {
			n.IPAM.Config = append(n.IPAM.Config, struct{ Subnet, Gateway string }{subnet, gateway})
		}
		return n
	}
	d.nets = []docker.Network{
		net("n1", "bridge", "bridge", "172.17.0.0/16", "172.17.0.1", nil), net("n2", "host", "host", "", "", nil), net("n3", "none", "null", "", "", nil),
		net("n4", "shop_default", "bridge", "172.18.0.0/16", "172.18.0.1", shop),
		net("n5", "blog_default", "bridge", "172.19.0.0/16", "172.19.0.1", map[string]string{LabelProject: "blog"}),
		net("n6", "shop_data", "bridge", "172.20.0.0/16", "172.20.0.1", shop),
	}
	d.nets[5].Internal = true // where the database is, without a way out
	return d
}

// demoAnon is the anonymous volume redis's image declares.
const demoAnon = "9c4e17ab30d25f68819c4e17ab30d25f68819c4e17ab30d25f68819c4e17ab30"

func (d *Demo) elapsed() float64 { return d.now().Sub(d.start).Seconds() }

// integral of base + amp·sin(2πt/period) from 0 to t.
func integ(base, amp, period, t float64) float64 {
	if period <= 0 {
		return base * t
	}
	w := 2 * math.Pi / period
	return base*t + amp*(1-math.Cos(w*t))/w
}

func (d *Demo) find(id string) *demoContainer {
	for _, c := range d.conts {
		if c.id == id || c.name == id || (len(id) >= 4 && strings.HasPrefix(id, c.id)) {
			return c
		}
	}
	return nil
}

// Info implements Source.
func (d *Demo) Info(context.Context) (docker.Info, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	run := 0
	for _, c := range d.conts {
		if c.state == "running" {
			run++
		}
	}
	return docker.Info{Name: "demo-vm", ServerVersion: "29.5.2", OperatingSystem: "Ubuntu 24.04 LTS", OSType: "linux",
		Architecture: "aarch64", KernelVersion: "6.8.0-117-generic", NCPU: 4, MemTotal: 8 << 30, Driver: "overlayfs",
		CgroupDriver: "systemd", CgroupVersion: "2", DockerRootDir: "/var/lib/docker",
		Containers: len(d.conts), ContainersRunning: run, ContainersStopped: len(d.conts) - run, Images: len(d.images)}, nil
}

func (d *Demo) summary(c *demoContainer) docker.Container {
	status := "Up " + humanDur(d.elapsed()+c.created.Seconds())
	switch c.state {
	case "exited":
		status = fmt.Sprintf("Exited (%d) %s ago", c.exit, humanDur(d.elapsed()+c.finished.Seconds()))
	case "restarting":
		status = fmt.Sprintf("Restarting (%d) 2 seconds ago", c.exit)
	}
	if c.health != "" && c.state == "running" {
		status += " (" + c.health + ")"
	}
	labels := map[string]string{}
	if c.project != "" {
		labels = map[string]string{LabelProject: c.project, LabelService: c.name, LabelDependsOn: c.dependsOn, LabelDir: "/home/me/" + c.project}
	}
	return docker.Container{ID: c.id + strings.Repeat("0", 60), Names: []string{"/" + c.name}, Image: c.image,
		ImageID: "sha256:" + imageID(c.image), Command: c.cmd, Created: d.start.Add(-c.created).Unix(), State: c.state,
		Status: status, Ports: c.ports, Mounts: c.mounts, Labels: labels}
}

// Version implements Source.
func (d *Demo) Version(context.Context) (docker.Version, error) {
	v := docker.Version{Version: "29.5.2", APIVersion: "1.54", Os: "linux", Arch: "arm64"}
	v.Platform.Name = "Docker Engine - Community"
	v.Components = []struct{ Name, Version string }{{"Engine", "29.5.2"}, {"containerd", "v2.2.4"}}
	return v, nil
}

// Containers implements Source.
func (d *Demo) Containers(context.Context) ([]docker.Container, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]docker.Container, len(d.conts))
	for i, c := range d.conts {
		out[i] = d.summary(c)
	}
	return out, nil
}

// Stats implements Source.
func (d *Demo) Stats(_ context.Context, id string) (docker.Stats, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.find(id)
	if c == nil {
		return docker.Stats{}, &docker.APIError{Status: 404, Message: "No such container: " + id}
	}
	t := d.elapsed() + 3600 // an hour of history already
	var s docker.Stats
	s.Read = d.now()
	cpuNS := integ(c.cpu, c.cpuAmp, c.period, t) * 1e9
	s.CPUStats.CPUUsage.TotalUsage = uint64(cpuNS)
	s.CPUStats.CPUUsage.UsageInKernelmode = uint64(cpuNS * c.sysFrac)
	s.CPUStats.CPUUsage.UsageInUsermode = uint64(cpuNS * (1 - c.sysFrac))
	s.CPUStats.OnlineCPUs = 4
	if c.cpuLimit > 0 {
		periods := uint64(t * 10)
		s.CPUStats.ThrottlingData.Periods = periods
		if c.cpu >= c.cpuLimit*0.95 {
			s.CPUStats.ThrottlingData.ThrottledPeriods = periods * 93 / 100
			s.CPUStats.ThrottlingData.ThrottledTime = uint64(t * 0.9 * 1e9)
		} else {
			s.CPUStats.ThrottlingData.ThrottledPeriods = periods / 200
		}
	}
	mem := c.mem
	if c.memGrow > 0 {
		mem = uint64(math.Mod(t*c.memGrow, float64(c.memLimit)))
	} else {
		mem += uint64(float64(c.mem) * 0.03 * math.Sin(t/17))
	}
	s.MemoryStats.Usage = mem + mem/10
	s.MemoryStats.Stats = map[string]uint64{"inactive_file": mem / 10, "anon": mem * 8 / 10, "file": mem * 3 / 10}
	s.MemoryStats.Limit = c.memLimit
	if c.memLimit == 0 {
		s.MemoryStats.Limit = 8 << 30
	}
	s.Networks = map[string]struct {
		RxBytes   uint64 `json:"rx_bytes"`
		RxPackets uint64 `json:"rx_packets"`
		RxErrors  uint64 `json:"rx_errors"`
		RxDropped uint64 `json:"rx_dropped"`
		TxBytes   uint64 `json:"tx_bytes"`
		TxPackets uint64 `json:"tx_packets"`
		TxErrors  uint64 `json:"tx_errors"`
		TxDropped uint64 `json:"tx_dropped"`
	}{"eth0": {RxBytes: uint64(integ(c.rx, c.rx*0.6, 13, t)), TxBytes: uint64(integ(c.tx, c.tx*0.6, 19, t))}}
	s.BlkioStats.IOServiceBytesRecursive = []struct {
		Op    string `json:"op"`
		Value uint64 `json:"value"`
	}{{Op: "read", Value: uint64(integ(c.rd, c.rd*0.8, 29, t))}, {Op: "write", Value: uint64(integ(c.wr, c.wr*0.8, 37, t))}}
	s.PidsStats.Current = 3 + uint64(len(c.name))
	return s, nil
}

// Inspect implements Source.
func (d *Demo) Inspect(_ context.Context, id string) (docker.ContainerJSON, []byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.find(id)
	if c == nil {
		return docker.ContainerJSON{}, nil, &docker.APIError{Status: 404, Message: "No such container: " + id}
	}
	now := d.now()
	sum := d.summary(c)
	j := docker.ContainerJSON{ID: sum.ID, Name: "/" + c.name, Created: d.start.Add(-c.created), Image: sum.ImageID,
		RestartCount: c.restarts, Driver: "overlayfs", Platform: "linux"}
	args := strings.Fields(c.cmd)
	j.Path, j.Args = args[0], args[1:]
	j.State = docker.State{Status: c.state, Running: c.state == "running" || c.state == "restarting" || c.state == "paused", Restarting: c.state == "restarting",
		OOMKilled: c.oom, ExitCode: c.exit, StartedAt: d.start.Add(-c.created + time.Second), Pid: 4000 + len(c.name), Paused: c.state == "paused"}
	if c.state == "restarting" {
		j.State.StartedAt, j.State.FinishedAt = now.Add(-9*time.Second), now.Add(-2*time.Second)
	}
	if c.state == "exited" {
		j.State.FinishedAt, j.State.Pid = d.start.Add(-c.finished), 0
	}
	j.HostConfig.Memory = int64(c.memLimit)
	j.HostConfig.NanoCPUs = int64(c.cpuLimit * 1e9)
	j.HostConfig.RestartPolicy.Name = c.policy
	network := "bridge"
	if c.project != "" {
		network = c.project + "_default"
	}
	j.HostConfig.NetworkMode = network
	j.HostConfig.LogConfig.Type = "json-file"
	j.HostConfig.PortBindings = map[string][]docker.PortBinding{}
	for _, p := range c.ports {
		if p.PublicPort != 0 {
			k := fmt.Sprintf("%d/%s", p.PrivatePort, p.Type)
			j.HostConfig.PortBindings[k] = append(j.HostConfig.PortBindings[k], docker.PortBinding{HostPort: fmt.Sprint(p.PublicPort)})
		}
	}
	j.Config = docker.Config{Hostname: c.id, Image: c.image, Cmd: args, WorkingDir: "/app",
		Env: d.env(c)}
	j.Config.Healthcheck, j.State.Health = d.healthOf(c, now)
	j.Mounts = c.mounts
	ip := 2 + slices.Index(d.conts, c)
	prefix := "172.17.0"
	if c.project != "" {
		prefix = "172.18.0"
	}
	end := func(prefix string) docker.EndpointSettings {
		return docker.EndpointSettings{IPAddress: fmt.Sprintf("%s.%d", prefix, ip), Gateway: prefix + ".1", IPPrefixLen: 16, Aliases: []string{c.name}}
	}
	j.NetworkSettings.Networks = map[string]docker.EndpointSettings{network: end(prefix)}
	switch c.name {
	case "db":
		j.NetworkSettings.Networks = map[string]docker.EndpointSettings{"shop_data": end("172.20.0")}
	case "api", "worker", "migrate", "importer":
		j.NetworkSettings.Networks["shop_data"] = end("172.20.0")
	}
	if j.State.Pid == 0 { // addresses are given when a container starts
		for n, e := range j.NetworkSettings.Networks {
			e.IPAddress, e.Gateway = "", ""
			j.NetworkSettings.Networks[n] = e
		}
	}
	j.GraphDriver.Name = "overlayfs"
	raw, _ := json.Marshal(j)
	return j, raw, nil
}

// Events implements Source: the importer's crash loop, replayed from an
// hour ago, then once every 20 seconds while ctx lasts.
func (d *Demo) Events(ctx context.Context, since time.Time) (<-chan docker.Event, <-chan error) {
	out := make(chan docker.Event, 256)
	errc := make(chan error, 1)
	now := d.now()
	ev := func(at time.Time, typ, action, id, name string, attrs ...string) docker.Event {
		e := docker.Event{Type: typ, Action: action, Time: at.Unix(), TimeNano: at.UnixNano()}
		e.Actor.ID = id
		e.Actor.Attributes = map[string]string{"name": name}
		for i := 0; i+1 < len(attrs); i += 2 {
			e.Actor.Attributes[attrs[i]] = attrs[i+1]
		}
		return e
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	live := make(chan docker.Event, 64)
	d.subs = append(d.subs, live)
	imp := *d.find("importer")
	looping := func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		c := d.find("importer")
		return c != nil && c.state == "restarting"
	}
	loop := func(at time.Time) []docker.Event {
		id := imp.id + strings.Repeat("0", 60)
		return []docker.Event{
			ev(at, "container", "oom", id, "importer", "image", imp.image),
			ev(at.Add(80*time.Millisecond), "container", "die", id, "importer", "exitCode", "137", "image", imp.image),
			ev(at.Add(1200*time.Millisecond), "container", "start", id, "importer", "image", imp.image),
		}
	}
	var past []docker.Event
	rep := *d.find("report")
	past = append(past,
		ev(now.Add(-2*time.Hour), "container", "start", rep.id+strings.Repeat("0", 60), "report", "image", rep.image),
		ev(now.Add(-2*time.Hour+3*time.Second), "container", "die", rep.id+strings.Repeat("0", 60), "report", "exitCode", "1", "image", rep.image),
		ev(now.Add(-41*time.Minute), "image", "pull", "shop/importer:0.9", "shop/importer:0.9"),
		ev(now.Add(-40*time.Minute), "container", "create", imp.id+strings.Repeat("0", 60), "importer", "image", imp.image),
		ev(now.Add(-40*time.Minute), "container", "start", imp.id+strings.Repeat("0", 60), "importer", "image", imp.image),
	)
	for i := 13; i >= 0; i-- {
		past = append(past, loop(now.Add(-time.Duration(i*150+10)*time.Second))...)
	}
	past = append(past, ev(now.Add(-5*time.Second), "container", "exec_start", d.find("db").id+strings.Repeat("0", 60), "db", "execID", "9f2"))
	for _, e := range past {
		if e.When().After(since) {
			out <- e
		}
	}
	go func() {
		defer close(out)
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-live:
				select {
				case out <- e:
				case <-ctx.Done():
					return
				}
			case <-t.C:
				if !looping() {
					continue
				}
				for _, e := range loop(d.now()) {
					select {
					case out <- e:
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}()
	return out, errc
}

// Logs implements Source.
func (d *Demo) Logs(ctx context.Context, id string, o docker.LogOptions) (LogStream, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.find(id)
	if c == nil {
		return nil, &docker.APIError{Status: 404, Message: "No such container: " + id}
	}
	now := d.now()
	var lines []docker.LogLine
	n := 60
	for i := 0; i < n; i++ {
		text := c.logs[i%len(c.logs)]
		stream := docker.Stdout
		if strings.HasPrefix(text, "Traceback") || strings.HasPrefix(text, "  File") || strings.HasPrefix(text, "KeyError") {
			stream = docker.Stderr
		}
		lines = append(lines, docker.LogLine{Stream: stream, Time: now.Add(-time.Duration(n-i) * 7 * time.Second), Text: text})
	}
	if c.name == "importer" {
		lines = append(lines, docker.LogLine{Stream: docker.Stderr, Time: now.Add(-2 * time.Second), Text: "Killed"})
	}
	if c.name == "report" || c.name == "migrate" {
		lines = lines[len(lines)-len(c.logs):]
	}
	if o.Tail > 0 && len(lines) > o.Tail {
		lines = lines[len(lines)-o.Tail:]
	}
	if !o.Since.IsZero() {
		lines = nil // a start begins a new run, with nothing said yet
	}
	return &demoLogs{lines: lines, follow: o.Follow && c.state == "running", ctx: ctx, c: c, d: d}, nil
}

type demoLogs struct {
	lines  []docker.LogLine
	follow bool
	ctx    context.Context
	c      *demoContainer
	d      *Demo
	n      int
}

func (l *demoLogs) Next() (docker.LogLine, error) {
	if len(l.lines) > 0 {
		line := l.lines[0]
		l.lines = l.lines[1:]
		return line, nil
	}
	if !l.follow {
		return docker.LogLine{}, io.EOF
	}
	select {
	case <-l.ctx.Done():
		return docker.LogLine{}, io.EOF
	case <-time.After(1500 * time.Millisecond):
	}
	l.n++
	return docker.LogLine{Stream: docker.Stdout, Time: l.d.now(), Text: l.c.logs[l.n%len(l.c.logs)]}, nil
}

func (l *demoLogs) Close() error { return nil }

// Endpoint implements Source.
func (d *Demo) Endpoint() string { return "demo" }

type demoImage struct {
	name    string
	size    int64
	age     time.Duration
	history []docker.HistoryItem // oldest first here; reversed when served
}

func step(size int64, by string) docker.HistoryItem {
	return docker.HistoryItem{Size: size, CreatedBy: by}
}

const mb = 1 << 20

var demoImages = []demoImage{
	{"shop/api:1.4.2", 376 * mb, 5 * time.Hour, []docker.HistoryItem{
		step(97*mb, "# debian.sh --arch 'arm64' out/ 'bookworm-slim'"),
		step(0, "ENV NODE_VERSION=22.12.0"),
		step(162*mb, "RUN /bin/sh -c set -ex && curl -fsSLO https://nodejs.org/dist/v22.12.0/node-v22.12.0-linux-arm64.tar.xz && tar -xJf node-v22.12.0-linux-arm64.tar.xz -C /usr/local --strip-components=1"),
		step(0, "CMD [\"node\"]"),
		step(0, "WORKDIR /app"),
		step(4*mb, "COPY package.json package-lock.json ./ # buildkit"),
		step(96*mb, "RUN npm ci --omit=dev # buildkit"),
		step(17*mb, "COPY . . # buildkit"),
		step(0, "EXPOSE map[3000/tcp:{}]"),
		step(0, "USER node"),
		step(0, "CMD [\"node\" \"server.js\"]"),
	}},
	{"postgres:17", 438 * mb, 9 * 24 * time.Hour, []docker.HistoryItem{
		step(97*mb, "# debian.sh --arch 'arm64' out/ 'bookworm'"),
		step(4*mb, "RUN /bin/sh -c set -eux; groupadd -r postgres --gid=999; useradd -r -g postgres --uid=999 postgres"),
		step(9*mb, "RUN /bin/sh -c set -ex; apt-get update; apt-get install -y --no-install-recommends gnupg less"),
		step(0, "ENV PG_MAJOR=17"),
		step(318*mb, "RUN /bin/sh -c set -ex; apt-get update; apt-get install -y --no-install-recommends \"postgresql-$PG_MAJOR=$PG_VERSION\""),
		step(10*mb, "RUN /bin/sh -c mkdir -p /var/run/postgresql && chown -R postgres:postgres /var/run/postgresql"),
		step(0, "VOLUME [/var/lib/postgresql/data]"),
		step(12*1024, "COPY docker-entrypoint.sh /usr/local/bin/ # buildkit"),
		step(0, "ENTRYPOINT [\"docker-entrypoint.sh\"]"),
		step(0, "STOPSIGNAL SIGINT"),
		step(0, "EXPOSE map[5432/tcp:{}]"),
		step(0, "CMD [\"postgres\"]"),
	}},
	{"nginx:1.29", 192 * mb, 30 * 24 * time.Hour, []docker.HistoryItem{
		step(104*mb, "# debian.sh --arch 'arm64' out/ 'trixie'"),
		step(0, "ENV NGINX_VERSION=1.29.8"),
		step(81*mb, "RUN /bin/sh -c set -x && groupadd --system --gid 101 nginx && apt-get install --no-install-recommends -y nginx=${NGINX_VERSION}"),
		step(8*1024, "COPY docker-entrypoint.sh / # buildkit"),
		step(12*1024, "COPY 10-listen-on-ipv6-by-default.sh /docker-entrypoint.d # buildkit"),
		step(0, "ENTRYPOINT [\"/docker-entrypoint.sh\"]"),
		step(0, "EXPOSE map[80/tcp:{}]"),
		step(0, "STOPSIGNAL SIGQUIT"),
		step(0, "CMD [\"nginx\" \"-g\" \"daemon off;\"]"),
	}},
	{"shop/worker:1.4.2", 214 * mb, 5 * time.Hour, []docker.HistoryItem{
		step(97*mb, "# debian.sh --arch 'arm64' out/ 'bookworm-slim'"),
		step(41*mb, "RUN /bin/sh -c set -eux; apt-get install -y python3.14"),
		step(0, "WORKDIR /app"),
		step(71*mb, "RUN pip install --no-cache-dir pillow==11.0 boto3 # buildkit"),
		step(5*mb, "COPY worker/ ./worker # buildkit"),
		step(0, "CMD [\"python\" \"-m\" \"worker\"]"),
	}},
	{"redis:8", 139 * mb, 14 * 24 * time.Hour, []docker.HistoryItem{
		step(97*mb, "# debian.sh --arch 'arm64' out/ 'bookworm'"),
		step(42*mb, "RUN /bin/sh -c set -eux; apt-get install -y redis-server"),
		step(0, "VOLUME [/data]"),
		step(0, "WORKDIR /data"),
		step(0, "CMD [\"redis-server\"]"),
	}},
	{"shop/importer:0.9", 1210 * mb, 41 * time.Minute, []docker.HistoryItem{
		step(97*mb, "# debian.sh --arch 'arm64' out/ 'bookworm-slim'"),
		step(41*mb, "RUN /bin/sh -c set -eux; apt-get install -y python3.14"),
		step(0, "WORKDIR /app"),
		step(1031*mb, "COPY data/ ./data # buildkit"),
		step(41*mb, "RUN pip install --no-cache-dir pandas # buildkit"),
		step(4*1024, "COPY import.py . # buildkit"),
		step(0, "CMD [\"python\" \"import.py\"]"),
	}},
	{"shop/report:2.0", 151 * mb, 2 * time.Hour, []docker.HistoryItem{
		step(97*mb, "# debian.sh --arch 'arm64' out/ 'bookworm-slim'"),
		step(54*mb, "RUN pip install --no-cache-dir psycopg jinja2 # buildkit"),
		step(3*1024, "COPY report.py . # buildkit"),
		step(0, "CMD [\"python\" \"report.py\"]"),
	}},
	{"<none>:<none>", 369 * mb, 6 * time.Hour, []docker.HistoryItem{
		step(97*mb, "# debian.sh --arch 'arm64' out/ 'bookworm-slim'"),
		step(272*mb, "RUN npm ci # buildkit"),
	}},
}

func imageID(name string) string {
	var h uint64 = 1469598103934665603
	for _, b := range []byte(name) {
		h = (h ^ uint64(b)) * 1099511628211
	}
	return fmt.Sprintf("%016x%016x%016x%016x", h, h*31, h*17, h*7)
}

// layerChains names each layer of an image by every step up to it, as a
// layer's chain ID does: two images share a layer only when all the steps
// before it are the same too.
func layerChains(im demoImage) map[string]int64 {
	out, chain := map[string]int64{}, ""
	for _, h := range im.history {
		chain += "\n" + h.CreatedBy
		if h.Size > 0 {
			out[chain] = h.Size
		}
	}
	return out
}

// Images implements Source.
func (d *Demo) Images(context.Context) ([]docker.Image, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.imageList(), nil
}

func (d *Demo) imageList() []docker.Image {
	holders := map[string]int{}
	for _, im := range d.images {
		for l := range layerChains(im) {
			holders[l]++
		}
	}
	now := d.now()
	out := make([]docker.Image, 0, len(d.images))
	for _, im := range d.images {
		used, shared := int64(0), int64(0)
		for _, c := range d.conts {
			if c.image == im.name {
				used++
			}
		}
		for l, size := range layerChains(im) {
			if holders[l] > 1 {
				shared += size
			}
		}
		img := docker.Image{ID: "sha256:" + imageID(im.name), Created: now.Add(-im.age).Unix(), Size: im.size, Containers: used, SharedSize: shared}
		if im.name != "<none>:<none>" {
			img.RepoTags = []string{im.name}
			repo, _, _ := strings.Cut(im.name, ":")
			img.RepoDigests = []string{repo + "@" + img.ID}
		}
		out = append(out, img)
	}
	return out
}

// History implements Source.
func (d *Demo) History(_ context.Context, id string) ([]docker.HistoryItem, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	for _, im := range d.images {
		if "sha256:"+imageID(im.name) == id || im.name == id {
			n := len(im.history)
			out := make([]docker.HistoryItem, n)
			for i, h := range im.history {
				h.Created = now.Add(-im.age - time.Duration(n-i)*time.Minute).Unix()
				h.ID = "<missing>"
				if i == n-1 {
					h.ID, h.Tags = "sha256:"+imageID(im.name), []string{im.name}
				}
				out[n-1-i] = h
			}
			return out, nil
		}
	}
	return nil, &docker.APIError{Status: 404, Message: "No such image: " + id}
}

// DiskUsage implements Source.
func (d *Demo) DiskUsage(context.Context) (docker.DiskUsage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var du docker.DiskUsage
	du.Images = d.imageList()
	layers := map[string]int64{}
	for _, im := range d.images {
		for l, size := range layerChains(im) {
			layers[l] = size
		}
	}
	for _, size := range layers {
		du.LayersSize += size
	}
	for _, c := range d.conts {
		du.Containers = append(du.Containers, struct {
			ID         string `json:"Id"`
			Names      []string
			SizeRw     int64
			SizeRootFs int64
			State      string
		}{ID: c.id + strings.Repeat("0", 60), Names: []string{"/" + c.name}, SizeRw: int64(len(c.name)) * 3 * mb, State: c.state})
	}
	for _, v := range d.vols {
		dv := docker.Volume{Name: v.name, Driver: "local", Mountpoint: "/var/lib/docker/volumes/" + v.name + "/_data", Scope: "local",
			CreatedAt: d.now().Add(-5 * time.Hour).Format(time.RFC3339), Labels: v.labels}
		dv.UsageData = &struct {
			Size     int64
			RefCount int64
		}{v.size, int64(len(d.mounting(v.name)))}
		du.Volumes = append(du.Volumes, dv)
	}
	if d.cache > 0 {
		du.BuildCache = append(du.BuildCache, struct {
			Size   int64
			InUse  bool
			Shared bool
		}{Size: d.cache})
	}
	return du, nil
}

func humanDur(s float64) string {
	d := time.Duration(s * float64(time.Second))
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d seconds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}
