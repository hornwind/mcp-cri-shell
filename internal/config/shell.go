package config

import (
	"fmt"
	"math"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	shellRuntimeCRI  = "cri"
	shellRuntimeHost = "host"

	shellNameSH   = "sh"
	shellNameBash = "bash"
	shellNameZsh  = "zsh"

	shellConflictPolicyError    = "Error"
	shellConflictPolicyRecreate = "Recreate"

	shellImagePullIfNotPresent = "IfNotPresent"
	shellImagePullAlways       = "Always"
	shellImagePullNever        = "Never"

	shellHostPathDirectory         = "Directory"
	shellHostPathDirectoryOrCreate = "DirectoryOrCreate"

	defaultShellRuntime         = shellRuntimeHost
	defaultShellName            = shellNameBash
	defaultShellTimeoutText     = "60s"
	defaultShellMaxOutputBytes  = 32768
	defaultShellCRIEndpoint     = "unix:///run/cri-dockerd.sock"
	defaultShellCRILifetimeText = "0"
	defaultShellCRIConflict     = shellConflictPolicyError
	defaultShellCRIPullPolicy   = shellImagePullIfNotPresent
	defaultShellCRICPU          = "1000m"
	defaultShellCRIMemory       = "1Gi"
	shellSeccompRuntimeDefault  = "RuntimeDefault"
	shellSeccompLocalhost       = "Localhost"
	shellSeccompUnconfined      = "Unconfined"
)

