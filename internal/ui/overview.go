package ui

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/moby/moby/api/types/container"
)

const historyLen = 60 // samples kept for sparklines (~1 minute)

var (
	boxStyle   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Padding(0, 1)
	labelStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	boldStyle  = lipgloss.NewStyle().Bold(true)
	sparkStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
)

// overview holds what the dashboard shows: the latest inspect result plus a
// rolling window of stats samples.
type overview struct {
	info      *container.InspectResponse
	last      *sample
	streaming bool

	cpu, mem, rxRate, txRate []float64 // history, newest last
	rdRate, wrRate           float64
}

func (o *overview) add(s sample) {
	if p := o.last; p != nil {
		if dt := s.at.Sub(p.at).Seconds(); dt > 0 {
			o.rxRate = push(o.rxRate, rate(p.rx, s.rx, dt))
			o.txRate = push(o.txRate, rate(p.tx, s.tx, dt))
			o.rdRate = rate(p.rd, s.rd, dt)
			o.wrRate = rate(p.wr, s.wr, dt)
		}
	}
	if s.hasCPU {
		o.cpu = push(o.cpu, s.cpuPct)
	}
	o.mem = push(o.mem, float64(s.mem))
	o.last = &s
}

// rate is bytes/second between two counter readings; counters reset when a
// container restarts, which would otherwise show as a huge negative spike.
func rate(prev, cur uint64, dt float64) float64 {
	if cur < prev {
		return 0
	}
	return float64(cur-prev) / dt
}

func push(h []float64, v float64) []float64 {
	h = append(h, v)
	if len(h) > historyLen {
		h = h[len(h)-historyLen:]
	}
	return h
}

func (o *overview) render(width int) string {
	if o.info == nil {
		return dimStyle.Render("loading…")
	}
	status := o.statusLine()

	if width >= 110 {
		half := (width - 1) / 2
		left := lipgloss.JoinVertical(lipgloss.Left,
			box("Resources", o.resources(half-4), half),
			box("Networks & ports", o.network(half-4), half))
		right := lipgloss.JoinVertical(lipgloss.Left,
			box("Container", o.details(width-half-5), width-half-1),
			box("Mounts", o.mounts(width-half-5), width-half-1))
		return status + "\n\n" + lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right)
	}
	inner := width - 4
	return status + "\n\n" + lipgloss.JoinVertical(lipgloss.Left,
		box("Resources", o.resources(inner), width),
		box("Container", o.details(inner), width),
		box("Networks & ports", o.network(inner), width),
		box("Mounts", o.mounts(inner), width))
}

func box(title, body string, width int) string {
	return boxStyle.Width(width).Render(boldStyle.Render(title) + "\n" + body)
}

func (o *overview) statusLine() string {
	st := o.info.State
	if st == nil {
		return ""
	}
	label := string(st.Status)
	if st.Health != nil && st.Health.Status != container.NoHealthcheck {
		label += " (" + string(st.Health.Status) + ")"
	}
	key := string(st.Status)
	if st.Health != nil && st.Health.Status == container.Unhealthy {
		key = "unhealthy"
	}
	parts := []string{stateStyles[key].Bold(true).Render("● " + label)}

	started, _ := time.Parse(time.RFC3339Nano, st.StartedAt)
	finished, _ := time.Parse(time.RFC3339Nano, st.FinishedAt)
	switch {
	case st.Running && !started.IsZero():
		parts = append(parts, "up "+human(time.Since(started)))
	case !finished.IsZero() && finished.Year() > 1:
		parts = append(parts, fmt.Sprintf("exit code %d, %s ago", st.ExitCode, human(time.Since(finished))))
	}
	parts = append(parts, fmt.Sprintf("restarts %d", o.info.RestartCount))
	if st.OOMKilled {
		parts = append(parts, errStyle.Render("OOM killed"))
	}
	if st.Error != "" {
		parts = append(parts, errStyle.Render(st.Error))
	}
	return strings.Join(parts, dimStyle.Render(" · "))
}

func (o *overview) resources(w int) string {
	if o.info.State == nil || !o.info.State.Running {
		return dimStyle.Render("not running")
	}
	if o.last == nil {
		return dimStyle.Render("waiting for stats…")
	}
	s := o.last
	const valueW = 26
	sparkW := max(w-6-valueW, 0)
	row := func(label, value, spark string) string {
		vw := valueW
		if spark == "" {
			vw = max(w-6, 1) // nothing to the right: use the full width
		}
		return labelStyle.Render(fmt.Sprintf("%-6s", label)) + ansi.Truncate(fmt.Sprintf("%-*s", valueW, value), vw, "…") + spark
	}

	cpu := "…"
	if len(o.cpu) > 0 {
		cpu = fmt.Sprintf("%.1f%% of %d CPUs", o.cpu[len(o.cpu)-1], s.cpus)
	}
	mem := humanBytes(s.mem)
	if s.memLimit > 0 {
		mem += fmt.Sprintf(" / %s (%.0f%%)", humanBytes(s.memLimit), float64(s.mem)/float64(s.memLimit)*100)
	}
	rx, tx := "…", "…"
	if len(o.rxRate) > 0 {
		rx = humanBytes(uint64(o.rxRate[len(o.rxRate)-1])) + "/s"
		tx = humanBytes(uint64(o.txRate[len(o.txRate)-1])) + "/s"
	}

	lines := []string{
		row("CPU", cpu, sparkline(o.cpu, sparkW, 5)),
		row("MEM", mem, sparkline(o.mem, sparkW, float64(s.memLimit))), // scaled to the limit, so the height means "how full"
		row("NET ↓", rx, sparkline(o.rxRate, sparkW, 1024)),
		row("NET ↑", tx, sparkline(o.txRate, sparkW, 1024)),
		row("", dimStyle.Render(fmt.Sprintf("total ↓ %s ↑ %s", humanBytes(s.rx), humanBytes(s.tx))), ""),
		row("DISK", fmt.Sprintf("r %s/s  w %s/s", humanBytes(uint64(o.rdRate)), humanBytes(uint64(o.wrRate))), ""),
		row("PIDS", fmt.Sprintf("%d", s.pids), ""),
	}
	if !o.streaming {
		lines = append(lines, dimStyle.Render("stats stream ended"))
	}
	return strings.Join(lines, "\n")
}

