package ui

import (
	"testing"

	"github.com/moby/moby/api/types/container"
)

func TestRowsSortedAndFormatted(t *testing.T) {
	got := rows([]container.Summary{
		{ID: "bbbbbbbbbbbbbbbbbbbb", Names: []string{"/web"}, State: "running", Image: "nginx:1.27@sha256:abc", Status: "Up 2 hours"},
		{ID: "aaaaaaaaaaaaaaaaaaaa", Names: []string{"/db"}, State: "exited", Image: "postgres", Status: "Exited (0)"},
		{ID: "cccccccccccccccccccc", State: "created", Image: "alpine"},
	})
	want := [][]string{
		{"cccccccccccc", "created", "alpine", "", "cccccccccccc"}, // no name falls back to short ID
		{"db", "exited", "postgres", "Exited (0)", "aaaaaaaaaaaa"},
		{"web", "running", "nginx:1.27", "Up 2 hours", "bbbbbbbbbbbb"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d rows, want %d", len(got), len(want))
	}
	for i := range want {
		for j := range want[i] {
			if got[i][j] != want[i][j] {
				t.Errorf("row %d col %d = %q, want %q", i, j, got[i][j], want[i][j])
			}
		}
	}
}
