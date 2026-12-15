package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Info is GET /info.
func (c *Client) Info(ctx context.Context) (Info, error) {
	var i Info
	_, err := c.get(ctx, "/info", nil, &i)
	return i, err
}

// Version is GET /version.
func (c *Client) Version(ctx context.Context) (Version, error) {
	var v Version
	_, err := c.get(ctx, "/version", nil, &v)
	return v, err
}

// Containers is GET /containers/json?all=1: every container, stopped ones
// included.
func (c *Client) Containers(ctx context.Context) ([]Container, error) {
	var cs []Container
	_, err := c.get(ctx, "/containers/json", url.Values{"all": {"1"}}, &cs)
	return cs, err
}

// Inspect is GET /containers/{id}/json. It also returns the raw answer,
// which the Inspect view shows as it came.
func (c *Client) Inspect(ctx context.Context, id string) (ContainerJSON, []byte, error) {
	var j ContainerJSON
	raw, err := c.get(ctx, "/containers/"+url.PathEscape(id)+"/json", nil, &j)
	return j, raw, err
}

// Stats is one reading of GET /containers/{id}/stats. one-shot asks the
// daemon not to wait a second for a second reading (it would compute
// "precpu" for us); harbor diffs its own readings instead.
func (c *Client) Stats(ctx context.Context, id string) (Stats, error) {
	var s Stats
	_, err := c.get(ctx, "/containers/"+url.PathEscape(id)+"/stats", url.Values{"stream": {"0"}, "one-shot": {"1"}}, &s)
	return s, err
}

// Images is GET /images/json.
func (c *Client) Images(ctx context.Context) ([]Image, error) {
	var is []Image
	_, err := c.get(ctx, "/images/json", nil, &is)
	return is, err
}

// History is GET /images/{id}/history: the image's build steps, newest
// first.
func (c *Client) History(ctx context.Context, id string) ([]HistoryItem, error) {
	var h []HistoryItem
	_, err := c.get(ctx, "/images/"+url.PathEscape(id)+"/history", nil, &h)
	return h, err
}

// InspectImage is GET /images/{id}/json.
func (c *Client) InspectImage(ctx context.Context, id string) (ImageJSON, error) {
	var j ImageJSON
	_, err := c.get(ctx, "/images/"+url.PathEscape(id)+"/json", nil, &j)
	return j, err
}

// DiskUsage is GET /system/df. The daemon walks every volume to size it,
// so this can take seconds.
func (c *Client) DiskUsage(ctx context.Context) (DiskUsage, error) {
	var d DiskUsage
	resp, err := c.do(ctx, c.stream, http.MethodGet, "/system/df", nil, nil)
	if err != nil {
		return d, err
	}
	defer resp.Body.Close()
	if err = json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return d, err
	}
	// Podman's report names images by their tag alone ("3.23"), counts its
	// intermediate ones, and gives as shared the size of the whole image.
	// Its IDs lack the algorithm, which tells it apart. Its image list has
	// the names; how much is shared stays unknown.
	if len(d.Images) > 0 && !strings.Contains(d.Images[0].ID, ":") {
		if d.Images, err = c.Images(ctx); err != nil {
			return d, err
		}
		for i := range d.Images {
			d.Images[i].SharedSize = -1
		}
	}
	return d, nil
}

// Volumes is GET /volumes: names and mountpoints, without sizes.
func (c *Client) Volumes(ctx context.Context) ([]Volume, error) {
	var v struct{ Volumes []Volume }
	_, err := c.get(ctx, "/volumes", nil, &v)
	return v.Volumes, err
}

// Action runs a lifecycle action on a container: start, stop, restart,
// pause, unpause or kill.
func (c *Client) Action(ctx context.Context, id, action string) error {
	switch action {
	case "start", "stop", "restart", "pause", "unpause", "kill":
	default:
		return fmt.Errorf("unknown action %q", action)
	}
	// Stopping waits for the container's grace period, which may be longer
	// than any request timeout: only ctx bounds it.
	resp, err := c.do(ctx, c.stream, http.MethodPost, "/containers/"+url.PathEscape(id)+"/"+action, nil, nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Events streams GET /events from since until ctx ends. Events arrive on
// the returned channel; it closes when the stream does, after sending any
// error on errc.
func (c *Client) Events(ctx context.Context, since time.Time) (<-chan Event, <-chan error) {
	out := make(chan Event, 64)
	errc := make(chan error, 1)
	go func() {
		defer close(out)
		q := url.Values{}
		if !since.IsZero() {
			q.Set("since", strconv.FormatInt(since.Unix(), 10))
		}
		resp, err := c.do(ctx, c.stream, http.MethodGet, "/events", q, nil)
		if err != nil {
			if ctx.Err() == nil { // not the caller giving up
				errc <- err
			}
			return
		}
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var e Event
			if json.Unmarshal(sc.Bytes(), &e) != nil {
				continue
			}
			select {
			case out <- e:
			case <-ctx.Done():
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err := sc.Err(); err != nil {
			errc <- err
		} else {
			errc <- ErrStreamEnded
		}
	}()
	return out, errc
}

// ErrStreamEnded is what Events reports when the engine closes the
// stream: it was restarted, or its VM went to sleep.
var ErrStreamEnded = errors.New("the engine closed the event stream")
