package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	"github.com/stretchr/testify/require"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

func TestCRIPruneInventoryAndRetry(t *testing.T) {
	logs := criLifecycleTestCaptureLogs(t)
	cfg := config.Config{
		CRI: &config.CRIConfig{InstanceName: "workspace"},
		Environments: map[string]config.ShellEffective{
			"active":    {Runtime: "cri"},
			"converted": {Runtime: "host"},
		},
	}
	sandboxes := []*runtimeapi.PodSandbox{
		{Id: "keep-cri", Labels: environmentLabels("workspace", "active")},
		{Id: "keep-instance", Labels: environmentLabels("other-instance", "retired")},
		{Id: "keep-unconfirmed", Labels: map[string]string{instanceLabelKey: "workspace"}},
		{Id: "remove-first", Labels: environmentLabels("workspace", "retired")},
		{Id: "retry-later", Labels: ownershipLabels("workspace")},
		{Id: "remove-converted", Labels: environmentLabels("workspace", "converted")},
	}
	removed := make(map[string]bool)
	fail := true
	cause := errors.New("temporary runtime failure")
	client := &criLifecycleTestClient{
		listPodSandboxes: func(_ context.Context, labels map[string]string) ([]*runtimeapi.PodSandbox, error) {
			require.Equal(t, ownershipLabels("workspace"), labels)
			var remaining []*runtimeapi.PodSandbox
			for _, sandbox := range sandboxes {
				if !removed[sandbox.GetId()] {
					remaining = append(remaining, sandbox)
				}
			}
			return remaining, nil
		},
		listContainers: func(_ context.Context, id string) ([]*runtimeapi.Container, error) {
			return []*runtimeapi.Container{{Id: "foreign-member", PodSandboxId: id}}, nil
		},
		removePodSandbox: func(_ context.Context, id string) error {
			if fail && id == "retry-later" {
				return cause
			}
			removed[id] = true
			return nil
		},
	}
	require.NoError(t, prepareCRI(t.Context(), client, cfg, nil))
	require.Equal(t, []string{"ListPodSandboxes"}, client.methodNames())
	require.Contains(t, logs.String(), "remove-first")
	require.Contains(t, logs.String(), "retry-later")
	require.Contains(t, logs.String(), "remove-converted")
	require.NotContains(t, logs.String(), "keep-")

	cfg.CRI.PruneUnconfiguredEnvironments = true
	err := prepareCRI(t.Context(), client, cfg, nil)
	require.ErrorIs(t, err, cause)
	require.ErrorContains(t, err, "retry-later")
	require.Equal(t, map[string]bool{"remove-first": true, "remove-converted": true}, removed)
	require.Len(t, client.callsByName("RemovePodSandbox"), 3)
	require.Zero(t, client.callCount("RemoveContainer"))

	fail = false
	delete(cfg.Environments, "active")
	require.NoError(t, prepareCRI(t.Context(), client, cfg, nil))
	require.Equal(t, map[string]bool{
		"remove-first": true, "retry-later": true, "remove-converted": true, "keep-cri": true,
	}, removed)
	require.Len(t, client.callsByName("RemovePodSandbox"), 5)
}

