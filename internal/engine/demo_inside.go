package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

// What the demo's containers look like inside.

type demoProc struct {
	parent int // index in the container's list, -1 for the main process
	user   string
	cpu    float64
	rss    uint64 // MiB
	cmd    string
}

var demoProcs = map[string][]demoProc{
	"api": {{-1, "1000", 20.4, 188, "node server.js"}, {0, "1000", 0.3, 24, "node worker-pool.js --threads 2"}},
	"db": {{-1, "999", 0.1, 29, "postgres"}, {0, "999", 0.4, 86, "postgres: checkpointer"}, {0, "999", 0.2, 22, "postgres: background writer"},
		{0, "999", 0.6, 19, "postgres: walwriter"}, {0, "999", 0.1, 9, "postgres: autovacuum launcher"},
		{0, "999", 7.2, 131, "postgres: shop shop 172.20.0.2(51514) idle"}, {0, "999", 2.8, 122, "postgres: shop shop 172.20.0.5(40122) SELECT"}},
	"web": {{-1, "root", 0.0, 8, "nginx: master process nginx -g daemon off;"}, {0, "101", 2.1, 4, "nginx: worker process"},
		{0, "101", 1.9, 4, "nginx: worker process"}, {0, "101", 0.6, 4, "nginx: worker process"}, {0, "101", 0.3, 4, "nginx: worker process"}},
	"worker":   {{-1, "root", 49.6, 92, "python -m worker"}},
	"cache":    {{-1, "999", 6.1, 58, "redis-server *:6379"}},
	"importer": {{-1, "root", 88.0, 61, "python import.py"}},
}

var demoChanges = map[string][]docker.Change{
	"api": {{Path: "/app", Kind: docker.Modified}, {Path: "/app/.cache", Kind: docker.Added}, {Path: "/app/.cache/v8", Kind: docker.Added},
		{Path: "/app/.cache/v8/server.js.bin", Kind: docker.Added}, {Path: "/app/.cache/v8/cart.js.bin", Kind: docker.Added},
		{Path: "/app/uploads", Kind: docker.Added}, {Path: "/app/uploads/avatar-81.png", Kind: docker.Added},
		{Path: "/tmp", Kind: docker.Modified}, {Path: "/tmp/node-compile-cache", Kind: docker.Added}, {Path: "/root/.npmrc", Kind: docker.Deleted}},
	"db": {{Path: "/run/postgresql", Kind: docker.Modified}, {Path: "/run/postgresql/.s.PGSQL.5432", Kind: docker.Added}, {Path: "/run/postgresql/.s.PGSQL.5432.lock", Kind: docker.Added}},
	"web": {{Path: "/etc", Kind: docker.Modified}, {Path: "/etc/nginx", Kind: docker.Modified}, {Path: "/etc/nginx/conf.d", Kind: docker.Modified},
		{Path: "/etc/nginx/conf.d/default.conf", Kind: docker.Modified}, {Path: "/run/nginx.pid", Kind: docker.Added},
		{Path: "/var/cache/nginx/client_temp", Kind: docker.Added}, {Path: "/var/cache/nginx/proxy_temp", Kind: docker.Added}},
}

const demoPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// demoImageEnv is what each image sets, and demoEnv what was set when the
// container was made.
var demoImageEnv = map[string][]string{
	"shop/api:1.4.2":    {demoPath, "NODE_VERSION=22.12.0"},
	"postgres:17":       {demoPath, "PG_MAJOR=17", "PGDATA=/var/lib/postgresql/data", "LANG=en_US.utf8"},
	"nginx:1.29":        {demoPath, "NGINX_VERSION=1.29.8"},
	"shop/worker:1.4.2": {demoPath, "PYTHONUNBUFFERED=1"},
	"redis:8":           {demoPath},
}

