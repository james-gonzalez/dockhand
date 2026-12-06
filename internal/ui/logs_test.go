package ui

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"testing"
)

// frame builds one multiplexed log frame: [stream, 0, 0, 0, size(uint32 BE)] + payload.
func frame(stream byte, payload string) []byte {
	h := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(h[4:], uint32(len(payload)))
	return append(h, payload...)
}

func collect(t *testing.T, input []byte, tty bool) []logLine {
	t.Helper()
	ch := make(chan logLine, 100)
	if err := copyLogs(context.Background(), ch, bytes.NewReader(input), tty); err != nil {
		t.Fatal(err)
	}
	close(ch)
	var out []logLine
	for l := range ch {
		out = append(out, l)
	}
	return out
}

func TestCopyLogsDemuxesNonTTY(t *testing.T) {
	var in []byte
	in = append(in, frame(1, "starting\npart")...)
	in = append(in, frame(2, "warn: disk low\n")...)
	in = append(in, frame(1, "ial line\r\n")...) // a line split across frames, CRLF
	in = append(in, frame(1, "no trailing newline")...)

	got := collect(t, in, false)
	want := []logLine{
		{text: "starting"},
		{text: "warn: disk low", stderr: true},
		{text: "partial line"},
		{text: "no trailing newline"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d lines %+v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCopyLogsTTYIsRaw(t *testing.T) {
	// Header-looking bytes must pass through untouched when the container has a TTY.
	got := collect(t, []byte("\x01\x00\x00\x00hello\r\nworld\r\n"), true)
	if len(got) != 2 || !strings.HasSuffix(got[0].text, "hello") || got[1].text != "world" || got[0].stderr {
		t.Fatalf("got %+v", got)
	}
}

func TestCopyLogsStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan logLine) // unbuffered and never read: must not block forever
	if err := copyLogs(ctx, ch, strings.NewReader("a\nb\n"), true); err == nil {
		t.Fatal("expected an error after cancellation")
	}
}

func TestDetailFilterAndCap(t *testing.T) {
	d := newDetail(nil, 1, "id", "name", 80, 24)
	lines := make([]logLine, 0, maxLogLines+10)
	for i := range maxLogLines + 10 {
		text := "info"
		if i%2 == 0 {
			text = "ERROR boom"
		}
		lines = append(lines, logLine{text: text})
	}
	d.update(logMsg{gen: 1, lines: lines})
	if len(d.lines) != maxLogLines {
		t.Fatalf("kept %d lines, want cap %d", len(d.lines), maxLogLines)
	}
	d.filter.SetValue("error")
	d.renderLogs()
	if n := d.logs.TotalLineCount(); n != maxLogLines/2 {
		t.Fatalf("filter matched %d lines, want %d", n, maxLogLines/2)
	}
}