func TestCRIPruneChecksAllHostPathsBeforeRemoval(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(root, alias))
	cfg := config.Config{
		CRI: &config.CRIConfig{InstanceName: "workspace", EmptyDirRoot: root, PruneUnconfiguredEnvironments: true},
		Environments: map[string]config.ShellEffective{
			"temporary": {Runtime: "cri", CRI: config.ShellCRIEffective{Volumes: []config.ShellVolume{
				{Name: "tmp", EmptyDir: &config.ShellEmptyDir{}},
			}}},
			"storage": {Runtime: "cri", CRI: config.ShellCRIEffective{Volumes: []config.ShellVolume{
				{Name: "data", HostPath: config.ShellHostPath{Path: filepath.Join(alias, "missing-parent", "data")}},
			}}},
		},
	}
	client := &criLifecycleTestClient{listPodSandboxes: func(context.Context, map[string]string) ([]*runtimeapi.PodSandbox, error) {
		return []*runtimeapi.PodSandbox{{Id: "retired", Labels: ownershipLabels("workspace")}}, nil
	}}
	err := prepareCRI(t.Context(), client, cfg, criHostPaths(cfg.Environments))
	require.ErrorContains(t, err, "environments.storage.cri.volumes[0].hostPath.path")
	require.Equal(t, []string{"ListPodSandboxes"}, client.methodNames())
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestCRIPruneOnlyRetiresConfirmedOwnedGenerations(t *testing.T) {
	logs := criLifecycleTestCaptureLogs(t)
	cri := &config.CRIConfig{RuntimeEndpoint: "unix:///runtime", InstanceName: "workspace", EmptyDirRoot: t.TempDir(), PruneUnconfiguredEnvironments: true}
	require.NoError(t, os.Chmod(cri.EmptyDirRoot, 0700))
	cfg := config.Config{CRI: cri, Environments: map[string]config.ShellEffective{"local": {Runtime: "host"}}}
	location := newEmptyDirLocation(cri.EmptyDirRoot, cri.RuntimeEndpoint, cri.InstanceName, "retired")
	require.NoError(t, location.checkParent())
	parent := filepath.Join(location.root, location.parent)
	generation := func(name string) string {
		t.Helper()
		path := filepath.Join(parent, name)
		require.NoError(t, os.Mkdir(path, 0700))
		return path
	}
	owned := generation("work-1")
	foreign := generation("work-2")
	missingFingerprint := generation("work-3")
	changedRoot := generation("work-4")
	ambiguous := generation("work-6")
	persistent := t.TempDir()
	symlink := filepath.Join(parent, "work-5")
	require.NoError(t, os.Symlink(persistent, symlink))
	sentinel := filepath.Join(persistent, "keep")
	require.NoError(t, os.WriteFile(sentinel, []byte("data"), 0600))

	member := func(id, environment, basename, fingerprint string) *runtimeapi.Container {
		return &runtimeapi.Container{
			Id: id, PodSandboxId: "sandbox-1",
			Labels:   environmentLabels(cri.InstanceName, environment),
			Metadata: &runtimeapi.ContainerMetadata{Name: containerName},
			Annotations: map[string]string{
				emptyDirAnnotation: basename, emptyDirRootAnnotation: fingerprint,
			},
		}
	}
	client := &criLifecycleTestClient{
		listPodSandboxes: func(context.Context, map[string]string) ([]*runtimeapi.PodSandbox, error) {
			return []*runtimeapi.PodSandbox{{Id: "sandbox-1", Labels: environmentLabels(cri.InstanceName, "retired")}}, nil
		},
		listContainers: func(context.Context, string) ([]*runtimeapi.Container, error) {
			return []*runtimeapi.Container{
				member("owned", "retired", "work-1", location.fingerprint()),
				member("foreign", "other", "work-2", location.fingerprint()),
				member("missing-fingerprint", "retired", "work-3", ""),
				member("changed-root", "retired", "work-4", "different-root"),
				member("symlink", "retired", "work-5", location.fingerprint()),
				member("unsafe-name", "retired", persistent, location.fingerprint()),
				member("duplicate", "retired", "work-6", location.fingerprint()),
				member("duplicate", "other", "work-7", location.fingerprint()),
			}, nil
		},
		removePodSandbox: func(context.Context, string) error { return errors.New("runtime deadline") },
	}
	require.ErrorContains(t, prepareCRI(t.Context(), client, cfg, nil), "runtime deadline")
	require.DirExists(t, owned)

	client.removePodSandbox = nil
	originalRoot := cri.EmptyDirRoot
	cri.EmptyDirRoot = ""
	require.NoError(t, prepareCRI(t.Context(), client, cfg, nil))
	require.DirExists(t, owned)
	cri.EmptyDirRoot = filepath.Join(originalRoot, "missing")
	require.NoError(t, prepareCRI(t.Context(), client, cfg, nil))
	require.DirExists(t, owned)

	cri.EmptyDirRoot = originalRoot
	require.NoError(t, prepareCRI(t.Context(), client, cfg, nil))
	require.NoDirExists(t, owned)
	for _, path := range []string{foreign, missingFingerprint, changedRoot, ambiguous} {
		require.DirExists(t, path)
	}
	target, err := os.Readlink(symlink)
	require.NoError(t, err)
	require.Equal(t, persistent, target)
	require.FileExists(t, sentinel)
	require.Contains(t, logs.String(), "manual cleanup")
}

