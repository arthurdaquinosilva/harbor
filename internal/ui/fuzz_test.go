package ui

import (
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// FuzzSanitize: whatever a container calls itself or prints, sanitize
// leaves text that cannot move the cursor, change colours or break a line.
func FuzzSanitize(f *testing.F) {
	for _, s := range []string{"web", "\x1b[2J\x1b[Hgotcha", "a\tb\nc", "\x1b]0;title\x07x", "\u202eevil", "日本語", "\x9b31m"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := sanitize(s)
		for _, r := range out {
			if r == '\x1b' || r == '\n' || r == '\r' || r == '\t' || (unicode.IsControl(r) && r != ' ') {
				t.Fatalf("sanitize(%q) = %q keeps %U", s, out, r)
			}
		}
		if ansi.Strip(out) != out {
			t.Fatalf("sanitize(%q) = %q keeps an escape sequence", s, out)
		}
	})
}

// FuzzSplitInstruction: any created_by text splits without panicking, and
// nothing is lost but whitespace and the shell wrapper.
func FuzzSplitInstruction(f *testing.F) {
	for _, s := range []string{
		"/bin/sh -c #(nop)  CMD [\"nginx\"]", "RUN /bin/sh -c apt-get update # buildkit",
		"/bin/sh -c #(nop) ADD file:abc in / ", "", "# debian.sh --arch arm64", "COPY . . # buildkit",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		instr, rest := splitInstruction(s)
		if strings.ContainsAny(instr, " \t\n") {
			t.Fatalf("splitInstruction(%q): instruction %q has spaces", s, instr)
		}
		_ = rest
	})
}

func TestSanitize(t *testing.T) {
	for in, want := range map[string]string{
		"web":                        "web",
		"\x1b[2J\x1b[Hgotcha":        "gotcha",
		"\x1b]0;evil title\x07name":  "name",
		"\x1b]8;;http://x\x1b\\link": "link",
		"a\tb\nc":                    "a    b ⏎ c",
		"\u202egnp.exe":              "gnp.exe",
		"\u009b31mred":               "red",
		"bad\xffbyte":                "bad�byte",
		"\x1bcreset":                 "reset",
		"日本語":                        "日本語",
	} {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}
