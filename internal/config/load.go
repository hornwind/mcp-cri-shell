package config

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Config is the effective configuration for the server and its environments.
type Config struct {
	DefaultEnvironment string
	Environments       map[string]ShellEffective
	CRI                *CRIConfig
}

// CRIConfig contains the effective settings shared across environments.
type CRIConfig struct {
	RuntimeEndpoint               string
	InstanceName                  string
	EmptyDirRoot                  string
	PruneUnconfiguredEnvironments bool
}

type configFile struct {
	DefaultEnvironment *string              `yaml:"defaultEnvironment"`
	Shell              string               `yaml:"shell"`
	Timeout            string               `yaml:"timeout"`
	MaxOutputBytes     int                  `yaml:"maxOutputBytes"`
	CRI                *criSettings         `yaml:"cri"`
	Environments       map[string]yaml.Node `yaml:"environments"`
}

type criSettings struct {
	RuntimeEndpoint               *string `yaml:"runtimeEndpoint"`
	InstanceName                  string  `yaml:"instanceName"`
	EmptyDirRoot                  *string `yaml:"emptyDirRoot"`
	PruneUnconfiguredEnvironments bool    `yaml:"pruneUnconfiguredEnvironments"`
}

var environmentNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// Load reads one strict YAML configuration. An empty path selects the built-in host.
func Load(path string) (Config, error) {
	file := configFile{
		Shell:          defaultShellName,
		Timeout:        defaultShellTimeoutText,
		MaxOutputBytes: defaultShellMaxOutputBytes,
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return Config{}, fmt.Errorf("read config: %w", err)
		}
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		var document yaml.Node
		if err := decoder.Decode(&document); err == io.EOF {
			return Config{}, fmt.Errorf("config must not be empty")
		} else if err != nil {
			return Config{}, fmt.Errorf("config must be valid YAML")
		}
		var extra yaml.Node
		if err := decoder.Decode(&extra); err == nil {
			return Config{}, fmt.Errorf("config must contain exactly one YAML document")
		} else if err != io.EOF {
			return Config{}, fmt.Errorf("config must be valid YAML")
		}
		root := document.Content[0]
		if err := checkYAML(root, reflect.TypeFor[configFile](), "config"); err != nil {
			return Config{}, err
		}
		if err := root.Decode(&file); err != nil {
			return Config{}, fmt.Errorf("config contains an invalid value")
		}
	}
	return file.resolve()
}

func (f configFile) resolve() (Config, error) {
	cfg := Config{Environments: make(map[string]ShellEffective)}
	global := ShellConfig{
		Runtime:        shellRuntimeHost,
		Shell:          f.Shell,
		Timeout:        f.Timeout,
		MaxOutputBytes: f.MaxOutputBytes,
	}
	if err := global.validateCommandSettings(); err != nil {
		return Config{}, err
	}
	if f.CRI != nil {
		if f.Environments == nil {
			return Config{}, fmt.Errorf("cri requires an explicit environments mapping")
		}
		cri, err := f.CRI.resolve()
		if err != nil {
			return Config{}, err
		}
		cfg.CRI = &cri
	}
	switch {
	case f.Environments == nil:
		effective, err := global.Effective()
		if err != nil {
			return Config{}, err
		}
		effective.Name = "host"
		cfg.Environments[effective.Name] = effective
	case len(f.Environments) == 0:
		return Config{}, fmt.Errorf("environments must declare at least one entry")
	default:
		for _, name := range slices.Sorted(maps.Keys(f.Environments)) {
			node := f.Environments[name]
			effective, err := f.resolveEnvironment(name, &node, cfg.CRI)
			if err != nil {
				return Config{}, err
			}
			cfg.Environments[name] = effective
		}
	}
	if f.DefaultEnvironment != nil {
		cfg.DefaultEnvironment = *f.DefaultEnvironment
		if _, ok := cfg.Environments[cfg.DefaultEnvironment]; !ok {
			return Config{}, fmt.Errorf("defaultEnvironment must name a configured environment, got %q", cfg.DefaultEnvironment)
		}
	} else {
		if len(cfg.Environments) != 1 {
			return Config{}, fmt.Errorf("defaultEnvironment is required when multiple environments are configured")
		}
		for name := range cfg.Environments {
			cfg.DefaultEnvironment = name
		}
	}
	return cfg, nil
}

func (c criSettings) resolve() (CRIConfig, error) {
	cri := CRIConfig{
		RuntimeEndpoint:               defaultShellCRIEndpoint,
		InstanceName:                  c.InstanceName,
		PruneUnconfiguredEnvironments: c.PruneUnconfiguredEnvironments,
	}
	if c.RuntimeEndpoint != nil {
		cri.RuntimeEndpoint = *c.RuntimeEndpoint
	}
	if err := validateShellRuntimeEndpoint(cri.RuntimeEndpoint); err != nil {
		return CRIConfig{}, err
	}
	if !shellInstanceLabelValueRE.MatchString(cri.InstanceName) {
		return CRIConfig{}, fmt.Errorf(
			"cri.instanceName is required and must be a valid Kubernetes label value: at most 63 characters from [A-Za-z0-9._-], starting and ending alphanumeric, got %q",
			cri.InstanceName,
		)
	}
	if c.EmptyDirRoot != nil {
		if err := validateShellEmptyDirRoot(*c.EmptyDirRoot); err != nil {
			return CRIConfig{}, err
		}
		cri.EmptyDirRoot = *c.EmptyDirRoot
	}
	return cri, nil
}

