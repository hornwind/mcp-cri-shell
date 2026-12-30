package shell

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	"github.com/stretchr/testify/require"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

func TestEmptyDirLifecycle(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	persistent := t.TempDir()
	cfg := criLifecycleTestEffective(t, func(c *config.ShellEffective) {
		c.CRI.EmptyDirRoot = root
		c.CRI.Volumes = []config.ShellVolume{
			{Name: "../../scratch", EmptyDir: &config.ShellEmptyDir{}},
			{Name: "other", EmptyDir: &config.ShellEmptyDir{}},
			{Name: "data", HostPath: config.ShellHostPath{Path: persistent, Type: "Directory"}},
		}
		c.CRI.VolumeMounts = []config.ShellVolumeMount{
			{Name: "../../scratch", MountPath: "/tmp"},
			{Name: "../../scratch", MountPath: "/same", ReadOnly: true},
			{Name: "other", MountPath: "/work"},
			{Name: "data", MountPath: "/data"},
		}
	})
	client := &criLifecycleTestClient{
		imageStatus: func(context.Context, string) (*runtimeapi.Image, error) { return &runtimeapi.Image{}, nil },
	}
	create := func(instance string) string {
		t.Helper()
		e := criLifecycleTestNewExecutor(t, cfg, client, instance)
		newCRILifecycleTestStreamRecorder().install(e)
		require.NoError(t, e.StartupEnsure(t.Context()))
		calls := client.callsByName("CreateContainer")
		mounts := calls[len(calls)-1].ContainerConfig.Mounts
		require.Len(t, mounts, 4)
		require.Equal(t, mounts[0].HostPath, mounts[1].HostPath)
		require.True(t, mounts[1].Readonly)
		require.NotEqual(t, mounts[0].HostPath, mounts[2].HostPath)
		require.Equal(t, persistent, mounts[3].HostPath)
		rel, err := filepath.Rel(root, mounts[0].HostPath)
		require.NoError(t, err)
		require.True(t, filepath.IsLocal(rel))
		info, err := buildCRIInfoDocument(cfg, criDiscovery{})
		require.NoError(t, err)
		require.Empty(t, info.Mounts[0].HostPath)
		require.True(t, info.Mounts[0].EmptyDir)
		require.NoError(t, e.Close())
		return mounts[0].HostPath
	}
	first := create("first")
	marker := filepath.Join(persistent, "keep")
	require.NoError(t, os.WriteFile(marker, []byte("data"), 0600))
	require.NoError(t, os.Symlink(persistent, filepath.Join(first, "link")))
	other := create("second")
	require.DirExists(t, first)
	// Missing discovery is not proof of removal.
	next := create("first")
	require.DirExists(t, first)
	old := client.callsByName("CreateContainer")[0].ContainerConfig
	criLifecycleTestNewExecutor(t, cfg, client, "first").retireEmptyDirs(old.Annotations[emptyDirAnnotation])
	require.NotEqual(t, first, next)
	require.NoDirExists(t, first)
	require.DirExists(t, other)
	require.FileExists(t, marker)
	entries, err := os.ReadDir(next)
	require.NoError(t, err)
	require.Empty(t, entries)
	before := workloadTestHash(t, cfg)
	cfg.CRI.EmptyDirRoot = filepath.Join(root, "missing")
	require.NotEqual(t, before, workloadTestHash(t, cfg))
	blocked := &criLifecycleTestClient{}
	e := criLifecycleTestNewExecutor(t, cfg, blocked, "first")
	require.ErrorContains(t, e.StartupEnsure(t.Context()), "emptyDirRoot")
	require.Equal(t, []string{"ListPodSandboxes"}, blocked.methodNames())
	require.DirExists(t, next)
	require.NoDirExists(t, cfg.CRI.EmptyDirRoot)
}

func TestSeccompProfiles(t *testing.T) {
	cfg := workloadTestEffective(t, nil)
	hashes := map[string]bool{}
	for name, kind := range map[string]runtimeapi.SecurityProfile_ProfileType{
		"RuntimeDefault": runtimeapi.SecurityProfile_RuntimeDefault,
		"Unconfined":     runtimeapi.SecurityProfile_Unconfined,
		"Localhost":      runtimeapi.SecurityProfile_Localhost,
	} {
		profile := config.ShellSeccompProfile{Type: name}
		if name == "Localhost" {
			profile.LocalhostProfile = "/etc/seccomp/agent.json"
		}
		cfg.CRI.SeccompProfile = profile
		m, err := newWorkloadModel(cfg)
		require.NoError(t, err)
		require.False(t, hashes[m.ConfigHash()])
		hashes[m.ConfigHash()] = true
		sandbox, err := m.NewSandboxConfig("test")
		require.NoError(t, err)
		require.NotNil(t, sandbox.Linux.SecurityContext.Seccomp)
		require.Equal(t, runtimeapi.SecurityProfile_RuntimeDefault, sandbox.Linux.SecurityContext.Seccomp.ProfileType)
		got := m.NewContainerConfig("test").Linux.SecurityContext.Seccomp
		require.NotNil(t, got)
		require.Equal(t, kind, got.ProfileType)
		require.Equal(t, profile.LocalhostProfile, got.LocalhostRef)
	}
}

func TestEmptyDirRejectsOverlappingHostPath(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "empty")
	require.NoError(t, os.Mkdir(root, 0700))
	alias := filepath.Join(base, "alias")
	require.NoError(t, os.Symlink(root, alias))
	for _, host := range []string{base, root, alias, filepath.Join(alias, "new")} {
		e := &criExecutor{model: workloadModel{emptyDirRoot: root, volumes: []workloadVolume{{HostPath: host, Type: "DirectoryOrCreate"}}}}
		require.ErrorContains(t, e.checkEmptyDirRoot(), "overlap")
		require.NoDirExists(t, e.emptyDirParent())
	}
}

func TestSandboxWithoutSeccompMarkerNeedsReplacement(t *testing.T) {
	client := &criLifecycleTestClient{}
	criLifecycleTestWireSingle(client, runtimeapi.PodSandboxState_SANDBOX_READY, nil)
	client.listPodSandboxes = func(context.Context, map[string]string) ([]*runtimeapi.PodSandbox, error) {
		old := criLifecycleTestSandbox("sandbox-1", "instance-123")
		old.Annotations = nil
		return []*runtimeapi.PodSandbox{old}, nil
	}
	e := criLifecycleTestNewExecutor(t, criLifecycleTestEffective(t, nil), client, "instance-123")
	require.Equal(t, criStatusUnready, e.Discover(t.Context()).Status)
}
