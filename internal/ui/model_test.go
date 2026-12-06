package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/moby/moby/api/types/container"
)

var fixtures = []container.Summary{
	{ID: "aaaaaaaaaaaaaaaaaaaa", Names: []string{"/db"}, State: "exited", Image: "postgres", Status: "Exited (0)"},
	{ID: "bbbbbbbbbbbbbbbbbbbb", Names: []string{"/web"}, State: "running", Image: "nginx:1.27@sha256:abc", Status: "Up 2 hours",
		Health: &container.HealthSummary{Status: container.Unhealthy}},
	{ID: "cccccccccccccccccccc", State: "created", Image: "alpine"},
}

func TestRowsFormatted(t *testing.T) {
	got := rows(fixtures, -1)
	want := [][]string{
		{"db", "exited", "postgres", "Exited (0)", "aaaaaaaaaaaa"},
		{"web", "unhealthy", "nginx:1.27", "Up 2 hours", "bbbbbbbbbbbb"}, // digest stripped, health wins
		{"cccccccccccc", "created", "alpine", "", "cccccccccccc"},        // no name falls back to short ID
	}
	for i := range want {
		for j := range want[i] {
			if g := ansi.Strip(got[i][j]); g != want[i][j] {
				t.Errorf("row %d col %d = %q, want %q", i, j, g, want[i][j])
			}
		}
	}
}

func TestSelectedRowStateUncoloured(t *testing.T) {
	got := rows(fixtures, 1)
	if got[1][1] != "unhealthy" {
		t.Errorf("selected state = %q, want plain text", got[1][1])
	}
	if !strings.Contains(got[0][1], "\x1b[") {
		t.Errorf("unselected state %q has no colour", got[0][1])
	}
}

func TestColumnsFitContent(t *testing.T) {
	widths := func(width int) map[string]int {
		m := map[string]int{}
		for _, c := range columns(width, fixtures) {
			m[c.Title] = c.Width
		}
		return m
	}

	wide := widths(200)
	for title, w := range map[string]int{"NAME": 12, "STATE": 9, "IMAGE": 10, "STATUS": 10, "ID": 12} {
		if wide[title] != w {
			t.Errorf("wide %s = %d, want %d", title, wide[title], w)
		}
	}

	long := []container.Summary{{Names: []string{"/" + strings.Repeat("n", 60)}, Image: strings.Repeat("i", 80)}}
	narrow := columns(90, long)
	if narrow[0].Width != maxNameWidth {
		t.Errorf("NAME = %d, want capped at %d", narrow[0].Width, maxNameWidth)
	}
	total := 10 // cell padding
	for _, c := range narrow {
		total += c.Width
	}
	if total > 90 {
		t.Errorf("columns need %d cells, terminal has 90", total)
	}
}
