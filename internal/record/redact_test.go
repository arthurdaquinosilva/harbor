package record

import "testing"

func TestRedactStep(t *testing.T) {
	for in, want := range map[string]string{
		"ENV TOKEN=abc":                    "ENV TOKEN=" + Redacted,
		"ENV A=1 TOKEN=abc def":            "ENV A=" + Redacted,
		"/bin/sh -c #(nop)  ENV TOKEN=abc": "/bin/sh -c #(nop)  ENV TOKEN=" + Redacted,
		"ARG TOKEN=abc":                    "ARG TOKEN=" + Redacted,
		"ARG TOKEN":                        "ARG TOKEN",
		"RUN |2 T=a b V=1 /bin/sh -c make # buildkit": "RUN |2 " + Redacted + " /bin/sh -c make # buildkit",
		"|1 T=abc /bin/sh -c make":                    "|1 " + Redacted + " /bin/sh -c make",
		"RUN |1 T=abc /bin/bash -c make":              "RUN |1 " + Redacted,
		"RUN /bin/sh -c apt-get install -y curl":      "RUN /bin/sh -c apt-get install -y curl",
		"COPY . /app # buildkit":                      "COPY . /app # buildkit",
	} {
		if got := redactStep(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
