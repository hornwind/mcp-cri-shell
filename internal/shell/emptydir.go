package shell

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/hornwind/mcp-cri-shell/internal/config"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

const (
	emptyDirAnnotation     = "mcp-cri-shell.io/empty-dir"
	emptyDirRootAnnotation = "mcp-cri-shell.io/empty-dir-root"
)

var (
	generationName   = regexp.MustCompile(`^work-[0-9]+$`)
	environmentLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

type criHostPath struct {
	configPath string
	path       string
}

func criHostPaths(environments map[string]config.ShellEffective) []criHostPath {
	var paths []criHostPath
	for _, name := range slices.Sorted(maps.Keys(environments)) {
		effective := environments[name]
		if effective.Runtime != "cri" {
			continue
		}
		for i, volume := range effective.CRI.Volumes {
			if volume.EmptyDir == nil {
				paths = append(paths, criHostPath{
					configPath: fmt.Sprintf("environments.%s.cri.volumes[%d].hostPath.path", name, i),
					path:       volume.HostPath.Path,
				})
			}
		}
	}
	return paths
}

type emptyDirLocation struct {
	root   string
	parent string
}

func newEmptyDirLocation(root, endpoint, instance, environment string) emptyDirLocation {
	key := sha256.Sum256([]byte(endpoint + "\x00" + instance + "\x00" + environment))
	return emptyDirLocation{root: root, parent: fmt.Sprintf("mcp-cri-shell-%x", key)}
}

func (e *criExecutor) emptyDirs() emptyDirLocation {
	return newEmptyDirLocation(e.effective.CRI.EmptyDirRoot, e.effective.CRI.RuntimeEndpoint, e.instanceName, e.effective.Name)
}

func (d emptyDirLocation) fingerprint() string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(d.root)))
}

// Check the operator-provided directory before removing an existing workload.
func (e *criExecutor) checkEmptyDirRoot() error {
	if err := checkVolumeSeparation(e.effective.CRI.EmptyDirRoot, e.hostPaths); err != nil {
		return err
	}
	if e.model.emptyDirRoot == "" {
		return nil
	}
	return e.emptyDirs().checkParent()
}

func (d emptyDirLocation) checkParent() error {
	parent, err := d.openParent(true)
	if err != nil {
		return err
	}
	defer parent.Close()
	probe, err := makePrivateDir(parent, "check-")
	if err != nil {
		return err
	}
	return parent.Remove(probe)
}

