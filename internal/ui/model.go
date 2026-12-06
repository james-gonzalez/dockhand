// Package ui implements the dockhand terminal interface.
package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	imagetypes "github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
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
	shown      []container.Summary // containers matching the filter; table rows index into this
	detail     *detail             // open container view, or nil
	gen        int                 // incremented per detail view; tags its async messages
	notice     string              // styled; shown in the footer until the next key press
	confirm    *pending            // action awaiting y/N

	page     page
	res      table.Model // table for every page except Containers
	images   []imagetypes.Summary
	networks []network.Summary
	volumes  []volume.Volume

	evs       []events.Message // oldest first, capped at maxEvents
	execEvs   []events.Message // healthchecks make these constant; kept apart so they can't evict the rest
	evRes     client.EventsResult
	lastEvent int64 // TimeNano of the newest event, to resume after a reconnect
	evErr     error
	showExec  bool

	filter    textinput.Model // list filter; cleared when switching pages
	filtering bool            // typing into filter
	help      bool            // help screen open

	sys *systemMsg // System page data; fetched on demand, not polled
}

// pruneNames label each System-page prune key in the footer.
var pruneNames = map[string]string{
	"c": "stopped containers", "i": "dangling images", "I": "unused images",
	"n": "unused networks", "v": "anonymous volumes", "b": "build cache",
}

type pending struct {
	act      action
	id, name string
}

func New(cli *client.Client, host string) Model {
	f := textinput.New()
	f.Prompt = "/"
	f.Placeholder = "filter"
	return Model{cli: cli, host: host, filter: f,
		table: table.New(table.WithFocused(true)), res: table.New(table.WithFocused(true))}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.fetch, func() tea.Msg { return eventsReconnectMsg{} }) // the latter opens the event stream
}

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
		if m.help {
			m.help = msg.String() == "ctrl+c" // any key closes help; ctrl+c still quits below
			if !m.help {
				return m, nil
			}
		}
		if m.filtering {
			switch msg.String() {
			case "enter":
				m.filtering = false
				m.filter.Blur()
			case "esc":
				m.clearFilter()
			default:
				var cmd tea.Cmd
				m.filter, cmd = m.filter.Update(msg)
				m.applyFilter()
				return m, cmd
			}
			return m, nil
		}
		if msg.String() == "?" && (m.detail == nil || !m.detail.filtering) {
			m.help = true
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
		switch k := msg.String(); k {
		case "tab", "shift+tab", "1", "2", "3", "4", "5", "6":
			switch k {
			case "tab":
				m.page = (m.page + 1) % numPages
			case "shift+tab":
				m.page = (m.page + numPages - 1) % numPages
			default:
				m.page = page(k[0] - '1')
			}
			m.res.SetCursor(0)
			m.clearFilter() // also re-renders
			return m, fetchPage(m.cli, m.page)
		case "/":
			if m.page == pageSystem {
				return m, nil // nothing to filter
			}
			m.filtering = true
			return m, m.filter.Focus()
		case "c", "i", "I", "n", "v", "b", "u":
			if m.page != pageSystem {
				break
			}
			if k == "u" || m.sys == nil {
				return m, fetchSystem(m.cli)
			}
			act, count, _ := pruneFor(k, pruneCandidates(*m.sys, m.containers))
			if count == 0 {
				m.notice = dimStyle.Render("no " + pruneNames[k] + " to prune")
				return m, nil
			}
			m.confirm = &pending{act, "", pruneNames[k]}
			m.notice = pendingStyle.Render(act.confirm + " [y/N]")
			return m, nil
		case "esc":
			if m.filter.Value() != "" {
				m.clearFilter()
				return m, nil
			}
		case "x":
			if m.page == pageEvents {
				m.showExec = !m.showExec
				m.renderRes()
				return m, nil
			}
		}
		if msg.String() == "enter" && m.page == pageContainers && len(m.shown) > 0 {
			c := m.shown[m.table.Cursor()]
			m.gen++
			m.detail = newDetail(m.cli, m.gen, c.ID, name(c), m.width, m.height)
			return m, m.detail.init()
		}
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.table.SetWidth(msg.Width)
		m.table.SetHeight(msg.Height - 4) // title + blank line + status line
		m.res.SetWidth(msg.Width)
		m.res.SetHeight(msg.Height - 4)
		m.render()
		m.renderRes()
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
			done := "done"
			if msg.result != "" {
				done = msg.result
			}
			m.notice = okStyle.Render(msg.act.verb + " " + msg.name + ": " + done)
			if msg.act.removes && m.detail != nil && m.detail.id == msg.id {
				m.detail.close() // its container no longer exists
				m.detail = nil
			}
		}
		if msg.act.verb == "prune" {
			return m, tea.Batch(m.refresh, fetchSystem(m.cli))
		}
		return m, m.refresh
	case systemMsg:
		m.sys = &msg
		return m, nil
	case execProbeMsg:
		return m, probe(msg)
	case inspectMsg, inspectTickMsg, logMsg, logEndMsg, statsMsg, statsEndMsg:
		if m.detail == nil || msgGen(msg) != m.detail.gen {
			return m, nil // from a view that has since been closed
		}
		cmd, _ := m.detail.update(msg)
		return m, cmd
	case tickMsg:
		if m.page == pageSystem {
			return m, m.fetch // disk usage is too expensive to poll
		}
		return m, tea.Batch(m.fetch, fetchPage(m.cli, m.page))
	case imagesMsg:
		m.images = msg
		m.renderRes()
		return m, nil
	case networksMsg:
		m.networks = msg
		m.renderRes()
		return m, nil
	case volumesMsg:
		m.volumes = msg
		m.renderRes()
		return m, nil
	case eventsReconnectMsg:
		var cmd tea.Cmd
		m.evRes, cmd = subscribe(context.Background(), m.cli, m.lastEvent)
		return m, cmd
	case eventsErrMsg:
		m.evErr = msg.err
		return m, tea.Tick(eventsReconnect, func(time.Time) tea.Msg { return eventsReconnectMsg{} })
	case eventsMsg:
		m.evErr = nil
		refresh := false
		for _, e := range msg {
			m.lastEvent = e.TimeNano
			if isExec(e) {
				m.execEvs = appendCapped(m.execEvs, e)
				continue
			}
			m.evs = appendCapped(m.evs, e)
			// Live state changes refresh the list now rather than at the next
			// poll; the startup backlog is skipped, or it would refresh needlessly.
			refresh = refresh || (refreshesContainers(e) && time.Since(time.Unix(0, e.TimeNano)) < 10*time.Second)
		}
		if m.page == pageEvents {
			m.renderRes()
		}
		if refresh {
			return m, tea.Batch(waitEvent(m.evRes), m.refresh)
		}
		return m, waitEvent(m.evRes)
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

	if m.page != pageContainers {
		var cmd tea.Cmd
		m.res, cmd = m.res.Update(msg)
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
	m.render()
	m.renderRes() // "used by" columns depend on containers
}

