package store

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const quadletRecord = "quadlets"

const (
	sharedNetworkUnit = "podme.network"
	sharedNetworkName = "podme"
)

func systemdUnitFor(fileName string) string {
	base := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	if strings.HasSuffix(fileName, ".pod") {
		return base + "-pod.service"
	}
	return base + ".service"
}

func readQuadletRecord(app string) ([]string, error) {
	cacheDir, err := GetCacheDir(app)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(cacheDir, quadletRecord))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for line := range strings.SplitSeq(string(data), "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

func writeQuadletRecord(app string, names []string) error {
	cacheDir, err := GetCacheDir(app)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(cacheDir, quadletRecord), []byte(strings.Join(names, "\n")+"\n"), filePerm)
}

func appQuadlets(app string) ([]string, error) {
	recorded, err := readQuadletRecord(app)
	if err != nil {
		return nil, err
	}
	if len(recorded) > 0 {
		return recorded, nil
	}
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return nil, err
	}
	matches, err := filepath.Glob(filepath.Join(systemdDir, app+"-*.container"))
	if err != nil {
		return nil, err
	}
	matches = slices.DeleteFunc(matches, func(path string) bool {
		return !unitBelongsToApp(path, app)
	})
	exact := filepath.Join(systemdDir, app+".container")
	if _, err := os.Stat(exact); err == nil {
		matches = append(matches, exact)
	}
	pod := filepath.Join(systemdDir, app+".pod")
	if _, err := os.Stat(pod); err == nil {
		matches = append(matches, pod)
	}
	if len(matches) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, filepath.Base(match))
	}
	slices.Sort(names)
	return names, nil
}

func unitBelongsToApp(path, app string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "Pod="+app+".pod" || trimmed == "ContainerName="+app {
			return true
		}
	}
	return false
}

func appUnits(app string) ([]string, error) {
	quadlets, err := appQuadlets(app)
	if err != nil {
		return nil, err
	}
	units := make([]string, 0, len(quadlets))
	for _, quadlet := range quadlets {
		if strings.HasSuffix(quadlet, ".pod") {
			return []string{systemdUnitFor(quadlet)}, nil
		}
		units = append(units, systemdUnitFor(quadlet))
	}
	return units, nil
}

func systemctlAction(ctx context.Context, app, action string) error {
	units, err := appUnits(app)
	if err != nil {
		return err
	}
	if len(units) == 0 {
		return notInstalled(app)
	}
	args := append([]string{"systemctl", "--user", action}, units...)
	if err := run(ctx, 2*time.Minute, args...); err != nil {
		return err
	}
	slog.Debug("systemctl "+action+" done", slog.String("app", app), slog.Any("units", units))
	return nil
}

func ensureSharedNetworkUnit(systemdDir string) error {
	content := "[Network]\nNetworkName=" + sharedNetworkName + "\n"
	return writeFileAtomic(filepath.Join(systemdDir, sharedNetworkUnit), []byte(content), filePerm)
}

// addPodNetworkConfig adds the shared network and optional service DNS alias to
// a [Pod] section. Podlet puts networks on containers for --pod composes, which
// cannot work because pod members share the pod's network namespace, so Podme
// attaches the network on the pod unit itself.
func addPodNetworkConfig(content, alias string) (string, bool) {
	lines := strings.Split(content, "\n")
	header := sectionHeader(lines, "[Pod]")
	if header < 0 {
		return content, false
	}
	end := len(lines)
	for i := header + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "[") {
			end = i
			break
		}
	}
	hasNetwork := false
	hasAlias := alias == ""
	for _, line := range lines[header+1 : end] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "Network="+sharedNetworkUnit {
			hasNetwork = true
		}
		if alias != "" && trimmed == "NetworkAlias="+alias {
			hasAlias = true
		}
	}
	var add []string
	if !hasNetwork {
		add = append(add, "Network="+sharedNetworkUnit)
	}
	if !hasAlias {
		add = append(add, "NetworkAlias="+alias)
	}
	if len(add) == 0 {
		return content, false
	}
	lines = slices.Insert(lines, header+1, add...)
	return strings.Join(lines, "\n"), true
}

func patchPodNetworkFile(path, alias string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if sectionHeader(strings.Split(string(data), "\n"), "[Pod]") < 0 {
		return fmt.Errorf("%s has no [Pod] section", filepath.Base(path))
	}
	updated, changed := addPodNetworkConfig(string(data), alias)
	if !changed {
		return nil
	}
	return os.WriteFile(path, []byte(updated), filePerm)
}

func generateQuadlets(ctx context.Context, podlet, composePath, systemdDir string, usePod, sharedNetwork bool, networkAlias string) (names []string, err error) {
	tmpDir, err := os.MkdirTemp("", "podme-quadlet-")
	if err != nil {
		return nil, fmt.Errorf("failed to create a temporary directory for podlet: %w", err)
	}
	var copied []string
	defer func() {
		if rmErr := os.RemoveAll(tmpDir); rmErr != nil {
			slog.Warn("failed to remove the temporary podlet directory", slog.String("path", tmpDir), slog.Any("error", rmErr))
		}
		if err == nil {
			return
		}
		for _, name := range copied {
			if rmErr := os.Remove(filepath.Join(systemdDir, name)); rmErr != nil && !os.IsNotExist(rmErr) {
				slog.Warn("failed to remove a copied unit after a failed generation", slog.String("unit", name), slog.Any("error", rmErr))
			}
		}
	}()

	// --install lets the Quadlet generator wire the units into default.target,
	// which is the only way a generated unit can start at boot.
	args := []string{podlet, "--file", tmpDir, "--overwrite", "--install", "compose"}
	if usePod {
		args = append(args, "--pod")
	}
	args = append(args, composePath)

	slog.Info("running podlet", slog.String("compose", composePath), slog.Bool("pod", usePod))
	if output, err := runOut(ctx, 2*time.Minute, args...); err != nil {
		if text := strings.TrimSpace(string(output)); text != "" {
			return nil, fmt.Errorf("podlet: %w: %s", err, text)
		}
		return nil, err
	}

	if sharedNetwork && !usePod {
		return nil, fmt.Errorf("host-network apps cannot join the shared Podman network")
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read the units podlet generated: %w", err)
	}
	names = make([]string, 0, len(entries))
	podFiles := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if sharedNetwork && strings.HasSuffix(name, ".pod") {
			if err := patchPodNetworkFile(filepath.Join(tmpDir, name), networkAlias); err != nil {
				return nil, fmt.Errorf("attaching %s to the shared network: %w", name, err)
			}
			podFiles++
		}
		dest := filepath.Join(systemdDir, name)
		if err := copyFile(filepath.Join(tmpDir, name), dest); err != nil {
			return nil, fmt.Errorf("failed to install the generated unit %s: %w", name, err)
		}
		copied = append(copied, name)
		if _, err := patchSELinuxUnitFile(dest, name); err != nil {
			return nil, fmt.Errorf("failed to apply SELinux label to the generated unit %s: %w", name, err)
		}
		names = append(names, name)
	}
	if sharedNetwork && podFiles == 0 {
		return nil, fmt.Errorf("podlet did not generate a pod unit to attach to the shared network")
	}
	slices.Sort(names)
	return names, nil
}