func (f configFile) resolveEnvironment(name string, node *yaml.Node, cri *CRIConfig) (ShellEffective, error) {
	if name == "default" || len(name) > 63 || !environmentNameRE.MatchString(name) {
		return ShellEffective{}, fmt.Errorf("environments: name %q must be a DNS-1123 label of at most 63 characters and cannot be reserved name %q", name, "default")
	}
	field := "environments." + name
	if err := checkYAML(node, reflect.TypeFor[ShellConfig](), field); err != nil {
		return ShellEffective{}, err
	}
	raw := DefaultShellConfig()
	raw.Runtime = ""
	raw.Shell, raw.Timeout, raw.MaxOutputBytes = f.Shell, f.Timeout, f.MaxOutputBytes
	if err := node.Decode(&raw); err != nil {
		return ShellEffective{}, fmt.Errorf("%s contains an invalid value", field)
	}
	if name == "host" && raw.Runtime != shellRuntimeHost {
		return ShellEffective{}, fmt.Errorf("%s.runtime must be %q for the environment named host", field, shellRuntimeHost)
	}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if key == "host" && raw.Runtime == shellRuntimeCRI || key == "cri" && raw.Runtime == shellRuntimeHost {
			return ShellEffective{}, fmt.Errorf("%s.%s is invalid for runtime %q", field, key, raw.Runtime)
		}
	}
	if raw.Runtime == shellRuntimeCRI {
		if cri == nil {
			return ShellEffective{}, fmt.Errorf("%s.runtime %q requires a global cri block", field, raw.Runtime)
		}
		raw.CRI.RuntimeEndpoint, raw.CRI.InstanceName, raw.CRI.EmptyDirRoot = cri.RuntimeEndpoint, cri.InstanceName, cri.EmptyDirRoot
	}
	if err := raw.validate(); err != nil {
		return ShellEffective{}, fmt.Errorf("%s.%w", field, err)
	}
	effective, err := raw.Effective()
	if err != nil {
		return ShellEffective{}, fmt.Errorf("%s.%w", field, err)
	}
	effective.Name = name
	return effective, nil
}

// checkYAML enforces the declared shape and types before yaml.v3 can coerce values.
func checkYAML(node *yaml.Node, want reflect.Type, field string) error {
	if node.Kind == yaml.AliasNode {
		return fmt.Errorf("%s does not support YAML aliases (line %d)", field, node.Line)
	}
	if node.Tag == "!!null" {
		return fmt.Errorf("%s cannot be null (line %d)", field, node.Line)
	}
	for want.Kind() == reflect.Pointer {
		want = want.Elem()
	}
	if want == reflect.TypeFor[yaml.Node]() {
		// Environment nodes are checked separately before decoding over inherited defaults.
		return nil
	}
	switch want.Kind() {
	case reflect.Struct, reflect.Map:
		if node.Kind != yaml.MappingNode || node.Tag != "!!map" {
			return fmt.Errorf("%s must be a YAML mapping (line %d)", field, node.Line)
		}
		return checkYAMLMapping(node, want, field)
	case reflect.Slice:
		if node.Kind != yaml.SequenceNode || node.Tag != "!!seq" {
			return fmt.Errorf("%s must be a YAML sequence (line %d)", field, node.Line)
		}
		for i, item := range node.Content {
			if err := checkYAML(item, want.Elem(), fmt.Sprintf("%s[%d]", field, i)); err != nil {
				return err
			}
		}
		return nil
	}

	tag := "!!str"
	switch want.Kind() {
	case reflect.Int, reflect.Int64:
		tag = "!!int"
	case reflect.Bool:
		tag = "!!bool"
	}
	quantity := strings.HasSuffix(field, ".resources.limits.cpu") || strings.HasSuffix(field, ".resources.limits.memory")
	if node.Kind != yaml.ScalarNode || node.Tag != tag && !(quantity && (node.Tag == "!!int" || node.Tag == "!!float")) {
		return fmt.Errorf("%s must be a YAML %s (line %d)", field, tag[2:], node.Line)
	}
	if err := node.Decode(reflect.New(want).Interface()); err != nil {
		return fmt.Errorf("%s contains an invalid value (line %d)", field, node.Line)
	}
	return nil
}

func checkYAMLMapping(node *yaml.Node, want reflect.Type, field string) error {
	seen := make(map[string]bool)
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			return fmt.Errorf("%s requires string keys (line %d)", field, key.Line)
		}
		child := field + "." + key.Value
		if seen[key.Value] {
			return fmt.Errorf("%s is duplicated (line %d)", child, key.Line)
		}
		seen[key.Value] = true
		var valueType reflect.Type
		if want.Kind() == reflect.Map {
			valueType = want.Elem()
		} else {
			for j := 0; j < want.NumField(); j++ {
				member := want.Field(j)
				if tag := member.Tag.Get("yaml"); tag != "-" && tag == key.Value {
					valueType = member.Type
					break
				}
			}
		}
		if valueType == nil {
			return fmt.Errorf("%s is an unknown field (line %d)", child, key.Line)
		}
		if err := checkYAML(node.Content[i+1], valueType, child); err != nil {
			return err
		}
	}
	if want == reflect.TypeFor[ShellVolume]() && seen["hostPath"] == seen["emptyDir"] {
		return fmt.Errorf("%s must configure exactly one of hostPath or emptyDir (line %d)", field, node.Line)
	}
	return nil
}
