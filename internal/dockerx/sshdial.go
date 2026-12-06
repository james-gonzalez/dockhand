package dockerx

import (
	"bytes"
	"context"
	"io"
	"net"
	"os/exec"
	"sync"
	"time"
)

// sshDialer tunnels the Docker API over SSH by running
// `ssh <target> docker system dial-stdio`, the same mechanism the docker CLI
// uses for ssh:// hosts. Each dial spawns one ssh process; enable SSH
// ControlMaster multiplexing to make that cheap.
type sshDialer struct {
	target string // passed straight to ssh, which accepts ssh://user@host[:port]

	mu     sync.Mutex
	stderr bytes.Buffer // ssh/remote stderr; kept off the terminal so it can't corrupt the TUI
}

func (d *sshDialer) DialContext(_ context.Context, _, _ string) (net.Conn, error) {
	// Deliberately not exec.CommandContext: the dial context can be cancelled
	// after the dial succeeds, which would kill long-lived streams.
	return dialCmd(&lockedWriter{mu: &d.mu, w: &d.stderr},
		"ssh", "-o", "BatchMode=yes", "-T", d.target, "docker", "system", "dial-stdio")
}

// Stderr returns everything ssh has written to stderr so far, for error reporting.
func (d *sshDialer) Stderr() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stderr.String()
}

func dialCmd(stderr io.Writer, name string, args ...string) (net.Conn, error) {
	cmd := exec.Command(name, args...)
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &cmdConn{cmd: cmd, Reader: stdout, WriteCloser: stdin}, nil
}

// cmdConn adapts a subprocess's stdin/stdout to net.Conn.
type cmdConn struct {
	cmd *exec.Cmd
	io.Reader
	io.WriteCloser
	closeOnce sync.Once
}

func (c *cmdConn) Close() error {
	c.closeOnce.Do(func() {
		_ = c.WriteCloser.Close()
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait() // reap; "signal: killed" is expected
	})
	return nil
}

// CloseWrite lets hijacked (attach/exec) connections signal EOF on stdin.
func (c *cmdConn) CloseWrite() error { return c.WriteCloser.Close() }

func (c *cmdConn) LocalAddr() net.Addr              { return cmdAddr{} }
func (c *cmdConn) RemoteAddr() net.Addr             { return cmdAddr{} }
func (c *cmdConn) SetDeadline(time.Time) error      { return nil }
func (c *cmdConn) SetReadDeadline(time.Time) error  { return nil }
func (c *cmdConn) SetWriteDeadline(time.Time) error { return nil }

type cmdAddr struct{}

func (cmdAddr) Network() string { return "cmd" }
func (cmdAddr) String() string  { return "cmd" }

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
