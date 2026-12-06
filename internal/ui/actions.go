package ui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// actionTimeout covers stop/restart, where the daemon waits up to the
// container's stop timeout (10s by default) before killing it.
const actionTimeout = 60 * time.Second

var (
	okStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	pendingStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
)

// action is a lifecycle operation on one container.
type action struct {
	verb    string // "stop", "start", ...
	doing   string // "stopping", shown while it runs
	confirm string // prompt; empty means run without asking
	removes bool   // container is gone afterwards
	run     func(ctx context.Context, cli *client.Client, id string) (result string, err error)
}

type actionDoneMsg struct {
	act    action
	id     string
	name   string
	result string // optional detail for the footer, e.g. space reclaimed
	err    error
}

// actionFor maps a key to the action it means for a container in the given
// state. s and p toggle; ok is false when the key isn't an action.
func actionFor(key string, state container.ContainerState, name string) (action, bool) {
	running := state == container.StateRunning || state == container.StateRestarting
	switch key {
	case "s":
		if running || state == container.StatePaused {
			return action{verb: "stop", doing: "stopping", confirm: "Stop " + name + "?",
				run: func(ctx context.Context, cli *client.Client, id string) (string, error) {
					_, err := cli.ContainerStop(ctx, id, client.ContainerStopOptions{})
					return "", err
				}}, true
		}
		return action{verb: "start", doing: "starting",
			run: func(ctx context.Context, cli *client.Client, id string) (string, error) {
				_, err := cli.ContainerStart(ctx, id, client.ContainerStartOptions{})
				return "", err
			}}, true
	case "R":
		return action{verb: "restart", doing: "restarting", confirm: "Restart " + name + "?",
			run: func(ctx context.Context, cli *client.Client, id string) (string, error) {
				_, err := cli.ContainerRestart(ctx, id, client.ContainerRestartOptions{})
				return "", err
			}}, true
	case "p":
		if state == container.StatePaused {
			return action{verb: "unpause", doing: "unpausing",
				run: func(ctx context.Context, cli *client.Client, id string) (string, error) {
					_, err := cli.ContainerUnpause(ctx, id, client.ContainerUnpauseOptions{})
					return "", err
				}}, true
		}
		return action{verb: "pause", doing: "pausing", confirm: "Pause " + name + "?",
			run: func(ctx context.Context, cli *client.Client, id string) (string, error) {
				_, err := cli.ContainerPause(ctx, id, client.ContainerPauseOptions{})
				return "", err
			}}, true
	case "D":
		prompt := "Remove " + name + "?"
		if running || state == container.StatePaused {
			prompt = "Remove " + name + "? It is " + string(state) + " and will be killed first."
		}
		return action{verb: "remove", doing: "removing", confirm: prompt, removes: true,
			run: func(ctx context.Context, cli *client.Client, id string) (string, error) {
				// Force covers running/paused containers; named and anonymous volumes are kept.
				_, err := cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true})
				return "", err
			}}, true
	}
	return action{}, false
}

func runAction(cli *client.Client, act action, id, name string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), actionTimeout)
		defer cancel()
		result, err := act.run(ctx, cli, id)
		return actionDoneMsg{act: act, id: id, name: name, result: result, err: err}
	}
}
