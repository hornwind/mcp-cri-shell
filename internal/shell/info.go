package shell

import (
	"fmt"

	"github.com/hornwind/mcp-cri-shell/internal/config"
)

const (
	shellRuntimeHost = "host"
	shellRuntimeCRI  = "cri"
)

type environmentSummary struct {
	Runtime     string `json:"runtime"`
	Description string `json:"description,omitempty"`
	Shell       string `json:"shell"`
	WorkingDir  string `json:"working_dir"`
	Image       string `json:"image,omitempty"`
}
type overviewDocument struct {
	DefaultEnvironment string                        `json:"default_environment"`
	Environments       map[string]environmentSummary `json:"environments"`
}

func overview(cfg config.Config) overviewDocument {
	entries := make(map[string]environmentSummary, len(cfg.Environments))
	for name, env := range cfg.Environments {
		summary := environmentSummary{Runtime: env.Runtime, Description: env.Description, Shell: env.Shell, WorkingDir: env.Host.WorkingDir}
		if env.Runtime == shellRuntimeCRI {
			summary.Image = env.CRI.Image
			summary.WorkingDir = env.CRI.WorkingDir
		}
		entries[name] = summary
	}
	return overviewDocument{DefaultEnvironment: cfg.DefaultEnvironment, Environments: entries}
}

type hostInfoDocument struct {
	Environment    string `json:"environment"`
	Description    string `json:"description,omitempty"`
	Runtime        string `json:"runtime"`
	Shell          string `json:"shell"`
	Timeout        string `json:"timeout"`
	MaxOutputBytes int    `json:"max_output_bytes"`
	WorkingDir     string `json:"working_dir"`
}

type criInfoDocument struct {
	Environment       string              `json:"environment"`
	Description       string              `json:"description,omitempty"`
	Runtime           string              `json:"runtime"`
	Shell             string              `json:"shell"`
	Timeout           string              `json:"timeout"`
	MaxOutputBytes    int                 `json:"max_output_bytes"`
	Image             string              `json:"image"`
	WorkingDir        string              `json:"working_dir"`
	Lifetime          string              `json:"lifetime"`
	ContainerStatus   string              `json:"container_status"`
	RecreationPending bool                `json:"recreation_pending"`
	Mounts            []mountInfoDocument `json:"mounts"`
}

type mountInfoDocument struct {
	Name      string `json:"name"`
	HostPath  string `json:"host_path,omitempty"`
	EmptyDir  bool   `json:"empty_dir,omitempty"`
	MountPath string `json:"mount_path"`
	ReadOnly  bool   `json:"read_only"`
}

func buildHostInfoDocument(effective config.ShellEffective) (hostInfoDocument, error) {
	workingDir, err := newHostExecutor(effective).resolveHostDirectory("")
	if err != nil {
		return hostInfoDocument{}, err
	}
	return hostInfoDocument{
		Environment: effective.Name, Description: effective.Description,
		Runtime:        shellRuntimeHost,
		Shell:          effective.Shell,
		Timeout:        effective.TimeoutText,
		MaxOutputBytes: effective.MaxOutputBytes,
		WorkingDir:     workingDir,
	}, nil
}

func buildCRIInfoDocument(
	effective config.ShellEffective,
	discovery criDiscovery,
) (criInfoDocument, error) {
	volumeHostPaths := make(map[string]string, len(effective.CRI.Volumes))
	for _, volume := range effective.CRI.Volumes {
		volumeHostPaths[volume.Name] = volume.HostPath.Path
	}

	mounts := make([]mountInfoDocument, 0, len(effective.CRI.VolumeMounts))
	for i, mount := range effective.CRI.VolumeMounts {
		hostPath, ok := volumeHostPaths[mount.Name]
		if !ok {
			return criInfoDocument{}, fmt.Errorf(
				"shell_info could not resolve environments.%s.cri.volumeMounts[%d].name %q to a volume under cri.volumes in that environment; fix the shell configuration and restart",
				effective.Name, i, mount.Name,
			)
		}
		mounts = append(mounts, mountInfoDocument{
			Name:      mount.Name,
			HostPath:  hostPath,
			EmptyDir:  hostPath == "",
			MountPath: mount.MountPath,
			ReadOnly:  mount.ReadOnly,
		})
	}

	return criInfoDocument{
		Environment: effective.Name, Description: effective.Description,
		Runtime:           shellRuntimeCRI,
		Shell:             effective.Shell,
		Timeout:           effective.TimeoutText,
		MaxOutputBytes:    effective.MaxOutputBytes,
		Image:             effective.CRI.Image,
		WorkingDir:        effective.CRI.WorkingDir,
		Lifetime:          effective.CRI.LifetimeText,
		ContainerStatus:   string(discovery.Status),
		RecreationPending: discovery.RecreationPending,
		Mounts:            mounts,
	}, nil
}
