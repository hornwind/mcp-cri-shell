package shell

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	"github.com/stretchr/testify/require"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

func TestCRILifecycleIsolatesNamedWorkloads(t *testing.T) {
	const instance = "workspace"
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	alpha := criLifecycleTestEffective(t, func(e *config.ShellEffective) {
		e.Name = "alpha"
		e.CRI.Lifetime = time.Hour
		e.CRI.ConflictPolicy = "Recreate"
		e.CRI.EmptyDirRoot = root
		e.CRI.Volumes = []config.ShellVolume{{Name: "temp", EmptyDir: &config.ShellEmptyDir{}}}
		e.CRI.VolumeMounts = []config.ShellVolumeMount{{Name: "temp", MountPath: "/work"}}
	})
	beta := alpha
	beta.Name = "beta"
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	sandboxes := []*runtimeapi.PodSandbox{
		{Id: "legacy", Labels: ownershipLabels(instance)},
		{Id: "other-instance", Labels: environmentLabels("other", "alpha")},
	}
	containers := make(map[string]*runtimeapi.Container)
	statuses := make(map[string]*runtimeapi.ContainerStatus)
	withForeignMember := false
	client := &criLifecycleTestClient{
		imageStatus: func(context.Context, string) (*runtimeapi.Image, error) { return &runtimeapi.Image{}, nil },
		listPodSandboxes: func(_ context.Context, labels map[string]string) ([]*runtimeapi.PodSandbox, error) {
			require.Equal(t, instance, labels[instanceLabelKey])
			require.Contains(t, []string{"alpha", "beta"}, labels[environmentLabelKey])
			return sandboxes, nil
		},
		runPodSandbox: func(_ context.Context, cfg *runtimeapi.PodSandboxConfig) (string, error) {
			id := "sandbox-" + cfg.Labels[environmentLabelKey]
			sandboxes = append(sandboxes, &runtimeapi.PodSandbox{
				Id: id, Metadata: cfg.Metadata, Labels: cfg.Labels, Annotations: cfg.Annotations,
			})
			return id, nil
		},
		podSandboxStatus: func(_ context.Context, id string) (*runtimeapi.PodSandboxStatus, error) {
			for _, sandbox := range sandboxes {
				if sandbox.Id == id && (id == "sandbox-alpha" || id == "sandbox-beta") {
					return &runtimeapi.PodSandboxStatus{
						Id: id, State: runtimeapi.PodSandboxState_SANDBOX_READY,
						Labels: sandbox.Labels, Metadata: sandbox.Metadata, Annotations: sandbox.Annotations,
					}, nil
				}
			}
			return nil, fmt.Errorf("unexpected sandbox status %q", id)
		},
		listContainers: func(_ context.Context, id string) ([]*runtimeapi.Container, error) {
			var result []*runtimeapi.Container
			if member := containers[id]; member != nil {
				result = append(result, member)
			}
			if withForeignMember && id == "sandbox-alpha" {
				result = append(result, &runtimeapi.Container{Id: "foreign-member", PodSandboxId: id})
			}
			return result, nil
		},
		containerStatus: func(_ context.Context, id string) (*runtimeapi.ContainerStatus, error) {
			return statuses[id], nil
		},
		createContainer: func(_ context.Context, sandbox string, cfg *runtimeapi.ContainerConfig, _ *runtimeapi.PodSandboxConfig) (string, error) {
			id := fmt.Sprintf("member-%d", len(statuses)+1)
			containers[sandbox] = &runtimeapi.Container{
				Id: id, PodSandboxId: sandbox, Metadata: cfg.Metadata, Labels: cfg.Labels, Annotations: cfg.Annotations,
			}
			status := criLifecycleTestContainerStatus(id, cfg.Annotations[configHashAnnotationKey], runtimeapi.ContainerState_CONTAINER_RUNNING, now)
			status.Labels = cfg.Labels
			status.Annotations = cfg.Annotations
			statuses[id] = status
			return id, nil
		},
		removePodSandbox: func(_ context.Context, id string) error {
			require.Equal(t, "sandbox-alpha", id)
			for i, sandbox := range sandboxes {
				if sandbox.Id == id {
					sandboxes = append(sandboxes[:i], sandboxes[i+1:]...)
					break
				}
			}
			delete(containers, id)
			withForeignMember = false
			return nil
		},
		removeContainer: func(_ context.Context, id string) error {
			require.Equal(t, containers["sandbox-alpha"].Id, id)
			delete(containers, "sandbox-alpha")
			return nil
		},
	}
	newExecutor := func(cfg config.ShellEffective) *criExecutor {
		t.Helper()
		e := criLifecycleTestNewExecutor(t, cfg, client, instance)
		e.clock = func() time.Time { return now }
		newCRILifecycleTestStreamRecorder().install(e)
		return e
	}
	first, second := newExecutor(alpha), newExecutor(beta)
	require.Equal(t, first.model.ConfigHash(), second.model.ConfigHash())
	require.NoError(t, first.StartupEnsure(t.Context()))
	now = now.Add(30 * time.Minute)
	require.NoError(t, second.StartupEnsure(t.Context()))
	runs := client.callsByName("RunPodSandbox")
	require.Len(t, runs, 2)
	require.NotEqual(t, runs[0].RunSandboxConfig.GetMetadata().GetName(), runs[1].RunSandboxConfig.GetMetadata().GetName())
	require.Equal(t, workloadSandboxName("workspace-alpha", "beta"), workloadSandboxName("workspace", "alpha-beta"))
	require.False(t, matchesOwnership(environmentLabels("workspace-alpha", "beta"), environmentLabels("workspace", "alpha-beta")))
	creates := client.callsByName("CreateContainer")
	firstMount := creates[0].ContainerConfig.GetMounts()[0].GetHostPath()
	secondMount := creates[1].ContainerConfig.GetMounts()[0].GetHostPath()
	require.NotEqual(t, firstMount, secondMount)

	alpha.Description = "Changed the operator-facing description"
	alpha.Prewarm = true
	first = newExecutor(alpha)
	require.NoError(t, first.StartupEnsure(t.Context()))
	require.Len(t, client.callsByName("CreateContainer"), 2)
	require.DirExists(t, firstMount)

	now = now.Add(30 * time.Minute)
	require.Equal(t, criStatusExpired, first.Discover(t.Context()).Status)
	require.Equal(t, criStatusRunning, second.Discover(t.Context()).Status)
	require.NoError(t, first.StartupEnsure(t.Context()))
	require.Zero(t, client.callCount("RemovePodSandbox"))
	require.NoDirExists(t, firstMount)
	require.DirExists(t, secondMount)

	withForeignMember = true
	require.Equal(t, criStatusConflict, first.Discover(t.Context()).Status)
	require.Equal(t, criStatusRunning, second.Discover(t.Context()).Status)
	require.NoError(t, first.StartupEnsure(t.Context()))
	require.Equal(t, 1, client.callCount("RemovePodSandbox"))
	require.Equal(t, criStatusRunning, second.Discover(t.Context()).Status)
	require.DirExists(t, secondMount)
}
