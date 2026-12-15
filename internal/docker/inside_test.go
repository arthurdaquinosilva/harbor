package docker

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTop(t *testing.T) {
	for _, tc := range []struct{ name, version, args, answer, user string }{
		{"docker", `{"Platform":{"Name":"Docker Engine"},"Components":[{"Name":"Engine"}]}`, "-eo pid,ppid,uid",
			`{"Titles":["PID","PPID","UID","%CPU","RSS","ELAPSED","COMMAND"],"Processes":[["226666","1","0","1.5","8548","1-02:03:04","nginx: master"]]}`, "root"},
		{"podman", `{"Components":[{"Name":"Podman Engine"}]}`, "pid,ppid,user",
			`{"Titles":["PID","PPID","USER","%CPU","RSS","ELAPSED","COMMAND"],"Processes":[["226666","1","nginx","1.500","8548","26h3m4s","nginx: master"]]}`, "nginx"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := fakeEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/version"):
					io.WriteString(w, tc.version)
				case strings.HasSuffix(r.URL.Path, "/top"):
					if a := r.URL.Query().Get("ps_args"); !strings.HasPrefix(a, tc.args) {
						t.Errorf("ps_args %q", a)
					}
					io.WriteString(w, tc.answer)
				}
			}))
			c, err := Dial(context.Background(), sock)
			if err != nil {
				t.Fatal(err)
			}
			p, err := c.Top(context.Background(), "x")
			if err != nil || len(p.List) != 1 || p.Inside != (tc.name == "podman") {
				t.Fatalf("%+v, %v", p, err)
			}
			want := Process{226666, 1, tc.user, 1.5, 8548 << 10, 26*time.Hour + 3*time.Minute + 4*time.Second, "nginx: master"}
			if p.List[0] != want {
				t.Errorf("got %+v, want %+v", p.List[0], want)
			}
		})
	}
}

func TestParseElapsed(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"00:05": 5 * time.Second, "02:03:04": 2*time.Hour + 3*time.Minute + 4*time.Second, "12.5s": 12500 * time.Millisecond, "": 0, "x-y:z": 0,
	} {
		if got := parseElapsed(in); got != want {
			t.Errorf("%q = %v, want %v", in, got, want)
		}
	}
}
