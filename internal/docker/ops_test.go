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
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			io.WriteString(w, `[{"Names":["/db"],"NetworkSettings":{"Networks":{"used":{"NetworkID":"n2"}}}}]`)
		case strings.HasSuffix(r.URL.Path, "/networks"):
			io.WriteString(w, `[{"Id":"n1","Name":"idle"},{"Id":"n2","Name":"used"}]`)
		}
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

// Podman removes a network containers are using: harbor must not ask.
func TestNetworkInUseIsNotRemoved(t *testing.T) {
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete:
			t.Error("asked to remove it")
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			io.WriteString(w, `[{"Names":["/db"],"NetworkSettings":{"Networks":{"shop_default":{"NetworkID":""}}}}]`)
		case strings.HasSuffix(r.URL.Path, "/networks"):
			io.WriteString(w, `[{"Id":"n2","Name":"shop_default"}]`)
		}
	}))
	c, err := Dial(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveNetwork(context.Background(), "n2"); err == nil || !strings.Contains(err.Error(), "db is connected") {
		t.Errorf("err = %v", err)
	}
}

// Podman's disk report garbles images; its image list does not.
func TestDiskUsageOfPodman(t *testing.T) {
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/system/df"):
			io.WriteString(w, `{"Images":[{"Id":"0afd","RepoTags":["3.23"],"Size":9,"SharedSize":8}]}`)
		case strings.HasSuffix(r.URL.Path, "/images/json"):
			io.WriteString(w, `[{"Id":"sha256:0afd","RepoTags":["docker.io/library/alpine:3.23"],"Size":9}]`)
		}
	}))
	c, err := Dial(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.DiskUsage(context.Background())
	if err != nil || len(d.Images) != 1 || d.Images[0].Name() != "docker.io/library/alpine:3.23" || d.Images[0].SharedSize != -1 {
		t.Errorf("%+v, %v", d.Images, err)
	}
}

func TestReadPull(t *testing.T) {
	var mid, last PullProgress
	err := readPull(strings.NewReader(`{"status":"Pulling from library/redis","id":"8"}
{"status":"Already exists","id":"a"}
{"status":"Pulling fs layer","id":"b"}
{"status":"Downloading","id":"b","progressDetail":{"current":30,"total":100}}
{"status":"Download complete","id":"manifest"}
`), func(p PullProgress) { mid, last = last, p })
	if err != nil || mid.Done != 30 || mid.Total != 100 || mid.Layers != 2 || mid.LayersDone != 1 || last.LayersDone != 2 {
		t.Errorf("progress %+v, then %+v, %v", mid, last, err)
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

// An engine accepts a memory limit below what the container uses, and the
// kernel kills it: harbor must not ask.
func TestLimitsThatWouldKillAreNotSent(t *testing.T) {
	var sent string
	sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/abc/json"):
			io.WriteString(w, `{"State":{"Running":true}}`)
		case strings.HasSuffix(r.URL.Path, "/stats"):
			io.WriteString(w, `{"memory_stats":{"usage":104857600,"stats":{"inactive_file":52428800}}}`) // 50 MiB
		case strings.HasSuffix(r.URL.Path, "/update"):
			b, _ := io.ReadAll(r.Body)
			sent = strings.TrimSpace(string(b))
			io.WriteString(w, `{"Warnings":null}`)
		}
	}))
	ctx := context.Background()
	c, err := Dial(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateLimits(ctx, "abc", Limits{Memory: 50 << 20, MemorySwap: 100 << 20}); err == nil || sent != "" {
		t.Errorf("sent %q, %v", sent, err)
	}
	if err := c.UpdateLimits(ctx, "abc", Limits{NanoCPUs: 1.5e9, Memory: 60 << 20, MemorySwap: 120 << 20}); err != nil || sent != `{"NanoCpus":1500000000,"Memory":62914560,"MemorySwap":125829120}` {
		t.Errorf("sent %q, %v", sent, err)
	}
}
