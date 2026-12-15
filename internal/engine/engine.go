// Package engine turns an engine's raw, cumulative counters into the rates
// and fractions a human wants to see, and keeps what the UI needs between
// readings.
//
// The split follows pulse: a Source only reads (container lists, cgroup
// counters as the daemon reports them: CPU nanoseconds, bytes received
// since the container started), while the Sampler remembers the previous
// reading and divides the differences by the time between them. The
// daemon never says "this container uses 40% CPU"; it says "this cgroup
// has run for N nanoseconds", and two readings make a rate.
package engine

import (
	"context"
	"io"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

// Source reads an engine's state. *Live (a real engine) and *Demo
// implement it.
type Source interface {
	Info(ctx context.Context) (docker.Info, error)
	Version(ctx context.Context) (docker.Version, error)
	Containers(ctx context.Context) ([]docker.Container, error)
	Stats(ctx context.Context, id string) (docker.Stats, error)
	Inspect(ctx context.Context, id string) (docker.ContainerJSON, []byte, error)
	Events(ctx context.Context, since time.Time) (<-chan docker.Event, <-chan error)
	Logs(ctx context.Context, id string, o docker.LogOptions) (LogStream, error)
	Images(ctx context.Context) ([]docker.Image, error)
	History(ctx context.Context, id string) ([]docker.HistoryItem, error)
	InspectImage(ctx context.Context, id string) (docker.ImageJSON, error)
	DiskUsage(ctx context.Context) (docker.DiskUsage, error)
	// Top and Changes look inside a container: what runs in it, and what
	// it changed on top of its image.
	Top(ctx context.Context, id string) (docker.Processes, error)
	Changes(ctx context.Context, id string) (docker.Writable, error)
	// StatFile, ListDir and Archive read a container's files.
	StatFile(ctx context.Context, id, name string) (docker.File, error)
	ListDir(ctx context.Context, id, dir string) (docker.Dir, error)
	Archive(ctx context.Context, id, name string) (io.ReadCloser, error)
	Networks(ctx context.Context) ([]docker.Network, error)
	// Do runs one operation, and returns the bytes it freed when the
	// engine says.
	Do(ctx context.Context, op Op) (freed int64, err error)
	Pull(ctx context.Context, ref string, progress func(docker.PullProgress)) error
	// Endpoint describes where the engine is, for the header and doctor.
	Endpoint() string
}

// LogStream yields log lines until io.EOF.
type LogStream interface {
	Next() (docker.LogLine, error)
	Close() error
}

// Live is a Source backed by a real engine.
type Live struct {
	*docker.Client
	Origin string // why harbor chose this socket: "docker context colima"
}

// LiveOf is the real engine behind src, also when src wraps it to record
// its answers.
func LiveOf(src Source) (*Live, bool) {
	if w, ok := src.(interface{ Unwrap() Source }); ok {
		src = w.Unwrap()
	}
	l, ok := src.(*Live)
	return l, ok
}

// Logs implements Source.
func (l *Live) Logs(ctx context.Context, id string, o docker.LogOptions) (LogStream, error) {
	r, err := l.Client.Logs(ctx, id, o)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// Endpoint implements Source.
func (l *Live) Endpoint() string { return l.Socket() }

// ConnectTimeout is how long finding an engine may take. Logging in over
// SSH takes longer than opening a socket.
func ConnectTimeout(want docker.Choice) time.Duration {
	for _, c := range docker.Candidates(want) {
		if docker.IsRemote(c.Socket) {
			return 20 * time.Second
		}
	}
	return 5 * time.Second
}

// Connect finds an engine: the first candidate socket that answers a ping.
// It returns every attempt's error when none does, for the caller to show.
func Connect(ctx context.Context, want docker.Choice) (*Live, []Attempt) {
	var tries []Attempt
	for _, c := range docker.Candidates(want) {
		cl, err := docker.Dial(ctx, c.Socket)
		tries = append(tries, Attempt{Candidate: c, Err: err})
		if err == nil {
			return &Live{Client: cl, Origin: c.Origin}, tries
		}
	}
	return nil, tries
}

// Attempt is one socket harbor tried.
type Attempt struct {
	docker.Candidate
	Err error
}
