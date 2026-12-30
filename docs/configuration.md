# Shell configuration

Pass a YAML file with `-config`. See [host](../examples/host.yaml), [container](../examples/cri.yaml) and [hardened container](../examples/cri-hardened.yaml) examples. Without `environments` or `cri`, the server provides only the built-in `host`. An explicit `environments` mapping replaces the entire set. Empty and null mappings are invalid.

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

## CRI

Using Docker Engine on Linux? Follow the [cri-dockerd setup guide](cri-dockerd.md) to install the [systemd unit](cri-dockerd.service) and verify access from MCP.

Declare a global `cri` block for container environments. It requires an explicit `environments` mapping and a unique `cri.instanceName` per installation on the runtime. Run only one server per instance. Sharing an identity can cause one server to delete another's workloads. The default `cri.runtimeEndpoint` is `unix:///run/cri-dockerd.sock`. The two other global options are `emptyDirRoot` and `pruneUnconfiguredEnvironments`.

New CRI sandboxes use `<instanceName>-<environment>`, for example `myenv-python`. The instance name is lowercased and dots and underscores become hyphens. Both parts share a 63-character limit. Display names can coincide, so discovery uses the full instance and environment labels.

Use a CRI v1 Unix socket with a reachable loopback exec streaming endpoint. For cri-dockerd, configure `--streaming-bind-addr=127.0.0.1`. The server needs access to the runtime socket. Keep that socket out of container mounts. The image must contain the selected shell and a process that stays alive. The example uses Debian with `sleep infinity`.

The following settings belong under each `environments.<name>.cri` block.

- Each environment owns a separate sandbox, container and lifetime. The first command prepares the workload. Set `prewarm: true` to prepare it in the background at startup. A failed prewarm is logged and the next command retries preparation.
- The server leaves the workload running on shutdown. It discovers its own resources by ownership labels and may recreate the workload after configuration changes or lifetime expiry. The default `lifetime: "0"` disables expiry. The CRI examples in this repository set it to `24h`. Store durable data on mounted volumes.
- Keep `conflictPolicy: Error` unless you intend to delete conflicting owned sandboxes and all containers in them. `Recreate` authorizes that removal.
- Image pull policies are `IfNotPresent`, `Always` and `Never`. Use `Never` for local images only. Set `env` as a list of name/value entries. CPU and memory default to `1000m` and `1Gi`. Explicit `"0"` removes the corresponding limit.
- The default security context drops all capabilities and disables privilege escalation. The image's user can still be root. Set `runAsUser` and optionally `runAsGroup` under `securityContext` to override it. With a read-only root, provide writable `/tmp` for background logs.
- Host volumes use `Directory` or `DirectoryOrCreate`. Mount only the paths you intend to expose. A writable mount lets commands modify host files.

## Startup and cleanup

Configuration, `--require-cri` and transport checks precede runtime access. With a global `cri` block the server checks the runtime, storage safeguards and sandbox inventory before serving requests or prewarming. Failure aborts startup. Without that block the server skips CRI entirely.

By default the server warns about retired sandboxes belonging to this instance. **Setting `cri.pruneUnconfiguredEnvironments: true` deletes those sandboxes and all their containers, including foreign members.** Retirement includes missing environment labels, deleted or renamed environments and entries changed to host. Pruning is independent of `conflictPolicy`. It never deletes hostPath data. To retire every container environment, keep the global block and explicitly declare only host entries. This also enables host execution if the server starts.

Pruning attempts every candidate and logs removals. If removal fails or a temporary directory cannot be cleaned up after confirmed removal, startup stops without rolling back earlier deletions. Restarting discovers remaining resources. Lost container metadata can prevent automatic disk cleanup. Follow the [manual cleanup guidance](emptydir.md#lifetime-and-cleanup).

## Hardening a container

The [hardened example](../examples/cri-hardened.yaml) runs as UID/GID 65532 with a read-only root and writable `emptyDir` volumes for `/tmp` and `/workspace`. [Provision the required private host directory](emptydir.md) before starting it. The operator chooses the disk and permissions. Temporary data survives MCP restarts and resets with container replacement.

`environments.<name>.cri.securityContext.seccompProfile.type` defaults to `RuntimeDefault`. The sandbox always requests `RuntimeDefault`. For a custom workload profile, use `type: Localhost` with `localhostProfile: /etc/seccomp/agent.json` on the runtime host. Use a new path when changing the file so the configuration change triggers replacement. Explicit `Unconfined` disables the workload filter and logs a warning. MCP trusts the runtime to enforce the requested profile. CRI errors block command execution without retrying under a weaker policy.

Network policy belongs to the deployment. Loopback streaming limits access to the adapter's exec endpoint. It does not restrict outbound traffic from commands. Use firewall or network isolation outside MCP to limit access to the internet, private services and cloud metadata as appropriate. Use separate instances and storage for different trust boundaries.
