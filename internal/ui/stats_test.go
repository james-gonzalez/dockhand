package ui

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/moby/moby/api/types/container"
)

func statsFixture(cpuTotal, preCPU, sys, preSys uint64) container.StatsResponse {
	var s container.StatsResponse
	s.CPUStats.CPUUsage.TotalUsage = cpuTotal
	s.CPUStats.SystemUsage = sys
	s.CPUStats.OnlineCPUs = 4
	s.PreCPUStats.CPUUsage.TotalUsage = preCPU
	s.PreCPUStats.SystemUsage = preSys
	s.MemoryStats = container.MemoryStats{Usage: 500 << 20, Limit: 2 << 30, Stats: map[string]uint64{"inactive_file": 100 << 20}}
	s.Networks = map[string]container.NetworkStats{"eth0": {RxBytes: 1000, TxBytes: 10}, "eth1": {RxBytes: 24, TxBytes: 5}}
	s.BlkioStats.IoServiceBytesRecursive = []container.BlkioStatEntry{{Op: "read", Value: 7}, {Op: "Write", Value: 3}, {Op: "read", Value: 1}}
	return s
}

func TestParseSample(t *testing.T) {
	// Container used 2e8 of 1e9 system ns across 4 CPUs → 20% × 4 = 80% (docker stats convention).
	s := parseSample(statsFixture(3e8, 1e8, 2e9, 1e9))
	if !s.hasCPU || math.Abs(s.cpuPct-80) > 1e-9 {
		t.Errorf("cpu = %v (has=%v), want 80", s.cpuPct, s.hasCPU)
	}
	if s.mem != 400<<20 {
		t.Errorf("mem = %d, want usage minus inactive_file (400 MiB)", s.mem)
	}
	if s.rx != 1024 || s.tx != 15 {
		t.Errorf("rx/tx = %d/%d, want summed across interfaces 1024/15", s.rx, s.tx)
	}
	if s.rd != 8 || s.wr != 3 {
		t.Errorf("rd/wr = %d/%d, want 8/3 (case-insensitive op)", s.rd, s.wr)
	}
}

func TestParseSampleFirstStreamRecordHasNoCPU(t *testing.T) {
	if s := parseSample(statsFixture(3e8, 0, 2e9, 0)); s.hasCPU {
		t.Errorf("first record (no precpu) produced cpu %v", s.cpuPct)
	}
}

func TestOverviewRates(t *testing.T) {
	var o overview
	t0 := time.Now()
	o.add(sample{at: t0, rx: 1000, tx: 0, rd: 0, wr: 0})
	o.add(sample{at: t0.Add(2 * time.Second), rx: 5000, tx: 200, rd: 4096, wr: 0, hasCPU: true, cpuPct: 12})
	if got := o.rxRate[len(o.rxRate)-1]; got != 2000 {
		t.Errorf("rx rate = %v, want 2000 B/s", got)
	}
	if o.rdRate != 2048 {
		t.Errorf("read rate = %v, want 2048 B/s", o.rdRate)
	}
	// Counters reset on container restart: must not produce a bogus spike.
	o.add(sample{at: t0.Add(3 * time.Second), rx: 10})
	if got := o.rxRate[len(o.rxRate)-1]; got != 0 {
		t.Errorf("rx rate after counter reset = %v, want 0", got)
	}
	if len(o.cpu) != 1 {
		t.Errorf("cpu history has %d points, want only samples with CPU data", len(o.cpu))
	}
}

func TestHistoryCapped(t *testing.T) {
	var h []float64
	for i := range historyLen + 5 {
		h = push(h, float64(i))
	}
	if len(h) != historyLen || h[len(h)-1] != historyLen+4 {
		t.Errorf("len=%d last=%v", len(h), h[len(h)-1])
	}
}

func TestSparkline(t *testing.T) {
	got := ansi.Strip(sparkline([]float64{0, 50, 100}, 10, 1))
	if got != "▁▄█" {
		t.Errorf("sparkline = %q", got)
	}
	// Values below the floor stay low instead of being stretched to full height.
	if got := ansi.Strip(sparkline([]float64{0.1, 0.2}, 10, 100)); strings.ContainsAny(got, "▄▅▆▇█") {
		t.Errorf("idle sparkline = %q, want flat", got)
	}
	if got := ansi.Strip(sparkline([]float64{1, 2, 3, 4}, 2, 1)); len([]rune(got)) != 2 {
		t.Errorf("sparkline not clipped to width: %q", got)
	}
}

func TestHumanBytes(t *testing.T) {
	for in, want := range map[uint64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536 << 20: "1.5 GiB"} {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", in, got, want)
		}
	}
}
