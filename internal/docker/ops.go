package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Network is one entry of GET /networks.
type Network struct {
	ID     string `json:"Id"`
	Name   string
	Driver string
	Scope  string
	Labels map[string]string
	// Internal networks have no route out of the engine's machine.
	Internal   bool
	EnableIPv6 bool
	IPAM       struct {
		Config []struct{ Subnet, Gateway string }
	}
	Options map[string]string
}

// Predefined reports whether the engine made the network itself; it cannot
// be removed.
func (n Network) Predefined() bool {
	switch n.Name {
	case "bridge", "host", "none", "podman":
		return true
	}
	return false
}

// Networks is GET /networks.
func (c *Client) Networks(ctx context.Context) ([]Network, error) {
	var ns []Network
	_, err := c.get(ctx, "/networks", nil, &ns)
	return ns, err
}

// delete sends a DELETE request. The engine may take its time removing
// files, so only ctx bounds it.
func (c *Client) delete(ctx context.Context, path string, q url.Values) error {
	resp, err := c.do(ctx, c.stream, http.MethodDelete, path, q, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

// RemoveContainer is DELETE /containers/{id}, and with volumes, of its
// anonymous volumes too. It never forces: the engine refuses to remove a
// running container, as it may have been started since harbor looked.
func (c *Client) RemoveContainer(ctx context.Context, id string, volumes bool) error {
	q := url.Values{}
	if volumes {
		q.Set("v", "1")
	}
	return c.delete(ctx, "/containers/"+url.PathEscape(id), q)
}

// RemoveImage is DELETE /images/{name}. Given a tag it removes the tag,
// and the image with its last one. It never forces: the engine refuses
// while a container uses the image.
func (c *Client) RemoveImage(ctx context.Context, name string) error {
	return c.delete(ctx, "/images/"+escapeRef(name), nil)
}

// RemoveVolume is DELETE /volumes/{name}; the engine refuses while a
// container, even a stopped one, mounts it.
func (c *Client) RemoveVolume(ctx context.Context, name string) error {
	return c.delete(ctx, "/volumes/"+url.PathEscape(name), nil)
}

// RemoveNetwork is DELETE /networks/{id}. Docker refuses while a running
// container is connected to it; Podman removes it all the same, after
// which the container can neither stop cleanly nor start. So this looks
// first, and refuses for both, for stopped containers too.
func (c *Client) RemoveNetwork(ctx context.Context, id string) error {
	ns, err := c.Networks(ctx)
	if err != nil {
		return err
	}
	var cs []struct {
		Names           []string
		NetworkSettings struct {
			Networks map[string]struct{ NetworkID string }
		}
	}
	if _, err := c.get(ctx, "/containers/json", url.Values{"all": {"1"}}, &cs); err != nil {
		return err
	}
	name := id
	for _, n := range ns {
		if n.ID == id {
			name = n.Name
		}
	}
	for _, ct := range cs {
		for n, e := range ct.NetworkSettings.Networks {
			if (n == name || e.NetworkID == id) && len(ct.Names) > 0 {
				return &APIError{Status: http.StatusConflict, Message: "container " + strings.TrimPrefix(ct.Names[0], "/") + " is connected to it"}
			}
		}
	}
	return c.delete(ctx, "/networks/"+url.PathEscape(id), nil)
}

// PruneBuildCache is POST /build/prune?all=1: it drops every build cache
// entry no build is using, and returns the bytes it freed.
func (c *Client) PruneBuildCache(ctx context.Context) (int64, error) {
	resp, err := c.do(ctx, c.stream, http.MethodPost, "/build/prune", url.Values{"all": {"1"}}, nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var r struct{ SpaceReclaimed int64 }
	err = json.NewDecoder(resp.Body).Decode(&r)
	return r.SpaceReclaimed, err
}

// escapeRef escapes an image reference for a path, keeping the slashes the
// engine's router expects: "shop/api:1.4".
func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// PullProgress is how far a pull has got.
type PullProgress struct {
	Status      string // the engine's latest message
	Done, Total int64  // bytes downloaded, of the layers whose size is known
	Layers      int    // layers the image needs
	LayersDone  int    // of them, here already or complete
}

// Pull downloads an image by reference, "nginx" meaning "nginx:latest",
// calling progress as it goes. It uses no registry credentials.
func (c *Client) Pull(ctx context.Context, ref string, progress func(PullProgress)) error {
	q := url.Values{"fromImage": {ref}}
	if !hasTag(ref) {
		q.Set("tag", "latest") // without one, the engine pulls every tag
	}
	resp, err := c.do(ctx, c.stream, http.MethodPost, "/images/create", q, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return readPull(resp.Body, progress)
}

// hasTag reports whether ref names a tag or digest. A colon before the
// last slash is a registry's port: localhost:5000/api.
func hasTag(ref string) bool {
	return strings.Contains(ref[strings.LastIndex(ref, "/")+1:], ":") || strings.Contains(ref, "@")
}

// readPull reads the JSON messages of a pull. The response is 200 before
// the pull begins, so a failure is a message too.
func readPull(r io.Reader, progress func(PullProgress)) error {
	type layer struct {
		cur, total int64
		done       bool
	}
	layers := map[string]*layer{}
	dec := json.NewDecoder(r)
	for {
		var msg struct {
			ID, Status, Error string
			ProgressDetail    struct{ Current, Total int64 }
		}
		if err := dec.Decode(&msg); errors.Is(err, io.EOF) {
			if progress != nil && len(layers) > 0 { // Podman does not say when a layer is complete
				progress(PullProgress{Status: "Pull complete", Layers: len(layers), LayersDone: len(layers)})
			}
			return nil
		} else if err != nil {
			return err
		}
		if msg.Error != "" {
			return errors.New(msg.Error)
		}
		l := layers[msg.ID]
		switch msg.Status {
		// Only these name a layer: with the containerd image store, the
		// image's manifests and config are downloaded with an ID too.
		case "Pulling fs layer", "Already exists":
			if l == nil {
				l = &layer{}
				layers[msg.ID] = l
			}
		}
		if l != nil {
			switch msg.Status {
			case "Downloading":
				l.cur, l.total = msg.ProgressDetail.Current, max(l.total, msg.ProgressDetail.Total)
			case "Download complete", "Extracting":
				l.cur = l.total
			case "Pull complete", "Already exists":
				l.cur, l.done = l.total, true
			}
		}
		p := PullProgress{Status: msg.Status, Layers: len(layers)}
		for _, l := range layers {
			p.Done, p.Total = p.Done+l.cur, p.Total+l.total
			if l.done {
				p.LayersDone++
			}
		}
		if progress != nil {
			progress(p)
		}
	}
}

// Limits are a container's CPU and memory limits, as POST
// /containers/{id}/update takes them. Zero leaves one as it is: the API
// has no way to take a limit away.
type Limits struct {
	NanoCPUs   int64 `json:"NanoCpus,omitempty"`
	CPUQuota   int64 `json:"CpuQuota,omitempty"` // for a container made with --cpu-quota, which refuses NanoCPUs
	CPUPeriod  int64 `json:"CpuPeriod,omitempty"`
	Memory     int64 `json:",omitempty"`
	MemorySwap int64 `json:",omitempty"` // memory and swap together; -1 for no limit
}

// UpdateLimits is POST /containers/{id}/update. Engines accept a memory
// limit below what the container uses, and the kernel then kills it at
// once, so this looks first, and refuses.
func (c *Client) UpdateLimits(ctx context.Context, id string, l Limits) error {
	var now ContainerJSON
	if l.Memory > 0 {
		var err error
		if now, _, err = c.Inspect(ctx, id); err != nil {
			return err
		}
	}
	if now.State.Running || now.State.Paused || now.State.Restarting { // Podman has no stats for a stopped one
		st, err := c.Stats(ctx, id)
		if err != nil {
			return fmt.Errorf("cannot tell how much memory it uses: %w", err)
		}
		if used := st.MemUsed(); used >= uint64(l.Memory) {
			return &APIError{Status: http.StatusConflict, Message: fmt.Sprintf("it now uses %d MiB, and a limit of %d MiB would kill it", used>>20, l.Memory>>20)}
		}
	}
	return c.post(ctx, "/containers/"+url.PathEscape(id)+"/update", nil, l, nil)
}
