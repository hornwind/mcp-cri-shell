# Writable scratch space with a read-only container

Use [cri-hardened.yaml](../examples/cri-hardened.yaml) to run as UID/GID 65532 with a read-only root filesystem. Two writable volumes provide temporary storage for logs and caches under `/tmp` and project files under `/workspace`.

## Why an explicit host directory?

This server talks directly to CRI. There is no kubelet to provision Kubernetes volumes. MCP creates an empty directory on the host for each named volume and passes it to CRI as a bind mount. Only the individual directories are mounted. The storage consumes host disk space, with no built-in quota or RAM-backed mode.

An explicit `cri.emptyDirRoot` lets the operator choose the filesystem, budget space and control access. A service account may lack a home directory, and a system temporary directory may be cleaned while the container is running. MCP never selects a fallback path, elevates privileges or changes ownership of the configured root.

## Prepare the directory

Run these commands **as the account that launches MCP**. Pick a new, dedicated path on the same host as the CRI daemon. For a user installation, use the following commands and copy the printed absolute path to `cri.emptyDirRoot` in your configuration. YAML does not expand `$HOME` or `~`.

```sh
mkdir -p "$HOME/.local/share"
mkdir -m 0700 "$HOME/.local/share/mcp-cri-shell"
realpath "$HOME/.local/share/mcp-cri-shell"
```

Alternatively, for the path in the example configuration, an administrator can provision a **new** directory for the current account once. Substitute the service account and its group if MCP runs under a different identity.

```sh
sudo install -d -m 0700 -o "$(id -un)" -g "$(id -gn)" /var/lib/mcp-cri-shell
stat -c '%U:%G %a %n' /var/lib/mcp-cri-shell
test -w /var/lib/mcp-cri-shell && test -x /var/lib/mcp-cri-shell && echo ready
```

Use a real path without symlinks, owned by the MCP user with mode `0700`. Keep its ancestors under trusted control. Do not mount it, its parents or its children as a `hostPath` in any environment. The MCP process checks access before replacing a workload. Missing permissions block creation and leave the existing container untouched.

The host account and container UID can differ. The host account owns private parent directories. The mounted leaf directories allow writes by the image user (mode `0777` behind the private parents). Anyone sharing the container can access this scratch space. Do not use it to isolate different clients.

## Configure and verify

Set `cri.emptyDirRoot` globally. For a single scratch volume, add the following fields under `environments.development.cri`.

```yaml
volumes:
  - name: scratch
    emptyDir: {}
volumeMounts:
  - name: scratch
    mountPath: /tmp
```

Each volume uses exactly one source, `hostPath` or `emptyDir: {}`. Multiple mounts of one name share its contents. Different names get separate directories.

Start the server through your MCP client with `mcp-cri-shell --require-cri -config examples/cri-hardened.yaml`. Call `shell_info` with `{"environment":"development"}` to check the mount destinations. Call `execute_command` with `{"command":"id && echo ok > /tmp/check && cat /tmp/check"}` to confirm write access.

## Lifetime and cleanup

- The runtime endpoint, instance and environment name determine a private parent below the global root. A new container gets fresh directories. Reconnecting or restarting MCP with the same running container keeps the files.
- Replacing the container clears the workspace even when the CRI sandbox is reused. Keep durable data elsewhere. The lifetime setting is checked on recovery and before commands, without a background deletion timer.
- After confirmed removal of an individual container, MCP attempts to delete only its recorded directory under the same managed root. It never sweeps arbitrary directories. Replacing a whole sandbox, external deletions, ambiguous CRI errors, changing the root or instance, removing the last temporary mount, and private subdirectories owned by another UID can leave data on disk.
- Prune uses the recorded generation and root fingerprint of a verified workload. Missing ownership, an unknown environment identity, missing fingerprints or a changed root can leave data on disk. Check warnings. Clean up with the original root before changing or removing it. If deletion fails after the runtime metadata is gone, restarting cannot recover the directory name.
- For manual cleanup, stop the relevant server, verify the old container is gone and check for other users of the directory. Remove only verified unused directories. Use a dedicated filesystem with a quota if disk exhaustion matters.
