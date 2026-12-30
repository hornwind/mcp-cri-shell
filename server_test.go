package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	"github.com/hornwind/mcp-cri-shell/internal/shell"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

type bearerTransport struct{ http.RoundTripper }

func (b bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer test-token")
	return b.RoundTripper.RoundTrip(r)
}

func TestStreamableHTTP(t *testing.T) {
	cfg, err := config.Load("")
	require.NoError(t, err)
	require.Equal(t, "host", cfg.DefaultEnvironment)
	require.Equal(t, "host", cfg.Environments["host"].Runtime)
	service, err := shell.NewService(cfg)
	require.NoError(t, err)
	defer service.Close()
	server := httptest.NewServer(httpHandler(newServer(t.Context(), service), "test-token"))
	defer server.Close()
	endpoint := server.URL + "/mcp"
	for _, auth := range []string{"", "Bearer wrong"} {
		req, err := http.NewRequest(http.MethodPost, endpoint, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", auth)
		resp, err := server.Client().Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearerTransport{server.Client().Transport}}}, nil)
	require.NoError(t, err)
	defer session.Close()
	require.NotEmpty(t, session.InitializeResult().ServerInfo.Version)
	require.Equal(t, buildVersion(), session.InitializeResult().ServerInfo.Version)
	tools, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, tools.Tools, 2)
	info, isError := callToolText(t, ctx, session, "shell_info", nil)
	require.False(t, isError)
	require.Equal(t, "host", decodeToolDocument(t, info)["default_environment"])
	output, isError := callToolText(t, ctx, session, "execute_command", json.RawMessage(`{"command":"printf ok; printf problem >&2; exit 7"}`))
	require.False(t, isError)
	result := decodeToolDocument(t, output)
	require.Equal(t, "host", result["environment"])
	require.Equal(t, "ok", result["stdout"])
	require.Equal(t, "problem", result["stderr"])
	require.Equal(t, float64(7), result["exit_code"])
	invalid, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "execute_command", Arguments: map[string]any{"command": "true", "runtime": "host"}})
	require.NoError(t, err)
	require.True(t, invalid.IsError)
}

func callToolText(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	require.Len(t, result.Content, 1)
	content, ok := result.Content[0].(*mcp.TextContent)
	require.True(t, ok, "%T", result.Content[0])
	return content.Text, result.IsError
}

func decodeToolDocument(t *testing.T, output string) map[string]any {
	t.Helper()
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &doc))
	return doc
}

func writeServerTestConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	return path
}

