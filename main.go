package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	"github.com/hornwind/mcp-cri-shell/internal/shell"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	path := flag.String("config", "", "YAML configuration (default: host shell)")
	requireCRI := flag.Bool("require-cri", false, "refuse to start without runtime: cri")
	listen := flag.String("listen", "", "serve Streamable HTTP at a loopback IP:port instead of stdio")
	flag.Parse()
	flag.Visit(func(f *flag.Flag) {
		if f.Value.String() == "" {
			log.Fatalf("-%s requires a non-empty value", f.Name)
		}
	})
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, *path, *listen, *requireCRI)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run(ctx context.Context, path, listen string, requireCRI bool) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if requireCRI && cfg.Runtime != "cri" {
		return fmt.Errorf("--require-cri needs a configuration with runtime: cri")
	}
	if cfg.Runtime == "cri" && cfg.CRI.SeccompProfile.Type == "Unconfined" {
		log.Print("WARNING: seccomp filtering is disabled for the CRI workload")
	}
	var listener net.Listener
	var token string
	if listen != "" {
		addr, err := netip.ParseAddrPort(listen)
		if err != nil || !addr.Addr().IsLoopback() {
			return fmt.Errorf("-listen requires a loopback IP:port such as 127.0.0.1:8080")
		}
		token = os.Getenv("MCP_CRI_SHELL_TOKEN")
		if strings.TrimSpace(token) == "" {
			return fmt.Errorf("set MCP_CRI_SHELL_TOKEN for HTTP")
		}
		if err := os.Unsetenv("MCP_CRI_SHELL_TOKEN"); err != nil {
			return err
		}
		listener, err = net.Listen("tcp", listen)
		if err != nil {
			return err
		}
		defer listener.Close()
	}
	service, err := shell.NewService(cfg)
	if err != nil {
		return err
	}
	defer service.Close()
	ctx, cancel := context.WithCancel(ctx)
	server := newServer(ctx, service)
	// Image pulls can outlast the client's initialization deadline.
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		if err := service.Startup(ctx); err != nil && ctx.Err() == nil {
			log.Printf("CRI startup failed, execute_command will retry: %v", err)
		}
	}()
	defer func() {
		cancel()
		for session := range server.Sessions() {
			_ = session.Close()
		}
		<-ready
	}()
	if listener == nil {
		return server.Run(ctx, &mcp.StdioTransport{})
	}
	srv := &http.Server{
		Handler:           httpHandler(server, token),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	log.Printf("serving MCP at http://%s/mcp", listener.Addr())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			return srv.Close()
		}
		return nil
	}
}
