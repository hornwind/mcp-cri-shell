package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, yaml string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func loadConfig(t *testing.T, yaml string) Config {
	t.Helper()
	cfg, err := Load(writeConfig(t, yaml))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestImplicitHost(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	host := cfg.Environments["host"]
	if cfg.DefaultEnvironment != "host" || len(cfg.Environments) != 1 || cfg.CRI != nil {
		t.Fatalf("unexpected default config: %#v", cfg)
	}
	if host.Name != "host" || host.Runtime != "host" || host.Shell != "bash" ||
		host.Timeout != time.Minute || host.TimeoutText != "60s" || host.MaxOutputBytes != 32768 ||
		len(host.Host.InheritEnv) != 5 {
		t.Fatalf("unexpected host defaults: %#v", host)
	}
	for name, input := range map[string]string{
		"empty mapping":    "{}",
		"explicit default": "defaultEnvironment: host",
	} {
		t.Run(name, func(t *testing.T) {
			got := loadConfig(t, input)
			if got.DefaultEnvironment != "host" || len(got.Environments) != 1 ||
				got.Environments["host"].Runtime != "host" || got.CRI != nil {
				t.Fatalf("unexpected implicit host: %#v", got)
			}
		})
	}
	withSettings := loadConfig(t, "shell: sh\ntimeout: 90s\nmaxOutputBytes: 80").Environments["host"]
	if withSettings.Shell != "sh" || withSettings.Timeout != 90*time.Second || withSettings.MaxOutputBytes != 80 {
		t.Fatalf("global defaults did not apply to implicit host: %#v", withSettings)
	}
}

func TestExplicitHostNames(t *testing.T) {
	for _, name := range []string{"a", "123", "volumes", strings.Repeat("x", 63)} {
		t.Run(name, func(t *testing.T) {
			cfg := loadConfig(t, "environments: {\""+name+"\": {runtime: host}}")
			env := cfg.Environments[name]
			if cfg.DefaultEnvironment != name || len(cfg.Environments) != 1 || env.Name != name || env.Runtime != "host" {
				t.Fatalf("unexpected explicit host: %#v", cfg)
			}
		})
	}
	cfg := loadConfig(t, `environments:
  host: {runtime: host}
  "123": {runtime: host}
defaultEnvironment: "123"
`)
	if cfg.DefaultEnvironment != "123" || len(cfg.Environments) != 2 {
		t.Fatalf("unexpected default or host count: %#v", cfg)
	}
}

func TestEnvironmentCommandInheritance(t *testing.T) {
	cfg := loadConfig(t, `shell: zsh
timeout: 60s
maxOutputBytes: 1024
defaultEnvironment: longer
cri:
  instanceName: config-test
  runtimeEndpoint: unix:///tmp/cri.sock
  emptyDirRoot: /var/lib/shell/empty
  pruneUnconfiguredEnvironments: true
environments:
  shorter:
    runtime: host
    description: Source checkout
    timeout: 10s
    maxOutputBytes: 64
    host:
      inheritEnv: []
      env:
        - name: TEST
          value: ""
  longer:
    runtime: cri
    shell: sh
    timeout: 90s
    maxOutputBytes: 2048
    cri:
      image: test
      prewarm: true
      lifetime: 24h
  inherited:
    runtime: host
`)
	if cfg.DefaultEnvironment != "longer" || len(cfg.Environments) != 3 {
		t.Fatalf("unexpected selection: %#v", cfg)
	}
	if cfg.CRI == nil || !cfg.CRI.PruneUnconfiguredEnvironments {
		t.Fatalf("unexpected shared CRI config: %#v", cfg.CRI)
	}
	shorter := cfg.Environments["shorter"]
	if shorter.Description != "Source checkout" || shorter.Shell != "zsh" || shorter.TimeoutText != "10s" || shorter.MaxOutputBytes != 64 {
		t.Fatalf("unexpected shorter overrides: %#v", shorter)
	}
	if shorter.Host.InheritEnv == nil || len(shorter.Host.InheritEnv) != 0 ||
		len(shorter.Host.Env) != 1 || shorter.Host.Env[0].Value != "" {
		t.Fatalf("empty host overrides were lost: %#v", shorter.Host)
	}
	longer := cfg.Environments["longer"]
	if longer.Shell != "sh" || longer.TimeoutText != "90s" || longer.MaxOutputBytes != 2048 ||
		!longer.Prewarm || longer.CRI.Lifetime != 24*time.Hour {
		t.Fatalf("unexpected longer overrides: %#v", longer)
	}
	if longer.CRI.RuntimeEndpoint != "unix:///tmp/cri.sock" || longer.CRI.InstanceName != "config-test" ||
		longer.CRI.EmptyDirRoot != "/var/lib/shell/empty" ||
		longer.CRI.RuntimeEndpoint != cfg.CRI.RuntimeEndpoint || longer.CRI.InstanceName != cfg.CRI.InstanceName ||
		longer.CRI.EmptyDirRoot != cfg.CRI.EmptyDirRoot {
		t.Fatalf("unexpected resolved CRI settings: %#v", longer.CRI)
	}
	inherited := cfg.Environments["inherited"]
	if inherited.Shell != "zsh" || inherited.TimeoutText != "60s" || inherited.MaxOutputBytes != 1024 ||
		len(inherited.Host.InheritEnv) != 5 {
		t.Fatalf("global or built-in defaults were lost: %#v", inherited)
	}
}

func TestCRICleanupAndWorkloadDefaults(t *testing.T) {
	cleanup := loadConfig(t, "cri: {instanceName: retired}\nenvironments: {local: {runtime: host}}")
	if cleanup.CRI == nil || cleanup.CRI.InstanceName != "retired" || cleanup.CRI.RuntimeEndpoint != defaultShellCRIEndpoint ||
		cleanup.CRI.PruneUnconfiguredEnvironments || cleanup.Environments["local"].Runtime != "host" {
		t.Fatalf("unexpected host-only cleanup config: %#v", cleanup)
	}
	cfg := loadConfig(t, `cri: {instanceName: test}
defaultEnvironment: explicit
environments:
  explicit:
    runtime: cri
    cri:
      image: test
      lifetime: "0"
      resources:
        limits: {cpu: "0", memory: 0}
      securityContext:
        runAsUser: 0
        runAsGroup: 0
        capabilities: {drop: []}
  inherited:
    runtime: cri
    cri: {image: test}
`)
	explicit := cfg.Environments["explicit"].CRI
	if explicit.CPULimitMillis != 0 || explicit.MemoryLimitBytes != 0 || explicit.Lifetime != 0 ||
		explicit.RunAsUser == nil || *explicit.RunAsUser != 0 || explicit.RunAsGroup == nil || *explicit.RunAsGroup != 0 ||
		explicit.DropCapabilities == nil || len(explicit.DropCapabilities) != 0 {
		t.Fatalf("explicit zeros or empty capability list were lost: %#v", explicit)
	}
	inherited := cfg.Environments["inherited"]
	if inherited.Prewarm || inherited.CRI.CPULimitMillis != 1000 || inherited.CRI.MemoryLimitBytes != 1<<30 ||
		inherited.CRI.ImagePullPolicy != "IfNotPresent" || inherited.CRI.ConflictPolicy != "Error" ||
		inherited.CRI.SeccompProfile.Type != "RuntimeDefault" ||
		len(inherited.CRI.DropCapabilities) != 1 || inherited.CRI.DropCapabilities[0] != "ALL" {
		t.Fatalf("workload defaults were lost or inherited from another entry: %#v", inherited)
	}
}

func TestRejectInvalidConfig(t *testing.T) {
	const host = "environments: {local: {runtime: host}}\n"
	const cri = "cri: {instanceName: test}\n"
	for _, tc := range []struct {
		name, input, path string
	}{
		{"empty file", "", "config"},
		{"empty document", "---", "config"},
		{"sequence", "[]", "config"},
		{"multiple documents", "{}\n---\n{}", "exactly one YAML document"},
		{"retired runtime", "runtime: host", "runtime"},
		{"retired host", "host: {}", "host"},
		{"retired output limit", "max_output_bytes: 4096", "max_output_bytes"},
		{"misplaced global workload", "cri: {instanceName: test, image: PRIVATE_VALUE}\n" + host, "cri.image"},
		{"global CRI alone", cri, "environments"},
		{"global CRI null", "cri: null\n" + host, "cri"},
		{"explicit empty map", "environments: {}", "environments"},
		{"explicit null map", "environments: null", "environments"},
		{"explicit list", "environments: [host]", "environments"},
		{"missing instance", "cri: {}\n" + host, "cri.instanceName"},
		{"empty instance", "cri: {instanceName: ''}\n" + host, "cri.instanceName"},
		{"null instance", "cri: {instanceName: null}\n" + host, "cri.instanceName"},
		{"invalid instance", "cri: {instanceName: -bad}\n" + host, "cri.instanceName"},
		{"empty endpoint", "cri: {instanceName: test, runtimeEndpoint: ''}\n" + host, "cri.runtimeEndpoint"},
		{"invalid endpoint", "cri: {instanceName: test, runtimeEndpoint: 'tcp://localhost:9000'}\n" + host, "cri.runtimeEndpoint"},
		{"empty root", "cri: {instanceName: test, emptyDirRoot: ''}\n" + host, "cri.emptyDirRoot"},
		{"unclean root", "cri: {instanceName: test, emptyDirRoot: /var/lib/../empty}\n" + host, "cri.emptyDirRoot"},
		{"legacy boolean", "cri: {instanceName: test, pruneUnconfiguredEnvironments: on}\n" + host, "cri.pruneUnconfiguredEnvironments"},
		{"missing default", "environments: {local: {runtime: host}, other: {runtime: host}}", "defaultEnvironment"},
		{"implicit default missing", "defaultEnvironment: other", "defaultEnvironment"},
		{"explicit default missing", "defaultEnvironment: host\n" + host, "defaultEnvironment"},
		{"empty default", "defaultEnvironment: ''\n" + host, "defaultEnvironment"},
		{"null default", "defaultEnvironment: null\n" + host, "defaultEnvironment"},
		{"numeric default", "defaultEnvironment: 123\n" + host, "defaultEnvironment"},
		{"numeric name", "environments: {123: {runtime: host}}", "environments"},
		{"invalid name whitespace", "environments: {' local': {runtime: host}}", "environments"},
		{"invalid name case", "environments: {A: {runtime: host}}", "environments"},
		{"invalid name suffix", "environments: {local-: {runtime: host}}", "environments"},
		{"long name", "environments: {" + strings.Repeat("x", 64) + ": {runtime: host}}", "environments"},
		{"reserved name", "environments: {default: {runtime: host}}", "environments"},
		{"host for CRI", cri + "environments: {host: {runtime: cri, cri: {image: test}}}", "environments.host.runtime"},
		{"duplicate environment mapping", host + host, "environments"},
		{"duplicate name", "environments: {local: {runtime: host}, local: {runtime: host}}", "environments.local"},
		{"duplicate setting", "environments: {local: {runtime: host, host: {workingDir: /a, workingDir: /b}}}", "environments.local.host.workingDir"},
		{"alias", "defaultEnvironment: local\nenvironments: {local: &entry {runtime: host}, copy: *entry}", "environments.copy"},
		{"null environment", "environments: {local: null}", "environments.local"},
		{"missing runtime", "environments: {local: {}}", "environments.local.runtime"},
		{"empty runtime", "environments: {local: {runtime: ''}}", "environments.local.runtime"},
		{"null runtime", "environments: {local: {runtime: null}}", "environments.local.runtime"},
		{"non-string runtime", "environments: {local: {runtime: false}}", "environments.local.runtime"},
		{"opposite block host", cri + "environments: {local: {runtime: cri, host: {}, cri: {image: test}}}", "environments.local.host"},
		{"opposite block CRI", "environments: {local: {runtime: host, cri: {}}}", "environments.local.cri"},
		{"opposite null CRI", "environments: {local: {runtime: host, cri: null}}", "environments.local.cri"},
		{"opposite null host", cri + "environments: {local: {runtime: cri, host: null, cri: {image: test}}}", "environments.local.host"},
		{"missing global CRI", "environments: {local: {runtime: cri, cri: {image: test}}}", "environments.local.runtime"},
		{"missing workload", cri + "environments: {local: {runtime: cri}}", "environments.local.cri"},
		{"missing image", cri + "environments: {local: {runtime: cri, cri: {}}}", "environments.local.cri.image"},
		{"invalid image type", cri + "environments: {local: {runtime: cri, cri: {image: true}}}", "environments.local.cri.image"},
		{"misplaced endpoint", cri + "environments: {local: {runtime: cri, cri: {image: test, runtimeEndpoint: PRIVATE_VALUE}}}", "environments.local.cri.runtimeEndpoint"},
		{"misplaced prewarm", cri + "environments: {local: {runtime: cri, prewarm: true, cri: {image: test}}}", "environments.local.prewarm"},
		{"invalid prewarm", cri + "environments: {local: {runtime: cri, cri: {image: test, prewarm: 'true'}}}", "environments.local.cri.prewarm"},
		{"invalid description", "environments: {local: {runtime: host, description: [host]}}", "environments.local.description"},
		{"invalid host type", "environments: {local: {runtime: host, host: false}}", "environments.local.host"},
		{"invalid unused entry", "defaultEnvironment: local\n" + cri + "environments: {local: {runtime: host}, lazy: {runtime: cri, cri: {image: test, lifetime: bad}}}", "environments.lazy.cri.lifetime"},
		{"invalid global shell overridden", "shell: ''\nenvironments: {local: {runtime: host, shell: bash}}", "shell"},
		{"invalid override shell", "shell: sh\nenvironments: {local: {runtime: host, shell: ''}}", "environments.local.shell"},
		{"invalid override timeout", "timeout: 30s\nenvironments: {local: {runtime: host, timeout: 0s}}", "environments.local.timeout"},
		{"invalid override limit", "maxOutputBytes: 256\nenvironments: {local: {runtime: host, maxOutputBytes: 0}}", "environments.local.maxOutputBytes"},
		{"null override timeout", "environments: {local: {runtime: host, timeout: null}}", "environments.local.timeout"},
		{"null list", "environments: {local: {runtime: host, host: {inheritEnv: null}}}", "environments.local.host.inheritEnv"},
		{"fractional limit", "maxOutputBytes: 12.5", "maxOutputBytes"},
		{"overflowing limit", "maxOutputBytes: 18446744073709551615", "maxOutputBytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.input))
			if err == nil || !strings.Contains(err.Error(), tc.path) || strings.Contains(err.Error(), "PRIVATE_VALUE") {
				t.Fatalf("expected error at %s without config values, got %v", tc.path, err)
			}
		})
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("missing config file unexpectedly loaded")
	}
}

