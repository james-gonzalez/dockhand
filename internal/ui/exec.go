package ui

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// shellScript prefers bash, falling back to sh (busybox/alpine images).
const shellScript = "command -v bash >/dev/null && exec bash || exec sh"

type (
	execDoneMsg  struct{ notice string }
	execProbeMsg struct{ host, id, name string } // exec exited 126/127: find out why
)

// execArgs builds the docker CLI arguments for an interactive shell. With
// root false the container's configured user is used, as plain `docker exec` does.
func execArgs(host, id string, root bool) []string {
	var args []string
	if host != "" {
		args = append(args, "-H", host) // the CLI handles ssh:// itself
	}
	args = append(args, "exec", "-it")
	if root {
		args = append(args, "-u", "0") // UID, so it works without /etc/passwd
	}
	return append(args, id, "sh", "-c", shellScript)
}

// shell suspends the TUI, hands the terminal to `docker exec`, and resumes
// when the shell exits. The CLI's stderr is also captured so API errors
// (e.g. "container is not running") can be reported once the TUI is back.
func shell(host, id, name string, root bool) tea.Cmd {
	var stderr bytes.Buffer
	c := exec.Command("docker", execArgs(host, id, root)...)
	c.Stderr = io.MultiWriter(os.Stderr, &stderr)
	return tea.ExecProcess(c, func(err error) tea.Msg {
		if err == nil {
			return execDoneMsg{}
		}
		if msg := cliError(stderr.String()); msg != "" {
			return execDoneMsg{notice: "exec " + name + ": " + msg}
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return execDoneMsg{notice: "exec " + name + ": " + err.Error()} // e.g. docker CLI not installed
		}
		// With -t, "no such executable" goes to stdout, which we can't capture
		// without breaking the TTY. Docker exits 126/127 for it, but so does a
		// shell whose last command failed; probe to tell the two apart.
		if code := exit.ExitCode(); code == 126 || code == 127 {
			return execProbeMsg{host, id, name}
		}
		return execDoneMsg{} // the shell's own exit status
	})
}

// probe runs the shell launcher non-interactively; if it fails, its output
// explains why the interactive exec did.
func probe(msg execProbeMsg) tea.Cmd {
	return func() tea.Msg {
		args := slices.DeleteFunc(execArgs(msg.host, msg.id, false), func(a string) bool { return a == "-it" })
		args[len(args)-1] = "true" // sh -c true: tests that sh can start, runs nothing
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err == nil {
			return execDoneMsg{}
		}
		if m := cliError(string(out)); m != "" {
			return execDoneMsg{notice: "exec " + msg.name + ": " + m}
		}
		return execDoneMsg{notice: "exec " + msg.name + ": " + err.Error()}
	}
}

// cliError returns the last meaningful stderr line, skipping ssh's
// "** WARNING" banners, which ssh:// hosts can print on every connection.
func cliError(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" && !strings.HasPrefix(l, "**") {
			return l
		}
	}
	return ""
}
