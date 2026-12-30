# mcp-cri-shell

Run shell commands from an MCP client on Linux. Use the host shell for trusted clients or give an agent a persistent container through the Container Runtime Interface (CRI). The server supports stdio and loopback Streamable HTTP.

**With no configuration, commands run as your host account.** A working directory or a restricted environment does not sandbox commands. For container-only access, use [`--require-cri`](#container-shell).

## Quick start

### Install

From [GitHub Releases](https://github.com/hornwind/mcp-cri-shell/releases), download `checksums.txt` and one executable into a fresh directory. Choose `_linux_amd64` for x86-64 or `_linux_arm64` for AArch64.

```sh
sha256sum --check --ignore-missing checksums.txt &&
  install -Dm755 mcp-cri-shell_*_linux_*64 "$HOME/.local/bin/mcp-cri-shell" &&
  export PATH="$HOME/.local/bin:$PATH" &&
  mcp-cri-shell --version
```

### Connect a client

Choose one of the stdio configurations below. Use `command -v mcp-cri-shell` to find the installed executable. Replace the sample paths with absolute paths on your machine. The client starts the server and sends MCP messages on stdin. The default shell is Bash, which must be on `PATH` in the selected environment.

### Host shell

Use this entry only for an agent you trust with your host account.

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

Set up a CRI v1 runtime first. For Docker Engine, follow the [cri-dockerd guide](docs/cri-dockerd.md). Set a unique `cri.instanceName` in [the example configuration](examples/cri.yaml) for each server on the runtime.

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

To verify the setup, call `execute_command` with `{"command":"pwd && cat /etc/os-release"}`. The example runs in Debian under `/tmp`.

All clients can select any configured environment. The guard rejects even a non-default host entry under another name. A CRI error never runs the command on the host.

## Streamable HTTP

Run the example from the repository root or replace `examples/cri.yaml` with the path to your configuration. Set a random secret and configure your client with the same value in the `Authorization: Bearer <token>` header. The endpoint is `http://127.0.0.1:8080/mcp`.

```sh
export MCP_CRI_SHELL_TOKEN="$(openssl rand -hex 32)"
mcp-cri-shell -listen 127.0.0.1:8080 --require-cri -config examples/cri.yaml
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

See the [configuration guide](docs/configuration.md) for named environments, timeouts, output limits, storage, cleanup and security settings. Start with the [host](examples/host.yaml), [container](examples/cri.yaml) or [hardened container](examples/cri-hardened.yaml) example. The hardened example requires [a private directory on the host](docs/emptydir.md).

## Releases

Push a new version tag such as `v1.2.3` on the commit to release. For a prerelease, use a tag such as `v1.2.3-rc.1`.

[GitHub Actions](https://github.com/hornwind/mcp-cri-shell/actions/workflows/release.yml) checks module files, runs `go vet` and tests with the race detector. Pull requests and pushes to `main` build snapshots without publishing. On a version tag, GoReleaser publishes both Linux executables and `checksums.txt` with their SHA-256 hashes to GitHub Releases after all checks pass.

## License

[MIT](LICENSE). The shell runtime and configuration are adapted from [tg-harness](https://github.com/hornwind/tg-harness). The server uses the [official Go SDK for MCP](https://github.com/modelcontextprotocol/go-sdk).
