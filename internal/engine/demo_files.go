package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

// demoTree is what every demo container's file system has, and demoFiles
// what each adds. A value starting with -> is a link, one starting with
// # a size for contents nobody reads.
var demoTree = map[string]string{
	"/bin": "->/usr/bin", "/lib": "->/usr/lib", "/etc/hostname": "a1c3f09be2d4\n",
	"/etc/hosts":       "127.0.0.1\tlocalhost\n::1\tlocalhost ip6-localhost ip6-loopback\n172.20.0.5\ta1c3f09be2d4\n",
	"/etc/mtab":        "->/proc/mounts",
	"/etc/os-release":  "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nNAME=\"Debian GNU/Linux\"\nVERSION_ID=\"13\"\nVERSION_CODENAME=trixie\nID=debian\n",
	"/etc/passwd":      "root:x:0:0:root:/root:/bin/bash\nnobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\n",
	"/etc/resolv.conf": "nameserver 127.0.0.11\noptions ndots:0\n",
	"/usr/bin/sh":      "->dash", "/usr/bin/dash": "#125640", "/usr/bin/ls": "#142312", "/usr/lib/libc.so.6": "#1922136",
	"/tmp/": "", "/root/": "", "/proc/": "", "/sys/": "", "/var/log/": "", "/home/": "",
}

var demoFiles = map[string]map[string]string{
	"api": {
		"/app/server.js":                  "import { createServer } from 'node:http'\nimport { cart } from './cart.js'\n\nconst port = process.env.PORT ?? 3000\n\ncreateServer(async (req, res) => {\n\tif (req.url === '/healthz') {\n\t\tres.end(JSON.stringify({ ok: true }))\n\t\treturn\n\t}\n\tawait cart(req, res)\n}).listen(port, () => console.log(`server listening on :${port}`))\n",
		"/app/cart.js":                    "export async function cart(req, res) {\n\tres.setHeader('content-type', 'application/json')\n\tres.end('[]')\n}\n",
		"/app/package.json":               "{\n  \"name\": \"shop-api\",\n  \"version\": \"1.4.2\",\n  \"type\": \"module\",\n  \"dependencies\": { \"pg\": \"^8.13.1\", \"redis\": \"^5.0.0\" }\n}\n",
		"/app/package-lock.json":          "#48211",
		"/app/node_modules/pg/index.js":   "module.exports = require('./lib')\n",
		"/app/uploads/avatar-81.png":      "#81920",
		"/app/.cache/v8/server.js.bin":    "#30122",
		"/usr/local/bin/node":             "#98566144",
		"/app/config/production.json":     "{ \"cacheSeconds\": 60, \"currency\": \"EUR\" }\n",
		"/app/config/current.json":        "->production.json",
		"/app/logs/2026-12-10-access.log": "#7340032",
	},
	"web": {"/etc/nginx/conf.d/default.conf": "server {\n    listen 80;\n    location / { proxy_pass http://api:3000; }\n}\n", "/usr/share/nginx/html/index.html": "<!doctype html>\n<title>shop</title>\n"},
	"db":  {"/var/lib/postgresql/data/PG_VERSION": "17\n", "/var/lib/postgresql/data/base/5/1259": "#122880", "/var/lib/postgresql/data/postgresql.conf": "max_connections = 100\nshared_buffers = 128MB\n"},
}

// tree is a container's files, by path.
func (d *Demo) tree(id string) (map[string]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.find(id)
	if c == nil {
		return nil, notFound("No such container: %s", id)
	}
	t := map[string]string{}
	for k, v := range demoTree {
		t[k] = v
	}
	for k, v := range demoFiles[c.name] {
		t[k] = v
	}
	return t, nil
}

// entry is the file or directory at p; ok is false when there is none.
func (d *Demo) entry(t map[string]string, p string) (f docker.File, ok bool) {
	f = docker.File{Name: path.Base(p), Known: true, Modified: d.start.Add(-26 * time.Hour)}
	if v, is := t[p]; is {
		f.Mode, f.Size = 0o644, int64(len(v))
		if to, link := strings.CutPrefix(v, "->"); link {
			if !path.IsAbs(to) {
				to = path.Join(path.Dir(p), to)
			}
			f.Mode, f.Link = fs.ModeSymlink|0o777, to
		} else if n, big := strings.CutPrefix(v, "#"); big {
			f.Size = 0
			for _, r := range n {
				f.Size = f.Size*10 + int64(r-'0')
			}
		}
		if strings.Contains(p, "/bin/") && f.Link == "" {
			f.Mode = 0o755
		}
		return f, true
	}
	for k := range t {
		if p == "/" || strings.HasPrefix(k, strings.TrimSuffix(p, "/")+"/") {
			f.Mode, f.Size = fs.ModeDir|0o755, 4096
			return f, true
		}
	}
	return f, false
}

// StatFile implements Source.
func (d *Demo) StatFile(_ context.Context, id, name string) (docker.File, error) {
	t, err := d.tree(id)
	if err != nil {
		return docker.File{}, err
	}
	f, ok := d.entry(t, path.Clean(name))
	if !ok {
		return f, notFound("no such file: %s", name)
	}
	return f, nil
}

// ListDir implements Source.
func (d *Demo) ListDir(_ context.Context, id, dir string) (docker.Dir, error) {
	var out docker.Dir
	t, err := d.tree(id)
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	base := strings.TrimSuffix(path.Clean(dir), "/") + "/"
	for k := range t {
		rest, ok := strings.CutPrefix(k, base)
		name, _, _ := strings.Cut(rest, "/")
		if ok && name != "" && !seen[name] {
			seen[name] = true
			f, _ := d.entry(t, base+name)
			out.Files = append(out.Files, f)
		}
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Name < out.Files[j].Name })
	return out, nil
}

// Archive implements Source.
func (d *Demo) Archive(_ context.Context, id, name string) (io.ReadCloser, error) {
	t, err := d.tree(id)
	if err != nil {
		return nil, err
	}
	name = path.Clean(name)
	f, ok := d.entry(t, name)
	if !ok {
		return nil, notFound("no such file: %s", name)
	}
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	add := func(as string, f docker.File, body string) {
		h := &tar.Header{Name: as, Mode: int64(f.Mode.Perm()), ModTime: f.Modified, Typeflag: tar.TypeReg, Size: int64(len(body))}
		switch {
		case f.Mode.IsDir():
			h.Typeflag = tar.TypeDir
		case f.Link != "":
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, f.Link, 0
		case strings.HasPrefix(body, "#"): // made up: zeros, and not that many
			body = string(make([]byte, min(f.Size, 64<<10)))
			h.Size = int64(len(body))
		}
		_ = w.WriteHeader(h)
		if h.Typeflag == tar.TypeReg {
			_, _ = io.WriteString(w, body)
		}
	}
	if !f.Mode.IsDir() {
		add(f.Name, f, t[name])
	} else {
		add(f.Name+"/", f, "")
		for k, v := range t {
			if rest, ok := strings.CutPrefix(k, strings.TrimSuffix(name, "/")+"/"); ok && !strings.HasSuffix(k, "/") {
				e, _ := d.entry(t, k)
				add(f.Name+"/"+rest, e, v)
			}
		}
	}
	w.Close()
	return io.NopCloser(&b), nil
}
