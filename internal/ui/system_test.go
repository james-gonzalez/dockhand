package ui

import (
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	imagetypes "github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
)

func TestPruneCandidates(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	hash2 := strings.Repeat("cd", 32)
	var s systemMsg
	s.df.Containers.Items = []container.Summary{
		{State: container.StateRunning, SizeRw: 100},
		{State: container.StateExited, SizeRw: 10},
		{State: container.StateCreated, SizeRw: 5},
		{State: container.StatePaused, SizeRw: 1}, // paused isn't stopped
	}
	s.df.Images.Items = []imagetypes.Summary{
		{RepoTags: []string{"app:1"}, Containers: 1, Size: 1000},
		{RepoTags: []string{"app:0"}, Containers: 0, Size: 500, SharedSize: 200},
		{Containers: 0, Size: 300},
	}
	s.df.Images.Reclaimable = 750
	s.df.Volumes.Items = []volume.Volume{
		{Name: hash, Labels: map[string]string{"com.docker.volume.anonymous": ""}, UsageData: &volume.UsageData{RefCount: 0, Size: 64}},
		{Name: hash2, UsageData: &volume.UsageData{RefCount: 0, Size: 1}},           // anonymous by name only (e.g. kiri)
		{Name: "pgdata", UsageData: &volume.UsageData{RefCount: 0, Size: 9999}},     // named: never a candidate
		{Name: strings.Repeat("ef", 32), UsageData: &volume.UsageData{RefCount: 1}}, // in use
	}
	for _, n := range []string{"bridge", "host", "none", "used", "idle"} {
		var ns network.Summary
		ns.Name = n
		s.networks = append(s.networks, ns)
	}
	cs := []container.Summary{
		{Names: []string{"/a"}, NetworkSettings: &container.NetworkSettingsSummary{Networks: map[string]*network.EndpointSettings{"used": {}}}},
		{Names: []string{"/b"}}, // no network settings: must not panic
	}

	c := pruneCandidates(s, cs)
	if c.containers != 2 || c.containersSize != 15 {
		t.Errorf("containers = %d (%d B), want 2 (15 B)", c.containers, c.containersSize)
	}
	if c.dangling != 1 || c.danglingSize != 300 {
		t.Errorf("dangling = %d (%d B), want 1 (300 B)", c.dangling, c.danglingSize)
	}
	if c.unused != 2 || c.unusedSize != 750 {
		t.Errorf("unused = %d (%d B), want 2 with the daemon's reclaimable 750 B", c.unused, c.unusedSize)
	}
	if c.networks != 1 || c.networkNames[0] != "idle" {
		t.Errorf("networks = %v, want only idle (predefined and used excluded)", c.networkNames)
	}
	if c.volumes != 2 || c.volumesSize != 65 {
		t.Errorf("volumes = %d (%d B), want 2 anonymous (65 B), named excluded", c.volumes, c.volumesSize)
	}
}

func TestPruneFor(t *testing.T) {
	c := candidates{dangling: 3, danglingSize: 2 << 20, networks: 1, networkNames: []string{"idle"}}
	act, n, ok := pruneFor("i", c)
	if !ok || n != 3 || !strings.Contains(act.confirm, "3 dangling images (~2.0 MiB)") {
		t.Errorf("i = %q (%d)", act.confirm, n)
	}
	if act, _, _ := pruneFor("n", c); !strings.Contains(act.confirm, "(idle)") {
		t.Errorf("n should name the networks: %q", act.confirm)
	}
	if act, _, _ := pruneFor("v", c); !strings.Contains(act.confirm, "data is lost") {
		t.Errorf("v should warn about data: %q", act.confirm)
	}
	if _, n, _ := pruneFor("b", c); n != 0 {
		t.Error("no build cache should mean nothing to prune")
	}
	if _, _, ok := pruneFor("z", c); ok {
		t.Error("z is not a prune key")
	}
}

func TestAPIAtLeast(t *testing.T) {
	for v, want := range map[string]bool{"1.41": false, "1.42": true, "1.47": true, "1.9": false, "2.0": true, "": false} {
		if got := apiAtLeast(v, 42); got != want {
			t.Errorf("apiAtLeast(%q) = %v", v, got)
		}
	}
}