var (
	defaultShellInheritEnv     = []string{"PATH", "HOME", "LANG", "USER", "TZ"}
	defaultShellDropCapability = []string{"ALL"}

	shellInstanceLabelValueRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,61}[A-Za-z0-9])?$`)
)

// ShellEnvVar is a static environment entry. Names are non-empty and contain
// no '=' or NUL; values contain no NUL and are never expanded.
type ShellEnvVar struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

// ShellHostPath is a named hostPath volume source. Type is Directory or
// DirectoryOrCreate.
type ShellHostPath struct {
	Path string `yaml:"path"`
	Type string `yaml:"type"`
}

// ShellEmptyDir is an emptyDir volume source with no configurable options.
type ShellEmptyDir struct{}

// ShellVolume is a named hostPath or emptyDir volume referenced by mounts.
type ShellVolume struct {
	Name     string         `yaml:"name"`
	HostPath ShellHostPath  `yaml:"hostPath"`
	EmptyDir *ShellEmptyDir `yaml:"emptyDir"`
}

// ShellVolumeMount mounts a named volume into the workload container.
type ShellVolumeMount struct {
	Name      string `yaml:"name"`
	MountPath string `yaml:"mountPath"`
	ReadOnly  bool   `yaml:"readOnly"`
}

// ShellHostEffective is the normalized host-runtime configuration.
type ShellHostEffective struct {
	InheritEnv []string
	Env        []ShellEnvVar
	WorkingDir string
}

// ShellCRIEffective is the normalized CRI-runtime configuration.
type ShellCRIEffective struct {
	RuntimeEndpoint          string
	InstanceName             string
	Lifetime                 time.Duration
	LifetimeText             string
	ConflictPolicy           string
	Image                    string
	ImagePullPolicy          string
	Command                  []string
	Args                     []string
	WorkingDir               string
	Env                      []ShellEnvVar
	CPULimitMillis           int64
	MemoryLimitBytes         int64
	RunAsUser                *int64
	RunAsGroup               *int64
	AllowPrivilegeEscalation bool
	ReadOnlyRootFilesystem   bool
	DropCapabilities         []string
	SeccompProfile           ShellSeccompProfile
	EmptyDirRoot             string
	Volumes                  []ShellVolume
	VolumeMounts             []ShellVolumeMount
}

// ShellSeccompProfile selects the container's seccomp policy.
type ShellSeccompProfile struct {
	Type             string `yaml:"type"`
	LocalhostProfile string `yaml:"localhostProfile"`
}

// ShellEffective is the normalized shell configuration snapshot consumed by
// the shell tool package.
type ShellEffective struct {
	Runtime        string
	Shell          string
	Timeout        time.Duration
	TimeoutText    string
	MaxOutputBytes int
	Host           ShellHostEffective
	CRI            ShellCRIEffective
}

// ShellConfig is the flat YAML configuration for the shell runtime. Nil pointer fields
// mean a key was omitted and defaults apply; a non-nil pointer to an empty slice
// or zero value is an explicit operator setting.
type ShellConfig struct {
	Runtime        string          `yaml:"runtime"`
	Shell          string          `yaml:"shell"`
	Timeout        string          `yaml:"timeout"`
	MaxOutputBytes int             `yaml:"max_output_bytes"`
	Host           ShellHostConfig `yaml:"host"`
	CRI            ShellCRIConfig  `yaml:"cri"`
}

// ShellHostConfig is the raw host-runtime block. A nil InheritEnv uses the
// default five variable names; a non-nil pointer (including an empty slice)
// is an explicit list.
type ShellHostConfig struct {
	InheritEnv *[]string     `yaml:"inheritEnv"`
	Env        []ShellEnvVar `yaml:"env"`
	WorkingDir string        `yaml:"workingDir"`
}

// ShellCRIConfig is the raw CRI-runtime block using Kubernetes-style keys.
type ShellCRIConfig struct {
	RuntimeEndpoint string                     `yaml:"runtimeEndpoint"`
	InstanceName    string                     `yaml:"instanceName"`
	EmptyDirRoot    string                     `yaml:"emptyDirRoot"`
	Lifetime        string                     `yaml:"lifetime"`
	ConflictPolicy  string                     `yaml:"conflictPolicy"`
	Image           string                     `yaml:"image"`
	ImagePullPolicy string                     `yaml:"imagePullPolicy"`
	Command         []string                   `yaml:"command"`
	Args            []string                   `yaml:"args"`
	WorkingDir      string                     `yaml:"workingDir"`
	Env             []ShellEnvVar              `yaml:"env"`
	Resources       ShellResourcesConfig       `yaml:"resources"`
	SecurityContext ShellSecurityContextConfig `yaml:"securityContext"`
	Volumes         []ShellVolume              `yaml:"volumes"`
	VolumeMounts    []ShellVolumeMount         `yaml:"volumeMounts"`
}

// ShellResourcesConfig holds the supported resource limit subset.
type ShellResourcesConfig struct {
	Limits ShellResourceLimitsConfig `yaml:"limits"`
}

// ShellResourceLimitsConfig holds CPU and memory quantities. Nil pointers use
// the defaults; non-nil pointers are explicit quantities, including "0" to
// disable a limit.
type ShellResourceLimitsConfig struct {
	CPU    *string `yaml:"cpu"`
	Memory *string `yaml:"memory"`
}

// ShellSecurityContextConfig holds the supported security context subset.
type ShellSecurityContextConfig struct {
	RunAsUser                *int64                  `yaml:"runAsUser"`
	RunAsGroup               *int64                  `yaml:"runAsGroup"`
	AllowPrivilegeEscalation bool                    `yaml:"allowPrivilegeEscalation"`
	ReadOnlyRootFilesystem   bool                    `yaml:"readOnlyRootFilesystem"`
	Capabilities             ShellCapabilitiesConfig `yaml:"capabilities"`
	SeccompProfile           *ShellSeccompProfile    `yaml:"seccompProfile"`
}

// ShellCapabilitiesConfig holds capability drops. A nil Drop uses the default
// ["ALL"]; a non-nil pointer (including an empty slice) is an explicit list.
type ShellCapabilitiesConfig struct {
	Drop *[]string `yaml:"drop"`
}

// DefaultShellConfig returns the raw shell configuration populated with all
// documented defaults, including nil-presence defaults materialized on valid
// pointer targets. Callers can copy it, set fields, and pass it to Effective.
func DefaultShellConfig() ShellConfig {
	inheritEnv := cloneShellSlice(defaultShellInheritEnv)
	cpu := defaultShellCRICPU
	memory := defaultShellCRIMemory
	drop := cloneShellSlice(defaultShellDropCapability)
	seccompProfile := &ShellSeccompProfile{Type: shellSeccompRuntimeDefault}
	return ShellConfig{
		Runtime:        defaultShellRuntime,
		Shell:          defaultShellName,
		Timeout:        defaultShellTimeoutText,
		MaxOutputBytes: defaultShellMaxOutputBytes,
		Host: ShellHostConfig{
			InheritEnv: &inheritEnv,
			Env:        []ShellEnvVar{},
			WorkingDir: "",
		},
		CRI: ShellCRIConfig{
			RuntimeEndpoint: defaultShellCRIEndpoint,
			InstanceName:    "default",
			EmptyDirRoot:    "",
			Lifetime:        defaultShellCRILifetimeText,
			ConflictPolicy:  defaultShellCRIConflict,
			Image:           "",
			ImagePullPolicy: defaultShellCRIPullPolicy,
			Command:         []string{},
			Args:            []string{},
			WorkingDir:      "",
			Env:             []ShellEnvVar{},
			Resources: ShellResourcesConfig{
				Limits: ShellResourceLimitsConfig{
					CPU:    &cpu,
					Memory: &memory,
				},
			},
			SecurityContext: ShellSecurityContextConfig{
				RunAsUser:                nil,
				RunAsGroup:               nil,
				AllowPrivilegeEscalation: false,
				ReadOnlyRootFilesystem:   false,
				Capabilities: ShellCapabilitiesConfig{
					Drop: &drop,
				},
				SeccompProfile: seccompProfile,
			},
			Volumes:      []ShellVolume{},
			VolumeMounts: []ShellVolumeMount{},
		},
	}
}

// Effective resolves defaults and presence distinctions into a normalized
// snapshot. Only the selected runtime's duration and
// resource quantities are resolved; malformed unselected runtime values do
// not fail. It returns an error when a configured duration or resource
// quantity cannot be resolved.
func (s *ShellConfig) Effective() (ShellEffective, error) {
	effective := ShellEffective{
		Runtime:        s.Runtime,
		Shell:          s.Shell,
		MaxOutputBytes: s.MaxOutputBytes,
	}
	if effective.Runtime == "" {
		effective.Runtime = defaultShellRuntime
	}
	if effective.Shell == "" {
		effective.Shell = defaultShellName
	}
	if effective.MaxOutputBytes == 0 {
		effective.MaxOutputBytes = defaultShellMaxOutputBytes
	}

	timeoutText := s.Timeout
	if timeoutText == "" {
		timeoutText = defaultShellTimeoutText
	}
	timeout, err := time.ParseDuration(timeoutText)
	if err != nil {
		return ShellEffective{}, fmt.Errorf(
			"timeout must be a valid Go duration such as %q, got %q: %v",
			defaultShellTimeoutText, timeoutText, err,
		)
	}
	effective.Timeout = timeout
	effective.TimeoutText = timeoutText

	effective.Host = ShellHostEffective{
		Env:        cloneShellSlice(s.Host.Env),
		WorkingDir: s.Host.WorkingDir,
	}
	if s.Host.InheritEnv == nil {
		effective.Host.InheritEnv = cloneShellSlice(defaultShellInheritEnv)
	} else {
		effective.Host.InheritEnv = cloneShellSlice(*s.Host.InheritEnv)
	}

	cri := ShellCRIEffective{
		RuntimeEndpoint:          s.CRI.RuntimeEndpoint,
		InstanceName:             s.CRI.InstanceName,
		EmptyDirRoot:             s.CRI.EmptyDirRoot,
		ConflictPolicy:           s.CRI.ConflictPolicy,
		Image:                    s.CRI.Image,
		ImagePullPolicy:          s.CRI.ImagePullPolicy,
		Command:                  cloneShellSlice(s.CRI.Command),
		Args:                     cloneShellSlice(s.CRI.Args),
		WorkingDir:               s.CRI.WorkingDir,
		Env:                      cloneShellSlice(s.CRI.Env),
		AllowPrivilegeEscalation: s.CRI.SecurityContext.AllowPrivilegeEscalation,
		ReadOnlyRootFilesystem:   s.CRI.SecurityContext.ReadOnlyRootFilesystem,
		RunAsUser:                cloneShellInt64(s.CRI.SecurityContext.RunAsUser),
		RunAsGroup:               cloneShellInt64(s.CRI.SecurityContext.RunAsGroup),
		Volumes:                  cloneShellSlice(s.CRI.Volumes),
		VolumeMounts:             cloneShellSlice(s.CRI.VolumeMounts),
	}
	cri.SeccompProfile.Type = shellSeccompRuntimeDefault
	if s.CRI.SecurityContext.SeccompProfile != nil {
		cri.SeccompProfile = *s.CRI.SecurityContext.SeccompProfile
	}
	if cri.InstanceName == "" {
		cri.InstanceName = "default"
	}
	if cri.RuntimeEndpoint == "" {
		cri.RuntimeEndpoint = defaultShellCRIEndpoint
	}
	if cri.ConflictPolicy == "" {
		cri.ConflictPolicy = defaultShellCRIConflict
	}
	if cri.ImagePullPolicy == "" {
		cri.ImagePullPolicy = defaultShellCRIPullPolicy
	}

	if effective.Runtime == shellRuntimeCRI {
		lifetimeText := s.CRI.Lifetime
		if lifetimeText == "" {
			lifetimeText = defaultShellCRILifetimeText
		}
		lifetime, err := time.ParseDuration(lifetimeText)
		if err != nil {
			return ShellEffective{}, fmt.Errorf(
				"cri.lifetime must be a valid Go duration such as %q, got %q: %v",
				defaultShellCRILifetimeText, lifetimeText, err,
			)
		}
		cri.Lifetime = lifetime
		cri.LifetimeText = lifetimeText

		cpuText := defaultShellCRICPU
		if s.CRI.Resources.Limits.CPU != nil {
			cpuText = *s.CRI.Resources.Limits.CPU
		}
		cpuQuantity, err := resource.ParseQuantity(cpuText)
		if err != nil {
			return ShellEffective{}, fmt.Errorf(
				"cri.resources.limits.cpu must be a valid Kubernetes quantity such as %q or %q, got %q: %v",
				defaultShellCRICPU, "0", cpuText, err,
			)
		}
		cpuMillis, ok := shellCPUMillis(&cpuQuantity)
		if !ok {
			return ShellEffective{}, shellQuantityRangeError("cri.resources.limits.cpu", cpuText, "milli-CPU units")
		}
		cri.CPULimitMillis = cpuMillis

		memoryText := defaultShellCRIMemory
		if s.CRI.Resources.Limits.Memory != nil {
			memoryText = *s.CRI.Resources.Limits.Memory
		}
		memoryQuantity, err := resource.ParseQuantity(memoryText)
		if err != nil {
			return ShellEffective{}, fmt.Errorf(
				"cri.resources.limits.memory must be a valid Kubernetes quantity such as %q or %q, got %q: %v",
				defaultShellCRIMemory, "0", memoryText, err,
			)
		}
		memoryBytes, ok := shellMemoryBytes(&memoryQuantity)
		if !ok {
			return ShellEffective{}, shellQuantityRangeError("cri.resources.limits.memory", memoryText, "bytes")
		}
		cri.MemoryLimitBytes = memoryBytes
	}

	if s.CRI.SecurityContext.Capabilities.Drop == nil {
		cri.DropCapabilities = cloneShellSlice(defaultShellDropCapability)
	} else {
		cri.DropCapabilities = cloneShellSlice(*s.CRI.SecurityContext.Capabilities.Drop)
	}

	effective.CRI = cri
	return effective, nil
}

// validate checks common settings and only the selected runtime block.
func (s *ShellConfig) validate() error {
	switch s.Runtime {
	case shellRuntimeCRI, shellRuntimeHost:
	default:
		return fmt.Errorf(
			"runtime must be %q or %q, got %q",
			shellRuntimeCRI, shellRuntimeHost, s.Runtime,
		)
	}
	switch s.Shell {
	case shellNameSH, shellNameBash, shellNameZsh:
	default:
		return fmt.Errorf(
			"shell must be %q, %q, or %q, got %q",
			shellNameSH, shellNameBash, shellNameZsh, s.Shell,
		)
	}
	timeout, err := time.ParseDuration(s.Timeout)
	if err != nil {
		return fmt.Errorf(
			"timeout must be a positive Go duration such as %q, got %q: %v",
			defaultShellTimeoutText, s.Timeout, err,
		)
	}
	if timeout <= 0 {
		return fmt.Errorf(
			"timeout must be a positive Go duration such as %q, got %q",
			defaultShellTimeoutText, s.Timeout,
		)
	}
	if s.MaxOutputBytes <= 0 {
		return fmt.Errorf("max_output_bytes must be a positive integer, got %d", s.MaxOutputBytes)
	}
	if s.Runtime == shellRuntimeHost {
		return s.Host.validate()
	}
	return s.CRI.validate()
}

func (h *ShellHostConfig) validate() error {
	if h.InheritEnv != nil {
		seen := make(map[string]int, len(*h.InheritEnv))
		for i, name := range *h.InheritEnv {
			key := fmt.Sprintf("host.inheritEnv[%d]", i)
			if name == "" {
				return fmt.Errorf("%s must not be empty", key)
			}
			if strings.ContainsRune(name, '=') {
				return fmt.Errorf("%s must not contain '=', got %q", key, name)
			}
			if strings.ContainsRune(name, '\x00') {
				return fmt.Errorf("%s must not contain NUL, got %q", key, name)
			}
			if first, duplicate := seen[name]; duplicate {
				return fmt.Errorf(
					"%s duplicates host.inheritEnv[%d] (%q); inheritEnv names must be unique",
					key, first, name,
				)
			}
			seen[name] = i
		}
	}
	if err := validateShellEnvVars("host.env", h.Env); err != nil {
		return err
	}
	if strings.ContainsRune(h.WorkingDir, '\x00') {
		return fmt.Errorf("host.workingDir must not contain NUL; remove NUL bytes from the configured working directory and retry")
	}
	return nil
}

func (c *ShellCRIConfig) validate() error {
	if err := validateShellRuntimeEndpoint(c.RuntimeEndpoint); err != nil {
		return err
	}
	if c.InstanceName != "" && !shellInstanceLabelValueRE.MatchString(c.InstanceName) {
		return fmt.Errorf(
			"cri.instanceName must be a valid Kubernetes label value: at most 63 characters from [A-Za-z0-9._-], starting and ending alphanumeric, got %q",
			c.InstanceName,
		)
	}
	lifetime, err := time.ParseDuration(c.Lifetime)
	if err != nil {
		return fmt.Errorf(
			"cri.lifetime must be a non-negative Go duration such as %q or %q, got %q: %v",
			defaultShellCRILifetimeText, "24h", c.Lifetime, err,
		)
	}
	if lifetime < 0 {
		return fmt.Errorf(
			"cri.lifetime must be a non-negative Go duration such as %q or %q, got %q",
			defaultShellCRILifetimeText, "24h", c.Lifetime,
		)
	}
	switch c.ConflictPolicy {
	case shellConflictPolicyError, shellConflictPolicyRecreate:
	default:
		return fmt.Errorf(
			"cri.conflictPolicy must be %q or %q, got %q",
			shellConflictPolicyError, shellConflictPolicyRecreate, c.ConflictPolicy,
		)
	}
	if c.Image == "" {
		return fmt.Errorf("cri.image must not be empty when shell is enabled with runtime %q", shellRuntimeCRI)
	}
	if strings.ContainsRune(c.Image, '\x00') {
		return fmt.Errorf("cri.image must not contain NUL; remove NUL bytes from the configured image and retry")
	}
	switch c.ImagePullPolicy {
	case shellImagePullIfNotPresent, shellImagePullAlways, shellImagePullNever:
	default:
		return fmt.Errorf(
			"cri.imagePullPolicy must be %q, %q, or %q, got %q",
			shellImagePullIfNotPresent, shellImagePullAlways, shellImagePullNever, c.ImagePullPolicy,
		)
	}
	for i, arg := range c.Command {
		if strings.ContainsRune(arg, '\x00') {
			return fmt.Errorf("cri.command[%d] must not contain NUL; remove NUL bytes from the configured command and retry", i)
		}
	}
	for i, arg := range c.Args {
		if strings.ContainsRune(arg, '\x00') {
			return fmt.Errorf("cri.args[%d] must not contain NUL; remove NUL bytes from the configured argument and retry", i)
		}
	}
	if c.WorkingDir != "" {
		if strings.ContainsRune(c.WorkingDir, '\x00') {
			return fmt.Errorf("cri.workingDir must not contain NUL; remove NUL bytes from the configured working directory and retry")
		}
		if !strings.HasPrefix(c.WorkingDir, "/") {
			return fmt.Errorf(
				"cri.workingDir must be an absolute container path starting with %q, got %q",
				"/", c.WorkingDir,
			)
		}
	}
	if err := validateShellEnvVars("cri.env", c.Env); err != nil {
		return err
	}
	if err := c.Resources.Limits.validate(); err != nil {
		return err
	}
	if err := c.SecurityContext.validate(); err != nil {
		return err
	}
	if err := validateShellEmptyDirRoot(c.EmptyDirRoot, c.Volumes); err != nil {
		return err
	}
	return validateShellVolumes(c.Volumes, c.VolumeMounts)
}

func (l *ShellResourceLimitsConfig) validate() error {
	if l.CPU != nil {
		cpu, err := parseValidatedShellQuantity(
			"cri.resources.limits.cpu", *l.CPU, defaultShellCRICPU, "1m",
			*resource.NewMilliQuantity(1, resource.DecimalSI),
		)
		if err != nil {
			return err
		}
		if _, ok := shellCPUMillis(&cpu); !ok {
			return shellQuantityRangeError("cri.resources.limits.cpu", *l.CPU, "milli-CPU units")
		}
	}
	if l.Memory != nil {
		memory, err := parseValidatedShellQuantity(
			"cri.resources.limits.memory", *l.Memory, defaultShellCRIMemory, "1 byte",
			*resource.NewQuantity(1, resource.BinarySI),
		)
		if err != nil {
			return err
		}
		if _, ok := shellMemoryBytes(&memory); !ok {
			return shellQuantityRangeError("cri.resources.limits.memory", *l.Memory, "bytes")
		}
	}
	return nil
}

func (s *ShellSecurityContextConfig) validate() error {
	if s.RunAsUser != nil && *s.RunAsUser < 0 {
		return fmt.Errorf(
			"cri.securityContext.runAsUser must be a non-negative integer, got %d",
			*s.RunAsUser,
		)
	}
	if s.RunAsGroup != nil {
		if *s.RunAsGroup < 0 {
			return fmt.Errorf(
				"cri.securityContext.runAsGroup must be a non-negative integer, got %d",
				*s.RunAsGroup,
			)
		}
		if s.RunAsUser == nil {
			return fmt.Errorf(
				"cri.securityContext.runAsGroup requires cri.securityContext.runAsUser to be set; omit both to use the image identity",
			)
		}
	}
	profile := ShellSeccompProfile{Type: shellSeccompRuntimeDefault}
	if s.SeccompProfile != nil {
		profile = *s.SeccompProfile
	}
	switch profile.Type {
	case shellSeccompRuntimeDefault, shellSeccompUnconfined:
		if profile.LocalhostProfile != "" {
			return fmt.Errorf("cri.securityContext.seccompProfile.localhostProfile must be empty unless type is %q", shellSeccompLocalhost)
		}
	case shellSeccompLocalhost:
		if strings.ContainsRune(profile.LocalhostProfile, '\x00') || !path.IsAbs(profile.LocalhostProfile) || path.Clean(profile.LocalhostProfile) != profile.LocalhostProfile {
			return fmt.Errorf("cri.securityContext.seccompProfile.localhostProfile must be a clean absolute path")
		}
	default:
		return fmt.Errorf("cri.securityContext.seccompProfile.type must be %q, %q, or %q", shellSeccompRuntimeDefault, shellSeccompLocalhost, shellSeccompUnconfined)
	}
	if s.Capabilities.Drop != nil {
		seen := make(map[string]int, len(*s.Capabilities.Drop))
		for i, name := range *s.Capabilities.Drop {
			key := fmt.Sprintf("cri.securityContext.capabilities.drop[%d]", i)
			if name == "" {
				return fmt.Errorf("%s must not be empty", key)
			}
			if strings.ContainsRune(name, '\x00') {
				return fmt.Errorf("%s must not contain NUL, got %q", key, name)
			}
			if first, duplicate := seen[name]; duplicate {
				return fmt.Errorf(
					"%s duplicates cri.securityContext.capabilities.drop[%d] (%q); capability drops must be unique",
					key, first, name,
				)
			}
			seen[name] = i
		}
	}
	return nil
}

func validateShellEnvVars(keyPrefix string, vars []ShellEnvVar) error {
	seen := make(map[string]int, len(vars))
	for i, envVar := range vars {
		key := fmt.Sprintf("%s[%d]", keyPrefix, i)
		if envVar.Name == "" {
			return fmt.Errorf("%s.name must not be empty", key)
		}
		if strings.ContainsRune(envVar.Name, '=') {
			return fmt.Errorf("%s.name must not contain '=', got %q", key, envVar.Name)
		}
		if strings.ContainsRune(envVar.Name, '\x00') {
			return fmt.Errorf("%s.name must not contain NUL, got %q", key, envVar.Name)
		}
		if strings.ContainsRune(envVar.Value, '\x00') {
			return fmt.Errorf("%s.value must not contain NUL", key)
		}
		if first, duplicate := seen[envVar.Name]; duplicate {
			return fmt.Errorf(
				"%s.name duplicates %s[%d].name (%q); static env names must be unique",
				key, keyPrefix, first, envVar.Name,
			)
		}
		seen[envVar.Name] = i
	}
	return nil
}

func parseValidatedShellQuantity(key, raw, example, minimumText string, minimum resource.Quantity) (resource.Quantity, error) {
	q, err := resource.ParseQuantity(raw)
	if err != nil {
		return resource.Quantity{}, fmt.Errorf(
			"%s must be a non-negative Kubernetes quantity (for example %q or %q), got %q: %v",
			key, example, "0", raw, err,
		)
	}
	if q.Sign() < 0 {
		return resource.Quantity{}, fmt.Errorf("%s must be non-negative, got %q", key, raw)
	}
	if q.Sign() > 0 && q.Cmp(minimum) < 0 {
		return resource.Quantity{}, fmt.Errorf("%s must be at least %s when positive, got %q", key, minimumText, raw)
	}
	return q, nil
}

func shellCPUMillis(q *resource.Quantity) (int64, bool) {
	return q.AsMilliInt64()
}

func shellMemoryBytes(q *resource.Quantity) (int64, bool) {
	bytes, ok := q.AsScaledInt64(0)
	if !ok {
		return 0, false
	}
	// ParseQuantity caps binary-SI quantities at MaxInt64 instead of
	// reporting overflow; a capped binary quantity exceeded the byte range.
	if q.Format == resource.BinarySI && bytes == math.MaxInt64 {
		return 0, false
	}
	return bytes, true
}

func shellQuantityRangeError(key, raw, unit string) error {
	return fmt.Errorf(
		"%s is out of range: the quantity must fit in a signed 64-bit integer number of %s (maximum %d), got %q; use a smaller quantity or %q to disable the limit",
		key, unit, int64(math.MaxInt64), raw, "0",
	)
}

func validateShellVolumes(volumes []ShellVolume, mounts []ShellVolumeMount) error {
	volumeIndex := make(map[string]int, len(volumes))
	for i, volume := range volumes {
		key := fmt.Sprintf("cri.volumes[%d]", i)
		if volume.Name == "" {
			return fmt.Errorf("%s.name must not be empty", key)
		}
		if strings.ContainsRune(volume.Name, '\x00') {
			return fmt.Errorf("%s.name must not contain NUL, got %q", key, volume.Name)
		}
		if first, duplicate := volumeIndex[volume.Name]; duplicate {
			return fmt.Errorf(
				"%s.name duplicates cri.volumes[%d].name (%q); volume names must be unique",
				key, first, volume.Name,
			)
		}
		volumeIndex[volume.Name] = i
		hasHostPath := volume.HostPath != (ShellHostPath{})
		hasEmptyDir := volume.EmptyDir != nil
		if hasHostPath && hasEmptyDir {
			return fmt.Errorf("%s must configure exactly one volume source", key)
		}
		if !hasHostPath && !hasEmptyDir {
			return fmt.Errorf("%s must configure hostPath or emptyDir", key)
		}
		if hasHostPath {
			switch volume.HostPath.Type {
			case shellHostPathDirectory, shellHostPathDirectoryOrCreate:
			default:
				return fmt.Errorf(
					"%s.hostPath.type must be %q or %q, got %q",
					key, shellHostPathDirectory, shellHostPathDirectoryOrCreate, volume.HostPath.Type,
				)
			}
			if !strings.HasPrefix(volume.HostPath.Path, "/") {
				return fmt.Errorf(
					"%s.hostPath.path must be an absolute host path starting with %q, got %q",
					key, "/", volume.HostPath.Path,
				)
			}
			if strings.ContainsRune(volume.HostPath.Path, '\x00') {
				return fmt.Errorf("%s.hostPath.path must not contain NUL, got %q", key, volume.HostPath.Path)
			}
		}
	}
	mountIndex := make(map[string]int, len(mounts))
	for i, mount := range mounts {
		key := fmt.Sprintf("cri.volumeMounts[%d]", i)
		if _, ok := volumeIndex[mount.Name]; !ok {
			return fmt.Errorf(
				"%s.name references unknown volume %q; declare it under cri.volumes",
				key, mount.Name,
			)
		}
		if !strings.HasPrefix(mount.MountPath, "/") {
			return fmt.Errorf(
				"%s.mountPath must be an absolute container path starting with %q, got %q",
				key, "/", mount.MountPath,
			)
		}
		if strings.ContainsRune(mount.MountPath, '\x00') {
			return fmt.Errorf("%s.mountPath must not contain NUL, got %q", key, mount.MountPath)
		}
		if first, duplicate := mountIndex[mount.MountPath]; duplicate {
			return fmt.Errorf(
				"%s.mountPath duplicates cri.volumeMounts[%d].mountPath (%q); mount paths must be unique",
				key, first, mount.MountPath,
			)
		}
		mountIndex[mount.MountPath] = i
	}
	return nil
}

func validateShellEmptyDirRoot(root string, volumes []ShellVolume) error {
	hasEmptyDir := false
	for _, volume := range volumes {
		hasEmptyDir = hasEmptyDir || volume.EmptyDir != nil
	}
	if root == "" {
		if hasEmptyDir {
			return fmt.Errorf("cri.emptyDirRoot is required when cri.volumes uses emptyDir")
		}
		return nil
	}
	if strings.ContainsRune(root, '\x00') || !path.IsAbs(root) || path.Clean(root) != root {
		return fmt.Errorf("cri.emptyDirRoot must be a clean absolute path")
	}
	return nil
}

func validateShellRuntimeEndpoint(endpoint string) error {
	if !strings.HasPrefix(endpoint, "unix://") {
		return fmt.Errorf(
			"cri.runtimeEndpoint must be a unix:// URL with an empty host and an absolute path (for example %q); fix the configured runtime endpoint",
			defaultShellCRIEndpoint,
		)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf(
			"cri.runtimeEndpoint must be a valid unix:// URL with an empty host and an absolute path (for example %q); fix the configured runtime endpoint",
			defaultShellCRIEndpoint,
		)
	}
	if strings.ContainsRune(parsed.Path, '\x00') {
		return fmt.Errorf(
			"cri.runtimeEndpoint must not contain NUL or percent-encoded NUL bytes in its path (for example %q); fix the configured runtime endpoint",
			defaultShellCRIEndpoint,
		)
	}
	if strings.ContainsAny(endpoint, "?#") ||
		parsed.Scheme != "unix" ||
		parsed.Host != "" ||
		parsed.User != nil ||
		parsed.RawQuery != "" ||
		parsed.ForceQuery ||
		parsed.Fragment != "" ||
		parsed.RawFragment != "" ||
		!strings.HasPrefix(parsed.Path, "/") {
		return fmt.Errorf(
			"cri.runtimeEndpoint must be a unix:// URL with an empty host, an absolute path, and no query, fragment, or userinfo (for example %q); fix the configured runtime endpoint",
			defaultShellCRIEndpoint,
		)
	}
	return nil
}

func cloneShellSlice[T any](in []T) []T {
	out := make([]T, len(in))
	copy(out, in)
	return out
}

func cloneShellInt64(in *int64) *int64 {
	if in == nil {
		return nil
	}
	return new(*in)
}
