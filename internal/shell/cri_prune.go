package shell

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

func prepareCRI(ctx context.Context, client criClient, cfg config.Config, paths []criHostPath) error {
	cri := cfg.CRI
	if cri == nil {
		return nil
	}
	labels := ownershipLabels(cri.InstanceName)
	sandboxes, err := client.ListPodSandboxes(ctx, labels)
	if err != nil {
		return fmt.Errorf("inventory CRI sandboxes through cri.runtimeEndpoint: %w", err)
	}

	if err := checkVolumeSeparation(cri.EmptyDirRoot, paths); err != nil {
		return err
	}
	for name, effective := range cfg.Environments {
		if effective.Runtime != "cri" {
			continue
		}
		for _, volume := range effective.CRI.Volumes {
			if volume.EmptyDir != nil {
				location := newEmptyDirLocation(cri.EmptyDirRoot, cri.RuntimeEndpoint, cri.InstanceName, name)
				if err := location.checkParent(); err != nil {
					return fmt.Errorf("check cri.emptyDirRoot for environment %q: %w", name, err)
				}
				break
			}
		}
	}

	counts := sandboxIDCounts(sandboxes)
	var failures []error
	for _, sandbox := range sandboxes {
		if !matchesOwnership(sandbox.GetLabels(), labels) {
			continue
		}
		id := sandbox.GetId()
		environment := sandbox.GetLabels()[environmentLabelKey]
		if effective, ok := cfg.Environments[environment]; ok && effective.Runtime == "cri" {
			continue
		}
		logger := criLifecycleLogger("prune", "retired").With("environment", environment, "sandbox", id)
		if !cri.PruneUnconfiguredEnvironments {
			logger.Warn("unconfigured CRI sandbox remains on the runtime; restore its environment or enable cri.pruneUnconfiguredEnvironments")
			continue
		}
		if id == "" || counts[id] != 1 {
			failures = append(failures, fmt.Errorf("confirm CRI sandbox identity for environment %q: missing or duplicate sandbox ID %q", environment, id))
			continue
		}
		var evidence []emptyDirEvidence
		if environmentLabel.MatchString(environment) && environment != "host" && environment != "default" {
			containers, err := client.ListContainers(ctx, id)
			if err != nil {
				logger.Warn("could not inspect retired emptyDir annotations; check the original cri.emptyDirRoot for manual cleanup", "error", err)
			} else {
				evidence = sandboxEmptyDirs(containers, id, cri.InstanceName, environment, logger)
			}
		} else {
			logger.Warn("retired sandbox has no usable environment label for emptyDir attribution; check the original cri.emptyDirRoot for manual cleanup")
		}

		if err := checkVolumeSeparation(cri.EmptyDirRoot, paths); err != nil {
			failures = append(failures, fmt.Errorf("prune CRI sandbox %q for environment %q: %w", id, environment, err))
			continue
		}
		// Sandbox removal also removes its member containers.
		if err := client.RemovePodSandbox(ctx, id); err != nil {
			failures = append(failures, fmt.Errorf("prune CRI sandbox %q for environment %q: %w", id, environment, err))
			continue
		}
		logger.Info("removed unconfigured CRI sandbox")
		location := newEmptyDirLocation(cri.EmptyDirRoot, cri.RuntimeEndpoint, cri.InstanceName, environment)
		for _, generation := range evidence {
			if err := location.retire(generation, paths, logger); err != nil {
				failures = append(failures, fmt.Errorf("prune CRI sandbox %q for environment %q: %w", id, environment, err))
			}
		}
	}
	return errors.Join(failures...)
}

func sandboxIDCounts(sandboxes []*runtimeapi.PodSandbox) map[string]int {
	counts := make(map[string]int, len(sandboxes))
	for _, sandbox := range sandboxes {
		counts[sandbox.GetId()]++
	}
	return counts
}

func sandboxEmptyDirs(containers []*runtimeapi.Container, id, instance, environment string, logger *slog.Logger) []emptyDirEvidence {
	counts := make(map[string]int, len(containers))
	for _, container := range containers {
		counts[container.GetId()]++
	}
	var evidence []emptyDirEvidence
	for _, container := range containers {
		if container.GetPodSandboxId() != id || !isExpectedWorkloadContainer(container, instance, environment) {
			continue
		}
		generation := emptyDirAnnotations(container.GetAnnotations())
		if generation == (emptyDirEvidence{}) {
			continue
		}
		if container.GetId() == "" || counts[container.GetId()] != 1 {
			logger.Warn("could not attribute retired emptyDir to a unique container; check the original cri.emptyDirRoot for manual cleanup", "container", container.GetId())
			continue
		}
		evidence = append(evidence, generation)
	}
	return evidence
}