func (o *overview) details(w int) string {
	c := o.info
	var kv [][2]string
	add := func(k, v string) {
		if v != "" {
			kv = append(kv, [2]string{k, v})
		}
	}
	if cfg := c.Config; cfg != nil {
		add("Image", cfg.Image)
		add("Command", strings.Join(append(slices.Clone(cfg.Entrypoint), cfg.Cmd...), " "))
		user := cfg.User
		if user == "" {
			user = "root (image default)"
		}
		add("User", user)
		if p, s := cfg.Labels["com.docker.compose.project"], cfg.Labels["com.docker.compose.service"]; p != "" {
			add("Compose", p+" / "+s)
		}
	}
	add("ID", shortID(c.ID))
	if created, err := time.Parse(time.RFC3339Nano, c.Created); err == nil {
		add("Created", created.Local().Format("2006-01-02 15:04")+" ("+human(time.Since(created))+" ago)")
	}
	if hc := c.HostConfig; hc != nil {
		policy := string(hc.RestartPolicy.Name)
		if policy == "" {
			policy = "no"
		}
		add("Restart", policy)
		limits := []string{}
		if hc.NanoCPUs > 0 {
			limits = append(limits, fmt.Sprintf("cpu %.2g", float64(hc.NanoCPUs)/1e9))
		}
		if hc.Memory > 0 {
			limits = append(limits, "mem "+humanBytes(uint64(hc.Memory)))
		}
		if len(limits) == 0 {
			limits = append(limits, "none")
		}
		add("Limits", strings.Join(limits, " · "))
	}
	if st := c.State; st != nil && st.Health != nil && len(st.Health.Log) > 0 {
		last := st.Health.Log[len(st.Health.Log)-1]
		out := strings.Join(strings.Fields(last.Output), " ")
		if st.Health.Status == container.Unhealthy {
			out = errStyle.Render(fmt.Sprintf("failing ×%d: %s", st.Health.FailingStreak, out))
		}
		add("Health", out)
	}

	lines := make([]string, len(kv))
	for i, p := range kv {
		lines[i] = labelStyle.Render(fmt.Sprintf("%-9s", p[0])) + ansi.Truncate(p[1], max(w-9, 1), "…")
	}
	return strings.Join(lines, "\n")
}

func (o *overview) network(w int) string {
	var lines []string
	if ns := o.info.NetworkSettings; ns != nil {
		names := make([]string, 0, len(ns.Networks))
		for n := range ns.Networks {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			ip := "-"
			if ep := ns.Networks[n]; ep != nil && ep.IPAddress.IsValid() {
				ip = ep.IPAddress.String()
			}
			lines = append(lines, labelStyle.Render("net  ")+ansi.Truncate(n+"  "+ip, max(w-5, 1), "…"))
		}
		var ports []string
		for p, bindings := range ns.Ports {
			if len(bindings) == 0 {
				ports = append(ports, p.String()+" (not published)")
			}
			for _, b := range bindings {
				host := b.HostPort
				if b.HostIP.IsValid() && !b.HostIP.IsUnspecified() {
					host = b.HostIP.String() + ":" + host
				}
				ports = append(ports, host+" → "+p.String())
			}
		}
		sort.Strings(ports)
		for _, p := range slices.Compact(ports) { // IPv4 and IPv6 wildcard bindings render identically

			lines = append(lines, labelStyle.Render("port ")+ansi.Truncate(p, max(w-5, 1), "…"))
		}
	}
	if len(lines) == 0 {
		if hc := o.info.HostConfig; hc != nil && hc.NetworkMode != "" {
			return dimStyle.Render("network mode: " + string(hc.NetworkMode))
		}
		return dimStyle.Render("none")
	}
	return strings.Join(lines, "\n")
}

func (o *overview) mounts(w int) string {
	if len(o.info.Mounts) == 0 {
		return dimStyle.Render("none")
	}
	lines := make([]string, len(o.info.Mounts))
	for i, m := range o.info.Mounts {
		src := m.Source
		if m.Name != "" && m.Type == "volume" {
			src = "volume " + shortID(m.Name) // more meaningful than its /var/lib/docker path; anonymous names are 64-char hashes
		}
		mode := ""
		if !m.RW {
			mode = dimStyle.Render(" (ro)")
		}
		lines[i] = ansi.Truncate(src+" → "+m.Destination, max(w-5, 1), "…") + mode
	}
	return strings.Join(lines, "\n")
}

// sparkline draws the most recent values that fit in width. It scales to the
// larger of the window's max and floor, so idle noise doesn't fill the chart.
func sparkline(vals []float64, width int, floor float64) string {
	if width <= 0 || len(vals) == 0 {
		return ""
	}
	if len(vals) > width {
		vals = vals[len(vals)-width:]
	}
	top := floor
	for _, v := range vals {
		top = math.Max(top, v)
	}
	ticks := []rune("▁▂▃▄▅▆▇█")
	var b strings.Builder
	for _, v := range vals {
		i := int(v / top * float64(len(ticks)-1))
		b.WriteRune(ticks[min(max(i, 0), len(ticks)-1)])
	}
	return sparkStyle.Render(b.String())
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func human(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
}
