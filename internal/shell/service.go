package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/hornwind/mcp-cri-shell/internal/config"
)

type executor interface {
	Execute(context.Context, Request) (Result, error)
}

type Service struct {
	cfg       config.Config
	runtimes  map[string]executor
	client    criClient
	hostPaths []criHostPath
	cancel    context.CancelFunc
	workers   sync.WaitGroup
	// Drain active calls before closing the shared runtime connection.
	calls  sync.RWMutex
	closed bool
}

func NewService(cfg config.Config) (*Service, error) {
	var client criClient
	if cfg.CRI != nil {
		var err error
		client, err = newCRIClient(cfg.CRI.RuntimeEndpoint)
		if err != nil {
			return nil, err
		}
	}
	return newService(cfg, client)
}

func newService(cfg config.Config, client criClient) (*Service, error) {
	s := &Service{cfg: cfg, client: client, runtimes: make(map[string]executor, len(cfg.Environments))}
	s.hostPaths = criHostPaths(cfg.Environments)
	for name, env := range cfg.Environments {
		switch env.Runtime {
		case shellRuntimeHost:
			s.runtimes[name] = newHostExecutor(env)
		case shellRuntimeCRI:
			e, err := newCRIExecutor(env, client, env.CRI.InstanceName, s.hostPaths)
			if err != nil {
				_ = s.Close()
				return nil, fmt.Errorf("environment %q: %w", name, err)
			}
			s.runtimes[name] = e
		default:
			_ = s.Close()
			return nil, fmt.Errorf("environment %q: unsupported runtime %q", name, env.Runtime)
		}
	}
	return s, nil
}

// Startup completes inventory and cleanup before the server accepts calls.
func (s *Service) Startup(ctx context.Context) error {
	if s.cfg.CRI == nil {
		return nil
	}
	if err := prepareCRI(ctx, s.client, s.cfg, s.hostPaths); err != nil {
		return err
	}
	ctx, s.cancel = context.WithCancel(ctx)
	for name, runtime := range s.runtimes {
		e, ok := runtime.(*criExecutor)
		if !ok || !s.cfg.Environments[name].Prewarm {
			continue
		}
		s.workers.Go(func() {
			if err := e.StartupEnsure(ctx); err != nil && ctx.Err() == nil {
				log.Printf("environment %q: prewarm failed, execute_command will retry: %v", name, err)
			}
		})
	}
	return nil
}

func (s *Service) Close() error {
	if s.cancel != nil {
		s.cancel()
	}
	s.calls.Lock()
	defer s.calls.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.workers.Wait()
	if s.client != nil {
		return s.client.Close()
	}
	return nil
}

func (s *Service) resolve(name string) (config.ShellEffective, error) {
	if name == "" || name == "default" {
		name = s.cfg.DefaultEnvironment
	}
	env, ok := s.cfg.Environments[name]
	if !ok {
		names := slices.Sorted(maps.Keys(s.cfg.Environments))
		return env, fmt.Errorf("Unknown environment %q. Available environments: %s. Default: %s.", name, strings.Join(names, ", "), s.cfg.DefaultEnvironment)
	}
	return env, nil
}

func (s *Service) ExecuteCommand(ctx context.Context, input string) (string, error) {
	args, err := decodeToolArgs("execute_command", input)
	if err != nil {
		return "", err
	}
	env, err := s.resolve(args.Environment)
	if err != nil {
		return "", err
	}
	req, err := args.validate(ctx, CommandConfig{Shell: env.Shell, DefaultTimeout: env.Timeout})
	if err != nil {
		return "", fmt.Errorf("environment %q: %w", env.Name, err)
	}
	s.calls.RLock()
	defer s.calls.RUnlock()
	if s.closed {
		return "", fmt.Errorf("environment %q: service closed", env.Name)
	}
	result, err := s.runtimes[env.Name].Execute(ctx, req)
	if err != nil {
		return "", fmt.Errorf("environment %q: %w", env.Name, err)
	}
	return result.environmentJSON(env.Name)
}

func (s *Service) ShellInfo(ctx context.Context, input string) (string, error) {
	name, err := decodeShellInfoArgs(input)
	if err != nil {
		return "", err
	}
	if name == "" {
		data, err := json.Marshal(overview(s.cfg))
		return string(data), err
	}
	env, err := s.resolve(name)
	if err != nil {
		return "", err
	}
	var document any
	if e, ok := s.runtimes[env.Name].(*criExecutor); ok {
		s.calls.RLock()
		defer s.calls.RUnlock()
		if s.closed {
			return "", fmt.Errorf("environment %q: service closed", env.Name)
		}
		document, err = buildCRIInfoDocument(env, e.Discover(ctx))
	} else {
		document, err = buildHostInfoDocument(env)
	}
	if err != nil {
		return "", fmt.Errorf("environment %q: %w", env.Name, err)
	}
	data, err := json.Marshal(document)
	return string(data), err
}
