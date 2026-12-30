package config

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v3"
)

// Load reads a flat YAML config and returns its validated effective settings.
// An empty path selects the default host configuration.
func Load(path string) (ShellEffective, error) {
	cfg := DefaultShellConfig()
	if path == "" {
		return effective(cfg)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return ShellEffective{}, fmt.Errorf("read config: %w", err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return ShellEffective{}, fmt.Errorf("config must be valid YAML")
	}
	if len(document.Content) == 0 {
		return ShellEffective{}, fmt.Errorf("config must not be empty")
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return ShellEffective{}, fmt.Errorf("config must be a mapping")
	}
	if err := checkTypes(root, "config"); err != nil {
		return ShellEffective{}, err
	}
	var hasRuntime, hasCRI bool
	for i := 0; i < len(root.Content); i += 2 {
		switch root.Content[i].Value {
		case "runtime":
			hasRuntime = true
			if root.Content[i+1].Tag == "!!null" {
				return ShellEffective{}, fmt.Errorf("runtime cannot be null")
			}
		case "cri":
			hasCRI = true
		}
	}
	if hasCRI && !hasRuntime {
		return ShellEffective{}, fmt.Errorf("runtime must be set when cri is configured")
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return ShellEffective{}, fmt.Errorf("config contains an unknown field or invalid value")
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err == nil {
		return ShellEffective{}, fmt.Errorf("config must contain exactly one YAML document")
	} else if err != io.EOF {
		return ShellEffective{}, fmt.Errorf("config must be valid YAML")
	}
	return effective(cfg)
}

func effective(cfg ShellConfig) (ShellEffective, error) {
	if err := cfg.validate(); err != nil {
		return ShellEffective{}, err
	}
	return cfg.Effective()
}

// yaml.v3 otherwise truncates fractional UIDs and accepts legacy booleans like "on".
func checkTypes(node *yaml.Node, field string) error {
	switch node.Kind {
	case yaml.MappingNode:
		if field == "volumes" {
			var hasHostPath, hasEmptyDir bool
			for i := 0; i+1 < len(node.Content); i += 2 {
				switch node.Content[i].Value {
				case "hostPath":
					hasHostPath = true
					if node.Content[i+1].Kind != yaml.MappingNode {
						return fmt.Errorf("hostPath must be a mapping at line %d", node.Content[i+1].Line)
					}
				case "emptyDir":
					hasEmptyDir = true
					if node.Content[i+1].Kind != yaml.MappingNode || len(node.Content[i+1].Content) != 0 {
						return fmt.Errorf("emptyDir must be an empty mapping at line %d", node.Content[i+1].Line)
					}
				}
			}
			if hasHostPath == hasEmptyDir {
				return fmt.Errorf("volume must configure exactly one of hostPath or emptyDir at line %d", node.Line)
			}
		}
		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
				return fmt.Errorf("expected a string key at line %d", key.Line)
			}
			if err := checkTypes(node.Content[i+1], key.Value); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if item.Tag == "!!null" {
				return fmt.Errorf("null list entry at line %d", item.Line)
			}
			if err := checkTypes(item, field); err != nil {
				return err
			}
		}
	case yaml.ScalarNode:
		want := "!!str"
		switch field {
		case "cpu", "memory":
			if node.Tag == "!!int" || node.Tag == "!!float" {
				return nil
			}
		case "max_output_bytes", "runAsUser", "runAsGroup":
			want = "!!int"
		case "allowPrivilegeEscalation", "readOnlyRootFilesystem", "readOnly":
			want = "!!bool"
		}
		if node.Tag != "!!null" && node.Tag != want {
			return fmt.Errorf("expected YAML %s at line %d", want[2:], node.Line)
		}
	default:
		return fmt.Errorf("YAML aliases are unsupported at line %d", node.Line)
	}
	return nil
}
