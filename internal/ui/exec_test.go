package ui

import (
	"slices"
	"testing"
)

func TestExecArgs(t *testing.T) {
	tests := []struct {
		host string
		root bool
		want []string
	}{
		{"", false, []string{"exec", "-it", "abc", "sh", "-c", shellScript}},
		{"", true, []string{"exec", "-it", "-u", "0", "abc", "sh", "-c", shellScript}},
		{"ssh://james@nas.lan", true, []string{"-H", "ssh://james@nas.lan", "exec", "-it", "-u", "0", "abc", "sh", "-c", shellScript}},
	}
	for _, tt := range tests {
		if got := execArgs(tt.host, "abc", tt.root); !slices.Equal(got, tt.want) {
			t.Errorf("execArgs(%q, root=%v) = %q, want %q", tt.host, tt.root, got, tt.want)
		}
	}
}

func TestCLIError(t *testing.T) {
	tests := map[string]string{
		"": "",
		"** WARNING: connection is not using a post-quantum key exchange algorithm.\n** This session may be vulnerable\n": "",
		"** WARNING: pq\nOCI runtime exec failed: exec: \"sh\": executable file not found in $PATH\n\n":                   `OCI runtime exec failed: exec: "sh": executable file not found in $PATH`,
	}
	for in, want := range tests {
		if got := cliError(in); got != want {
			t.Errorf("cliError(%q) = %q, want %q", in, got, want)
		}
	}
}
