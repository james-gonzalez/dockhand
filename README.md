# dockhand

A terminal UI for browsing a Docker daemon — local or remote over SSH.

## Usage

```sh
make build
./bin/dockhand                              # current docker context / DOCKER_HOST / default socket
./bin/dockhand --host ssh://james@nas.lan   # remote daemon over SSH
./bin/dockhand --context nas                # named docker context
```

### SSH hosts

dockhand runs `ssh <host> docker system dial-stdio`, like the docker CLI. Requirements:

- key-based auth (dockhand uses `BatchMode=yes`, so it never prompts for a password)
- `docker` on the remote user's non-interactive `PATH`, and the user in the `docker` group

Each API connection spawns an `ssh` process, so enable multiplexing in `~/.ssh/config`:

```
Host nas.lan
  ControlMaster auto
  ControlPath ~/.ssh/cm-%C
  ControlPersist 10m
```
