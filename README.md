# mcp-cri-shell

A standalone Go MCP server for running commands on the host or in named, persistent CRI containers. Built with the [official Go SDK](https://github.com/modelcontextprotocol/go-sdk). The shell runtime and configuration are adapted from [tg-harness](https://github.com/hornwind/tg-harness) under the [MIT license](LICENSE).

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

All clients can select any configured environment. The guard rejects even a non-default host entry under another name. A CRI error never runs the command on the host.

## Streamable HTTP

Set a random secret and configure your client with the same value in the `Authorization: Bearer <token>` header. The endpoint is `http://127.0.0.1:8080/mcp`.

```sh
export MCP_CRI_SHELL_TOKEN="$(openssl rand -hex 32)"
./mcp-cri-shell -listen 127.0.0.1:8080 --require-cri -config examples/cri.yaml
```

For trusted host execution omit both `--require-cri` and `-config`. HTTP accepts only loopback IP addresses and requires a token on every request. Anyone with the token and access to the listener can execute arbitrary commands. Sessions share the environments, files and processes. Use separate servers for separate trust boundaries.

## Tools

Call `shell_info` with `{}` or `{"environment":""}` to list environments, their descriptions, shells, working directories and images, and identify `default_environment`. This reads configuration only. Use `{"environment":"default"}` or a specific name to inspect limits and runtime details, including container status and mounts. Inspection never creates a workload.

`execute_command` accepts a required `command` and optional `environment`, `directory`, `timeout` and `background`. Omit the environment, pass an empty string or use `"default"` to select the configured default. Unknown names fail without executing anything. Each call starts a new shell. Relative directories resolve from the environment's working directory. Changes to shell variables and `cd` do not persist.

```json
{"environment":"development","command":"pwd && ls -a","directory":".","timeout":"10s"}
```

Results are JSON text with the resolved `environment` name. A completed command returns `exit_code`, `stdout`, `stderr`, `duration_ms` and `truncated`. A nonzero exit code is a command result. Invalid arguments and execution failures are MCP tool errors. On timeout, host mode attempts to kill the process group. **A CRI command can keep running after a timeout or disconnect.** Check its effects before retrying.

Use `background: true` instead of a trailing `&`. Background commands reject explicit `timeout` and have no foreground time limit. The launcher waits only for acknowledgement. Check progress in the same environment. The result contains a runtime-local `pid` and combined `log_file`. Manage the process and its log in that runtime. Background logs need writable temporary storage and have no output cap.

## Configuration

Pass a YAML file with `-config`. See [host](examples/host.yaml), [container](examples/cri.yaml) and [hardened container](examples/cri-hardened.yaml) examples. Without `environments` or `cri`, the server provides only the built-in `host`. An explicit `environments` mapping replaces the entire set. Empty and null mappings are invalid.

This mixed configuration defaults to a container. **Every client can still execute commands on the host** through `local`. Remove that entry to restrict execution to the container.

```yaml
defaultEnvironment: development
timeout: 60s
cri:
  instanceName: my-workspace
environments:
  local:
    runtime: host
    description: Host project directory
    host:
      workingDir: .
  development:
    runtime: cri
    description: Debian build shell
    timeout: 300s
    cri:
      image: docker.io/library/debian:bookworm-slim
      command: ["sleep"]
      args: ["infinity"]
      prewarm: true
      workingDir: /tmp
```

- A sole entry is the default. With multiple entries set `defaultEnvironment` to an exact name. Use 1–63 lowercase ASCII letters, digits or hyphens, beginning and ending with a letter or digit. Reserve `default` for tool calls and use `host` only for a host runtime.
- Each entry requires `runtime: host` or `runtime: cri` and may include a description. Only the matching settings block is allowed. All entries are checked before startup. Use plain YAML without aliases or merge keys. Quote numeric or boolean-looking strings, including names. Use integers for IDs and byte limits and booleans for flags.
- Set `shell` (default `bash`, also `sh` or experimental `zsh`), `timeout` (default `60s`) and `maxOutputBytes` (default `32768` shared by foreground stdout and stderr) globally or override any of them in an entry. Overrides may increase or decrease limits. A call may only shorten the effective timeout.
- Host commands start in the server's working directory unless the entry specifies `host.workingDir`. Set `host.inheritEnv: []` to inherit no variables. Static `host.env` entries override inherited values.

### CRI

Using Docker Engine on Linux? Follow the [cri-dockerd setup guide](docs/cri-dockerd.md) to install the [systemd unit](docs/cri-dockerd.service) and verify access from MCP.

Declare a global `cri` block for container environments. It requires an explicit `environments` mapping and a unique `cri.instanceName` per installation on the runtime. Run only one server per instance. Sharing an identity can cause one server to delete another's workloads. The default `cri.runtimeEndpoint` is `unix:///run/cri-dockerd.sock`. The two other global options are `emptyDirRoot` and `pruneUnconfiguredEnvironments`.

New CRI sandboxes use `<instanceName>-<environment>`, for example `myenv-python`. The instance name is lowercased and dots and underscores become hyphens. Both parts share a 63-character limit. Display names can coincide, so discovery uses the full instance and environment labels.

Use a CRI v1 Unix socket with a reachable loopback exec streaming endpoint. For cri-dockerd, configure `--streaming-bind-addr=127.0.0.1`. The server needs access to the runtime socket. Keep that socket out of container mounts. The image must contain the selected shell and a process that stays alive. The example uses Debian with `sleep infinity`.

The following settings belong under each `environments.<name>.cri` block.

- Each environment owns a separate sandbox, container and lifetime. The first command prepares the workload. Set `prewarm: true` to prepare it in the background at startup. A failed prewarm is logged and the next command retries preparation.
- The server leaves the workload running on shutdown. It discovers its own resources by ownership labels and may recreate the workload after configuration changes or lifetime expiry. Lifetime `"0"` disables expiry. Store durable data on mounted volumes.
- Keep `conflictPolicy: Error` unless you intend to delete conflicting owned sandboxes and all containers in them. `Recreate` authorizes that removal.
- Image pull policies are `IfNotPresent`, `Always` and `Never`. Use `Never` for local images only. Set `env` as a list of name/value entries. CPU and memory default to `1000m` and `1Gi`. Explicit `"0"` removes the corresponding limit.
- The default security context drops all capabilities and disables privilege escalation. The image's user can still be root. Set `runAsUser` and optionally `runAsGroup` under `securityContext` to override it. With a read-only root, provide writable `/tmp` for background logs.
- Host volumes use `Directory` or `DirectoryOrCreate`. Mount only the paths you intend to expose. A writable mount lets commands modify host files.

### Startup and cleanup

Configuration, `--require-cri` and transport checks precede runtime access. With a global `cri` block the server checks the runtime, storage safeguards and sandbox inventory before serving requests or prewarming. Failure aborts startup. Without that block the server skips CRI entirely.

By default the server warns about retired sandboxes belonging to this instance. **Setting `cri.pruneUnconfiguredEnvironments: true` deletes those sandboxes and all their containers, including foreign members.** Retirement includes missing environment labels, deleted or renamed environments and entries changed to host. Pruning is independent of `conflictPolicy`. It never deletes hostPath data. To retire every container environment, keep the global block and explicitly declare only host entries. This also enables host execution if the server starts.

Pruning attempts every candidate and logs removals. A failed removal or confirmed temporary directory cleanup aborts startup without rollback. Restarting discovers remaining resources. Lost container metadata can prevent automatic disk cleanup. Follow the [manual cleanup guidance](docs/emptydir.md#lifetime-and-cleanup).

### Hardening a container

The [hardened example](examples/cri-hardened.yaml) runs as UID/GID 65532 with a read-only root and writable `emptyDir` volumes for `/tmp` and `/workspace`. [Provision the required private host directory](docs/emptydir.md) before starting it. The operator chooses the disk and permissions. Temporary data survives MCP restarts and resets with container replacement.

`environments.<name>.cri.securityContext.seccompProfile.type` defaults to `RuntimeDefault`. The sandbox always requests `RuntimeDefault`. For a custom workload profile, use `type: Localhost` with `localhostProfile: /etc/seccomp/agent.json` on the runtime host. Use a new path when changing the file so the configuration change triggers replacement. Explicit `Unconfined` disables the workload filter and logs a warning. MCP trusts the runtime to enforce the requested profile. CRI errors block command execution without retrying under a weaker policy.

Network policy belongs to the deployment. Loopback streaming limits access to the adapter's exec endpoint. It does not restrict outbound traffic from commands. Use firewall or network isolation outside MCP to limit access to the internet, private services and cloud metadata as appropriate. Use separate instances and storage for different trust boundaries.
