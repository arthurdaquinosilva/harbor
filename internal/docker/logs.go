package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Stream numbers, as in the multiplexed log format's first byte.
const (
	Stdout = 1
	Stderr = 2
)

// LogLine is one line a container wrote.
type LogLine struct {
	Stream int // Stdout or Stderr; Stdout for TTY containers, which merge them
	Time   time.Time
	Text   string
}

// LogOptions select what GET /containers/{id}/logs returns.
type LogOptions struct {
	Tail   int  // lines from the end; 0 means all
	Follow bool // keep the stream open for new lines
	TTY    bool // the container has a TTY: its stream is raw, not framed
}

// LogReader yields a container's log lines.
type LogReader struct {
	body    io.ReadCloser
	r       *bufio.Reader
	tty     bool
	pending []LogLine
	partial [3]bytes.Buffer // an unfinished line per stream
}

// Logs opens GET /containers/{id}/logs with timestamps, which the daemon
// prepends to every line (RFC 3339, nanoseconds).
//
// Without a TTY the daemon multiplexes stdout and stderr into one stream of
// frames: an 8-byte header (stream number, three zero bytes, a big-endian
// uint32 length) followed by that many bytes of output. Frames do not align
// with lines, so LogReader keeps the unfinished end of each stream.
func (c *Client) Logs(ctx context.Context, id string, o LogOptions) (*LogReader, error) {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}}
	if o.Tail > 0 {
		q.Set("tail", strconv.Itoa(o.Tail))
	}
	if o.Follow {
		q.Set("follow", "1")
	}
	resp, err := c.do(ctx, c.stream, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs", q, nil)
	if err != nil {
		return nil, err
	}
	return NewLogReader(resp.Body, o.TTY), nil
}

// NewLogReader reads log lines from a logs answer body.
func NewLogReader(body io.ReadCloser, tty bool) *LogReader {
	return &LogReader{body: body, r: bufio.NewReaderSize(body, 32<<10), tty: tty}
}

// Next returns the next line, or io.EOF at the end of the stream.
func (l *LogReader) Next() (LogLine, error) {
	for len(l.pending) == 0 {
		if err := l.fill(); err != nil {
			// Flush unfinished lines at the end of the stream.
			for s := 1; s <= 2; s++ {
				if l.partial[s].Len() > 0 {
					l.pending = append(l.pending, parseLine(s, l.partial[s].String()))
					l.partial[s].Reset()
				}
			}
			if len(l.pending) == 0 {
				return LogLine{}, err
			}
		}
	}
	line := l.pending[0]
	l.pending = l.pending[1:]
	return line, nil
}

func (l *LogReader) fill() error {
	if l.tty {
		s, err := l.r.ReadString('\n')
		if s != "" {
			l.add(Stdout, []byte(s))
		}
		return err
	}
	var hdr [8]byte
	if _, err := io.ReadFull(l.r, hdr[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			err = io.EOF
		}
		return err
	}
	stream := int(hdr[0])
	if stream != Stdout && stream != Stderr {
		stream = Stdout // stdin (0) or an unknown stream: show it as output
	}
	n := binary.BigEndian.Uint32(hdr[4:])
	buf := make([]byte, n)
	if _, err := io.ReadFull(l.r, buf); err != nil {
		return io.EOF
	}
	l.add(stream, buf)
	return nil
}

func (l *LogReader) add(stream int, b []byte) {
	p := &l.partial[stream]
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			p.Write(b)
			return
		}
		p.Write(b[:i])
		l.pending = append(l.pending, parseLine(stream, p.String()))
		p.Reset()
		b = b[i+1:]
	}
}

// parseLine splits the timestamp the daemon prepended from the text.
func parseLine(stream int, s string) LogLine {
	s = strings.TrimSuffix(s, "\r")
	line := LogLine{Stream: stream, Text: s}
	if ts, rest, ok := strings.Cut(s, " "); ok {
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			line.Time, line.Text = t, rest
		}
	}
	return line
}

// Close ends the stream.
func (l *LogReader) Close() error { return l.body.Close() }
