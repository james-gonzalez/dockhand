// Package dockerx connects to a Docker daemon, locally or over SSH.
package dockerx

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/moby/moby/client"
)

// ResolveHost picks the daemon address, in order of precedence:
// explicit host, named docker context, DOCKER_HOST, the CLI's current context.
// An empty result means "let the SDK use its default socket".
func ResolveHost(host, dockerContext string) (string, error) {
	if host != "" {
		return host, nil
	}
	if dockerContext != "" {
		return contextHost(dockerContext)
	}
	if h := os.Getenv("DOCKER_HOST"); h != "" {
		return h, nil
	}
	h, _ := contextHost("") // no docker CLI or no context: fall back to the default socket
	return h, nil
}

func contextHost(name string) (string, error) {
	args := []string{"context", "inspect", "--format", "{{.Endpoints.docker.Host}}"}
	if name != "" {
		args = append(args, name)
	}
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		return "", fmt.Errorf("resolving docker context %q: %w", name, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Connect builds a client for host and pings the daemon so connection
// problems surface before the TUI starts.
func Connect(host string) (*client.Client, error) {
	opts := []client.Opt{client.FromEnv}
	var ssh *sshDialer
	switch {
	case strings.HasPrefix(host, "ssh://"):
		ssh = &sshDialer{target: host}
		// The SDK needs an http URL; the dialer ignores it and tunnels over ssh.
		opts = append(opts, client.WithHost("http://docker"), client.WithDialContext(ssh.DialContext))
	case host != "":
		opts = append(opts, client.WithHost(host))
	}

	cli, err := client.New(opts...)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := cli.Ping(ctx, client.PingOptions{}); err != nil {
		_ = cli.Close()
		if ssh != nil {
			if s := strings.TrimSpace(ssh.Stderr()); s != "" {
				err = fmt.Errorf("%w\nssh stderr:\n%s", err, s)
			}
		}
		return nil, fmt.Errorf("connecting to %s: %w", displayHost(host), err)
	}
	return cli, nil
}

func displayHost(host string) string {
	if host == "" {
		return "default docker socket"
	}
	return host
}
