package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	"github.com/hornwind/mcp-cri-shell/internal/shell"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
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
	require.Equal(t, "host", cfg.Runtime)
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
	tools, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, tools.Tools, 2)
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, err)
		require.False(t, result.IsError, "%v", result.Content)
		var doc map[string]any
		require.NoError(t, json.Unmarshal([]byte(result.Content[0].(*mcp.TextContent).Text), &doc))
		return doc
	}
	require.Equal(t, "host", call("shell_info", map[string]any{})["runtime"])
	result := call("execute_command", map[string]any{"command": "printf ok; printf problem >&2; exit 7"})
	require.Equal(t, "ok", result["stdout"])
	require.Equal(t, "problem", result["stderr"])
	require.Equal(t, float64(7), result["exit_code"])
	invalid, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "execute_command", Arguments: map[string]any{"command": "true", "runtime": "host"}})
	require.NoError(t, err)
	require.True(t, invalid.IsError)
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

func TestExampleConfigs(t *testing.T) {
	for example, runtime := range map[string]string{"host": "host", "cri": "cri", "cri-hardened": "cri"} {
		t.Run(example, func(t *testing.T) {
			cfg, err := config.Load("examples/" + example + ".yaml")
			require.NoError(t, err)
			require.Equal(t, runtime, cfg.Runtime)
			if runtime == "cri" {
				cfg.CRI.RuntimeEndpoint = "unix://" + t.TempDir() + "/missing.sock"
			}
			service, err := shell.NewService(cfg)
			require.NoError(t, err)
			defer service.Close()
			if runtime == "cri" {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				output, err := service.ExecuteCommand(ctx, `{"command":"printf unexpected-host"}`)
				require.Error(t, err)
				require.Empty(t, output)
			}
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
