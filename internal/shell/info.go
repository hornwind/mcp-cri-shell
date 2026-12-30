package shell

import (
	"fmt"

	"github.com/hornwind/mcp-cri-shell/internal/config"
)

const (
	shellRuntimeHost = "host"
	shellRuntimeCRI  = "cri"
)

type hostInfoDocument struct {
	Runtime        string `json:"runtime"`
	Shell          string `json:"shell"`
	Timeout        string `json:"timeout"`
	MaxOutputBytes int    `json:"max_output_bytes"`
	WorkingDir     string `json:"working_dir"`
}

type criInfoDocument struct {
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
	HostPath  string `json:"hostPath,omitempty"`
	EmptyDir  bool   `json:"emptyDir,omitempty"`
	MountPath string `json:"mountPath"`
	ReadOnly  bool   `json:"readOnly"`
}

func buildHostInfoDocument(effective config.ShellEffective) (hostInfoDocument, error) {
	workingDir, err := newHostExecutor(effective).resolveHostDirectory("")
	if err != nil {
		return hostInfoDocument{}, err
	}
	return hostInfoDocument{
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
				"shell_info could not resolve cri.volumeMounts[%d].name %q to a volume under cri.volumes; fix the shell configuration and restart",
				i, mount.Name,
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
