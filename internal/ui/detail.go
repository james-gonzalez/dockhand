package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/moby/moby/client"
)

type tab int

const (
	tabLogs tab = iota
	tabInspect
)

var (
	activeTabStyle = lipgloss.NewStyle().Bold(true).Reverse(true).Padding(0, 1)
	tabStyle       = dimStyle.Padding(0, 1)
	stderrStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

type inspectMsg struct {
	gen  int
	json string
	tty  bool
	user string
	err  error
}

// detail is the full-screen view of one container: followed logs and inspect output.
type detail struct {
	cli  *client.Client
	gen  int // tags this view's async messages so stale ones are dropped
	id   string
	name string
	user string // configured exec user; "" until inspect returns

	tab       tab
	logs      viewport.Model
	inspect   viewport.Model
	filter    textinput.Model
	filtering bool

	lines     []logLine
	logCh     <-chan logLine
	following bool // log stream still open
	err       error
	cancel    context.CancelFunc
}

func newDetail(cli *client.Client, gen int, id, name string, width, height int) *detail {
	f := textinput.New()
	f.Prompt = "/"
	f.Placeholder = "filter logs"
	d := &detail{
		cli: cli, gen: gen, id: id, name: name,
		logs: viewport.New(), inspect: viewport.New(), filter: f,
		cancel: func() {}, // replaced when the log stream starts
	}
	d.logs.SoftWrap = true
	d.inspect.SoftWrap = true
	d.resize(width, height)
	return d
}

func (d *detail) init() tea.Cmd {
	cli, id, gen := d.cli, d.id, d.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		if err != nil {
			return inspectMsg{gen: gen, err: err}
		}
		var buf bytes.Buffer
		if err := json.Indent(&buf, res.Raw, "", "  "); err != nil {
			return inspectMsg{gen: gen, err: err}
		}
		var tty bool
		user := "root" // Docker's default when the image sets no USER
		if cfg := res.Container.Config; cfg != nil {
			tty = cfg.Tty
			if cfg.User != "" {
				user = cfg.User
			}
		}
		return inspectMsg{gen: gen, json: buf.String(), tty: tty, user: user}
	}
}

func (d *detail) close() { d.cancel() }

func (d *detail) resize(width, height int) {
	for _, vp := range []*viewport.Model{&d.logs, &d.inspect} {
		vp.SetWidth(width)
		vp.SetHeight(max(height-4, 1)) // title + blank line + footer + blank line
	}
	d.filter.SetWidth(max(width-2, 10))
}

// update handles a message; done reports that the user asked to leave the view.
func (d *detail) update(msg tea.Msg) (cmd tea.Cmd, done bool) {
	switch msg := msg.(type) {
	case inspectMsg:
		if msg.err != nil {
			d.err = msg.err
			return nil, false
		}
		d.inspect.SetContent(msg.json)
		d.user = msg.user
		ctx, cancel := context.WithCancel(context.Background())
		d.cancel = cancel
		d.following = true
		// The stream starts only now: inspect tells us whether the container has a TTY.
		d.logCh = streamLogs(ctx, d.cli, d.id, msg.tty)
		return waitLogs(d.gen, d.logCh), false

	case logMsg:
		d.lines = append(d.lines, msg.lines...)
		if over := len(d.lines) - maxLogLines; over > 0 {
			d.lines = append(d.lines[:0:0], d.lines[over:]...)
		}
		d.renderLogs()
		return waitLogs(d.gen, d.logCh), false

	case logEndMsg:
		d.following = false
		return nil, false

	case tea.KeyPressMsg:
		if d.filtering {
			switch msg.String() {
			case "enter":
				d.filtering = false
				d.filter.Blur()
				return nil, false
			case "esc":
				d.filtering = false
				d.filter.Blur()
				d.filter.Reset()
				d.renderLogs()
				return nil, false
			}
			d.filter, cmd = d.filter.Update(msg)
			d.renderLogs()
			return cmd, false
		}

		switch msg.String() {
		case "esc":
			if d.filter.Value() != "" {
				d.filter.Reset()
				d.renderLogs()
				return nil, false
			}
			return nil, true
		case "tab":
			d.tab = 1 - d.tab
			return nil, false
		case "/":
			if d.tab == tabLogs {
				d.filtering = true
				return d.filter.Focus(), false
			}
		case "g", "home":
			d.active().GotoTop()
			return nil, false
		case "G", "end":
			d.active().GotoBottom()
			return nil, false
		}
	}

	vp := d.active()
	*vp, cmd = vp.Update(msg)
	return cmd, false
}

func (d *detail) active() *viewport.Model {
	if d.tab == tabInspect {
		return &d.inspect
	}
	return &d.logs
}

// renderLogs rebuilds the logs viewport, keeping it pinned to the bottom if
// it was already there (i.e. the user hasn't scrolled up to read).
func (d *detail) renderLogs() {
	atBottom := d.logs.AtBottom() || d.logs.TotalLineCount() == 0
	q := strings.ToLower(d.filter.Value())
	out := make([]string, 0, len(d.lines))
	for _, l := range d.lines {
		if q != "" && !strings.Contains(strings.ToLower(ansi.Strip(l.text)), q) {
			continue
		}
		if l.stderr {
			out = append(out, stderrStyle.Render(ansi.Strip(l.text)))
		} else {
			out = append(out, l.text)
		}
	}
	d.logs.SetContentLines(out)
	if atBottom {
		d.logs.GotoBottom()
	}
}

func (d *detail) view(host, notice string) string {
	tabs := []string{"Logs", "Inspect"}
	for i, t := range tabs {
		if tab(i) == d.tab {
			tabs[i] = activeTabStyle.Render(t)
		} else {
			tabs[i] = tabStyle.Render(t)
		}
	}
	title := titleStyle.Render("dockhand") + dimStyle.Render(" · "+host+" › ") +
		lipgloss.NewStyle().Bold(true).Render(d.name) + "  " + strings.Join(tabs, "")

	body := d.active().View()
	if d.err != nil {
		body = errStyle.Render("error: " + d.err.Error())
	}

	shells := "e shell · r root"
	if d.user != "" {
		shells = "e shell (" + d.user + ") · r root"
	}
	var footer string
	switch {
	case notice != "":
		footer = errStyle.Render(notice)
	case d.filtering:
		footer = d.filter.View()
	case d.tab == tabLogs:
		state := "● following"
		if !d.following {
			state = "stream ended"
		}
		footer = dimStyle.Render("esc back · tab inspect · / filter · " + shells + " · g/G top/bottom · " + state)
		if q := d.filter.Value(); q != "" {
			footer = dimStyle.Render("filter: ") + q + dimStyle.Render(" (esc to clear) · ") + dimStyle.Render(state)
		}
	default:
		footer = dimStyle.Render("esc back · tab logs · " + shells + " · g/G top/bottom")
	}
	return title + "\n\n" + body + "\n\n" + footer
}