func (m *Model) applyFilter() {
	m.table.SetCursor(0)
	m.res.SetCursor(0)
	m.render()
	m.renderRes()
}

func (m *Model) clearFilter() {
	m.filtering = false
	m.filter.Blur()
	m.filter.Reset()
	m.applyFilter()
}

// matches reports whether any field contains the filter (case-insensitive).
func (m Model) matches(fields ...string) bool {
	q := strings.ToLower(m.filter.Value())
	if q == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(ansi.Strip(f)), q) {
			return true
		}
	}
	return false
}

// renderRes rebuilds the table for the current non-container page.
func (m *Model) renderRes() {
	var titles []string
	var rows []table.Row
	flex := 0
	switch m.page {
	case pageImages:
		titles, flex = []string{"IMAGE", "ID", "SIZE", "CREATED", "USED BY"}, 4
		rows = imageRows(m.images, m.containers)
	case pageNetworks:
		titles, flex = []string{"NAME", "DRIVER", "SCOPE", "SUBNET", "CONTAINERS"}, 4
		rows = networkRows(m.networks, m.containers)
	case pageVolumes:
		titles, flex = []string{"NAME", "DRIVER", "CREATED", "USED BY"}, 3
		rows = volumeRows(m.volumes, m.containers)
	case pageEvents:
		titles, flex = []string{"TIME", "TYPE", "ACTION", "NAME", "DETAILS"}, 4
		evs := m.evs
		if m.showExec {
			evs = merge(m.evs, m.execEvs)
		}
		rows = eventRows(evs, m.containerName)
	default:
		return
	}
	shown := rows[:0:0]
	for _, r := range rows {
		if m.matches(r...) {
			shown = append(shown, r)
		}
	}
	m.res.SetRows(nil) // columns and rows must agree while switching pages
	m.res.SetColumns(fitColumns(titles, shown, m.width, flex))
	m.res.SetRows(shown)
	if c := m.res.Cursor(); c >= len(shown) && len(shown) > 0 {
		m.res.SetCursor(len(shown) - 1)
	}
}

