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
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	"github.com/hornwind/mcp-cri-shell/internal/shell"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/unix"
)

var version string

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "dev"
}

func main() {
	showVersion := flag.Bool("version", false, "print the server version and exit")
	path := flag.String("config", "", "YAML configuration (default: host shell)")
	requireCRI := flag.Bool("require-cri", false, "require runtime: cri in every environment")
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
	if *showVersion {
		fmt.Println(buildVersion())
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, *path, *listen, *requireCRI)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

// The SDK wraps stdio without checking it. Reject unusable descriptors before prune.
func checkStdio() error {
	for _, stream := range []struct {
		name         string
		file         *os.File
		requiredMode int
	}{{"stdin", os.Stdin, unix.O_RDONLY}, {"stdout", os.Stdout, unix.O_WRONLY}} {
		info, err := stream.file.Stat()
		if err != nil {
			return fmt.Errorf("check %s: %w", stream.name, err)
		}
		flags, err := unix.FcntlInt(stream.file.Fd(), unix.F_GETFL, 0)
		if err != nil {
			return fmt.Errorf("check %s: %w", stream.name, err)
		}
		mode := flags & unix.O_ACCMODE
		if info.IsDir() || flags&unix.O_PATH != 0 || (mode != unix.O_RDWR && mode != stream.requiredMode) {
			return fmt.Errorf("invalid %s for MCP stdio", stream.name)
		}
	}
	return nil
}

func run(ctx context.Context, path, listen string, requireCRI bool) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	for name, env := range cfg.Environments {
		if requireCRI && env.Runtime != "cri" {
			return fmt.Errorf("--require-cri requires runtime: cri for every environment (found host environment %q)", name)
		}
		if env.Runtime == "cri" && env.CRI.SeccompProfile.Type == "Unconfined" {
			log.Printf("WARNING: seccomp filtering is disabled for environment %q", name)
		}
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
	} else if err := checkStdio(); err != nil {
		return err
	}
	service, err := shell.NewService(cfg)
	if err != nil {
		return err
	}
	defer service.Close()
	ctx, cancel := context.WithCancel(ctx)
	server := newServer(ctx, service)
	if err := service.Startup(ctx); err != nil {
		cancel()
		return err
	}
	defer func() {
		cancel()
		for session := range server.Sessions() {
			_ = session.Close()
		}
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
