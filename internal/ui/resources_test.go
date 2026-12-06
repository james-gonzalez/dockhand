package ui

import (
	"net/netip"
	"strings"
	"testing"

	"charm.land/bubbles/v2/table"
	"github.com/charmbracelet/x/ansi"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	imagetypes "github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
)

var users = []container.Summary{
	{ID: "c1", Names: []string{"/web"}, ImageID: "sha256:aaa",
		NetworkSettings: &container.NetworkSettingsSummary{Networks: map[string]*network.EndpointSettings{"front": {}}},
		Mounts:          []container.MountPoint{{Type: "volume", Name: "data"}}},
	{ID: "c2", Names: []string{"/db"}, ImageID: "sha256:aaa",
		NetworkSettings: &container.NetworkSettingsSummary{Networks: map[string]*network.EndpointSettings{"front": {}, "back": {}}}},
}

func TestImageRows(t *testing.T) {
	rows := imageRows([]imagetypes.Summary{
		{ID: "sha256:aaa", RepoTags: []string{"app:1", "app:latest"}},
		{ID: "sha256:bbb", RepoDigests: []string{"ghcr.io/x/app@sha256:123"}},
		{ID: "sha256:ccc"},
	}, users)
	want := map[string]string{"app:1 (+1)": "web, db", "ghcr.io/x/app (untagged)": "—", "<none>": "—"}
	for _, r := range rows {
		if used, ok := want[r[0]]; !ok || used != r[4] {
			t.Errorf("row %q used by %q", r[0], r[4])
		}
	}
}

func TestNetworkRows(t *testing.T) {
	front := network.Summary{}
	front.Name, front.Driver = "front", "bridge"
	front.IPAM.Config = []network.IPAMConfig{{Subnet: netip.MustParsePrefix("172.20.0.0/16")}}
	back := network.Summary{}
	back.Name, back.Driver, back.Internal = "back", "bridge", true

	rows := networkRows([]network.Summary{front, back}, users)
	if rows[0][0] != "back" || rows[0][1] != "bridge (internal)" || rows[0][4] != "db" {
		t.Errorf("back = %q", rows[0])
	}
	if rows[1][3] != "172.20.0.0/16" || rows[1][4] != "web, db" {
		t.Errorf("front = %q", rows[1])
	}
}

func TestVolumeRows(t *testing.T) {
	anon := strings.Repeat("ab", 32)
	rows := volumeRows([]volume.Volume{{Name: "data"}, {Name: anon}, {Name: "a_long_named_volume_kept_whole"}}, users)
	got := map[string]string{}
	for _, r := range rows {
		got[r[0]] = r[3]
	}
	if got["data"] != "web" || got[anon[:12]] != "—" || got["a_long_named_volume_kept_whole"] != "—" {
		t.Errorf("rows = %v", got)
	}
}

func TestFitColumnsTruncatesFlex(t *testing.T) {
	cols := fitColumns([]string{"A", "LIST"}, []table.Row{{"xxxx", strings.Repeat("n", 100)}}, 50, 1)
	if cols[0].Width != 4 || cols[1].Width+cols[0].Width+4 > 50 {
		t.Errorf("widths = %d, %d", cols[0].Width, cols[1].Width)
	}
}

func ev(nano int64, action string, attrs map[string]string) events.Message {
	return events.Message{Type: events.ContainerEventType, Action: events.Action(action), TimeNano: nano,
		Actor: events.Actor{ID: "c1", Attributes: attrs}}
}

func TestEventBuffers(t *testing.T) {
	a := []events.Message{ev(1, "start", nil), ev(4, "die", nil)}
	b := []events.Message{ev(2, "exec_create", nil), ev(3, "exec_die", nil)}
	m := merge(a, b)
	for i, want := range []int64{1, 2, 3, 4} {
		if m[i].TimeNano != want {
			t.Fatalf("merge order = %v", m)
		}
	}

	var buf []events.Message
	for i := range maxEvents + 5 {
		buf = appendCapped(buf, ev(int64(i), "start", nil))
	}
	if len(buf) != maxEvents || buf[0].TimeNano != 5 {
		t.Errorf("cap kept %d, oldest %d", len(buf), buf[0].TimeNano)
	}
}

func TestEventRows(t *testing.T) {
	rows := eventRows([]events.Message{
		ev(1, "exec_create: /bin/sh -c pgrep app", map[string]string{"name": "web"}),
		ev(2, "health_status: unhealthy", map[string]string{"name": "web"}),
		ev(3, "die", map[string]string{"name": "web", "image": "app:1@sha256:x", "exitCode": "3"}),
	}, func(id string) string { return id })

	// Newest first; exec command moved to details; health status kept whole.
	want := [][2]string{{"die", "image=app:1 exitCode=3"}, {"health_status: unhealthy", ""}, {"exec_create", "cmd=/bin/sh -c pgrep app"}}
	for i, w := range want {
		if a := ansi.Strip(rows[i][2]); a != w[0] || rows[i][4] != w[1] {
			t.Errorf("row %d = %q / %q, want %q / %q", i, a, rows[i][4], w[0], w[1])
		}
	}
	if !refreshesContainers(ev(0, "health_status: healthy", nil)) || refreshesContainers(ev(0, "exec_die", nil)) {
		t.Error("refreshesContainers misclassifies health/exec events")
	}
}
