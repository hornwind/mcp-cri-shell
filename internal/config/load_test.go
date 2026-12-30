package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, yaml string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadEmptyPathDefaultsToHost(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Runtime != "host" || cfg.Shell != "bash" || cfg.TimeoutText != "60s" {
		t.Fatalf("unexpected defaults: %#v", cfg)
	}
	if cfg.MaxOutputBytes != 32768 || len(cfg.Host.InheritEnv) != 5 {
		t.Fatalf("unexpected host defaults: %#v", cfg.Host)
	}
	if cfg.CRI.InstanceName != "default" {
		t.Fatalf("CRI instance name = %q, want default", cfg.CRI.InstanceName)
	}
}

func TestLoadHostYAMLAndEmptyPointerOverride(t *testing.T) {
	cfg, err := Load(writeConfig(t, `shell: sh
host:
  inheritEnv: []
  env:
    - name: TEST
      value: ""
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Runtime != "host" || cfg.Shell != "sh" {
		t.Fatalf("unexpected host config: %#v", cfg)
	}
	if cfg.Host.InheritEnv == nil || len(cfg.Host.InheritEnv) != 0 {
		t.Fatalf("empty inheritEnv override lost: %#v", cfg.Host.InheritEnv)
	}
	if len(cfg.Host.Env) != 1 || cfg.Host.Env[0].Value != "" {
		t.Fatalf("empty env value lost: %#v", cfg.Host.Env)
	}
}

func TestLoadCRIAndPreservesEmptyOverrides(t *testing.T) {
	cfg, err := Load(writeConfig(t, `runtime: cri
cri:
  image: python:3.13-slim
  instanceName: ""
  resources:
    limits:
      cpu: "0"
      memory: "0"
  securityContext:
    capabilities:
      drop: []
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Runtime != "cri" || cfg.CRI.Image != "python:3.13-slim" {
		t.Fatalf("unexpected CRI config: %#v", cfg)
	}
	if cfg.CRI.InstanceName != "default" || cfg.CRI.CPULimitMillis != 0 || cfg.CRI.MemoryLimitBytes != 0 {
		t.Fatalf("empty and zero overrides were not applied: %#v", cfg.CRI)
	}
	if cfg.CRI.DropCapabilities == nil || len(cfg.CRI.DropCapabilities) != 0 {
		t.Fatalf("empty capability override lost: %#v", cfg.CRI.DropCapabilities)
	}
}

func TestLoadIgnoresUnselectedRuntimeButRejectsUnknownActiveFields(t *testing.T) {
	t.Run("unselected CRI values are not validated", func(t *testing.T) {
		cfg, err := Load(writeConfig(t, `runtime: host
cri:
  lifetime: not-a-duration
  resources:
    limits:
      cpu: not-a-quantity
`))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Runtime != "host" {
			t.Fatalf("runtime = %q, want host", cfg.Runtime)
		}
	})

	t.Run("unknown active field is rejected without echoing values", func(t *testing.T) {
		_, err := Load(writeConfig(t, `runtime: host
host:
  unknownSecretField: TOP_SECRET_VALUE
`))
		if err == nil {
			t.Fatal("expected unknown field error")
		}
		if strings.Contains(err.Error(), "TOP_SECRET_VALUE") {
			t.Fatalf("error leaked a config value: %v", err)
		}
	})
}

func TestLoadRejectsAmbiguousRuntimeAndMultipleDocuments(t *testing.T) {
	for name, yaml := range map[string]string{
		"ambiguous runtime": `host: {}
cri: {}
`,
		"null runtime": `runtime: null
`,
		"multiple documents": `runtime: host
---
runtime: cri
`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, yaml)); err == nil {
				t.Fatal("expected config error")
			}
		})
	}
}

func TestLoadExplicitEmptyOrMissingPathFails(t *testing.T) {
	empty := writeConfig(t, "")
	if _, err := Load(empty); err == nil {
		t.Fatal("empty config file unexpectedly loaded")
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("missing config file unexpectedly loaded")
	}
}

func TestRejectFractionalIntegers(t *testing.T) {
	for _, input := range []string{
		"max_output_bytes: 10.9",
		"runtime: cri\ncri:\n  image: test\n  securityContext: {runAsUser: 0.9}",
		"runtime: cri\ncri:\n  image: test\n  securityContext: {runAsUser: 1000, runAsGroup: 0.9}",
	} {
		if _, err := Load(writeConfig(t, input)); err == nil {
			t.Errorf("accepted fractional integer in %q", input)
		}
	}
}

