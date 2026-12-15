package docker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Each operation sends the request it should, and none asks to force.
func TestOperationsAskForWhatTheyShould(t *testing.T) {
	var got string
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			return
		}
		got = r.Method + " " + strings.TrimPrefix(r.URL.RequestURI(), "/v"+MinAPIVersion)
		if strings.Contains(r.URL.Path, "/prune") {
			io.WriteString(w, `{"SpaceReclaimed":42}`)
		}
	}))
	ctx := context.Background()
	c, err := Dial(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		want string
		do   func() error
	}{
		{"DELETE /containers/abc", func() error { return c.RemoveContainer(ctx, "abc", false) }},
		{"DELETE /containers/abc?v=1", func() error { return c.RemoveContainer(ctx, "abc", true) }},
		{"DELETE /images/localhost:5000/shop/api:1.4", func() error { return c.RemoveImage(ctx, "localhost:5000/shop/api:1.4") }},
		{"DELETE /images/a%3Fforce=1", func() error { return c.RemoveImage(ctx, "a?force=1") }},
		{"DELETE /volumes/data", func() error { return c.RemoveVolume(ctx, "data") }},
		{"DELETE /networks/n1", func() error { return c.RemoveNetwork(ctx, "n1") }},
		{"POST /images/create?fromImage=nginx&tag=latest", func() error { return c.Pull(ctx, "nginx", nil) }},
		{"POST /images/create?fromImage=localhost%3A5000%2Fapi&tag=latest", func() error { return c.Pull(ctx, "localhost:5000/api", nil) }},
		{"POST /images/create?fromImage=redis%3A8", func() error { return c.Pull(ctx, "redis:8", nil) }},
		{"POST /build/prune?all=1", func() error {
			n, err := c.PruneBuildCache(ctx)
			if n != 42 {
				t.Errorf("freed %d", n)
			}
			return err
		}},
	} {
		if err := tc.do(); err != nil || got != tc.want {
			t.Errorf("sent %q, %v; want %q", got, err, tc.want)
		}
	}
}

func TestReadPull(t *testing.T) {
	var last PullProgress
	err := readPull(strings.NewReader(`{"status":"Pulling from library/redis","id":"8"}
{"status":"Already exists","id":"a"}
{"status":"Pulling fs layer","id":"b"}
{"status":"Downloading","id":"b","progressDetail":{"current":30,"total":100}}
{"status":"Download complete","id":"manifest"}
`), func(p PullProgress) { last = p })
	if err != nil || last.Done != 30 || last.Total != 100 || last.Layers != 2 || last.LayersDone != 1 {
		t.Errorf("progress %+v, %v", last, err)
	}
	// The engine answers 200 and then fails.
	err = readPull(strings.NewReader(`{"status":"Pulling"}{"errorDetail":{"message":"no"},"error":"manifest unknown"}`), nil)
	if err == nil || err.Error() != "manifest unknown" {
		t.Errorf("err = %v", err)
	}
	if err := readPull(strings.NewReader(`{"status":`), nil); err == nil {
		t.Error("a cut stream is not a finished pull")
	}
}

func TestPullCanBeCancelled(t *testing.T) {
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			return
		}
		io.WriteString(w, `{"status":"Pulling"}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	c, err := Dial(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Pull(ctx, "nginx", func(PullProgress) { cancel() }) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling did not end the pull")
	}
}

func FuzzReadPull(f *testing.F) {
	f.Add(`{"status":"Downloading","id":"b","progressDetail":{"current":30,"total":100}}`)
	f.Add(`{"error":"x"}`)
	f.Fuzz(func(t *testing.T, s string) {
		readPull(strings.NewReader(s), func(p PullProgress) {
			if p.LayersDone > p.Layers {
				t.Errorf("%+v", p)
			}
		})
	})
}
