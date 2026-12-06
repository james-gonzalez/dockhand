# dockhand

A terminal UI for browsing and managing a Docker daemon — local or remote over SSH.

- **Containers** with colour-coded state; open one for a live **overview** (CPU, memory,
  network, disk, PIDs with sparklines, health, ports, mounts), followed **logs**, and **inspect**
- **Shell** into a container as its own user or as root
- **Stop / start / restart / pause / remove**, with confirmation for anything disruptive
- **Images, networks, volumes** with which containers use each (unused ones show `—`)
- **Live events**, with healthcheck noise hidden by default

## Install

```sh
go install github.com/james-gonzalez/dockhand@latest
```

or `make build` for `./bin/dockhand`. Exec needs the `docker` CLI on your `PATH`.

## Usage

```sh
dockhand                              # current docker context / DOCKER_HOST / default socket
dockhand --host ssh://james@nas.lan   # remote daemon over SSH
dockhand --context nas                # named docker context
```

## Keys

Press `?` in the app for this list.

| Key | Action |
|---|---|
| `tab` / `shift+tab`, `1`–`5` | switch page (Containers, Images, Networks, Volumes, Events) |
| `/` | filter the current list or log (`enter` keeps it, `esc` clears) |
| `enter` | open a container: Overview, Logs, Inspect (`tab` cycles, `esc` goes back) |
| `e` / `r` | shell as the container's user / as root |
| `s` | stop (asks) / start |
| `R` | restart (asks) |
| `p` | pause (asks) / unpause |
| `D` | remove (asks; kills it first if running; volumes are kept) |
| `x` | Events: show / hide healthcheck `exec_*` events |
| `q` | quit |

## SSH hosts

dockhand runs `ssh <host> docker system dial-stdio`, like the docker CLI. Requirements:

- key-based auth (dockhand uses `BatchMode=yes`, so it never prompts for a password)
- `docker` on the remote user's non-interactive `PATH`, and the user in the `docker` group

Each API connection spawns an `ssh` process (an open container uses about three), so enable
multiplexing in `~/.ssh/config`:

```
Host nas.lan
  ControlMaster auto
  ControlPath ~/.ssh/cm-%C
  ControlPersist 10m
```

## Notes

- The daemon keeps only its last 256 events, so the Events page shows history from shortly
  before dockhand started; everything after that is captured live.
- `restarts` in the overview counts restart-policy restarts, not manual ones (Docker's definition).

## Releasing

Push a `v*` tag; the Release workflow runs GoReleaser to publish binaries for
Linux and macOS (amd64, arm64).
