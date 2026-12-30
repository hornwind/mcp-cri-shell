package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	"github.com/stretchr/testify/require"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

func newTestService(t *testing.T, yaml string, client *criLifecycleTestClient) *Service {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(yaml), 0o600))
	cfg, err := config.Load(path)
	require.NoError(t, err)
	service, err := newService(cfg, client)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })
	return service
}

func TestServiceInspectionAndInvalidSelectionAvoidWorkloadPreparation(t *testing.T) {
	root, project := t.TempDir(), t.TempDir()
	require.NoError(t, os.Chmod(root, 0o700))
	client := &criLifecycleTestClient{}
	service := newTestService(t, fmt.Sprintf(`
defaultEnvironment: development
cri: {instanceName: inspection, emptyDirRoot: %q}
environments:
  development:
    runtime: cri
    description: Development workspace
    cri:
      image: example/development:test
      lifetime: 24h
      volumes:
        - name: project
          hostPath: {path: %q, type: Directory}
        - name: temp
          emptyDir: {}
      volumeMounts:
        - {name: project, mountPath: /project, readOnly: true}
        - {name: temp, mountPath: /temp}
  second:
    runtime: cri
    cri: {image: example/second:test, workingDir: /work}
  local: {runtime: host, host: {workingDir: .}}
`, root, project), client)

	overview, err := service.ShellInfo(t.Context(), `{}`)
	require.NoError(t, err)
	require.JSONEq(t, `{
		"default_environment":"development",
		"environments":{
			"development":{"runtime":"cri","shell":"bash","working_dir":"","image":"example/development:test","description":"Development workspace"},
			"second":{"runtime":"cri","shell":"bash","working_dir":"/work","image":"example/second:test"},
			"local":{"runtime":"host","shell":"bash","working_dir":"."}
		}
	}`, overview)
	localDir, err := os.Getwd()
	require.NoError(t, err)
	local, err := service.ShellInfo(t.Context(), `{"environment":"local"}`)
	require.NoError(t, err)
	require.JSONEq(t, fmt.Sprintf(`{
		"environment":"local","runtime":"host","shell":"bash","working_dir":%q,"timeout":"60s","max_output_bytes":32768
	}`, localDir), local)
	_, inspectErr := service.ShellInfo(t.Context(), `{"environment":"unknown"}`)
	_, executeErr := service.ExecuteCommand(t.Context(), `{"environment":"unknown","command":"printf unexpected"}`)
	const unknown = `Unknown environment "unknown". Available environments: development, local, second. Default: development.`
	require.EqualError(t, inspectErr, unknown)
	require.EqualError(t, executeErr, unknown)

	_, err = service.ExecuteCommand(t.Context(), `{"command":"true","environment":"development","timeout":"100ms","background":true}`)
	require.ErrorContains(t, err, `environment "development"`)
	_, err = service.ExecuteCommand(t.Context(), `{"command":"true","environment":"development","directory":null}`)
	require.ErrorContains(t, err, `environment "development"`)
	require.Empty(t, client.callsSnapshot())

	details, err := service.ShellInfo(t.Context(), `{"environment":"default"}`)
	require.NoError(t, err)
	require.JSONEq(t, fmt.Sprintf(`{
		"environment":"development","description":"Development workspace","runtime":"cri","shell":"bash",
		"working_dir":"","timeout":"60s","max_output_bytes":32768,
		"image":"example/development:test","lifetime":"24h","container_status":"missing",
		"recreation_pending":true,"mounts":[
			{"name":"project","host_path":%q,"mount_path":"/project","read_only":true},
			{"name":"temp","empty_dir":true,"mount_path":"/temp","read_only":false}
		]
	}`, project), details)
	list := client.callsByName("ListPodSandboxes")
	require.Equal(t, []string{"ListPodSandboxes"}, client.methodNames())
	require.Equal(t, environmentLabels("inspection", "development"), list[0].Selector)
}

const servicePrewarmConfig = `
defaultEnvironment: warm
cri: {instanceName: prewarm-test}
environments:
  warm:
    runtime: cri
    cri: {image: example/warm:test, prewarm: true, imagePullPolicy: Always}
  lazy:
    runtime: cri
    cri: {image: example/lazy:test, imagePullPolicy: Always}
`

