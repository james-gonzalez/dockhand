package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/moby/moby/api/types/container"
)

func press(t *testing.T, m Model, keys ...string) (Model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		var next tea.Model
		next, cmd = m.Update(key(k))
		m = next.(Model)
	}
	return m, cmd
}

func TestFilterTargetsFilteredRow(t *testing.T) {
	m := New(nil, "")
	m.width = 200
	m.setContainers([]container.Summary{
		{ID: "a", Names: []string{"/alpha"}, State: container.StateRunning, Image: "nginx"},
		{ID: "b", Names: []string{"/bravo"}, State: container.StateRunning, Image: "redis"},
		{ID: "c", Names: []string{"/charlie"}, State: container.StateRunning, Image: "postgres"},
	})

	// Typing q into the filter must not quit; "redis" matches bravo's image.
	m, cmd := press(t, m, "/", "r", "e", "d", "i", "s")
	if cmd != nil {
		if _, quit := cmd().(tea.QuitMsg); quit {
			t.Fatal("typing in the filter quit the app")
		}
	}
	m, _ = press(t, m, "enter")
	if len(m.shown) != 1 || m.shown[0].ID != "b" {
		t.Fatalf("shown = %v", m.shown)
	}

	// The selected row is now index 0 — which must mean bravo, not alpha.
	m, _ = press(t, m, "D")
	if m.confirm == nil || m.confirm.id != "b" {
		t.Fatalf("remove targeted %+v, want bravo", m.confirm)
	}
	m, _ = press(t, m, "n")

	// esc clears the filter.
	m, _ = press(t, m, "esc")
	if m.filter.Value() != "" || len(m.shown) != 3 {
		t.Errorf("after esc: filter=%q shown=%d", m.filter.Value(), len(m.shown))
	}
}

func TestFilterOnResourcePage(t *testing.T) {
	m := New(nil, "")
	m.width = 200
	m, _ = press(t, m, "3")
	m.networks = networksMsg{{}, {}}
	m.networks[0].Name, m.networks[1].Name = "front", "back"
	m.renderRes()
	m, _ = press(t, m, "/", "f", "r", "enter")
	if rows := m.res.Rows(); len(rows) != 1 || rows[0][0] != "front" {
		t.Errorf("rows = %v", rows)
	}
	m, _ = press(t, m, "1") // switching pages clears the filter
	if m.filter.Value() != "" {
		t.Errorf("filter survived a page switch: %q", m.filter.Value())
	}
}

func TestHelpToggle(t *testing.T) {
	m := New(nil, "")
	m, _ = press(t, m, "?")
	if !m.help || !strings.Contains(ansi.Strip(m.View().Content), "shell as root") {
		t.Fatal("? should open help")
	}
	m, cmd := press(t, m, "q") // closes help rather than quitting
	if m.help || cmd != nil {
		t.Error("any key should close help without acting")
	}
}
