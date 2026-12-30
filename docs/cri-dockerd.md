# Run mcp-cri-shell with Docker Engine

This setup uses Linux, systemd and rootful Docker Engine on the same host as MCP. The [standalone unit](cri-dockerd.service) was tested with cri-dockerd 0.4.11. It opens its own socket, binds command streaming to loopback and uses Docker networking without CNI.

## 1. Check Docker and install cri-dockerd

Start with [Docker Engine](https://docs.docker.com/engine/install/) installed. Check for an existing adapter before installing another one.

```sh
sudo systemctl enable --now docker.service
systemctl list-unit-files 'cri-docker*'
```

If a packaged `cri-docker.socket` or service already owns `/run/cri-dockerd.sock`, keep one owner. Check its streaming address and socket permissions before using it. Avoid changing an adapter shared with Kubernetes.

For a fresh install, download the Linux archive for your CPU from [Mirantis releases](https://github.com/Mirantis/cri-dockerd/releases), verify the published checksum and extract it. From the directory containing the extracted binary, run

```sh
sudo install -m 0755 ./cri-dockerd /usr/local/bin/cri-dockerd
/usr/local/bin/cri-dockerd --version
```

## 2. Install the service

Run these commands from the repository root on a fresh installation. The unit orders startup after Docker, so enable Docker separately as shown above.

```sh
systemd-analyze verify ./docs/cri-dockerd.service
sudo install -m 0644 ./docs/cri-dockerd.service /etc/systemd/system/cri-dockerd.service
sudo systemctl daemon-reload
sudo systemctl enable --now cri-dockerd.service
systemctl is-active cri-dockerd.service
stat -c '%U:%G %a %n' /run/cri-dockerd.sock
```

Expect `active` and `root:docker 770`. The unit sets `Group=docker` and `UMask=0007` so the socket is created with group access on each start.

## 3. Check access as the MCP user

Run `id -nG` and `test -w /run/cri-dockerd.sock && echo writable` as the account that launches MCP. If it needs access, **only grant it to a trusted account**. [Docker group membership grants root-level privileges](https://docs.docker.com/engine/install/linux-postinstall/).

For the current login account, run `sudo usermod -aG docker "$USER"` if needed. Log out and back in, then restart your MCP client from the new session. Keep the socket private and outside container mounts.

## 4. Verify through MCP

Install the server using the [quick start](../README.md#quick-start). Follow the [container shell example](../README.md#container-shell) and use absolute paths for both the executable and the configuration. The [example](../examples/cri.yaml) pulls Debian if missing. To use a local image, set `environments.development.cri.image` to its exact tag and `environments.development.cri.imagePullPolicy` to `Never`. We tested `astral/uv:python3.13-trixie` with Bash and `sleep 600`. Use a unique `cri.instanceName` for each installation.

Call `execute_command` with `{"command":"pwd && cat /etc/os-release"}`, then call `shell_info` with `{"environment":"development"}`. Expect `runtime` to be `cri`, `container_status` to be `running` and `image` to match your configuration. The workload stays up when MCP exits.

If startup fails, check `sudo journalctl -u cri-dockerd.service -n 50 --no-pager`. For permission errors, check the groups and sandbox restrictions of the actual MCP process. If discovery works but commands fail to stream, check `--streaming-bind-addr=127.0.0.1` and ensure MCP can reach the adapter's loopback interface.
