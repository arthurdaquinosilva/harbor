package explain

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/arthurdaquinosilva/harbor/internal/docker"
)

// Masked stands for a secret that is not shown. Its length says nothing
// about the secret's.
const Masked = "••••••••"

var (
	secretName = regexp.MustCompile(`(?i)(PASS(WORD|WD|PHRASE)?|PWD|SECRET|TOKEN|CREDENTIALS?|API_?KEY|ACCESS_?KEY|PRIVATE_?KEY|_KEY|_AUTH|_DSN)(_|$)`)
	// A password in a URL: postgres://app:hunter2@db/shop.
	urlPassword = regexp.MustCompile(`(://[^/@:\s]*:)([^/\s]+)(@)`)
)

// MaskEnv hides what looks secret in an environment variable, "NAME=value":
// the value, when the name says so, or the password in a URL. It is a
// guess from names: a secret called GREETING is shown.
func MaskEnv(kv string) (masked string, hidden bool) {
	name, value, ok := strings.Cut(kv, "=")
	if !ok || value == "" {
		return kv, false
	}
	// NAME_FILE holds where the secret is, not the secret; PWD and OLDPWD
	// are the shell's directory.
	upper := strings.ToUpper(name)
	if secretName.MatchString(name) && !strings.HasSuffix(upper, "_FILE") && upper != "PWD" && upper != "OLDPWD" {
		return name + "=" + Masked, true
	}
	if m := urlPassword.ReplaceAllString(value, "${1}"+Masked+"${3}"); m != value {
		return name + "=" + m, true
	}
	return kv, false
}

// FileChange is a change worth a line of its own.
type FileChange struct {
	docker.Change
	Inside int // for an added directory, how many paths came with it
}

// FoldChanges leaves out the noise in a container's changes: a directory
// is reported as modified whenever something in it changed, and a new
// directory comes with every path inside it.
func FoldChanges(cs []docker.Change) []FileChange {
	kind := make(map[string]docker.ChangeKind, len(cs))
	for _, c := range cs {
		kind[c.Path] = c.Kind
	}
	parent := map[string]bool{} // of a change
	inside := map[string]int{}
	under := map[string]bool{} // an added directory
	for _, c := range cs {
		top := ""
		for d := path.Dir(c.Path); d != "/" && d != "."; d = path.Dir(d) {
			parent[d] = true
			if k, ok := kind[d]; ok && k == docker.Added {
				top = d
			}
		}
		if top != "" {
			under[c.Path] = true
			inside[top]++
		}
	}
	var out []FileChange
	for _, c := range cs {
		if under[c.Path] || (c.Kind == docker.Modified && parent[c.Path]) {
			continue
		}
		out = append(out, FileChange{c, inside[c.Path]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