var demoEnv = map[string][]string{
	"api": {"NODE_ENV=production", "PORT=3000", "DATABASE_URL=postgres://shop:correct-horse@db:5432/shop", "REDIS_URL=redis://cache:6379",
		"SESSION_SECRET=1f0c9b7ae4", "STRIPE_API_KEY=sk_demo_4242"},
	"db":     {"POSTGRES_USER=shop", "POSTGRES_PASSWORD=correct-horse", "POSTGRES_DB=shop"},
	"worker": {"DATABASE_URL=postgres://shop:correct-horse@db:5432/shop", "S3_BUCKET=shop-images"},
}

func (d *Demo) env(c *demoContainer) []string {
	e := demoImageEnv[c.image]
	if e == nil {
		e = []string{demoPath}
	}
	return append(append([]string(nil), demoEnv[c.name]...), e...)
}

// healthOf is the api's health check and its last results.
func (d *Demo) healthOf(c *demoContainer, now time.Time) (*docker.Healthcheck, *docker.Health) {
	if c.health == "" {
		return nil, nil
	}
	h := &docker.Health{Status: c.health}
	const every = 10 * time.Second
	last := now.Truncate(every).Add(-3 * time.Second)
	for i := 4; i >= 0; i-- {
		at := last.Add(-time.Duration(i) * every)
		h.Log = append(h.Log, struct {
			Start, End time.Time
			ExitCode   int
			Output     string
		}{at, at.Add(time.Duration(38+i*7) * time.Millisecond), 0, "{\"ok\":true,\"db\":\"up\",\"cache\":\"up\"}\n"})
	}
	return &docker.Healthcheck{Test: []string{"CMD-SHELL", "curl -fsS http://localhost:3000/healthz || exit 1"}, Interval: every,
		Timeout: 3 * time.Second, StartPeriod: 20 * time.Second, Retries: 3}, h
}

// Top implements Source.
func (d *Demo) Top(_ context.Context, id string) (docker.Processes, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.find(id)
	switch {
	case c == nil:
		return docker.Processes{}, notFound("No such container: %s", id)
	case c.state != "running" && c.state != "paused":
		return docker.Processes{}, conflict("container %s is not running", id)
	}
	base := 4000 + len(c.name)*100
	up := d.now().Sub(d.start.Add(-c.created + time.Second))
	var p docker.Processes
	for i, q := range demoProcs[c.name] {
		pp := base - 1
		if q.parent >= 0 {
			pp = base + q.parent
		}
		p.List = append(p.List, docker.Process{PID: base + i, PPID: pp, User: q.user, CPU: q.cpu, RSS: q.rss << 20, Elapsed: up, Command: q.cmd})
	}
	return p, nil
}

// Changes implements Source.
func (d *Demo) Changes(_ context.Context, id string) (docker.Writable, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.find(id)
	if c == nil {
		return docker.Writable{}, notFound("No such container: %s", id)
	}
	return docker.Writable{Changes: demoChanges[c.name], Size: int64(len(c.name)) * 3 * mb}, nil
}

// InspectImage implements Source.
func (d *Demo) InspectImage(_ context.Context, id string) (docker.ImageJSON, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, im := range d.images {
		if "sha256:"+imageID(im.name) != id && im.name != id {
			continue
		}
		j := docker.ImageJSON{ID: "sha256:" + imageID(im.name), RepoTags: []string{im.name}, Architecture: "arm64", Os: "linux", Size: im.size}
		if j.Config.Env = demoImageEnv[im.name]; j.Config.Env == nil {
			j.Config.Env = []string{demoPath}
		}
		chain := ""
		for _, h := range im.history {
			chain += "\n" + h.CreatedBy
			if h.Size > 0 || strings.HasPrefix(h.CreatedBy, "WORKDIR") {
				j.RootFS.Layers = append(j.RootFS.Layers, "sha256:"+imageID(fmt.Sprint(chain, h.Size)))
			}
		}
		return j, nil
	}
	return docker.ImageJSON{}, notFound("No such image: %s", id)
}
