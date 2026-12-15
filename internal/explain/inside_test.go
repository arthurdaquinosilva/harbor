package explain

import (
	"fmt"
	"strings"
	"testing"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

func TestMaskEnv(t *testing.T) {
	for in, want := range map[string]string{
		"POSTGRES_PASSWORD=hunter2":               "POSTGRES_PASSWORD=" + Masked,
		"db_password=x=y":                         "db_password=" + Masked,
		"GITHUB_TOKEN=ghp_1":                      "GITHUB_TOKEN=" + Masked,
		"AWS_SECRET_ACCESS_KEY=a":                 "AWS_SECRET_ACCESS_KEY=" + Masked,
		"STRIPE_KEY=sk":                           "STRIPE_KEY=" + Masked,
		"MYSQL_PWD=a":                             "MYSQL_PWD=" + Masked,
		"APIKEY=a":                                "APIKEY=" + Masked,
		"POSTGRES_PASSWORD_FILE=/run/secrets/pg":  "POSTGRES_PASSWORD_FILE=/run/secrets/pg",
		"DATABASE_URL=postgres://app:h:u@db/shop": "DATABASE_URL=postgres://app:" + Masked + "@db/shop",
		"URL=https://example.com:8080/a@b":        "URL=https://example.com:8080/a@b",
		"PATH=/usr/bin":                           "PATH=/usr/bin",
		"PWD=/app":                                "PWD=/app",
		"KEYBOARD=us":                             "KEYBOARD=us",
		"MONKEY=1":                                "MONKEY=1",
		"PASSWORD=":                               "PASSWORD=",
		"NOVALUE":                                 "NOVALUE",
	} {
		got, hidden := MaskEnv(in)
		if got != want || hidden != strings.Contains(want, Masked) {
			t.Errorf("%q: got %q, hidden %v", in, got, hidden)
		}
	}
}

func TestFoldChanges(t *testing.T) {
	got := ""
	for _, c := range FoldChanges([]docker.Change{
		{Path: "/etc", Kind: docker.Modified}, {Path: "/etc/nginx", Kind: docker.Modified}, {Path: "/etc/nginx/nginx.conf", Kind: docker.Modified},
		{Path: "/app", Kind: docker.Modified}, {Path: "/app/cache", Kind: docker.Added}, {Path: "/app/cache/a", Kind: docker.Added},
		{Path: "/app/cache/a/b", Kind: docker.Added}, {Path: "/app/cache-2", Kind: docker.Added},
		{Path: "/tmp", Kind: docker.Modified}, {Path: "/tmp/old", Kind: docker.Deleted}, {Path: "/opt", Kind: docker.Modified},
	}) {
		got += fmt.Sprintf("%d%s:%d ", c.Kind, c.Path, c.Inside)
	}
	if want := "1/app/cache:2 1/app/cache-2:0 0/etc/nginx/nginx.conf:0 0/opt:0 2/tmp/old:0 "; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
