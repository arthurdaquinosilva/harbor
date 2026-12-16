package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	c, err := Parse(strings.NewReader(`
# a comment
host = "ssh://me@far" # another
interval = "500ms"
tab = 'images'
sort = "cpu"
mouse = false
group = true
rewind = "0"
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "ssh://me@far" || c.Interval != 500*time.Millisecond || c.Tab != "images" || c.Sort != "cpu" ||
		*c.Mouse || !*c.Group || *c.Rewind != 0 || c.RunningOnly != nil || !c.ShouldRemember() {
		t.Errorf("%+v", c)
	}
	for in, want := range map[string]string{
		"nonsense":                    "line 1: expected key = value",
		"\ncolour = \"red\"":          "line 2: unknown setting",
		"tab = \"home\"":              "not one of containers",
		"sort = cpu":                  "quoted string",
		"mouse = yes":                 "true or false",
		"interval = \"1ms\"":          "at least 250ms",
		"interval = \"soon\"":         "not a duration",
		"rewind = \"-1m\"":            "negative",
		"mouse = true\nmouse = false": "already set on line 1",
	} {
		if _, err := Parse(strings.NewReader(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
}

// Every setting the template shows must parse when uncommented.
func TestTemplate(t *testing.T) {
	n, hosts := 0, 0
	var b strings.Builder
	for _, l := range strings.Split(Template, "\n") {
		s, ok := strings.CutPrefix(l, "# ")
		if key, _, is := strings.Cut(s, " = "); ok && is && !strings.Contains(key, " ") {
			if key == "host" {
				if hosts++; hosts > 1 {
					continue
				}
			}
			n++
			b.WriteString(s + "\n")
		}
	}
	if _, err := Parse(strings.NewReader(b.String())); err != nil || n != 11 {
		t.Errorf("%d settings, %v", n, err)
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a", "config.toml")
	if c, err := Load(p); err != nil || c.Host != "" {
		t.Errorf("a missing file: %+v, %v", c, err)
	}
	if err := WriteTemplate(p); err != nil {
		t.Fatal(err)
	}
	if err := WriteTemplate(p); !os.IsExist(err) {
		t.Errorf("overwrote the user's file: %v", err)
	}
	sp := filepath.Join(dir, "b", "state.json")
	want := State{Tab: "images", Sort: "cpu", Ungrouped: true}
	if err := SaveState(sp, want); err != nil {
		t.Fatal(err)
	}
	if got, ok := LoadState(sp); !ok || got != want {
		t.Errorf("%+v, %v", got, ok)
	}
	os.WriteFile(sp, []byte("{"), 0o600)
	if _, ok := LoadState(sp); ok {
		t.Error("a truncated state was accepted")
	}
}
