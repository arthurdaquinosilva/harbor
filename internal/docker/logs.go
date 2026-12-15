package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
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
	// Since leaves out lines up to and including this time.
	Since time.Time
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
	if !o.Since.IsZero() {
		t := o.Since.Add(1) // the engine includes the moment itself
		q.Set("since", fmt.Sprintf("%d.%09d", t.Unix(), t.Nanosecond()))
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
		// At most a buffer at a time: a line may be any length.
		b, err := l.r.ReadSlice('\n')
		l.add(Stdout, b)
		if errors.Is(err, bufio.ErrBufferFull) {
			return nil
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
	// Read the frame in pieces rather than allocating its stated length:
	// a stream read with the wrong TTY setting turns text into headers,
	// and "hello wo" would ask for 1.8 GB.
	n := int64(binary.BigEndian.Uint32(hdr[4:]))
	var buf [32 << 10]byte
	for n > 0 {
		k, err := io.ReadFull(l.r, buf[:min(n, int64(len(buf)))])
		l.add(stream, buf[:k])
		n -= int64(k)
		if err != nil {
			return io.EOF
		}
	}
	return nil
}

// maxLineLen is the longest line harbor keeps whole: a container that
// prints megabytes without a newline gets them split, not buffered.
const maxLineLen = 64 << 10

func (l *LogReader) add(stream int, b []byte) {
	p := &l.partial[stream]
	emit := func() {
		l.pending = append(l.pending, parseLine(stream, p.String()))
		p.Reset()
	}
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		seg := b
		if i >= 0 {
			seg = b[:i]
		}
		for p.Len()+len(seg) > maxLineLen { // split, rather than buffer, a huge line
			k := maxLineLen - p.Len()
			p.Write(seg[:k])
			emit()
			seg = seg[k:]
		}
		p.Write(seg)
		if i < 0 {
			return
		}
		emit()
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
