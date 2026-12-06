package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"
)

type systemMsg struct {
	df       client.DiskUsageResult
	info     system.Info
	networks []network.Summary
}

// fetchSystem gathers what the System page shows. Disk usage makes the
// daemon size every image and volume, so it is fetched on demand rather
// than on the regular poll.
func fetchSystem(cli *client.Client) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		df, err := cli.DiskUsage(ctx, client.DiskUsageOptions{Containers: true, Images: true, Volumes: true, BuildCache: true, Verbose: true})
		if err != nil {
			return errMsg{err}
		}
		info, err := cli.Info(ctx, client.InfoOptions{})
		if err != nil {
			return errMsg{err}
		}
		nets, err := cli.NetworkList(ctx, client.NetworkListOptions{})
		if err != nil {
			return errMsg{err}
		}
		return systemMsg{df: df, info: info.Info, networks: nets.Items}
	}
}

// candidates is what each prune would remove right now.
type candidates struct {
	containers, dangling, unused, networks, volumes int
	containersSize, danglingSize, unusedSize        int64
	volumesSize, buildCache                         int64
	networkNames                                    []string
}

func pruneCandidates(s systemMsg, cs []container.Summary) candidates {
	var c candidates
	for _, ct := range s.df.Containers.Items {
		if ct.State != container.StateRunning && ct.State != container.StatePaused && ct.State != container.StateRestarting {
			c.containers++
			c.containersSize += ct.SizeRw
		}
	}
	for _, img := range s.df.Images.Items {
		if img.Containers != 0 {
			continue
		}
		size := img.Size
		if img.SharedSize > 0 {
			size -= img.SharedSize // layers shared with other images aren't freed
		}
		c.unused++
		c.unusedSize += size
		if len(img.RepoTags) == 0 || (len(img.RepoTags) == 1 && img.RepoTags[0] == "<none>:<none>") {
			c.dangling++
			c.danglingSize += size
		}
	}
	for _, n := range s.networks {
		switch n.Name {
		case "bridge", "host", "none": // predefined; never pruned
			continue
		}
		if usedBy(cs, func(ct container.Summary) bool {
			if ct.NetworkSettings == nil {
				return false
			}
			_, ok := ct.NetworkSettings.Networks[n.Name]
			return ok
		}) == "—" {
			c.networks++
			c.networkNames = append(c.networkNames, n.Name)
		}
	}
	for _, v := range s.df.Volumes.Items {
		// Docker 23+ labels anonymous volumes; some engines (e.g. kiri) track
		// anonymity internally instead. Either way they're named by a hash.
		_, labelled := v.Labels["com.docker.volume.anonymous"]
		if (labelled || volumeName(v.Name) != v.Name) && v.UsageData != nil && v.UsageData.RefCount == 0 {
			c.volumes++
			c.volumesSize += max(v.UsageData.Size, 0)
		}
	}
	// Per-image shared sizes aren't comparable across image stores; the
	// daemon's own figure is exactly what pruning all unused images frees.
	c.unusedSize = s.df.Images.Reclaimable
	c.buildCache = s.df.BuildCache.Reclaimable
	return c
}

// pruneFor maps a System-page key to its prune action; ok is false for other keys.
func pruneFor(key string, c candidates) (act action, count int, ok bool) {
	size := func(n int64) string { return humanBytes(uint64(max(n, 0))) }
	switch key {
	case "c":
		return action{verb: "prune", doing: "pruning", confirm: fmt.Sprintf("Remove %d stopped containers (%s)?", c.containers, size(c.containersSize)),
			run: func(ctx context.Context, cli *client.Client, _ string) (string, error) {
				r, err := cli.ContainerPrune(ctx, client.ContainerPruneOptions{})
				return fmt.Sprintf("removed %d, freed %s", len(r.Report.ContainersDeleted), humanBytes(r.Report.SpaceReclaimed)), err
			}}, c.containers, true
	case "i", "I":
		n, sz, what, dangling := c.dangling, c.danglingSize, "dangling", "true"
		if key == "I" {
			n, sz, what, dangling = c.unused, c.unusedSize, "unused", "false" // dangling=false: all images without containers
		}
		approx := "~"
		if key == "I" {
			approx = "" // the daemon's exact reclaimable figure
		}
		return action{verb: "prune", doing: "pruning", confirm: fmt.Sprintf("Remove %d %s images (%s%s)?", n, what, approx, size(sz)),
			run: func(ctx context.Context, cli *client.Client, _ string) (string, error) {
				r, err := cli.ImagePrune(ctx, client.ImagePruneOptions{Filters: client.Filters{}.Add("dangling", dangling)})
				return "freed " + humanBytes(r.Report.SpaceReclaimed), err
			}}, n, true
	case "n":
		return action{verb: "prune", doing: "pruning", confirm: fmt.Sprintf("Remove %d unused networks (%s)?", c.networks, strings.Join(c.networkNames, ", ")),
			run: func(ctx context.Context, cli *client.Client, _ string) (string, error) {
				r, err := cli.NetworkPrune(ctx, client.NetworkPruneOptions{})
				return fmt.Sprintf("removed %d", len(r.Report.NetworksDeleted)), err
			}}, c.networks, true
	case "v":
		return action{verb: "prune", doing: "pruning", confirm: fmt.Sprintf("Remove %d unused anonymous volumes (%s)? Their data is lost.", c.volumes, size(c.volumesSize)),
			run: func(ctx context.Context, cli *client.Client, _ string) (string, error) {
				// Before API 1.42 (Docker 23), volume prune also removed unused *named* volumes.
				if !apiAtLeast(cli.ClientVersion(), 42) {
					return "", fmt.Errorf("daemon API %s would also remove named volumes; refusing", cli.ClientVersion())
				}
				r, err := cli.VolumePrune(ctx, client.VolumePruneOptions{}) // All=false: anonymous only
				return fmt.Sprintf("removed %d, freed %s", len(r.Report.VolumesDeleted), humanBytes(r.Report.SpaceReclaimed)), err
			}}, c.volumes, true
	case "b":
		count := 0
		if c.buildCache > 0 {
			count = 1
		}
		return action{verb: "prune", doing: "pruning", confirm: fmt.Sprintf("Remove unused build cache (%s)?", size(c.buildCache)),
			run: func(ctx context.Context, cli *client.Client, _ string) (string, error) {
				r, err := cli.BuildCachePrune(ctx, client.BuildCachePruneOptions{All: true})
				return "freed " + humanBytes(r.Report.SpaceReclaimed), err
			}}, count, true
	}
	return action{}, 0, false
}