func connectTestMCP(t *testing.T, cfg config.Config) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	service, err := shell.NewService(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := newServer(t.Context(), service)
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestEnvironmentToolDefinitionsAreStatic(t *testing.T) {
	host, err := config.Load("")
	require.NoError(t, err)
	mixed, err := config.Load(writeServerTestConfig(t, `
defaultEnvironment: development
cri: {instanceName: registration-test}
environments:
  development:
    runtime: cri
    description: private project description
    cri: {image: example/shell:test}
  local: {runtime: host}
`))
	require.NoError(t, err)

	hostTools, err := connectTestMCP(t, host).ListTools(t.Context(), nil)
	require.NoError(t, err)
	mixedTools, err := connectTestMCP(t, mixed).ListTools(t.Context(), nil)
	require.NoError(t, err)
	require.Equal(t, hostTools.Tools, mixedTools.Tools)
	require.Len(t, mixedTools.Tools, 2)

	for _, tool := range mixedTools.Tools {
		schema := tool.InputSchema.(map[string]any)
		properties := schema["properties"].(map[string]any)
		selector := properties["environment"].(map[string]any)
		require.Equal(t, "object", schema["type"])
		require.Equal(t, false, schema["additionalProperties"])
		require.Equal(t, "string", selector["type"])
		require.NotContains(t, selector, "enum")
		require.Contains(t, selector["description"], "default")
		require.NotContains(t, strings.ToLower(tool.Description+" "+selector["description"].(string)), "cri")
		if tool.Name == "shell_info" {
			require.True(t, tool.Annotations.ReadOnlyHint)
			require.Len(t, properties, 1)
			require.NotContains(t, schema, "required")
		} else {
			require.Equal(t, "execute_command", tool.Name)
			require.Len(t, properties, 5)
			require.Equal(t, []any{"command"}, schema["required"])
		}
	}
}

func TestEnvironmentToolRouting(t *testing.T) {
	workDir := t.TempDir()
	t.Setenv("TMPDIR", t.TempDir())
	cfg, err := config.Load(writeServerTestConfig(t, fmt.Sprintf(`
defaultEnvironment: zinc
environments:
  zinc:
    runtime: host
    host:
      workingDir: %q
      env: [{name: SHELL_TEST_ENV, value: zinc}]
  amber:
    runtime: host
    shell: sh
    description: Limited local shell
    timeout: 1s
    maxOutputBytes: 4
    host:
      workingDir: %q
      env: [{name: SHELL_TEST_ENV, value: ambr}]
`, workDir, workDir)))
	require.NoError(t, err)
	session := connectTestMCP(t, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	call := func(name, args string) map[string]any {
		t.Helper()
		output, isError := callToolText(t, ctx, session, name, json.RawMessage(args))
		require.False(t, isError, "%s", output)
		return decodeToolDocument(t, output)
	}
	for _, args := range []string{`{}`, `{"environment":""}`} {
		require.Equal(t, map[string]any{
			"default_environment": "zinc",
			"environments": map[string]any{
				"zinc":  map[string]any{"runtime": "host", "shell": "bash", "working_dir": workDir},
				"amber": map[string]any{"runtime": "host", "shell": "sh", "working_dir": workDir, "description": "Limited local shell"},
			},
		}, call("shell_info", args))
	}
	for _, selector := range []string{"default", "zinc"} {
		require.Equal(t, map[string]any{
			"environment": "zinc", "runtime": "host", "shell": "bash", "working_dir": workDir,
			"timeout": "60s", "max_output_bytes": float64(32768),
		}, call("shell_info", fmt.Sprintf(`{"environment":%q}`, selector)))
	}
	require.Equal(t, map[string]any{
		"environment": "amber", "runtime": "host", "shell": "sh", "working_dir": workDir,
		"description": "Limited local shell", "timeout": "1s", "max_output_bytes": float64(4),
	}, call("shell_info", `{"environment":"amber"}`))

	for _, fields := range []string{"", `,"environment":""`, `,"environment":"default"`, `,"environment":"zinc"`} {
		result := call("execute_command", `{"command":"[[ 1 == 1 ]] && printf %s \"$SHELL_TEST_ENV\""`+fields+`}`)
		require.Equal(t, "zinc", result["environment"])
		require.Equal(t, "completed", result["status"])
		require.Equal(t, "zinc", result["stdout"])
	}
	result := call("execute_command", `{"command":"printf %s \"$SHELL_TEST_ENV\"","environment":"amber"}`)
	require.Equal(t, "amber", result["environment"])
	require.Equal(t, "ambr", result["stdout"])
	result = call("execute_command", `{"command":"printf abcdefgh","environment":"amber"}`)
	require.Equal(t, true, result["truncated"])
	require.Equal(t, false, call("execute_command", `{"command":"printf abcdefgh"}`)["truncated"])

	result = call("execute_command", `{"command":"sleep 10","environment":"amber","timeout":"10ms"}`)
	require.Equal(t, "timeout", result["status"])
	require.Equal(t, "amber", result["environment"])
	require.NotContains(t, result, "exit_code")
	result = call("execute_command", `{"command":"printf done","environment":"amber","background":true}`)
	require.Equal(t, "started", result["status"])
	require.Equal(t, "amber", result["environment"])
	require.Positive(t, result["pid"].(float64))
	require.FileExists(t, result["log_file"].(string))

	for _, test := range []struct {
		args string
		want string
	}{
		{`{"command":"[[ 1 == 1 ]]","environment":"amber"}`, "POSIX"},
		{`{"command":"true","environment":"amber","timeout":"2s"}`, "timeout"},
		{`{"command":"true","environment":"amber","timeout":"100ms","background":true}`, "background"},
		{`{"command":"true &","environment":"amber"}`, "background"},
		{`{"command":"true","environment":"amber","directory":"does-not-exist"}`, "does-not-exist"},
	} {
		output, isError := callToolText(t, ctx, session, "execute_command", json.RawMessage(test.args))
		require.True(t, isError, "%s", test.args)
		require.Contains(t, output, `environment "amber"`)
		require.Contains(t, output, test.want)
	}

	for _, selector := range []string{"host", "AMBER", " amber"} {
		want := fmt.Sprintf("Unknown environment %q. Available environments: amber, zinc. Default: zinc.", selector)
		execution, isError := callToolText(t, ctx, session, "execute_command", json.RawMessage(fmt.Sprintf(`{"command":"printf no > fallback","environment":%q}`, selector)))
		require.True(t, isError)
		require.Equal(t, want, execution)
		inspection, isError := callToolText(t, ctx, session, "shell_info", json.RawMessage(fmt.Sprintf(`{"environment":%q}`, selector)))
		require.True(t, isError)
		require.Equal(t, want, inspection)
	}
	require.NoFileExists(t, filepath.Join(workDir, "fallback"))

	for _, tool := range []string{"execute_command", "shell_info"} {
		prefix := ""
		if tool == "execute_command" {
			prefix = `"command":"true",`
		}
		for _, invalid := range []string{
			`"environment":null`, `"environment":1`, `"Environment":"amber"`, `"environment":"amber","environment":"zinc"`,
		} {
			output, isError := callToolText(t, ctx, session, tool, json.RawMessage("{"+prefix+invalid+"}"))
			require.True(t, isError, "%s accepted %s", tool, invalid)
			require.Contains(t, output, "environment")
		}
	}
}

func TestHTTPRequiresLocalAddressAndToken(t *testing.T) {
	t.Setenv("MCP_CRI_SHELL_TOKEN", "")
	require.ErrorContains(t, run(t.Context(), "", "0.0.0.0:8080", false), "loopback")
	require.ErrorContains(t, run(t.Context(), "", "127.0.0.1:8080", false), "MCP_CRI_SHELL_TOKEN")
}

func TestRequireCRI(t *testing.T) {
	for _, path := range []string{"", "examples/host.yaml"} {
		require.ErrorContains(t, run(t.Context(), path, "", true), "--require-cri")
	}
}

type testRuntimeInventory struct {
	runtimeapi.UnimplementedRuntimeServiceServer
	calls atomic.Int32
}

func (s *testRuntimeInventory) ListPodSandbox(context.Context, *runtimeapi.ListPodSandboxRequest) (*runtimeapi.ListPodSandboxResponse, error) {
	s.calls.Add(1)
	return nil, status.Error(codes.PermissionDenied, "test inventory denied")
}

func TestTransportAndGuardPrecedeCRIStartup(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "cri.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	defer listener.Close()
	runtime := &testRuntimeInventory{}
	grpcServer := grpc.NewServer()
	runtimeapi.RegisterRuntimeServiceServer(grpcServer, runtime)
	defer grpcServer.Stop()
	go func() { _ = grpcServer.Serve(listener) }()

	base := fmt.Sprintf(`
defaultEnvironment: development
cri: {instanceName: startup-test, runtimeEndpoint: %q, pruneUnconfiguredEnvironments: true}
environments:
  development:
    runtime: cri
    cri: {image: example/shell:test, prewarm: true}
`, "unix://"+socket)
	mixed := writeServerTestConfig(t, base+"  local: {runtime: host}\n")
	criOnly := writeServerTestConfig(t, base)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	require.ErrorContains(t, run(ctx, mixed, "", true), `host environment "local"`)
	t.Run("invalid stdio", func(t *testing.T) {
		stdin, stdout := os.Stdin, os.Stdout
		defer func() { os.Stdin, os.Stdout = stdin, stdout }()
		read, write, err := os.Pipe()
		require.NoError(t, err)
		defer write.Close()
		pathOnly, err := os.OpenFile(criOnly, unix.O_PATH, 0)
		require.NoError(t, err)
		defer pathOnly.Close()
		os.Stdin, os.Stdout = pathOnly, write
		require.ErrorContains(t, run(ctx, criOnly, "", true), "stdin")
		os.Stdin, os.Stdout = write, read
		require.ErrorContains(t, run(ctx, criOnly, "", true), "stdin")
		os.Stdin = read
		require.ErrorContains(t, run(ctx, criOnly, "", true), "stdout")
		require.NoError(t, read.Close())
		require.ErrorContains(t, run(ctx, criOnly, "", true), "stdin")
	})
	t.Setenv("MCP_CRI_SHELL_TOKEN", "")
	require.ErrorContains(t, run(ctx, criOnly, "0.0.0.0:0", true), "loopback")
	require.ErrorContains(t, run(ctx, criOnly, "127.0.0.1:0", true), "MCP_CRI_SHELL_TOKEN")

	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer occupied.Close()
	t.Setenv("MCP_CRI_SHELL_TOKEN", "test-token")
	require.ErrorContains(t, run(ctx, criOnly, occupied.Addr().String(), true), "bind")
	require.Zero(t, runtime.calls.Load())

	t.Setenv("MCP_CRI_SHELL_TOKEN", "test-token")
	require.ErrorContains(t, run(ctx, criOnly, "127.0.0.1:0", true), "inventory")
	require.EqualValues(t, 1, runtime.calls.Load())
}

func TestExampleConfigs(t *testing.T) {
	for example, runtime := range map[string]string{"host": "host", "cri": "cri", "cri-hardened": "cri"} {
		t.Run(example, func(t *testing.T) {
			cfg, err := config.Load("examples/" + example + ".yaml")
			require.NoError(t, err)
			require.Equal(t, runtime, cfg.Environments[cfg.DefaultEnvironment].Runtime)
		})
	}
}

func TestShutdownCancelsDetachedToolCall(t *testing.T) {
	lifetime, stop := context.WithCancel(t.Context())
	defer stop()
	handler := toolHandler(lifetime, func(ctx context.Context, _ string) (string, error) {
		stop()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
			t.Fatal("tool call outlived server shutdown")
		}
		return "", nil
	})
	result, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}})
	require.NoError(t, err)
	require.True(t, result.IsError)
}