func TestServicePrewarmAndConcurrentExecution(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := &criLifecycleTestClient{}
	service := newTestService(t, servicePrewarmConfig, client)
	recorder := installServiceTestRuntime(client, service)

	inventoryStarted, inventoryRelease := make(chan struct{}), make(chan struct{})
	prewarmStarted, prewarmRelease := make(chan struct{}), make(chan struct{})
	list := client.listPodSandboxes
	client.listPodSandboxes = func(ctx context.Context, selector map[string]string) ([]*runtimeapi.PodSandbox, error) {
		if selector[environmentLabelKey] == "" {
			close(inventoryStarted)
			select {
			case <-inventoryRelease:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return list(ctx, selector)
	}
	client.pullImage = func(ctx context.Context, image string) (string, error) {
		if image == "example/warm:test" {
			close(prewarmStarted)
			select {
			case <-prewarmRelease:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return image, nil
	}
	guardWait := make(chan struct{})
	var guardWaitOnce sync.Once
	service.runtimes["warm"].(*criExecutor).guardWaitHook = func() {
		guardWaitOnce.Do(func() { close(guardWait) })
	}
	slowCommandStarted, slowCommandRelease := make(chan struct{}), make(chan struct{})
	recorder.setStreamHook(func(ctx context.Context, open criLifecycleTestOpenCall, stdout, _ io.Writer) StreamOutcome {
		switch open.command() {
		case "printf slow":
			close(slowCommandStarted)
			select {
			case <-slowCommandRelease:
			case <-ctx.Done():
				return StreamOutcome{Established: true, Err: ctx.Err()}
			}
		case "printf fast":
			_, _ = io.WriteString(stdout, "fast")
		}
		return StreamOutcome{Established: true}
	})

	startup := make(chan error, 1)
	go func() { startup <- service.Startup(ctx) }()
	criLifecycleTestWaitClosed(t, inventoryStarted, "startup inventory")
	require.Equal(t, []string{"ListPodSandboxes"}, client.methodNames())
	select {
	case err := <-startup:
		t.Fatalf("startup returned before inventory completed: %v", err)
	default:
	}
	close(inventoryRelease)
	require.NoError(t, criLifecycleTestWaitValue(t, startup))
	criLifecycleTestWaitClosed(t, prewarmStarted, "prewarm pull")
	require.Zero(t, client.callCount("RunPodSandbox"))
	require.Equal(t, "example/warm:test", client.callsByName("PullImage")[0].Image)

	firstWarmUse := make(chan error, 1)
	go func() {
		_, err := service.ExecuteCommand(ctx, `{"command":"true","environment":"warm"}`)
		firstWarmUse <- err
	}()
	criLifecycleTestWaitClosed(t, guardWait, "first warm command to wait on prewarm")

	slowLazyUse := make(chan error, 1)
	go func() {
		_, err := service.ExecuteCommand(ctx, `{"command":"printf slow","environment":"lazy"}`)
		slowLazyUse <- err
	}()
	criLifecycleTestWaitClosed(t, slowCommandStarted, "lazy command stream while warm image pulls")
	result, err := service.ExecuteCommand(ctx, `{"command":"printf fast","environment":"lazy"}`)
	require.NoError(t, err)
	require.Contains(t, result, `"environment":"lazy"`)
	require.Contains(t, result, `"stdout":"fast"`)
	require.Equal(t, 1, client.callCount("RunPodSandbox"))
	require.Equal(t, "lazy", client.callsByName("RunPodSandbox")[0].RunSandboxConfig.Labels[environmentLabelKey])
	close(slowCommandRelease)
	require.NoError(t, criLifecycleTestWaitValue(t, slowLazyUse))
	close(prewarmRelease)
	require.NoError(t, criLifecycleTestWaitValue(t, firstWarmUse))
	require.Equal(t, 2, client.callCount("PullImage"))
	require.Equal(t, 2, client.callCount("RunPodSandbox"))
	require.Equal(t, 2, client.callCount("CreateContainer"))
	require.Equal(t, 2, client.callCount("StartContainer"))
}

// Keep the runtime inventory consistent with the CRI calls already recorded by the fake.
func installServiceTestRuntime(client *criLifecycleTestClient, service *Service) *criLifecycleTestStreamRecorder {
	client.runPodSandbox = func(_ context.Context, cfg *runtimeapi.PodSandboxConfig) (string, error) {
		return cfg.GetMetadata().GetName(), nil
	}
	client.createContainer = func(_ context.Context, sandbox string, _ *runtimeapi.ContainerConfig, _ *runtimeapi.PodSandboxConfig) (string, error) {
		return sandbox + "-container", nil
	}
	client.listPodSandboxes = func(_ context.Context, selector map[string]string) ([]*runtimeapi.PodSandbox, error) {
		var sandboxes []*runtimeapi.PodSandbox
		for _, call := range client.callsByName("RunPodSandbox") {
			cfg := call.RunSandboxConfig
			if matchesOwnership(cfg.Labels, selector) {
				sandboxes = append(sandboxes, &runtimeapi.PodSandbox{
					Id: cfg.GetMetadata().GetName(), Labels: cfg.Labels, Metadata: cfg.Metadata, Annotations: cfg.Annotations,
				})
			}
		}
		return sandboxes, nil
	}
	client.podSandboxStatus = func(_ context.Context, id string) (*runtimeapi.PodSandboxStatus, error) {
		return &runtimeapi.PodSandboxStatus{Id: id, State: runtimeapi.PodSandboxState_SANDBOX_READY}, nil
	}
	client.listContainers = func(_ context.Context, sandbox string) ([]*runtimeapi.Container, error) {
		var containers []*runtimeapi.Container
		for _, call := range client.callsByName("CreateContainer") {
			if call.SandboxID == sandbox {
				cfg := call.ContainerConfig
				containers = append(containers, &runtimeapi.Container{
					Id: sandbox + "-container", PodSandboxId: sandbox, Labels: cfg.Labels, Metadata: cfg.Metadata,
				})
			}
		}
		return containers, nil
	}
	client.containerStatus = func(_ context.Context, id string) (*runtimeapi.ContainerStatus, error) {
		for _, call := range client.callsByName("CreateContainer") {
			if id == call.SandboxID+"-container" {
				return &runtimeapi.ContainerStatus{
					Id: id, State: runtimeapi.ContainerState_CONTAINER_RUNNING, StartedAt: time.Now().UnixNano(),
					Labels: call.ContainerConfig.Labels, Annotations: call.ContainerConfig.Annotations,
				}, nil
			}
		}
		return nil, fmt.Errorf("unexpected container ID %q", id)
	}
	recorder := newCRILifecycleTestStreamRecorder()
	for _, executor := range service.runtimes {
		recorder.install(executor.(*criExecutor))
	}
	return recorder
}

func TestServiceStartupFailureAndPrewarmRecovery(t *testing.T) {
	t.Run("inventory failure prevents prewarm", func(t *testing.T) {
		inventoryError := errors.New("test runtime unavailable")
		client := &criLifecycleTestClient{listPodSandboxes: func(context.Context, map[string]string) ([]*runtimeapi.PodSandbox, error) {
			return nil, inventoryError
		}}
		service := newTestService(t, servicePrewarmConfig, client)
		require.ErrorIs(t, service.Startup(t.Context()), inventoryError)
		require.NoError(t, service.Close())
		require.Equal(t, []string{"ListPodSandboxes", "Close"}, client.methodNames())
	})

	t.Run("failed prewarm is retried by a command", func(t *testing.T) {
		client := &criLifecycleTestClient{}
		service := newTestService(t, servicePrewarmConfig, client)
		installServiceTestRuntime(client, service)
		failed := make(chan struct{})
		var pulls atomic.Int32
		client.pullImage = func(_ context.Context, image string) (string, error) {
			if pulls.Add(1) == 1 {
				close(failed)
				return "", errors.New("test initial pull failure")
			}
			return image, nil
		}
		require.NoError(t, service.Startup(t.Context()))
		criLifecycleTestWaitClosed(t, failed, "first prewarm pull")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		output, err := service.ExecuteCommand(ctx, `{"command":"true"}`)
		require.NoError(t, err)
		require.Contains(t, output, `"environment":"warm"`)
		require.Equal(t, 2, client.callCount("PullImage"))
		require.Equal(t, 1, client.callCount("CreateContainer"))
	})
}

func TestServiceCloseWaitsForPrewarmBeforeClosingSharedClient(t *testing.T) {
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	client := &criLifecycleTestClient{pullImage: func(ctx context.Context, _ string) (string, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		<-release
		return "", ctx.Err()
	}}
	service := newTestService(t, servicePrewarmConfig, client)
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	require.NoError(t, service.Startup(t.Context()))
	criLifecycleTestWaitClosed(t, started, "prewarm pull")

	closed := make(chan error, 1)
	go func() { closed <- service.Close() }()
	criLifecycleTestWaitClosed(t, canceled, "prewarm cancellation")
	require.Zero(t, client.callCount("Close"))
	unblock()
	require.NoError(t, criLifecycleTestWaitValue(t, closed))
	require.NoError(t, service.Close())
	require.Equal(t, 1, client.callCount("Close"))
	criExecutorTestNoWorkloadMutation(t, client)
}
