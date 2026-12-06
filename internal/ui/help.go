package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

var helpSections = []struct {
	title string
	keys  [][2]string
}{
	{"Everywhere", [][2]string{
		{"?", "toggle this help"},
		{"q, ctrl+c", "quit"},
		{"↑/↓, j/k", "move / scroll"},
		{"pgup/pgdn, g/G", "page, top / bottom"},
		{"/", "filter (enter keeps it, esc clears)"},
	}},
	{"Lists", [][2]string{
		{"tab, shift+tab", "next / previous page"},
		{"1-6", "Containers, Images, Networks, Volumes, Events, System"},
		{"x", "Events: show / hide healthcheck exec events"},
	}},
	{"System (each prune shows what it removes and asks first)", [][2]string{
		{"c", "prune stopped containers"},
		{"i / I", "prune dangling images / all images not used by a container"},
		{"n", "prune unused networks"},
		{"v", "prune unused anonymous volumes (named volumes are never pruned)"},
		{"b", "prune unused build cache"},
		{"u", "refresh disk usage"},
	}},
	{"Containers (in the list or an open container)", [][2]string{
		{"enter", "open: live overview, logs, inspect"},
		{"e", "shell as the container's user"},
		{"r", "shell as root"},
		{"s", "stop (asks) / start"},
		{"R", "restart (asks)"},
		{"p", "pause (asks) / unpause"},
		{"D", "remove (asks; kills it first if running; volumes are kept)"},
	}},
	{"Open container", [][2]string{
		{"tab, shift+tab", "Overview, Logs, Inspect"},
		{"/", "filter log lines"},
		{"esc", "clear the log filter, then back to the list"},
	}},
}

func helpView() string {
	keyStyle := lipgloss.NewStyle().Bold(true).Width(18)
	var b strings.Builder
	b.WriteString(titleStyle.Render("dockhand") + dimStyle.Render(" · keys") + "\n")
	for _, s := range helpSections {
		b.WriteString("\n" + boldStyle.Render(s.title) + "\n")
		for _, k := range s.keys {
			b.WriteString("  " + keyStyle.Render(k[0]) + k[1] + "\n")
		}
	}
	b.WriteString("\n" + dimStyle.Render("press any key to close"))
	return b.String()
}
