package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/moby/moby/api/types/container"
	imagetypes "github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"
)

type page int

const (
	pageContainers page = iota
	pageImages
	pageNetworks
	pageVolumes
	pageEvents
	pageSystem
	numPages
)

var pageNames = [numPages]string{"Containers", "Images", "Networks", "Volumes", "Events", "System"}

type (
	imagesMsg   []imagetypes.Summary
	networksMsg []network.Summary
	volumesMsg  []volume.Volume
)

// fetchPage lists the resources shown on p. Containers have their own
// polling loop and events are streamed, so those return nil.
func fetchPage(cli *client.Client, p page) tea.Cmd {
	var fetch func(ctx context.Context) (tea.Msg, error)
	switch p {
	case pageImages:
		fetch = func(ctx context.Context) (tea.Msg, error) {
			res, err := cli.ImageList(ctx, client.ImageListOptions{})
			return imagesMsg(res.Items), err
		}
	case pageNetworks:
		fetch = func(ctx context.Context) (tea.Msg, error) {
			res, err := cli.NetworkList(ctx, client.NetworkListOptions{})
			return networksMsg(res.Items), err
		}
	case pageVolumes:
		fetch = func(ctx context.Context) (tea.Msg, error) {
			res, err := cli.VolumeList(ctx, client.VolumeListOptions{})
			return volumesMsg(res.Items), err
		}
	case pageSystem:
		return fetchSystem(cli)
	default:
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		msg, err := fetch(ctx)
		if err != nil {
			return errMsg{err}
		}
		return msg
	}
}

// usedBy joins the names of containers matching pred, or "—" if none
// (making unused resources easy to spot).
func usedBy(cs []container.Summary, pred func(container.Summary) bool) string {
	var names []string
	for _, c := range cs {
		if pred(c) {
			names = append(names, name(c))
		}
	}
	if len(names) == 0 {
		return "—"
	}
	return strings.Join(names, ", ")
}

func imageRows(imgs []imagetypes.Summary, cs []container.Summary) []table.Row {
	rows := make([]table.Row, 0, len(imgs))
	for _, img := range imgs {
		ref := "<none>"
		switch {
		case len(img.RepoTags) > 1:
			ref = fmt.Sprintf("%s (+%d)", img.RepoTags[0], len(img.RepoTags)-1)
		case len(img.RepoTags) == 1:
			ref = img.RepoTags[0]
		case len(img.RepoDigests) > 0: // untagged, e.g. superseded by a newer pull
			repo, _, _ := strings.Cut(img.RepoDigests[0], "@")
			ref = repo + " (untagged)"
		}
		rows = append(rows, table.Row{
			ref,
			shortID(strings.TrimPrefix(img.ID, "sha256:")),
			humanBytes(uint64(max(img.Size, 0))),
			human(time.Since(time.Unix(img.Created, 0))) + " ago",
			usedBy(cs, func(c container.Summary) bool { return c.ImageID == img.ID }),
		})
	}
	sortRows(rows)
	return rows
}

func networkRows(nets []network.Summary, cs []container.Summary) []table.Row {
	rows := make([]table.Row, 0, len(nets))
	for _, n := range nets {
		var subnets []string
		for _, c := range n.IPAM.Config {
			if c.Subnet.IsValid() {
				subnets = append(subnets, c.Subnet.String())
			}
		}
		driver := n.Driver
		if n.Internal {
			driver += " (internal)"
		}
		rows = append(rows, table.Row{
			n.Name, driver, n.Scope, strings.Join(subnets, ", "),
			usedBy(cs, func(c container.Summary) bool {
				if c.NetworkSettings == nil {
					return false
				}
				_, ok := c.NetworkSettings.Networks[n.Name]
				return ok
			}),
		})
	}
	sortRows(rows)
	return rows
}

func volumeRows(vols []volume.Volume, cs []container.Summary) []table.Row {
	rows := make([]table.Row, 0, len(vols))
	for _, v := range vols {
		created := ""
		if t, err := time.Parse(time.RFC3339, v.CreatedAt); err == nil {
			created = human(time.Since(t)) + " ago"
		}
		rows = append(rows, table.Row{
			volumeName(v.Name),
			v.Driver, created,
			usedBy(cs, func(c container.Summary) bool {
				for _, m := range c.Mounts {
					if m.Type == "volume" && m.Name == v.Name {
						return true
					}
				}
				return false
			}),
		})
	}
	sortRows(rows)
	return rows
}

// volumeName shortens anonymous volumes, which are named by a 64-char hex hash.
func volumeName(n string) string {
	if len(n) == 64 && strings.Trim(n, "0123456789abcdef") == "" {
		return shortID(n)
	}
	return n
}

func sortRows(rows []table.Row) {
	sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
}

// fitColumns sizes each column to its content. If the table is too wide for
// the terminal, the flex column (typically a list of names) is truncated.
func fitColumns(titles []string, rows []table.Row, width, flex int) []table.Column {
	cols := make([]table.Column, len(titles))
	total := 0
	for i, t := range titles {
		w := len(t)
		for _, r := range rows {
			w = max(w, lipgloss.Width(r[i]))
		}
		cols[i] = table.Column{Title: t, Width: w}
		total += w + 2 // cell padding
	}
	if over := total - width; over > 0 {
		cols[flex].Width = max(cols[flex].Width-over, 10)
	}
	return cols
}
