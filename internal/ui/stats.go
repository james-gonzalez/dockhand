package ui

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// sample is one stats reading. Network and disk figures are cumulative
// counters; rates come from the difference between consecutive samples.
type sample struct {
	at       time.Time
	cpuPct   float64 // 100% = one full CPU, as `docker stats` reports it
	hasCPU   bool    // false for the first streamed sample (no previous reading)
	cpus     uint32
	mem      uint64 // excludes reclaimable page cache, as `docker stats` does
	memLimit uint64
	rx, tx   uint64
	rd, wr   uint64
	pids     uint64
}

type (
	statsMsg struct {
		gen int
		s   sample
	}
	statsEndMsg struct{ gen int }
)

func parseSample(s container.StatsResponse) sample {
	out := sample{
		at:       s.Read,
		cpus:     s.CPUStats.OnlineCPUs,
		memLimit: s.MemoryStats.Limit,
		pids:     s.PidsStats.Current,
	}
	if out.cpus == 0 {
		out.cpus = uint32(len(s.CPUStats.CPUUsage.PercpuUsage)) // cgroup v1 fallback
	}

	cpuDelta := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(s.CPUStats.SystemUsage) - float64(s.PreCPUStats.SystemUsage)
	if s.PreCPUStats.SystemUsage > 0 && sysDelta > 0 && cpuDelta >= 0 {
		out.cpuPct = cpuDelta / sysDelta * float64(out.cpus) * 100
		out.hasCPU = true
	}

	out.mem = s.MemoryStats.Usage
	cache, ok := s.MemoryStats.Stats["total_inactive_file"] // cgroup v1
	if !ok {
		cache = s.MemoryStats.Stats["inactive_file"] // cgroup v2
	}
	if cache < out.mem {
		out.mem -= cache
	}

	for _, n := range s.Networks {
		out.rx += n.RxBytes
		out.tx += n.TxBytes
	}
	for _, e := range s.BlkioStats.IoServiceBytesRecursive {
		switch strings.ToLower(e.Op) {
		case "read":
			out.rd += e.Value
		case "write":
			out.wr += e.Value
		}
	}
	return out
}

// streamStats decodes the daemon's stats stream (about one sample per second)
// until ctx is cancelled or the container stops.
func streamStats(ctx context.Context, cli *client.Client, id string) <-chan sample {
	ch := make(chan sample, 1)
	go func() {
		defer close(ch)
		res, err := cli.ContainerStats(ctx, id, client.ContainerStatsOptions{Stream: true})
		if err != nil {
			return
		}
		defer func() { _ = res.Body.Close() }()
		dec := json.NewDecoder(res.Body)
		for {
			var s container.StatsResponse
			if err := dec.Decode(&s); err != nil {
				return
			}
			select {
			case ch <- parseSample(s):
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch
}

func waitStats(gen int, ch <-chan sample) tea.Cmd {
	return func() tea.Msg {
		s, ok := <-ch
		if !ok {
			return statsEndMsg{gen}
		}
		return statsMsg{gen, s}
	}
}
