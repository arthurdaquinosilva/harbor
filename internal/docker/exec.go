package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ExecSession is a running `docker exec`: a new process started inside a
// container's namespaces and cgroup, with its terminal wired to Conn.
type ExecSession struct {
	ID   string
	Conn io.ReadWriteCloser
}

// DefaultShell starts bash when the image has it, sh otherwise.
var DefaultShell = []string{"/bin/sh", "-c", "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"}

// Exec creates an exec instance and starts it with a TTY, as `docker exec
// -it` does: POST /containers/{id}/exec, then POST /exec/{id}/start on a
// connection the daemon upgrades from HTTP to a raw byte stream
// ("Upgrade: tcp"), which then carries the terminal both ways.
func (c *Client) Exec(ctx context.Context, container string, cmd []string, height, width uint) (*ExecSession, error) {
	cfg := ExecConfig{AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: true, Cmd: cmd,
		Env: []string{"TERM=xterm-256color"}}
	if height > 0 && width > 0 {
		cfg.ConsoleSize = &[2]uint{height, width}
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := c.post(ctx, "/containers/"+url.PathEscape(container)+"/exec", nil, cfg, &created); err != nil {
		return nil, err
	}
	conn, err := c.hijack(ctx, "/exec/"+created.ID+"/start", map[string]any{"Detach": false, "Tty": true})
	if err != nil {
		return nil, err
	}
	return &ExecSession{ID: created.ID, Conn: conn}, nil
}

// ResizeExec tells the daemon the terminal's new size.
func (c *Client) ResizeExec(ctx context.Context, id string, height, width uint) error {
	q := url.Values{"h": {strconv.FormatUint(uint64(height), 10)}, "w": {strconv.FormatUint(uint64(width), 10)}}
	return c.post(ctx, "/exec/"+id+"/resize", q, nil, nil)
}

// InspectExec is GET /exec/{id}/json: whether it still runs, and its exit
// code once it does not.
func (c *Client) InspectExec(ctx context.Context, id string) (ExecInspect, error) {
	var e ExecInspect
	_, err := c.get(ctx, "/exec/"+id+"/json", nil, &e)
	return e, err
}

// hijack sends a POST asking to upgrade the connection, and returns the
// connection once the daemon answers 101 Switching Protocols (or 200, as
// older daemons do).
func (c *Client) hijack(ctx context.Context, path string, body any) (io.ReadWriteCloser, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, c.url(path, nil), strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		conn.Close()
		return nil, &APIError{Status: resp.StatusCode, Message: strings.TrimSpace(string(msg))}
	}
	return &hijacked{Reader: br, Conn: conn}, nil
}

// hijacked reads through the buffered reader, which may already hold the
// first bytes of output, and writes to the connection.
type hijacked struct {
	io.Reader
	net.Conn
}

func (h *hijacked) Read(p []byte) (int, error) { return h.Reader.Read(p) }

// CloseWrite signals end of input, so the shell sees EOF on stdin.
func (h *hijacked) CloseWrite() error {
	if cw, ok := h.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (h *hijacked) String() string { return fmt.Sprintf("exec over %s", h.Conn.RemoteAddr()) }
