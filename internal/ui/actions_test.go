package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/moby/moby/api/types/container"
)

func TestActionFor(t *testing.T) {
	tests := []struct {
		key     string
		state   container.ContainerState
		verb    string
		confirm bool
	}{
		{"s", container.StateRunning, "stop", true},
		{"s", container.StatePaused, "stop", true},
		{"s", container.StateExited, "start", false},
		{"s", container.StateCreated, "start", false},
		{"R", container.StateRunning, "restart", true},
		{"R", container.StateExited, "restart", true},
		{"p", container.StateRunning, "pause", true},
		{"p", container.StatePaused, "unpause", false},
		{"D", container.StateExited, "remove", true},
		{"D", container.StateRunning, "remove", true},
	}
	for _, tt := range tests {
		act, ok := actionFor(tt.key, tt.state, "web")
		if !ok || act.verb != tt.verb || (act.confirm != "") != tt.confirm {
			t.Errorf("%s on %s = %q confirm=%q, want %q confirm=%v", tt.key, tt.state, act.verb, act.confirm, tt.verb, tt.confirm)
		}
	}
	if act, _ := actionFor("D", container.StateRunning, "web"); !strings.Contains(act.confirm, "killed") {
		t.Errorf("removing a running container should warn: %q", act.confirm)
	}
	if _, ok := actionFor("x", container.StateRunning, "web"); ok {
		t.Error("x is not an action")
	}
}

func key(s string) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
}

func TestConfirmFlow(t *testing.T) {
	m := New(nil, "")
	m.width = 200
	m.setContainers([]container.Summary{{ID: "abc", Names: []string{"/web"}, State: container.StateRunning}})

	update := func(msg tea.Msg) tea.Cmd {
		next, cmd := m.Update(msg)
		m = next.(Model)
		return cmd
	}

	// s on a running container asks first and does nothing yet.
	if cmd := update(key("s")); cmd != nil || m.confirm == nil {
		t.Fatalf("stop should wait for confirmation (cmd=%v, confirm=%v)", cmd != nil, m.confirm)
	}
	if !strings.Contains(ansi.Strip(m.notice), "Stop web? [y/N]") {
		t.Errorf("prompt = %q", ansi.Strip(m.notice))
	}

	// Anything but y cancels — including q, which must not quit here.
	if cmd := update(key("q")); cmd != nil || m.confirm != nil {
		t.Fatal("q should cancel the prompt, not quit or run")
	}
	if !strings.Contains(ansi.Strip(m.notice), "cancelled") {
		t.Errorf("notice = %q", ansi.Strip(m.notice))
	}

	// y runs it (the returned command would call the daemon; not executed here).
	update(key("s"))
	if cmd := update(key("y")); cmd == nil || m.confirm != nil {
		t.Fatal("y should run the action")
	}
	if !strings.Contains(ansi.Strip(m.notice), "stopping web…") {
		t.Errorf("notice = %q", ansi.Strip(m.notice))
	}
}

func TestRemoveClosesOpenView(t *testing.T) {
	m := New(nil, "")
	m.setContainers([]container.Summary{{ID: "abc", Names: []string{"/web"}, State: container.StateExited}})
	m.detail = newDetail(nil, 1, "abc", "web", 80, 24)

	act, _ := actionFor("D", container.StateExited, "web")
	next, _ := m.Update(actionDoneMsg{act: act, id: "abc", name: "web"})
	if next.(Model).detail != nil {
		t.Error("detail view of a removed container should close")
	}
}

func TestActionKeysOnlyOnContainersPage(t *testing.T) {
	m := New(nil, "")
	m.setContainers([]container.Summary{{ID: "abc", Names: []string{"/web"}, State: container.StateRunning}})
	for _, k := range []string{"2", "3", "4", "5"} {
		next, _ := m.Update(key(k))
		pm := next.(Model)
		for _, a := range []string{"s", "R", "p", "D", "e", "r"} {
			if next, cmd := pm.Update(key(a)); cmd != nil || next.(Model).confirm != nil {
				t.Errorf("%s on page %s acted on the hidden container selection", a, k)
			}
		}
	}
}
