package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Candidate is a place an engine's socket might be, and why harbor looks
// there.
type Candidate struct {
	Socket string
	Origin string // "--host", "DOCKER_HOST", "docker context colima", "colima"…
}

// Choice is the engine the user asked for; empty fields say nothing.
type Choice struct {
	Flag   string // --host
	Config string // host in the settings file
}

// Candidates lists the sockets to try, in order: an explicit host, then
// what the docker command itself would use (DOCKER_HOST, then the current
// docker context), then the default paths of the common engines. The same
// socket is listed once, under its first origin.
//
// An address the user chose that names another machine ends the list. A
// local engine in its place would be the wrong one to change.
func Candidates(want Choice) []Candidate {
	home, _ := os.UserHomeDir()
	var out []Candidate
	seen := map[string]bool{}
	add := func(origin, h string) (local bool) {
		p, ok := socketPath(h)
		if !ok {
			p = h // Dial says what is wrong with it
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, Candidate{Socket: p, Origin: origin})
		}
		return ok
	}
	if want.Flag != "" {
		add("--host", want.Flag)
		return out
	}
	if h := os.Getenv("DOCKER_HOST"); h != "" {
		if !add("DOCKER_HOST", h) {
			return out
		}
	} else if want.Config != "" {
		add("host in harbor's settings", want.Config)
		return out
	}
	if name, h := currentContext(home); h != "" && !add("docker context "+name, h) {
		return out
	}
	add("default", "/var/run/docker.sock")
	if home != "" {
		add("Docker Desktop", filepath.Join(home, ".docker/run/docker.sock"))
		add("colima", filepath.Join(home, ".colima/default/docker.sock"))
		add("colima", filepath.Join(home, ".colima/docker.sock"))
		add("OrbStack", filepath.Join(home, ".orbstack/run/docker.sock"))
		add("Rancher Desktop", filepath.Join(home, ".rd/docker.sock"))
		add("Podman machine", filepath.Join(home, ".local/share/containers/podman/machine/podman.sock"))
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		add("Podman", filepath.Join(d, "podman/podman.sock"))
		add("rootless Docker", filepath.Join(d, "docker.sock"))
	}
	add("Podman", "/run/podman/podman.sock")
	return out
}

// socketPath turns "unix:///path" or "/path" into a path; ok is false for
// any other address.
func socketPath(h string) (string, bool) {
	if p, ok := strings.CutPrefix(h, "unix://"); ok {
		return p, p != ""
	}
	if strings.HasPrefix(h, "/") {
		return h, true
	}
	return "", false
}

// currentContext reads the docker CLI's current context and its endpoint,
// as `docker context use` stored them: the name in ~/.docker/config.json,
// the endpoint in contexts/meta/<sha256 of the name>/meta.json.
func currentContext(home string) (name, host string) {
	dir := os.Getenv("DOCKER_CONFIG")
	if dir == "" {
		if home == "" {
			return "", ""
		}
		dir = filepath.Join(home, ".docker")
	}
	name = os.Getenv("DOCKER_CONTEXT")
	if name == "" {
		var cfg struct{ CurrentContext string }
		if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
			_ = json.Unmarshal(b, &cfg)
		}
		name = cfg.CurrentContext
	}
	if name == "" || name == "default" {
		return "", ""
	}
	sum := sha256.Sum256([]byte(name))
	b, err := os.ReadFile(filepath.Join(dir, "contexts/meta", hex.EncodeToString(sum[:]), "meta.json"))
	if err != nil {
		return name, ""
	}
	var meta struct {
		Endpoints map[string]struct{ Host string }
	}
	if json.Unmarshal(b, &meta) != nil {
		return name, ""
	}
	return name, meta.Endpoints["docker"].Host
}