func TestRejectImplicitScalarConversions(t *testing.T) {
	for _, field := range []string{
		"image: true",
		"image: test\n  command: [123]",
		"image: test\n  securityContext: {allowPrivilegeEscalation: on}",
	} {
		if _, err := Load(writeConfig(t, "runtime: cri\ncri:\n  "+field)); err == nil {
			t.Errorf("accepted implicit conversion in %q", field)
		}
	}
}

func TestNumericQuantitiesAndNullArguments(t *testing.T) {
	const base = "runtime: cri\ncri:\n  image: test\n"
	cfg, err := Load(writeConfig(t, base+"  resources: {limits: {cpu: 0.5, memory: 0}}"))
	if err != nil || cfg.CRI.CPULimitMillis != 500 || cfg.CRI.MemoryLimitBytes != 0 {
		t.Errorf("expected 500m CPU and unlimited memory, got %d and %d (%v)", cfg.CRI.CPULimitMillis, cfg.CRI.MemoryLimitBytes, err)
	}
	if _, err := Load(writeConfig(t, base+"  command: [sleep, null, infinity]")); err == nil {
		t.Error("accepted a null argument")
	}
}

func TestLoadCRIEmptyDirVolume(t *testing.T) {
	valid := `runtime: cri
cri:
  image: test
  emptyDirRoot: /var/lib/shell/empty
  volumes:
    - name: scratch
      emptyDir: {}
`
	cfg, err := Load(writeConfig(t, valid))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CRI.EmptyDirRoot != "/var/lib/shell/empty" || len(cfg.CRI.Volumes) != 1 || cfg.CRI.Volumes[0].EmptyDir == nil {
		t.Fatalf("emptyDir config was not preserved: %#v", cfg.CRI)
	}
	if cfg.CRI.Volumes[0].HostPath != (ShellHostPath{}) {
		t.Fatalf("emptyDir volume has a hostPath: %#v", cfg.CRI.Volumes[0])
	}

	cases := map[string]string{
		"both sources": `runtime: cri
cri:
  image: test
  emptyDirRoot: /var/lib/shell/empty
  volumes: [{name: scratch, hostPath: {path: /tmp, type: Directory}, emptyDir: {}}]
`,
		"missing source": `runtime: cri
cri:
  image: test
  volumes: [{name: scratch}]
`,
		"emptyDir missing root": `runtime: cri
cri:
  image: test
  volumes: [{name: scratch, emptyDir: {}}]
`,
		"emptyDir option rejected": `runtime: cri
cri:
  image: test
  emptyDirRoot: /var/lib/shell/empty
  volumes: [{name: scratch, emptyDir: {medium: Memory}}]
`,
		"invalid emptyDir shape": `runtime: cri
cri:
  image: test
  emptyDirRoot: /var/lib/shell/empty
  volumes: [{name: scratch, emptyDir: null}]
`,
		"unclean root": `runtime: cri
cri:
  image: test
  emptyDirRoot: /var/lib/shell/../empty
  volumes: [{name: scratch, emptyDir: {}}]
`,
	}
	for name, yaml := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, yaml)); err == nil {
				t.Fatal("expected config error")
			}
		})
	}
}

func TestLoadSeccompProfile(t *testing.T) {
	defaults, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if defaults.CRI.SeccompProfile.Type != shellSeccompRuntimeDefault {
		t.Fatalf("default seccomp profile = %#v", defaults.CRI.SeccompProfile)
	}

	localhost, err := Load(writeConfig(t, `runtime: cri
cri:
  image: test
  securityContext:
    seccompProfile:
      type: Localhost
      localhostProfile: /etc/security/profiles/shell.json
`))
	if err != nil {
		t.Fatal(err)
	}
	if localhost.CRI.SeccompProfile != (ShellSeccompProfile{Type: "Localhost", LocalhostProfile: "/etc/security/profiles/shell.json"}) {
		t.Fatalf("unexpected seccomp profile: %#v", localhost.CRI.SeccompProfile)
	}

	for name, profile := range map[string]string{
		"unknown type":         `type: Other`,
		"localhost needs path": `type: Localhost`,
		"localhost path must be absolute": `type: Localhost
      localhostProfile: profiles/shell.json`,
		"localhost path must be clean": `type: Localhost
      localhostProfile: /etc/security/../shell.json`,
		"extraneous path": `type: RuntimeDefault
      localhostProfile: /etc/security/shell.json`,
	} {
		t.Run(name, func(t *testing.T) {
			yaml := "runtime: cri\ncri:\n  image: test\n  securityContext:\n    seccompProfile:\n      " + profile + "\n"
			if _, err := Load(writeConfig(t, yaml)); err == nil {
				t.Fatal("expected seccomp validation error")
			}
		})
	}
}
