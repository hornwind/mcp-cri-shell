# mcp-cri-shell

A standalone Go MCP server for running commands on the host or in a managed, persistent CRI container. Built with the [official Go SDK](https://github.com/modelcontextprotocol/go-sdk). The shell runtime and configuration are adapted from [tg-harness](https://github.com/hornwind/tg-harness) under the [MIT license](LICENSE).

## Quick start

Build on Linux with Go 1.27.1 or later. Bash must be available on PATH for the default configuration.

```sh
go build -o mcp-cri-shell .
./mcp-cri-shell
```

With no arguments the server waits for MCP messages on stdin. **Commands run with your host account's permissions.** Only connect trusted clients. The working directory and environment settings do not sandbox a command.

### Host shell

Use this entry only for an agent you trust with your host account. Replace the absolute path with the installed binary.

```json
{
  "mcpServers": {
    "local-shell": {
      "command": "/opt/mcp-cri-shell"
    }
  }
}
```

### Container shell

For a container-only agent, register just this server and disable other tools that grant host access. Keep the executable and configuration outside writable mounts. `--require-cri` rejects missing or host configurations before the server starts.

```json
{
  "mcpServers": {
    "container-shell": {
      "command": "/opt/mcp-cri-shell",
      "args": ["--require-cri", "-config", "/opt/examples/cri.yaml"]
    }
  }
}
```

Each process has one runtime. The caller cannot switch it. A CRI error never runs the command on the host.

## Streamable HTTP

Set a random secret and configure your client with the same value in the `Authorization: Bearer <token>` header. The endpoint is `http://127.0.0.1:8080/mcp`.

```sh
export MCP_CRI_SHELL_TOKEN="$(openssl rand -hex 32)"
./mcp-cri-shell -listen 127.0.0.1:8080 --require-cri -config examples/cri.yaml
```

For trusted host execution omit both `--require-cri` and `-config`. HTTP accepts only loopback IP addresses and requires a token on every request. Anyone with the token and access to the listener can execute arbitrary commands. Sessions share the same runtime, files and processes. Use separate servers for separate trust boundaries.

## Tools

- `shell_info` takes `{}` and reports the runtime, shell, working directory, timeout and output limit. In CRI mode it also reports the image, status, lifetime, recreation flag and mounts, including host paths.
- `execute_command` accepts a required `command` and optional `directory`, `timeout` and `background`. Each call starts a new shell. Relative directories resolve from the configured working directory. Changes to shell variables and `cd` do not persist.

```json
{"command":"pwd && ls -a","directory":".","timeout":"10s"}
```

Results are JSON text. A completed command returns `exit_code`, `stdout`, `stderr`, `duration_ms` and `truncated`. A nonzero exit code is a command result. Invalid arguments and execution failures are MCP tool errors. On timeout, host mode attempts to kill the process group. **A CRI command can keep running after a timeout or disconnect.** Check its effects before retrying.

Use `background: true` instead of a trailing `&`. Omit `timeout` for background commands. The result contains a runtime-local `pid` and combined `log_file`. Manage the process and its log in that runtime. Background logs need writable temporary storage and have no output cap.

## Configuration

Pass a flat YAML file with `-config`. See [host.yaml](examples/host.yaml) and [cri.yaml](examples/cri.yaml). The defaults are `runtime: host`, `shell: bash`, `timeout: 60s` and `max_output_bytes: 32768` shared by stdout and stderr. Per-call timeouts can only shorten the configured duration. Supported shells are `sh`, `bash` and `zsh` (experimental syntax parsing).

Host commands start in the server's working directory unless `host.workingDir` overrides it. Set `host.inheritEnv: []` to inherit no variables. Static `host.env` entries override inherited values.

Use plain YAML mappings without aliases or merge keys. Write IDs and byte limits as integers, flags as `true` or `false`, and quote strings that look like numbers or booleans. Field names and types are checked in both runtime blocks. Runtime-specific values are validated for the selected runtime.

### CRI

Using Docker Engine on Linux? Follow the [cri-dockerd setup guide](docs/cri-dockerd.md) to install the [systemd unit](docs/cri-dockerd.service) and verify access from MCP.

Set `runtime: cri` explicitly when you add a `cri` block. An omitted runtime with CRI settings is rejected to avoid accidental host execution.

Use a CRI v1 Unix socket with a reachable loopback exec streaming endpoint. For cri-dockerd, configure `--streaming-bind-addr=127.0.0.1`. The server needs access to the runtime socket. Keep that socket out of container mounts. The image must contain the selected shell and a process that stays alive. The example uses Debian with `sleep infinity`.

- Set a distinct `cri.instanceName` per installation (default `default`). Use one server process per instance. Startup attempts recovery while MCP connects. A failed startup leaves the tools available for diagnosis and another attempt on the next command.
- The server leaves the workload running on shutdown. It discovers its own resources by ownership labels and may recreate the workload after configuration changes or lifetime expiry. Lifetime `"0"` disables expiry. Store durable data on mounted volumes.
- Keep `conflictPolicy: Error` unless you intend to delete conflicting owned sandboxes and all containers in them. `Recreate` authorizes that removal.
- Image pull policies are `IfNotPresent`, `Always` and `Never`. Use `Never` for local images only. Set `cri.env` as a list of name/value entries. CPU and memory default to `1000m` and `1Gi`. Explicit `"0"` removes the corresponding limit.
- The default security context drops all capabilities and disables privilege escalation. The image's user can still be root. Set `runAsUser` and optionally `runAsGroup` under `cri.securityContext` to override it. With a read-only root, provide writable `/tmp` for background logs.
- Host volumes use `Directory` or `DirectoryOrCreate`. Mount only the paths you intend to expose. A writable mount lets commands modify host files.

### Hardening a container

The [hardened example](examples/cri-hardened.yaml) runs as UID/GID 65532 with a read-only root and writable `emptyDir` volumes for `/tmp` and `/workspace`. [Provision the required private host directory](docs/emptydir.md) before starting it. The operator chooses the disk and permissions. Temporary data survives MCP restarts and resets with container replacement.

`cri.securityContext.seccompProfile.type` defaults to `RuntimeDefault`. The sandbox always requests `RuntimeDefault`. For a custom workload profile, use `type: Localhost` with `localhostProfile: /etc/seccomp/agent.json` on the runtime host. Use a new path when changing the file so the configuration change triggers replacement. Explicit `Unconfined` disables the workload filter and logs a warning. MCP trusts the runtime to enforce the requested profile. CRI errors block command execution without retrying under a weaker policy.

**Upgrade note:** Existing managed sandboxes without the seccomp policy annotation are replaced on recovery. Back up any data you need from the container layer first.

Network policy belongs to the deployment. Loopback streaming limits access to the adapter's exec endpoint. It does not restrict outbound traffic from commands. Use firewall or network isolation outside MCP to limit access to the internet, private services and cloud metadata as appropriate. Use separate instances and storage for different trust boundaries.
