// Package ui implements the dockhand terminal interface.
package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const refreshInterval = 2 * time.Second

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))

	stateStyles = map[string]lipgloss.Style{
		"running":    lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
		"unhealthy":  lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
		"restarting": lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
		"paused":     lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
		"exited":     lipgloss.NewStyle().Foreground(lipgloss.Color("1")),
		"dead":       lipgloss.NewStyle().Foreground(lipgloss.Color("1")),
		"created":    dimStyle,
		"removing":   dimStyle,
	}
)

const maxNameWidth = 40

type (
	containersMsg []container.Summary
	errMsg        struct{ err error }
	tickMsg       struct{}
)

type Model struct {
	cli     *client.Client
	host    string
	table   table.Model
	err     error
	updated time.Time
	width   int

	containers []container.Summary // sorted by name
}

func New(cli *client.Client, host string) Model {
	t := table.New(table.WithFocused(true))
	return Model{cli: cli, host: host, table: t}
}

func (m Model) Init() tea.Cmd { return m.fetch }

func (m Model) fetch() tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := m.cli.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return errMsg{err}
	}
	return containersMsg(res.Items)
}

// tick schedules the next refresh only after the previous one has finished,
// so a slow daemon (e.g. over SSH) never gets overlapping requests.
func tick() tea.Cmd {
	return tea.Tick(refreshInterval, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.table.SetWidth(msg.Width)
		m.table.SetHeight(msg.Height - 4) // title + blank line + status line
		m.render()
		return m, nil
	case tickMsg:
		return m, m.fetch
	case containersMsg:
		m.err = nil
		m.updated = time.Now()
		m.containers = msg
		sort.Slice(m.containers, func(i, j int) bool { return name(m.containers[i]) < name(m.containers[j]) })
		m.render()
		return m, tick()
	case errMsg:
		m.err = msg.err
		return m, tick()
	}

	cursor := m.table.Cursor()
	var cmd tea.Cmd
	m.table, cmd = m.table.Update(msg)
	if m.table.Cursor() != cursor {
		m.render() // the selected row is rendered without state colour
	}
	return m, cmd
}

func (m *Model) render() {
	m.table.SetColumns(columns(m.width, m.containers))
	m.table.SetRows(rows(m.containers, m.table.Cursor()))
}

func (m Model) View() tea.View {
	host := m.host
	if host == "" {
		host = "default socket"
	}
	title := titleStyle.Render("dockhand") + dimStyle.Render(" · "+host)

	status := dimStyle.Render(fmt.Sprintf("%d containers · ↑/↓ move · q quit", len(m.table.Rows())))
	if !m.updated.IsZero() {
		status += dimStyle.Render(" · updated " + m.updated.Format("15:04:05"))
	}
	if m.err != nil {
		status = errStyle.Render("error: " + m.err.Error())
	}

	v := tea.NewView(title + "\n\n" + m.table.View() + "\n" + status)
	v.AltScreen = true
	return v
}

// columns sizes each column to its content. NAME is capped at maxNameWidth;
// IMAGE absorbs any shortfall and is truncated (with …) on narrow terminals.
func columns(width int, cs []container.Summary) []table.Column {
	fit := func(title string, field func(container.Summary) string) int {
		w := len(title)
		for _, c := range cs {
			w = max(w, lipgloss.Width(field(c)))
		}
		return w
	}
	const idW, padding = 12, 10 // 5 columns × 1 cell padding each side
	nameW := min(fit("NAME", name), maxNameWidth)
	stateW := fit("STATE", state)
	statusW := fit("STATUS", func(c container.Summary) string { return c.Status })
	imageW := min(fit("IMAGE", func(c container.Summary) string { return image(c.Image) }),
		max(width-nameW-stateW-statusW-idW-padding, 10))
	return []table.Column{
		{Title: "NAME", Width: nameW},
		{Title: "STATE", Width: stateW},
		{Title: "IMAGE", Width: imageW},
		{Title: "STATUS", Width: statusW},
		{Title: "ID", Width: idW},
	}
}

// rows renders cs as table rows. The state of the selected row is left
// uncoloured: a cell's colour reset would otherwise cut the row highlight short.
func rows(cs []container.Summary, selected int) []table.Row {
	out := make([]table.Row, len(cs))
	for i, c := range cs {
		st := state(c)
		if i != selected {
			st = stateStyles[st].Render(st)
		}
		out[i] = table.Row{name(c), st, image(c.Image), c.Status, shortID(c.ID)}
	}
	return out
}

// state is the container state, with "unhealthy" taking precedence over "running".
func state(c container.Summary) string {
	if c.State == container.StateRunning && c.Health != nil && c.Health.Status == container.Unhealthy {
		return "unhealthy"
	}
	return string(c.State)
}

func name(c container.Summary) string {
	if len(c.Names) == 0 {
		return shortID(c.ID)
	}
	return strings.TrimPrefix(c.Names[0], "/")
}

// image drops a pinned digest ("nginx:1.27@sha256:…" → "nginx:1.27"), as `docker ps` does.
func image(ref string) string {
	if before, _, ok := strings.Cut(ref, "@"); ok && before != "" {
		return before
	}
	return ref
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