func TestCRIPruneReportsConfirmedDiskCleanupFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires an unprivileged user to verify deletion failure")
	}
	logs := criLifecycleTestCaptureLogs(t)
	cri := &config.CRIConfig{RuntimeEndpoint: "unix:///runtime", InstanceName: "workspace", EmptyDirRoot: t.TempDir(), PruneUnconfiguredEnvironments: true}
	require.NoError(t, os.Chmod(cri.EmptyDirRoot, 0700))
	cfg := config.Config{CRI: cri, Environments: map[string]config.ShellEffective{"local": {Runtime: "host"}}}
	location := newEmptyDirLocation(cri.EmptyDirRoot, cri.RuntimeEndpoint, cri.InstanceName, "retired")
	require.NoError(t, location.checkParent())
	generation := filepath.Join(location.root, location.parent, "work-1")
	require.NoError(t, os.Mkdir(generation, 0700))
	blocked := filepath.Join(generation, "protected")
	require.NoError(t, os.Mkdir(blocked, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(blocked, "keep"), []byte("data"), 0600))
	require.NoError(t, os.Chmod(blocked, 0000))
	t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })

	client := &criLifecycleTestClient{
		listPodSandboxes: func(context.Context, map[string]string) ([]*runtimeapi.PodSandbox, error) {
			return []*runtimeapi.PodSandbox{
				{Id: "sandbox-1", Labels: environmentLabels(cri.InstanceName, "retired")},
				{Id: "sandbox-2", Labels: ownershipLabels(cri.InstanceName)},
			}, nil
		},
		listContainers: func(context.Context, string) ([]*runtimeapi.Container, error) {
			return []*runtimeapi.Container{{
				Id: "owned", PodSandboxId: "sandbox-1",
				Labels:   environmentLabels(cri.InstanceName, "retired"),
				Metadata: &runtimeapi.ContainerMetadata{Name: containerName},
				Annotations: map[string]string{
					emptyDirAnnotation: "work-1", emptyDirRootAnnotation: location.fingerprint(),
				},
			}}, nil
		},
	}
	err := prepareCRI(t.Context(), client, cfg, nil)
	require.ErrorContains(t, err, "sandbox-1")
	require.ErrorContains(t, err, generation)
	require.Contains(t, logs.String(), "remove the recorded location manually")
	require.Len(t, client.callsByName("RemovePodSandbox"), 2)
}

func TestCRIPruneAmbiguousSandboxIDs(t *testing.T) {
	logs := criLifecycleTestCaptureLogs(t)
	cfg := config.Config{CRI: &config.CRIConfig{InstanceName: "workspace"}}
	client := &criLifecycleTestClient{
		listPodSandboxes: func(context.Context, map[string]string) ([]*runtimeapi.PodSandbox, error) {
			return []*runtimeapi.PodSandbox{
				{Labels: environmentLabels("workspace", "missing-id")},
				{Id: "duplicate", Labels: environmentLabels("workspace", "old")},
				{Id: "duplicate", Labels: environmentLabels("other", "old")},
			}, nil
		},
	}
	require.NoError(t, prepareCRI(t.Context(), client, cfg, nil))
	require.Contains(t, logs.String(), "missing-id")
	require.Contains(t, logs.String(), "duplicate")
	cfg.CRI.PruneUnconfiguredEnvironments = true
	err := prepareCRI(t.Context(), client, cfg, nil)
	require.ErrorContains(t, err, "missing-id")
	require.ErrorContains(t, err, "duplicate")
	require.Equal(t, []string{"ListPodSandboxes", "ListPodSandboxes"}, client.methodNames())
}
