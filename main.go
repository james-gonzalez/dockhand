package main

import (
	"flag"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/james-gonzalez/dockhand/internal/dockerx"
	"github.com/james-gonzalez/dockhand/internal/ui"
)

func main() {
	host := flag.String("host", "", "daemon address, e.g. ssh://james@nas.lan or unix:///var/run/docker.sock")
	dockerContext := flag.String("context", "", "docker context name (see `docker context ls`)")
	flag.Parse()

	if err := run(*host, *dockerContext); err != nil {
		fmt.Fprintln(os.Stderr, "dockhand:", err)
		os.Exit(1)
	}
}

func run(host, dockerContext string) error {
	h, err := dockerx.ResolveHost(host, dockerContext)
	if err != nil {
		return err
	}
	cli, err := dockerx.Connect(h)
	if err != nil {
		return err
	}
	defer cli.Close()

	_, err = tea.NewProgram(ui.New(cli, h)).Run()
	return err
}
