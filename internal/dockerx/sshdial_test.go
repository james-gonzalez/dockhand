package dockerx

import (
	"bytes"
	"io"
	"testing"
)

// cat stands in for `ssh ... dial-stdio`: bytes written must come back on read.
func TestCmdConnRoundTrip(t *testing.T) {
	conn, err := dialCmd(io.Discard, "cat")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	want := []byte("GET /_ping HTTP/1.1\r\n\r\n")
	if _, err := conn.Write(want); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCmdConnCloseIsIdempotent(t *testing.T) {
	conn, err := dialCmd(io.Discard, "cat")
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDialerCapturesStderr(t *testing.T) {
	d := &sshDialer{}
	conn, err := dialCmd(&lockedWriter{mu: &d.mu, w: &d.stderr}, "sh", "-c", "echo boom >&2")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(conn) // wait for the process to finish writing
	_ = conn.Close()
	if got := d.Stderr(); got != "boom\n" {
		t.Fatalf("stderr = %q", got)
	}
}
