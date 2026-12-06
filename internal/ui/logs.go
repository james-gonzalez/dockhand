package ui

import (
	"bytes"
	"context"
	"io"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

const (
	logTail     = "500"
	maxLogLines = 5000
	maxLogBatch = 1000
)

type logLine struct {
	text   string
	stderr bool
}

type (
	logMsg struct {
		gen   int
		lines []logLine
	}
	logEndMsg struct{ gen int }
)

// streamLogs follows a container's logs until ctx is cancelled or the stream
// ends, sending one logLine per line on the returned channel, which is closed
// when the stream ends. Non-TTY containers multiplex stdout and stderr with
// frame headers, so they are split with stdcopy; TTY output is a raw stream.
func streamLogs(ctx context.Context, cli *client.Client, id string, tty bool) <-chan logLine {
	ch := make(chan logLine, 256)
	go func() {
		defer close(ch)
		rc, err := cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{
			ShowStdout: true, ShowStderr: true, Follow: true, Tail: logTail,
		})
		if err != nil {
			send(ctx, ch, logLine{text: "error: " + err.Error(), stderr: true})
			return
		}
		defer func() { _ = rc.Close() }()

		if err := copyLogs(ctx, ch, rc, tty); err != nil && ctx.Err() == nil {
			send(ctx, ch, logLine{text: "error: " + err.Error(), stderr: true})
		}
	}()
	return ch
}

// copyLogs splits a log stream from r into lines on ch.
func copyLogs(ctx context.Context, ch chan<- logLine, r io.Reader, tty bool) error {
	stdout := &lineWriter{ctx: ctx, ch: ch}
	stderr := &lineWriter{ctx: ctx, ch: ch, stderr: true}
	var err error
	if tty {
		_, err = io.Copy(stdout, r)
	} else {
		_, err = stdcopy.StdCopy(stdout, stderr, r)
	}
	stdout.flush()
	stderr.flush()
	return err
}

// waitLogs delivers the next batch of lines: it blocks for one, then takes
// whatever else is already buffered so bursts render in a single update.
func waitLogs(gen int, ch <-chan logLine) tea.Cmd {
	return func() tea.Msg {
		l, ok := <-ch
		if !ok {
			return logEndMsg{gen}
		}
		batch := []logLine{l}
		for len(batch) < maxLogBatch {
			select {
			case l, ok := <-ch:
				if !ok {
					return logMsg{gen, batch} // the next waitLogs sees the closed channel
				}
				batch = append(batch, l)
			default:
				return logMsg{gen, batch}
			}
		}
		return logMsg{gen, batch}
	}
}

func send(ctx context.Context, ch chan<- logLine, l logLine) bool {
	select {
	case ch <- l:
		return true
	case <-ctx.Done():
		return false
	}
}

// lineWriter splits written bytes into lines and sends each on ch.
type lineWriter struct {
	ctx    context.Context
	ch     chan<- logLine
	stderr bool
	buf    []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r")
		w.buf = w.buf[i+1:]
		if !send(w.ctx, w.ch, logLine{text: line, stderr: w.stderr}) {
			return 0, w.ctx.Err()
		}
	}
}

func (w *lineWriter) flush() {
	if len(w.buf) > 0 {
		send(w.ctx, w.ch, logLine{text: strings.TrimRight(string(w.buf), "\r"), stderr: w.stderr})
		w.buf = nil
	}
}
