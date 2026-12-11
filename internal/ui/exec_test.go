package ui

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
)

func TestShellOutcome(t *testing.T) {
	noShell := "OCI runtime exec failed: exec failed: unable to start container process: exec: \"/bin/sh\": stat /bin/sh: no such file or directory\r\n"
	podman := "crun: executable file `/bin/sh` not found in $PATH: No such file or directory: OCI runtime attempted to invoke a command that was not found\r\n"
	for _, tc := range []struct {
		name          string
		head          string
		code          int
		inspect, copy error
		want          string // in the error; "" for none
	}{
		{"exit", "harbor: shell in web.\r\n# exit\r\n", 0, nil, nil, ""},
		{"ctrl+c last", "", 130, nil, nil, ""},
		{"last command failed", "# false\r\n# exit\r\n", 1, nil, nil, "exited with code 1"},
		{"no shell, Docker", noShell, 127, nil, nil, "web has no shell"},
		{"no shell, Podman", podman, 127, nil, nil, "web has no shell"},
		{"command not found typed", "# foo\r\nsh: foo: not found\r\n# exit\r\n", 127, nil, nil, "exited with code 127"},
		{"connection reset", "", 0, nil, &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}, "lost the connection"},
		{"closed by harbor", "", 0, nil, fmt.Errorf("read: %w", net.ErrClosed), ""},
		{"engine gone", "", 0, errors.New("dial unix: connection refused"), nil, "stopped answering"},
	} {
		err := shellOutcome("web", []byte(tc.head), tc.code, tc.inspect, tc.copy)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestHeadWriter(t *testing.T) {
	h := &headWriter{max: 5}
	for _, s := range []string{"abc", "defg", "hij"} {
		if n, err := h.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if string(h.b) != "abcde" {
		t.Errorf("kept %q", h.b)
	}
}
