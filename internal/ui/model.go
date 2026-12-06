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
	"github.com/charmbracelet/x/ansi"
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
	refreshedMsg  []container.Summary // out-of-band refresh (after an action); doesn't schedule a tick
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
	height  int

	containers []container.Summary // sorted by name
	detail     *detail             // open container view, or nil
	gen        int                 // incremented per detail view; tags its async messages
	notice     string              // styled; shown in the footer until the next key press
	confirm    *pending            // action awaiting y/N
}

type pending struct {
	act      action
	id, name string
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
		m.notice = ""
		if p := m.confirm; p != nil {
			m.confirm = nil
			if msg.String() == "y" {
				return m, m.start(p.act, p.id, p.name)
			}
			m.notice = dimStyle.Render(p.act.verb + " cancelled")
			return m, nil
		}
		typing := m.detail != nil && m.detail.filtering
		switch k := msg.String(); {
		case k == "ctrl+c", k == "q" && !typing:
			return m, tea.Quit
		case (k == "e" || k == "r") && !typing:
			if id, name, ok := m.target(); ok {
				return m, shell(m.host, id, name, k == "r")
			}
			return m, nil
		case (k == "s" || k == "R" || k == "p" || k == "D") && !typing:
			id, name, ok := m.target()
			if !ok {
				return m, nil
			}
			act, _ := actionFor(k, m.stateOf(id), name)
			if act.confirm != "" {
				m.confirm = &pending{act, id, name}
				m.notice = pendingStyle.Render(act.confirm + " [y/N]")
				return m, nil
			}
			return m, m.start(act, id, name)
		}
		if m.detail != nil {
			cmd, done := m.detail.update(msg)
			if done {
				m.detail.close()
				m.detail = nil
			}
			return m, cmd
		}
		if msg.String() == "enter" && len(m.containers) > 0 {
			c := m.containers[m.table.Cursor()]
			m.gen++
			m.detail = newDetail(m.cli, m.gen, c.ID, name(c), m.width, m.height)
			return m, m.detail.init()
		}
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.table.SetWidth(msg.Width)
		m.table.SetHeight(msg.Height - 4) // title + blank line + status line
		m.render()
		if m.detail != nil {
			m.detail.resize(msg.Width, msg.Height)
		}
		return m, nil
	case execDoneMsg:
		if msg.notice != "" {
			m.notice = errStyle.Render(msg.notice)
		}
		return m, nil
	case actionDoneMsg:
		if msg.err != nil {
			m.notice = errStyle.Render(msg.act.verb + " " + msg.name + ": " + msg.err.Error())
		} else {
			m.notice = okStyle.Render(msg.act.verb + " " + msg.name + ": done")
			if msg.act.removes && m.detail != nil && m.detail.id == msg.id {
				m.detail.close() // its container no longer exists
				m.detail = nil
			}
		}
		return m, m.refresh
	case execProbeMsg:
		return m, probe(msg)
	case inspectMsg, inspectTickMsg, logMsg, logEndMsg, statsMsg, statsEndMsg:
		if m.detail == nil || msgGen(msg) != m.detail.gen {
			return m, nil // from a view that has since been closed
		}
		cmd, _ := m.detail.update(msg)
		return m, cmd
	case tickMsg:
		return m, m.fetch
	case containersMsg:
		m.setContainers(msg)
		return m, tick()
	case refreshedMsg:
		m.setContainers(msg)
		return m, nil
	case errMsg:
		m.err = msg.err
		return m, tick()
	}

	if m.detail != nil {
		cmd, _ := m.detail.update(msg) // e.g. mouse wheel, cursor blink
		return m, cmd
	}

	cursor := m.table.Cursor()
	var cmd tea.Cmd
	m.table, cmd = m.table.Update(msg)
	if m.table.Cursor() != cursor {
		m.render() // the selected row is rendered without state colour
	}
	return m, cmd
}

func (m *Model) setContainers(cs []container.Summary) {
	m.err = nil
	m.updated = time.Now()
	m.containers = cs
	sort.Slice(m.containers, func(i, j int) bool { return name(m.containers[i]) < name(m.containers[j]) })
	if c := m.table.Cursor(); c >= len(cs) && len(cs) > 0 {
		m.table.SetCursor(len(cs) - 1) // e.g. the last row was just removed
	}
	m.render()
}

// refresh re-lists containers right away, e.g. after an action, without
// starting a second polling loop.
func (m Model) refresh() tea.Msg {
	if cs, ok := m.fetch().(containersMsg); ok {
		return refreshedMsg(cs)
	}
	return nil
}

func (m *Model) start(act action, id, name string) tea.Cmd {
	m.notice = pendingStyle.Render(act.doing + " " + name + "…")
	return runAction(m.cli, act, id, name)
}

// stateOf returns a container's state, preferring the open view's inspect
// data (refreshed every 3s) over the list's (every 2s, but may lag an action).
func (m Model) stateOf(id string) container.ContainerState {
	if d := m.detail; d != nil && d.id == id && d.ov.info != nil && d.ov.info.State != nil {
		return d.ov.info.State.Status
	}
	for _, c := range m.containers {
		if c.ID == id {
			return c.State
		}
	}
	return ""
}

// target is the container that keys act on: the open one, else the selected row.
func (m Model) target() (id, label string, ok bool) {
	if m.detail != nil {
		return m.detail.id, m.detail.name, true
	}
	if len(m.containers) == 0 {
		return "", "", false
	}
	c := m.containers[m.table.Cursor()]
	return c.ID, name(c), true
}

func msgGen(msg tea.Msg) int {
	switch msg := msg.(type) {
	case inspectMsg:
		return msg.gen
	case logMsg:
		return msg.gen
	case logEndMsg:
		return msg.gen
	case inspectTickMsg:
		return msg.gen
	case statsMsg:
		return msg.gen
	case statsEndMsg:
		return msg.gen
	}
	return -1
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
	if m.detail != nil {
		v := tea.NewView(m.detail.view(host, m.notice))
		v.AltScreen = true
		return v
	}
	title := titleStyle.Render("dockhand") + dimStyle.Render(" · "+host)

	status := dimStyle.Render(fmt.Sprintf("%d containers · enter open · e shell · r root shell · s stop/start · R restart · p pause · D remove · q quit", len(m.table.Rows())))
	if !m.updated.IsZero() {
		status += dimStyle.Render(" · updated " + m.updated.Format("15:04:05"))
	}
	if m.err != nil {
		status = errStyle.Render("error: " + m.err.Error())
	}
	if m.notice != "" {
		status = m.notice
	}
	status = ansi.Truncate(status, max(m.width, 1), "…") // a wrapped footer would push the table up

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
