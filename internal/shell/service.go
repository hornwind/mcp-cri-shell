package shell

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hornwind/mcp-cri-shell/internal/config"
)

type Service struct {
	cfg     config.ShellEffective
	runtime interface {
		Execute(context.Context, Request) (Result, error)
	}
	cri *criExecutor
}

func NewService(cfg config.ShellEffective) (*Service, error) {
	s := &Service{cfg: cfg}
	switch cfg.Runtime {
	case "host":
		s.runtime = newHostExecutor(cfg)
	case "cri":
		client, err := newCRIClient(cfg.CRI.RuntimeEndpoint)
		if err != nil {
			return nil, err
		}
		s.cri, err = newCRIExecutor(cfg, client, cfg.CRI.InstanceName)
		if err != nil {
			_ = client.Close()
			return nil, err
		}
		s.runtime = s.cri
	default:
		return nil, fmt.Errorf("unsupported shell runtime %q", cfg.Runtime)
	}
	return s, nil
}

func (s *Service) Startup(ctx context.Context) error {
	if s.cri != nil {
		return s.cri.StartupEnsure(ctx)
	}
	return nil
}

func (s *Service) Close() error {
	if s.cri != nil {
		return s.cri.Close()
	}
	return nil
}

func (s *Service) ExecuteCommand(ctx context.Context, input string) (string, error) {
	req, err := ValidateExecuteCommand(ctx, input, CommandConfig{Shell: s.cfg.Shell, DefaultTimeout: s.cfg.Timeout})
	if err != nil {
		return "", err
	}
	result, err := s.runtime.Execute(ctx, req)
	if err != nil {
		return "", err
	}
	return result.JSON()
}

func (s *Service) ShellInfo(ctx context.Context, input string) (string, error) {
	if err := ValidateShellInfoArgs(input); err != nil {
		return "", err
	}
	var document any
	var err error
	if s.cri != nil {
		document, err = buildCRIInfoDocument(s.cfg, s.cri.Discover(ctx))
	} else {
		document, err = buildHostInfoDocument(s.cfg)
	}
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(document)
	return string(data), err
}