const criWorkloadYAML = `cri:
  instanceName: test
  emptyDirRoot: /var/lib/shell/empty
environments:
  local:
    runtime: cri
    cri:
      image: test
`

func TestCRIWorkloadValidation(t *testing.T) {
	cfg := loadConfig(t, criWorkloadYAML+`      volumes: [{name: scratch, emptyDir: {}}]
      volumeMounts: [{name: scratch, mountPath: /workspace}]
      resources: {limits: {cpu: 0.5}}
      securityContext:
        seccompProfile:
          type: Localhost
          localhostProfile: /etc/security/shell.json
`)
	cri := cfg.Environments["local"].CRI
	if len(cri.Volumes) != 1 || cri.Volumes[0].EmptyDir == nil || cri.Volumes[0].HostPath != (ShellHostPath{}) ||
		len(cri.VolumeMounts) != 1 || cri.VolumeMounts[0].MountPath != "/workspace" || cri.CPULimitMillis != 500 ||
		cri.SeccompProfile != (ShellSeccompProfile{Type: "Localhost", LocalhostProfile: "/etc/security/shell.json"}) {
		t.Fatalf("CRI workload settings were lost: %#v", cri)
	}

	for _, tc := range []struct {
		name, field, path string
	}{
		{"both sources", "volumes: [{name: scratch, hostPath: {}, emptyDir: {}}]", "volumes[0]"},
		{"missing source", "volumes: [{name: scratch}]", "volumes[0]"},
		{"unsupported source", "volumes: [{name: scratch, emptyDir: {medium: Memory}}]", "volumes[0].emptyDir.medium"},
		{"null emptyDir", "volumes: [{name: scratch, emptyDir: null}]", "volumes[0].emptyDir"},
		{"fractional user", "securityContext: {runAsUser: 0.9}", "securityContext.runAsUser"},
		{"fractional group", "securityContext: {runAsUser: 0, runAsGroup: 0.9}", "securityContext.runAsGroup"},
		{"legacy boolean", "securityContext: {allowPrivilegeEscalation: on}", "securityContext.allowPrivilegeEscalation"},
		{"invalid command scalar", "command: [123]", "command[0]"},
		{"null argument", "args: [sleep, null, infinity]", "args[1]"},
		{"empty conflict policy", "conflictPolicy: ''", "conflictPolicy"},
		{"empty lifetime", "lifetime: ''", "lifetime"},
		{"unknown seccomp type", "securityContext: {seccompProfile: {type: Other}}", "securityContext.seccompProfile.type"},
		{"localhost needs path", "securityContext: {seccompProfile: {type: Localhost}}", "securityContext.seccompProfile.localhostProfile"},
		{"localhost path must be absolute", "securityContext: {seccompProfile: {type: Localhost, localhostProfile: profiles/seccomp.json}}", "securityContext.seccompProfile.localhostProfile"},
		{"localhost path must be clean", "securityContext: {seccompProfile: {type: Localhost, localhostProfile: /etc/security/../seccomp.json}}", "securityContext.seccompProfile.localhostProfile"},
		{"extraneous path", "securityContext: {seccompProfile: {type: RuntimeDefault, localhostProfile: /etc/security/seccomp.json}}", "securityContext.seccompProfile.localhostProfile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, criWorkloadYAML+"      "+tc.field))
			want := "environments.local.cri." + tc.path
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected error at %s, got %v", want, err)
			}
		})
	}
	noRoot := strings.Replace(criWorkloadYAML, "  emptyDirRoot: /var/lib/shell/empty\n", "", 1)
	_, err := Load(writeConfig(t, noRoot+"      volumes: [{name: scratch, emptyDir: {}}]"))
	if err == nil || !strings.Contains(err.Error(), "environments.local.cri.volumes[0].emptyDir") ||
		!strings.Contains(err.Error(), "cri.emptyDirRoot") {
		t.Fatalf("expected error for emptyDir with no global root, got %v", err)
	}
}
