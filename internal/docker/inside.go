package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Process is one process of a container.
type Process struct {
	PID, PPID int
	User      string  // a name, or on Docker a UID other than root's
	CPU       float64 // percent of one CPU, on average since it started
	RSS       uint64  // memory in RAM, bytes; shared pages count in each
	Elapsed   time.Duration
	Command   string
}

// Processes is what runs in a container.
type Processes struct {
	List []Process
	// Inside is set when PIDs and users are the container's own (Podman).
	// Docker's are those of the engine's machine, where the same process
	// has another PID.
	Inside bool
}

// Top is GET /containers/{id}/top. Docker runs ps on its machine with the
// arguments given. Podman would run the container's own ps, which many
// images lack, unless given column names, which it reads itself.
func (c *Client) Top(ctx context.Context, id string) (Processes, error) {
	v, err := c.Version(ctx)
	if err != nil {
		return Processes{}, err
	}
	p := Processes{Inside: v.Engine() == "Podman"}
	args := "-eo pid,ppid,uid,pcpu,rss,etime,args"
	if p.Inside {
		args = "pid,ppid,user,pcpu,rss,etime,args"
	}
	var r struct {
		Titles    []string
		Processes [][]string
	}
	if _, err := c.get(ctx, "/containers/"+url.PathEscape(id)+"/top", url.Values{"ps_args": {args}}, &r); err != nil {
		return p, err
	}
	for _, row := range r.Processes {
		if len(row) != 7 {
			return p, fmt.Errorf("top: unexpected columns %v", r.Titles)
		}
		pid, err := strconv.Atoi(row[0])
		if err != nil {
			return p, fmt.Errorf("top: PID %q", row[0])
		}
		q := Process{PID: pid, User: row[2], Elapsed: parseElapsed(row[5]), Command: row[6]}
		q.PPID, _ = strconv.Atoi(row[1])
		q.CPU, _ = strconv.ParseFloat(row[3], 64)
		kib, _ := strconv.ParseUint(row[4], 10, 54)
		q.RSS = kib << 10
		if q.User == "0" {
			q.User = "root"
		}
		p.List = append(p.List, q)
	}
	return p, nil
}

// parseElapsed reads ps's [[dd-]hh:]mm:ss, or Podman's "12.2s".
func parseElapsed(s string) time.Duration {
	if !strings.Contains(s, ":") {
		d, _ := time.ParseDuration(s)
		return d
	}
	var days int
	if d, rest, ok := strings.Cut(s, "-"); ok {
		days, _ = strconv.Atoi(d)
		s = rest
	}
	secs := 0
	for _, part := range strings.Split(s, ":") {
		n, _ := strconv.Atoi(part)
		secs = secs*60 + n
	}
	return time.Duration(days)*24*time.Hour + time.Duration(secs)*time.Second
}

// ChangeKind says how a path differs from the image.
type ChangeKind int

// The kinds, as the API numbers them.
const (
	Modified ChangeKind = iota
	Added
	Deleted
)

// Change is one path in a container that differs from its image.
type Change struct {
	Path string
	Kind ChangeKind
}

// Writable is a container's writable layer: what it changed on top of its
// image, outside volumes.
type Writable struct {
	Changes []Change
	Size    int64 // bytes, -1 when unknown
}

// Changes is GET /containers/{id}/changes, and the writable layer's size.
// The engine compares file trees for it, so only ctx bounds it.
func (c *Client) Changes(ctx context.Context, id string) (Writable, error) {
	w := Writable{Size: -1}
	path := "/containers/" + url.PathEscape(id)
	read := func(path string, q url.Values, v any) error {
		resp, err := c.do(ctx, c.stream, http.MethodGet, path, q, nil)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		return json.NewDecoder(resp.Body).Decode(v)
	}
	if err := read(path+"/changes", nil, &w.Changes); err != nil {
		return w, err
	}
	var j struct{ SizeRw *int64 }
	if err := read(path+"/json", url.Values{"size": {"1"}}, &j); err == nil && j.SizeRw != nil {
		w.Size = *j.SizeRw
	}
	return w, nil
}