func (m Model) containerName(id string) string {
	for _, c := range m.containers {
		if c.ID == id {
			return name(c)
		}
	}
	return shortID(id)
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

// target is the container that keys act on: the open one, else the selected
// row on the Containers page. Other pages have no target.
func (m Model) target() (id, label string, ok bool) {
	if m.detail != nil {
		return m.detail.id, m.detail.name, true
	}
	if m.page != pageContainers || len(m.shown) == 0 {
		return "", "", false
	}
	c := m.shown[m.table.Cursor()]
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
	m.shown = m.shown[:0:0]
	for _, c := range m.containers {
		if m.matches(name(c), string(state(c)), image(c.Image), c.Status, c.ID) {
			m.shown = append(m.shown, c)
		}
	}
	if c := m.table.Cursor(); c >= len(m.shown) && len(m.shown) > 0 {
		m.table.SetCursor(len(m.shown) - 1) // e.g. the last row was just removed
	}
	m.table.SetColumns(columns(m.width, m.shown))
	m.table.SetRows(rows(m.shown, m.table.Cursor()))
}

func (m Model) View() tea.View {
	host := m.host
	if host == "" {
		host = "default socket"
	}
	if m.help {
		v := tea.NewView(helpView())
		v.AltScreen = true
		return v
	}
	if m.detail != nil {
		v := tea.NewView(m.detail.view(host, m.notice))
		v.AltScreen = true
		return v
	}
	tabs := make([]string, numPages)
	for i, n := range pageNames {
		if page(i) == m.page {
			tabs[i] = activeTabStyle.Render(n)
		} else {
			tabs[i] = tabStyle.Render(n)
		}
	}
	title := titleStyle.Render("dockhand") + dimStyle.Render(" · "+host) + "  " + strings.Join(tabs, "")

	body := m.res.View()
	n := len(m.res.Rows())
	var status string
	switch m.page {
	case pageContainers:
		body = m.table.View()
		status = dimStyle.Render(fmt.Sprintf("%d containers · enter open · e/r shell · s/R/p/D actions · / filter · ? help", len(m.containers)))
	case pageEvents:
		exec := "exec events hidden, x to show"
		if m.showExec {
			exec = "x to hide exec events"
		}
		// The daemon only retains its last 256 events, so history is often far
		// shorter than eventsBacklog; report what we actually have.
		since := ""
		if oldest := merge(m.evs[:min(len(m.evs), 1)], m.execEvs[:min(len(m.execEvs), 1)]); len(oldest) > 0 {
			since = " since " + time.Unix(0, oldest[0].TimeNano).Local().Format("15:04:05")
		}
		status = dimStyle.Render(fmt.Sprintf("%d events%s · %s · / filter · ? help", n, since, exec))
		if m.evErr != nil {
			status = errStyle.Render("event stream: " + m.evErr.Error() + " (reconnecting)")
		}
	case pageSystem:
		body = m.systemView()
		status = dimStyle.Render("c/i/I/n/v/b prune · u refresh · tab switch · ? help")
	default:
		status = dimStyle.Render(fmt.Sprintf("%d %s · / filter · tab switch · ? help", n, strings.ToLower(pageNames[m.page])))
	}
	if !m.updated.IsZero() && m.page != pageEvents {
		status += dimStyle.Render(" · updated " + m.updated.Format("15:04:05"))
	}
	if m.err != nil {
		status = errStyle.Render("error: " + m.err.Error())
	}
	if q := m.filter.Value(); q != "" && !m.filtering {
		shown, total := len(m.res.Rows()), -1
		if m.page == pageContainers {
			shown, total = len(m.shown), len(m.containers)
		}
		status = dimStyle.Render("filter: ") + q + dimStyle.Render(fmt.Sprintf(" · %d shown", shown))
		if total >= 0 {
			status += dimStyle.Render(fmt.Sprintf(" of %d", total))
		}
		status += dimStyle.Render(" · esc clears · ? help")
	}
	if m.filtering {
		status = m.filter.View()
	}
	if m.notice != "" {
		status = m.notice
	}
	status = ansi.Truncate(status, max(m.width, 1), "…") // a wrapped footer would push the table up

	v := tea.NewView(title + "\n\n" + body + "\n" + status)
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