func (d emptyDirLocation) openParent(create bool) (*os.Root, error) {
	if !filepath.IsAbs(d.root) || filepath.Clean(d.root) != d.root {
		return nil, errors.New("cri.emptyDirRoot must use a clean absolute path")
	}
	resolved, err := filepath.EvalSymlinks(d.root)
	if err != nil {
		return nil, err
	}
	if resolved != d.root {
		return nil, errors.New("cri.emptyDirRoot must use its real path without symlinks")
	}
	root, err := os.OpenRoot(d.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := privateDir(root, "."); err != nil {
		return nil, err
	}
	if create {
		if err := root.Mkdir(d.parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	if err := privateDir(root, d.parent); err != nil {
		return nil, err
	}
	return root.OpenRoot(d.parent)
}

func privateDir(root *os.Root, path string) error {
	info, err := root.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm() != 0700 {
		return fmt.Errorf("%q must be a private real directory owned by the MCP user (mode 0700)", filepath.Join(root.Name(), path))
	}
	return nil
}

func makePrivateDir(parent *os.Root, prefix string) (string, error) {
	for {
		var random [8]byte
		_, _ = rand.Read(random[:])
		name := fmt.Sprintf("%s%d", prefix, binary.BigEndian.Uint64(random[:]))
		err := parent.Mkdir(name, 0700)
		if !errors.Is(err, os.ErrExist) {
			return name, err
		}
	}
}

// Only the leaf directories are bind-mounted. The generation stays private on the host.
func (e *criExecutor) mountEmptyDirs(cfg *runtimeapi.ContainerConfig) error {
	if e.model.emptyDirRoot == "" {
		return nil
	}
	location := e.emptyDirs()
	parent, err := location.openParent(false)
	if err != nil {
		return err
	}
	defer parent.Close()
	generation, err := makePrivateDir(parent, "work-")
	if err != nil {
		return err
	}
	paths := make(map[string]string)
	for i, mount := range cfg.Mounts {
		if mount.HostPath != "" {
			continue
		}
		name := e.model.mounts[i].VolumeName
		path, ok := paths[name]
		if !ok {
			path = filepath.Join(generation, fmt.Sprint(i))
			if err := parent.Mkdir(path, 0700); err != nil {
				return errors.Join(err, parent.RemoveAll(generation))
			}
			// The image UID can differ from the MCP user. The 0700 parent protects host access.
			if err := parent.Chmod(path, 0777); err != nil {
				return errors.Join(err, parent.RemoveAll(generation))
			}
			paths[name] = path
		}
		mount.HostPath = filepath.Join(location.root, location.parent, path)
	}
	cfg.Annotations[emptyDirAnnotation] = generation
	cfg.Annotations[emptyDirRootAnnotation] = location.fingerprint()
	return nil
}

type emptyDirEvidence struct {
	generation  string
	fingerprint string
}

func emptyDirAnnotations(annotations map[string]string) emptyDirEvidence {
	return emptyDirEvidence{annotations[emptyDirAnnotation], annotations[emptyDirRootAnnotation]}
}

// Retire only a generation recorded by the removed workload.
func (d emptyDirLocation) retire(evidence emptyDirEvidence, paths []criHostPath, logger *slog.Logger) error {
	if evidence == (emptyDirEvidence{}) {
		return nil
	}
	if d.root == "" || !generationName.MatchString(evidence.generation) || evidence.fingerprint != d.fingerprint() {
		logger.Warn("could not attribute retired emptyDir; check the original cri.emptyDirRoot for manual cleanup")
		return nil
	}
	path := filepath.Join(d.root, d.parent, evidence.generation)
	parent, err := d.openParent(false)
	if err != nil {
		logger.Warn("could not verify retired emptyDir path; check the original cri.emptyDirRoot for manual cleanup", "location", path, "error", err)
		return nil
	}
	defer parent.Close()
	if err := checkVolumeSeparation(d.root, paths); err != nil {
		logger.Warn("could not verify retired emptyDir separation from hostPath; check the recorded location for manual cleanup", "location", path, "error", err)
		return nil
	}
	if err := privateDir(parent, evidence.generation); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logger.Warn("could not verify retired emptyDir path; check the original cri.emptyDirRoot for manual cleanup", "location", path, "error", err)
		}
		return nil
	}
	if err := parent.RemoveAll(evidence.generation); err != nil {
		logger.Warn("could not remove retired emptyDir; check permissions and remove the recorded location manually", "location", path, "error", err)
		return fmt.Errorf("remove retired emptyDir %q: %w", path, err)
	}
	return nil
}

func checkVolumeSeparation(root string, paths []criHostPath) error {
	if root == "" || len(paths) == 0 {
		return nil
	}
	resolvedRoot, rootErr := resolveExistingPrefix(root)
	for _, source := range paths {
		if pathsOverlap(root, source.path) {
			return fmt.Errorf("cri.emptyDirRoot and %s must not overlap", source.configPath)
		}
		// An unresolved root cannot be opened for disk cleanup.
		if rootErr != nil {
			continue
		}
		host, err := resolveExistingPrefix(source.path)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", source.configPath, err)
		}
		if pathsOverlap(resolvedRoot, host) {
			return fmt.Errorf("cri.emptyDirRoot and %s must not overlap", source.configPath)
		}
	}
	return nil
}

func pathsOverlap(a, b string) bool {
	a = strings.TrimSuffix(a, "/") + "/"
	b = strings.TrimSuffix(b, "/") + "/"
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func resolveExistingPrefix(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("path must be clean and absolute")
	}
	prefix := path
	for {
		_, err := os.Lstat(prefix)
		if !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return "", err
			}
			break
		}
		prefix = filepath.Dir(prefix)
	}
	base, err := filepath.EvalSymlinks(prefix)
	if err != nil {
		return "", err
	}
	suffix, err := filepath.Rel(prefix, path)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, suffix), nil
}
