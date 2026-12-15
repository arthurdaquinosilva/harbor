// Package docker is a small client for the Docker Engine API, spoken over
// the daemon's Unix socket, or over SSH to another machine's.
//
// The docker command is itself only such a client: `docker ps` is
// GET /containers/json, `docker stats` is GET /containers/{id}/stats. harbor
// talks to the same API directly, so it works with any engine that serves
// it: Docker Engine, Docker Desktop, colima, OrbStack, Rancher Desktop and
// Podman's compatibility socket.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to one engine.
type Client struct {
	socket  string
	version string // API version negotiated with the daemon, e.g. "1.54"
	http    *http.Client
	stream  *http.Client // no timeout: for logs and events
	dial    func(ctx context.Context) (net.Conn, error)
	tunnel  *tunnel // nil for a local socket

	// Trace, when set, is called after every request (for --debug).
	Trace func(method, path string, status int, d time.Duration, err error)
}

// MaxAPIVersion is the newest API version harbor knows. Newer daemons serve
// older versions unchanged, so asking for at most this keeps their answers
// in the shape harbor expects.
const MaxAPIVersion = "1.54"

// MinAPIVersion is the oldest version harbor needs (Docker 19.03).
const MinAPIVersion = "1.40"

// APIError is a non-2xx answer from the daemon, with its message.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status) }

// IsNotFound reports whether err is the daemon saying "no such object".
func IsNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// Dial opens a client for the engine at address, a socket's path or
// ssh://user@host, and negotiates the API
// version with GET /_ping, which every engine answers without a version
// prefix.
func Dial(ctx context.Context, address string) (*Client, error) {
	c := &Client{socket: address}
	switch {
	case IsRemote(address):
		r, err := parseSSH(address)
		if err != nil {
			return nil, err
		}
		c.tunnel = &tunnel{to: r}
		c.dial = c.tunnel.dial
	case strings.HasPrefix(address, "/"):
		c.dial = func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", address)
		}
	default:
		return nil, errors.New("harbor speaks to a Unix socket (unix:///path) or over SSH (ssh://user@host), not to this")
	}
	if err := c.ping(ctx); err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // Get "http://docker/_ping": says nothing to a person
			err = ue.Err
		}
		if c.tunnel != nil {
			err = c.tunnel.why(err)
		}
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) ping(ctx context.Context) error {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) { return c.dial(ctx) }
	tr := &http.Transport{DialContext: dial, MaxIdleConns: 16, MaxIdleConnsPerHost: 16, IdleConnTimeout: 30 * time.Second}
	c.http = &http.Client{Transport: tr, Timeout: 15 * time.Second}
	c.stream = &http.Client{Transport: &http.Transport{DialContext: dial}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/_ping", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ping: HTTP %d", resp.StatusCode)
	}
	c.version = negotiate(resp.Header.Get("Api-Version"))
	return nil
}

// negotiate picks the API version to use: the daemon's, capped at ours.
func negotiate(server string) string {
	if server == "" {
		return MinAPIVersion
	}
	if versionLess(MaxAPIVersion, server) {
		return MaxAPIVersion
	}
	return server
}

// versionLess compares "1.41"-style versions numerically.
func versionLess(a, b string) bool {
	var a1, a2, b1, b2 int
	fmt.Sscanf(a, "%d.%d", &a1, &a2)
	fmt.Sscanf(b, "%d.%d", &b1, &b2)
	return a1 < b1 || (a1 == b1 && a2 < b2)
}

// Socket is the address this client talks to: a Unix socket's path, or
// ssh://user@host.
func (c *Client) Socket() string { return c.socket }

// APIVersion is the negotiated API version.
func (c *Client) APIVersion() string { return c.version }

func (c *Client) url(path string, q url.Values) string {
	u := "http://docker/v" + c.version + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

// do sends a request and returns the response if it succeeded. The caller
// closes the body.
func (c *Client) do(ctx context.Context, hc *http.Client, method, path string, q url.Values, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path, q), rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	start := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		c.trace(method, path, 0, start, err)
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		e := &APIError{Status: resp.StatusCode}
		var m struct{ Message string }
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if json.Unmarshal(b, &m) == nil && m.Message != "" {
			e.Message = m.Message
		} else {
			e.Message = strings.TrimSpace(string(b))
		}
		c.trace(method, path, resp.StatusCode, start, e)
		return nil, e
	}
	c.trace(method, path, resp.StatusCode, start, nil)
	return resp, nil
}

func (c *Client) trace(method, path string, status int, start time.Time, err error) {
	if c.Trace != nil {
		c.Trace(method, path, status, time.Since(start), err)
	}
}

// get decodes the JSON answer to GET path into out, and returns the raw
// bytes too.
func (c *Client) get(ctx context.Context, path string, q url.Values, out any) ([]byte, error) {
	resp, err := c.do(ctx, c.http, http.MethodGet, path, q, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return b, fmt.Errorf("decoding %s: %w", path, err)
		}
	}
	return b, nil
}

func (c *Client) post(ctx context.Context, path string, q url.Values, body, out any) error {
	resp, err := c.do(ctx, c.http, http.MethodPost, path, q, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

// Close releases idle connections, and ends the ssh of a remote engine.
func (c *Client) Close() {
	if c.tunnel != nil {
		defer c.tunnel.close()
	}
	c.http.CloseIdleConnections()
	c.stream.CloseIdleConnections()
}
