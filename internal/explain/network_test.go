package explain

import (
	"context"
	"strings"
	"testing"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
	"github.com/arthurdaquinosilva/harbor/internal/engine"
)

func TestNetwork(t *testing.T) {
	d := engine.NewDemo(nil)
	s, err := engine.NewSampler(d, nil).Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	nets, _ := d.Networks(context.Background())
	for _, tc := range []struct {
		name      string
		want, not []string
	}{
		{"bridge", []string{"No names here"}, []string{"Its containers find", "can be reached"}},
		{"host", []string{"machine's own network"}, []string{"DNS"}},
		{"none", []string{"No network"}, []string{"DNS"}},
		{"shop_default", []string{"find each other by name", "api and web can be reached from other machines", "also reach shop_data"}, []string{"No way out"}},
		{"shop_data", []string{"No way out", "find each other by name"}, []string{"can be reached from other machines"}},
		{"blog_default", []string{"No container is on it"}, nil},
	} {
		var n docker.Network
		for _, x := range nets {
			if x.Name == tc.name {
				n = x
			}
		}
		text := ""
		for _, f := range Network(n, s) {
			text += f.Title + ". " + f.Detail + "\n"
		}
		for _, w := range tc.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s lacks %q:\n%s", tc.name, w, text)
			}
		}
		for _, w := range tc.not {
			if strings.Contains(text, w) {
				t.Errorf("%s says %q:\n%s", tc.name, w, text)
			}
		}
	}
}
