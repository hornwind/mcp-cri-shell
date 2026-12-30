package main

import (
	"context"
	"crypto/subtle"
	"net/http"
	"time"

	"github.com/hornwind/mcp-cri-shell/internal/shell"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const executeCommandToolDescription = `Run a shell command in the selected execution environment. Use shell_info to discover available environments and inspect their shells, working directories, mounts, and execution limits.

Each call starts a fresh shell. Changes to the working directory and shell variables do not persist across calls. Files and processes may be shared with other users or sessions. Avoid interfering with unrelated work.

Completed foreground commands return an exit code, stdout, and stderr. A nonzero exit code still indicates that the command finished. Large output is truncated. Redirect it to a file when you need the full output.

A timeout does not guarantee that the command stopped. Check for running processes and existing side effects before retrying.

Use background: true instead of a trailing & for asynchronous execution. The result contains a PID and the path to a temporary combined log file. Check progress in the same environment. There are no completion notifications. Manage background processes and their logs manually. The foreground timeout does not apply to background commands.`

const shellInfoToolDescription = `List available execution environments or inspect a specific environment.

Omit environment or pass an empty string to list all available environments and identify the default. Pass "default" to inspect the default environment, or a specific name to inspect that environment.

Detailed information includes the shell, working directory, execution limits, and, where applicable, container status and mounted directories.

Inspection does not start commands or create containers.`

func newServer(lifetime context.Context, service *shell.Service) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-cri-shell", Version: buildVersion()}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "execute_command",
		Description: executeCommandToolDescription,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"command"},
			"properties": map[string]any{
				"environment": map[string]string{"type": "string", "description": "Environment in which to execute the command. Omit, pass an empty string, or use \"default\" to select the configured default environment. Use shell_info with no arguments to discover available environments and their capabilities."},
				"command":     map[string]string{"type": "string", "description": "Shell command. Use background instead of a trailing &."},
				"directory":   map[string]string{"type": "string", "description": "Working directory for this call, relative to the runtime working directory or absolute."},
				"timeout":     map[string]string{"type": "string", "description": "Positive foreground duration such as 10s, up to the configured timeout."},
				"background":  map[string]string{"type": "boolean", "description": "Start asynchronously and return pid and log_file. Omit timeout."},
			},
		},
	}, toolHandler(lifetime, service.ExecuteCommand))
	server.AddTool(&mcp.Tool{
		Name:        "shell_info",
		Description: shellInfoToolDescription,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				"environment": map[string]string{"type": "string", "description": "Environment name to inspect. Omit or pass an empty string to list all available environments and identify the default. Pass \"default\" to inspect the default environment, or a specific name to inspect that environment."},
			},
		},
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
