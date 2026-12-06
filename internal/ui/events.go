package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
)

const (
	eventsBacklog   = time.Hour // history fetched on startup
	maxEvents       = 1000      // per buffer: exec events are kept separately so they can't evict the rest
	maxEventBatch   = 500
	eventsReconnect = 3 * time.Second
)

type (
	eventsMsg          []events.Message
	eventsErrMsg       struct{ err error }
	eventsReconnectMsg struct{}
)

// containerStateActions are the container events that change what the list
// shows, so they trigger an immediate refresh instead of waiting for the poll.
var containerStateActions = []events.Action{
	events.ActionCreate, events.ActionStart, events.ActionStop, events.ActionDie,
	events.ActionKill, events.ActionPause, events.ActionUnPause, events.ActionRestart,
	events.ActionDestroy, events.ActionRename,
}

// subscribe opens the daemon's event stream, starting just after since (or
// eventsBacklog ago when since is zero). Events returns at once; the stream
// itself runs in the client's goroutine until ctx is cancelled.
func subscribe(ctx context.Context, cli *client.Client, since int64) (client.EventsResult, tea.Cmd) {
	start := fmt.Sprintf("%d", time.Now().Add(-eventsBacklog).Unix())
	if since > 0 {
		start = fmt.Sprintf("%d.%09d", (since+1)/1e9, (since+1)%1e9) // resume without repeating the last event
	}
	res := cli.Events(ctx, client.EventsListOptions{Since: start})
	return res, waitEvent(res)
}

// waitEvent blocks for one event, then takes whatever else is already
// queued (up to maxEventBatch), so the startup backlog renders in a few
// updates rather than thousands.
func waitEvent(res client.EventsResult) tea.Cmd {
	return func() tea.Msg {
		var batch []events.Message
		select {
		case m := <-res.Messages:
			batch = append(batch, m)
		case err := <-res.Err:
			return eventsErrMsg{err}
		}
		for len(batch) < maxEventBatch {
			select {
			case m := <-res.Messages:
				batch = append(batch, m)
			default:
				return eventsMsg(batch)
			}
		}
		return eventsMsg(batch)
	}
}

// appendCapped appends evs, keeping only the newest maxEvents.
func appendCapped(buf []events.Message, evs ...events.Message) []events.Message {
	buf = append(buf, evs...)
	if over := len(buf) - maxEvents; over > 0 {
		buf = append(buf[:0:0], buf[over:]...)
	}
	return buf
}

// merge interleaves two oldest-first event slices by time.
func merge(a, b []events.Message) []events.Message {
	out := make([]events.Message, 0, len(a)+len(b))
	for len(a) > 0 && len(b) > 0 {
		if a[0].TimeNano <= b[0].TimeNano {
			out, a = append(out, a[0]), a[1:]
		} else {
			out, b = append(out, b[0]), b[1:]
		}
	}
	return append(append(out, a...), b...)
}

func isExec(e events.Message) bool { return strings.HasPrefix(string(e.Action), "exec_") }

// refreshesContainers reports whether e changes container state; health
// status changes come as "health_status: healthy" and similar.
func refreshesContainers(e events.Message) bool {
	return e.Type == events.ContainerEventType &&
		(slices.Contains(containerStateActions, e.Action) || strings.HasPrefix(string(e.Action), "health_status"))
}

// eventRows renders events (oldest first) as rows, newest first.
func eventRows(evs []events.Message, containerName func(id string) string) []table.Row {
	rows := make([]table.Row, 0, len(evs))
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		a := e.Actor.Attributes
		who := a["name"]
		if who == "" {
			who = shortID(e.Actor.ID)
		}
		var details []string
		action, cmd, _ := strings.Cut(string(e.Action), ": ")
		if isExec(e) {
			if cmd != "" {
				details = append(details, "cmd="+cmd) // exec_create/exec_start carry the full command
			}
		} else {
			action = string(e.Action) // e.g. "health_status: healthy" stays whole
		}
		if e.Type == events.ContainerEventType && a["image"] != "" {
			details = append(details, "image="+image(a["image"]))
		}
		if c := a["container"]; c != "" { // network connect/disconnect, volume mount
			details = append(details, "container="+containerName(c))
		}
		for _, k := range []string{"exitCode", "signal"} {
			if v := a[k]; v != "" {
				details = append(details, k+"="+v)
			}
		}
		if s, ok := stateStyles[eventState(e.Action)]; ok {
			action = s.Render(action)
		}
		rows = append(rows, table.Row{
			time.Unix(0, e.TimeNano).Local().Format("15:04:05"),
			string(e.Type), action, who, strings.Join(details, " "),
		})
	}
	return rows
}

// eventState maps an event to a state colour key.
func eventState(a events.Action) string {
	switch {
	case a == events.ActionStart || a == events.ActionUnPause || a == "health_status: healthy":
		return "running"
	case a == events.ActionDie || a == events.ActionKill || a == events.ActionOOM || a == events.ActionDestroy || a == "health_status: unhealthy":
		return "exited"
	case a == events.ActionStop || a == events.ActionPause || a == events.ActionRestart:
		return "paused"
	}
	return ""
}
