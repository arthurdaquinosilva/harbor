package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

func TestWhy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   []string
	}{
		{"importer", whyWrong, []string{"◆ Restarting", "out of memory", "Last events", "OOM-killed", "Last log lines", "Killed"}},
		{"api", whyFine, []string{"api  shop/api:1.4.2", "● Running normally", "Last log lines"}},
		{"report", whyWrong, []string{"◆ ", "KeyError"}},
		{"", whyWrong, []string{"◆ importer keeps crashing"}},
		{"nothere", whyNoIdea, []string{`no container is called "nothere"`}},
	} {
		var b bytes.Buffer
		got := why(context.Background(), engine.NewDemo(nil), tc.name, 10*time.Millisecond, &b)
		if got != tc.status {
			t.Errorf("%q: status %d, want %d\n%s", tc.name, got, tc.status, b.String())
		}
		for _, w := range tc.want {
			if !strings.Contains(b.String(), w) {
				t.Errorf("%q: missing %q in\n%s", tc.name, w, b.String())
			}
		}
		if strings.Contains(b.String(), "press l") {
			t.Errorf("%q: speaks of a key there is not:\n%s", tc.name, b.String())
		}
	}
}