// apiAtLeast reports whether an API version like "1.47" is at least 1.<minor>.
func apiAtLeast(v string, minor int) bool {
	major, minorStr, ok := strings.Cut(v, ".")
	if !ok || major != "1" {
		return major > "1" // a hypothetical 2.x
	}
	n, err := strconv.Atoi(minorStr)
	return err == nil && n >= minor
}

func (m Model) systemView() string {
	s := m.sys
	if s == nil {
		return dimStyle.Render("loading disk usage… (the daemon sizes every image and volume, this can take a moment)")
	}
	i := s.info
	label := func(l string) string { return labelStyle.Render(fmt.Sprintf("%-11s", l)) }
	var b strings.Builder
	b.WriteString(boldStyle.Render("Daemon") + "\n")
	b.WriteString(label("Host") + fmt.Sprintf("%s · Docker %s · %s (%s)", i.Name, i.ServerVersion, i.OperatingSystem, i.Architecture) + "\n")
	b.WriteString(label("Resources") + fmt.Sprintf("%d CPUs · %s memory · kernel %s", i.NCPU, humanBytes(uint64(max(i.MemTotal, 0))), i.KernelVersion) + "\n")
	b.WriteString(label("Storage") + fmt.Sprintf("%s · %s", i.Driver, i.DockerRootDir) + "\n")
	b.WriteString(label("Containers") + fmt.Sprintf("%d (%d running, %d paused, %d stopped)", i.Containers, i.ContainersRunning, i.ContainersPaused, i.ContainersStopped) + "\n")

	b.WriteString("\n" + boldStyle.Render("Disk usage") + "\n")
	b.WriteString(labelStyle.Render(fmt.Sprintf("%-13s%7s%8s%12s  %s", "TYPE", "TOTAL", "ACTIVE", "SIZE", "RECLAIMABLE")) + "\n")
	for _, r := range []struct {
		name                      string
		total, active, size, recl int64
	}{
		{"Images", s.df.Images.TotalCount, s.df.Images.ActiveCount, s.df.Images.TotalSize, s.df.Images.Reclaimable},
		{"Containers", s.df.Containers.TotalCount, s.df.Containers.ActiveCount, s.df.Containers.TotalSize, s.df.Containers.Reclaimable},
		{"Volumes", s.df.Volumes.TotalCount, s.df.Volumes.ActiveCount, s.df.Volumes.TotalSize, s.df.Volumes.Reclaimable},
		{"Build cache", s.df.BuildCache.TotalCount, s.df.BuildCache.ActiveCount, s.df.BuildCache.TotalSize, s.df.BuildCache.Reclaimable},
	} {
		pct := ""
		if r.size > 0 {
			pct = fmt.Sprintf(" (%d%%)", r.recl*100/r.size)
		}
		b.WriteString(fmt.Sprintf("%-13s%7d%8d%12s  %s%s\n", r.name, r.total, r.active, humanBytes(uint64(max(r.size, 0))), humanBytes(uint64(max(r.recl, 0))), pct))
	}

	c := pruneCandidates(*s, m.containers)
	b.WriteString("\n" + boldStyle.Render("Prune") + dimStyle.Render("  (each asks before removing anything)") + "\n")
	for _, p := range []struct{ key, what, detail string }{
		{"c", "stopped containers", fmt.Sprintf("%d · %s", c.containers, humanBytes(uint64(max(c.containersSize, 0))))},
		{"i", "dangling images", fmt.Sprintf("%d · ~%s", c.dangling, humanBytes(uint64(max(c.danglingSize, 0))))},
		{"I", "all unused images", fmt.Sprintf("%d · %s", c.unused, humanBytes(uint64(max(c.unusedSize, 0))))},
		{"n", "unused networks", fmt.Sprintf("%d %s", c.networks, dimStyle.Render(strings.Join(c.networkNames, ", ")))},
		{"v", "unused anonymous volumes", fmt.Sprintf("%d · %s %s", c.volumes, humanBytes(uint64(max(c.volumesSize, 0))), dimStyle.Render("(named volumes are never pruned here)"))},
		{"b", "build cache", humanBytes(uint64(max(c.buildCache, 0)))},
	} {
		b.WriteString("  " + boldStyle.Render(p.key) + "  " + fmt.Sprintf("%-26s", p.what) + p.detail + "\n")
	}
	return b.String()
}
