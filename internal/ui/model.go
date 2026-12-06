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
)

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
		m.table.SetColumns(columns(msg.Width))
		return m, nil
	case tickMsg:
		return m, m.fetch
	case containersMsg:
		m.err = nil
		m.updated = time.Now()
		m.table.SetRows(rows(msg))
		return m, tick()
	case errMsg:
		m.err = msg.err
		return m, tick()
	}

	var cmd tea.Cmd
	m.table, cmd = m.table.Update(msg)
	return m, cmd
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

func columns(width int) []table.Column {
	const id, state, status, padding = 12, 10, 24, 10 // 5 columns × 1 cell padding each side
	flex := max(width-id-state-status-padding, 20)
	return []table.Column{
		{Title: "NAME", Width: flex * 2 / 5},
		{Title: "STATE", Width: state},
		{Title: "IMAGE", Width: flex - flex*2/5},
		{Title: "STATUS", Width: status},
		{Title: "ID", Width: id},
	}
}

func rows(cs []container.Summary) []table.Row {
	sort.Slice(cs, func(i, j int) bool { return name(cs[i]) < name(cs[j]) })
	out := make([]table.Row, len(cs))
	for i, c := range cs {
		out[i] = table.Row{name(c), string(c.State), image(c.Image), c.Status, shortID(c.ID)}
	}
	return out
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
