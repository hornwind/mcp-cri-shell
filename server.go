package main

import (
	"context"
	"crypto/subtle"
	"net/http"
	"time"

	"github.com/hornwind/mcp-cri-shell/internal/shell"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newServer(lifetime context.Context, service *shell.Service) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-cri-shell", Version: "0.1.0"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "execute_command",
		Description: "Run a command in a fresh shell on the configured host or shared CRI container. Check shell_info for the runtime. Returns JSON with exit_code, stdout, stderr, duration_ms and truncated on completion, or a timeout or background result. A CRI timeout may leave the command running. Do not retry side effects blindly.",
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"command"},
			"properties": map[string]any{
				"command":    map[string]string{"type": "string", "description": "Shell command. Use background instead of a trailing &."},
				"directory":  map[string]string{"type": "string", "description": "Working directory for this call, relative to the runtime working directory or absolute."},
				"timeout":    map[string]string{"type": "string", "description": "Positive foreground duration such as 10s, up to the configured timeout."},
				"background": map[string]string{"type": "boolean", "description": "Start asynchronously and return pid and log_file. Omit timeout."},
			},
		},
	}, toolHandler(lifetime, service.ExecuteCommand))
	server.AddTool(&mcp.Tool{
		Name: "shell_info", Description: "Inspect the configured runtime, shell, working directory, limits and, for CRI, container status and mounts without creating a workload.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
	}, toolHandler(lifetime, service.ShellInfo))
	return server
}

// Pass raw arguments through so the shell validator can reject duplicate keys.
func toolHandler(lifetime context.Context, call func(context.Context, string) (string, error)) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// Stateful MCP sessions detach request cancellation from the server lifetime.
		if err := lifetime.Err(); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		args := req.Params.Arguments
		if len(args) == 0 {
			args = []byte("{}")
		}
		output, err := call(ctx, string(args))
		result := &mcp.CallToolResult{}
		if err != nil {
			result.SetError(err)
		} else {
			result.Content = []mcp.Content{&mcp.TextContent{Text: output}}
		}
		return result, nil
	}
}

func httpHandler(server *mcp.Server, token string) http.Handler {
	stream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		SessionTimeout:        30 * time.Minute,
		CrossOriginProtection: http.NewCrossOriginProtection(),
	})
	expected := []byte("Bearer " + token)
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), expected) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		stream.ServeHTTP(w, r)
	})
	return mux
}
