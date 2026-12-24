package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
)

const (
	appNetworkPrefix  = "podme-"
	appNetworkOptions = "isolate=strict"
)

// legacySharedServices are shared-service apps from before the Redis removal.
var legacySharedServices = []string{"redis"}

// appNetworkName returns the Podman network owned by one app pod.
func appNetworkName(app string) (string, error) {
	if err := validateAppName(app); err != nil {
		return "", err
	}
	return appNetworkPrefix + app, nil
}

func isPodmeNetworkName(name string) bool {
	if name == sharedNetworkName {
		return true
	}
	if !strings.HasPrefix(name, appNetworkPrefix) {
		return false
	}
	return validateAppName(strings.TrimPrefix(name, appNetworkPrefix)) == nil
}

func appNetworkUnitContent(name string) string {
	return "[Network]\nNetworkName=" + name + "\nOptions=" + appNetworkOptions + "\n"
}

func listNetworkNames(ctx context.Context) ([]string, error) {
	out, err := runOut(ctx, 30*time.Second, "podman", "network", "ls", "--format", "{{.Name}}")
	if err != nil {
		return nil, err
	}
	var names []string
	for line := range strings.SplitSeq(string(out), "\n") {
		name := strings.TrimSpace(line)
		if name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

// verifyStrictNetwork checks that an existing Podman network carries the
// isolate=strict option. This also catches a runtime that accepted the option
// at create time without applying it (or an older netavark that ignores it).
func verifyStrictNetwork(ctx context.Context, name string) error {
	out, err := runOut(ctx, 30*time.Second, "podman", "network", "inspect", name, "--format", "{{json .Options}}")
	if err != nil {
		return fmt.Errorf("inspecting network %s: %w", name, err)
	}
	var opts map[string]string
	if err := json.Unmarshal(out, &opts); err != nil {
		return fmt.Errorf("reading network %s options: %w", name, err)
	}
	if opts["isolate"] != "strict" {
		return fmt.Errorf("network %s exists without isolate=strict; remove it or recreate it with --opt isolate=strict", name)
	}
	return nil
}

// ensureNetworkExists creates a Podman bridge network if it does not exist and
// verifies strict isolation when requireStrict is set.
func ensureNetworkExists(ctx context.Context, name string, createStrict, requireStrict bool) error {
	if !isPodmeNetworkName(name) {
		return fmt.Errorf("invalid Podme network name %q", name)
	}
	names, err := listNetworkNames(ctx)
	if err != nil {
		return fmt.Errorf("listing Podman networks: %w", err)
	}
	if slices.Contains(names, name) {
		if !requireStrict {
			return nil
		}
		return verifyStrictNetwork(ctx, name)
	}
	args := []string{"podman", "network", "create"}
	if createStrict {
		args = append(args, "--opt", appNetworkOptions)
	}
	args = append(args, name)
	if err := run(ctx, 30*time.Second, args...); err != nil {
		return fmt.Errorf("creating network %s: %w", name, err)
	}
	if requireStrict {
		if err := verifyStrictNetwork(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// ensureAppNetwork writes the per-app .network unit and creates the strict
// isolated Podman network if needed. Callers hold the store lock.
func ensureAppNetwork(ctx context.Context, app string) (string, error) {
	name, err := appNetworkName(app)
	if err != nil {
		return "", err
	}
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(systemdDir, dirPerm); err != nil {
		return "", fmt.Errorf("creating the systemd directory: %w", err)
	}
	unitPath := filepath.Join(systemdDir, name+".network")
	want := []byte(appNetworkUnitContent(name))
	existing, readErr := os.ReadFile(unitPath)
	if readErr != nil || string(existing) != string(want) {
		if err := writeFileAtomic(unitPath, want, filePerm); err != nil {
			return "", fmt.Errorf("writing network unit %s: %w", name+".network", err)
		}
	}
	if err := ensureNetworkExists(ctx, name, true, true); err != nil {
		return "", err
	}
	return name, nil
}

func ensureLegacyNetwork(ctx context.Context) error {
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(systemdDir, dirPerm); err != nil {
		return fmt.Errorf("creating the systemd directory: %w", err)
	}
	if err := ensureSharedNetworkUnit(systemdDir); err != nil {
		return err
	}
	// Existing installs keep their original podme network options. A newly
	// created legacy network is strict as well.
	return ensureNetworkExists(ctx, sharedNetworkName, true, false)
}

func setPodNetworkConfig(content string, networks []string, alias string) (string, bool, error) {
	lines := strings.Split(content, "\n")
	header := sectionHeader(lines, "[Pod]")
	if header < 0 {
		if len(networks) == 0 && alias == "" {
			return content, false, nil
		}
		return "", false, fmt.Errorf("pod unit has no [Pod] section")
	}
	end := len(lines)
	for i := header + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "[") {
			end = i
			break
		}
	}

	clean := make([]string, 0, len(networks))
	for _, name := range networks {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !isPodmeNetworkName(name) {
			return "", false, fmt.Errorf("invalid Podme network name %q", name)
		}
		if !slices.Contains(clean, name) {
			clean = append(clean, name)
		}
	}
	slices.Sort(clean)
	if alias != "" {
		if err := validateAppName(alias); err != nil {
			return "", false, fmt.Errorf("invalid network alias %q: %w", alias, err)
		}
	}

	out := make([]string, 0, len(lines)+len(clean)+1)
	out = append(out, lines[:header+1]...)
	for _, name := range clean {
		out = append(out, "Network="+name+".network")
	}
	if alias != "" {
		out = append(out, "NetworkAlias="+alias)
	}
	for _, line := range lines[header+1 : end] {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Network=") || strings.HasPrefix(trimmed, "NetworkAlias=") {
			continue
		}
		out = append(out, line)
	}
	out = append(out, lines[end:]...)
	updated := strings.Join(out, "\n")
	return updated, updated != content, nil
}

func patchPodNetworkFile(path string, networks []string, alias string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	updated, changed, err := setPodNetworkConfig(string(data), networks, alias)
	if err != nil {
		return false, err
	}
	if !changed {
		return false, nil
	}
	if err := os.WriteFile(path, []byte(updated), filePerm); err != nil {
		return false, err
	}
	return true, nil
}

func parsePodUnitNetworks(content string) []string {
	lines := strings.Split(content, "\n")
	header := sectionHeader(lines, "[Pod]")
	if header < 0 {
		return nil
	}
	var networks []string
	for i := header + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "[") {
			break
		}
		value, ok := strings.CutPrefix(trimmed, "Network=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		value = strings.TrimSuffix(value, ".network")
		if !isPodmeNetworkName(value) {
			continue
		}
		if !slices.Contains(networks, value) {
			networks = append(networks, value)
		}
	}
	return networks
}

func appPodFileName(app string) (string, error) {
	quadlets, err := appQuadlets(app)
	if err != nil {
		return "", err
	}
	for _, quadlet := range quadlets {
		if strings.HasSuffix(quadlet, ".pod") {
			return quadlet, nil
		}
	}
	return "", nil
}

func podFileNameFromUnits(units []string) string {
	for _, unit := range units {
		if strings.HasSuffix(unit, ".pod") {
			return unit
		}
	}
	return ""
}

// appCurrentNetworks reads the networks currently recorded in the app's pod
// unit. Existing pre-isolation installs report "podme"; migrated installs
// report their per-app network.
func appCurrentNetworks(app string) ([]string, error) {
	podFile, err := appPodFileName(app)
	if err != nil {
		return nil, err
	}
	if podFile == "" {
		return nil, nil
	}
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(systemdDir, podFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return parsePodUnitNetworks(string(data)), nil
}

func installedAppRequires(app string) []string {
	cacheDir, err := GetCacheDir(app)
	if err == nil {
		metaPath := filepath.Join(cacheDir, metaFileName)
		if _, statErr := os.Stat(metaPath); statErr == nil {
			return ReadAppMeta(cacheDir).Requires
		}
	}
	storeDir, err := GetStoreDir()
	if err != nil {
		return nil
	}
	return ReadAppMeta(filepath.Join(storeDir, app)).Requires
}

func serviceDesiredNetworks(service string, extra []string, excludeApp string) ([]string, error) {
	installed, err := InstalledAppNames()
	if err != nil {
		return nil, err
	}
	var networks []string
	add := func(name string) {
		if isPodmeNetworkName(name) && !slices.Contains(networks, name) {
			networks = append(networks, name)
		}
	}
	for app := range installed {
		if app == service || app == excludeApp || isSharedServiceApp(app) {
			continue
		}
		if !slices.Contains(installedAppRequires(app), service) {
			continue
		}
		nets, err := appCurrentNetworks(app)
		if err != nil {
			return nil, fmt.Errorf("reading networks for %s: %w", app, err)
		}
		if len(nets) == 0 {
			// An installed app whose pod unit could not be read is kept on the
			// legacy network rather than being silently disconnected.
			nets = []string{sharedNetworkName}
		}
		for _, name := range nets {
			add(name)
		}
	}
	for _, name := range extra {
		if !isPodmeNetworkName(name) {
			return nil, fmt.Errorf("invalid network %q for %s", name, service)
		}
		add(name)
	}
	if len(networks) == 0 {
		// A Podman pod always needs a network to be created and to allow live
		// attach/detach later. Keep standalone services (and services whose
		// last dependent was removed) on the Podme-owned legacy network as an
		// anchor; apps on strict per-app networks cannot reach it there.
		networks = append(networks, sharedNetworkName)
	}
	slices.Sort(networks)
	return networks, nil
}

type inspectedNetwork struct {
	Aliases []string `json:"Aliases"`
}

func podInfraNetworks(ctx context.Context, infraID string) (map[string]inspectedNetwork, error) {
	out, err := runOut(ctx, 15*time.Second, "podman", "inspect", infraID, "--format", "{{json .NetworkSettings.Networks}}")
	if err != nil {
		return nil, err
	}
	var networks map[string]inspectedNetwork
	if err := json.Unmarshal(out, &networks); err != nil {
		return nil, fmt.Errorf("reading networks for container %s: %w", infraID, err)
	}
	return networks, nil
}

func podInfraIDForPodFile(ctx context.Context, podFileName string) (string, error) {
	podUnit := systemdUnitFor(podFileName)
	out, err := runOut(ctx, 15*time.Second, "podman", "ps", "--all", "--quiet",
		"--filter", "label=PODMAN_SYSTEMD_UNIT="+podUnit)
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		id := strings.TrimSpace(line)
		if len(id) >= 12 && strings.Trim(id, "0123456789abcdef") == "" {
			return id, nil
		}
	}
	return "", nil
}

func syncServiceLiveNetworks(ctx context.Context, podFileName, service string, desired []string) error {
	if podFileName == "" {
		return nil
	}
	infraID, err := podInfraIDForPodFile(ctx, podFileName)
	if err != nil {
		return fmt.Errorf("finding the %s pod container: %w", service, err)
	}
	if infraID == "" {
		return nil
	}
	state, err := runOut(ctx, 15*time.Second, "podman", "inspect", infraID, "--format", "{{.State.Running}}")
	if err != nil {
		return fmt.Errorf("checking whether %s is running: %w", service, err)
	}
	if strings.TrimSpace(string(state)) != "true" {
		return nil
	}
	current, err := podInfraNetworks(ctx, infraID)
	if err != nil {
		return fmt.Errorf("reading %s networks: %w", service, err)
	}
	wanted := map[string]bool{}
	for _, name := range desired {
		wanted[name] = true
		if cur, ok := current[name]; ok && !slices.Contains(cur.Aliases, service) {
			if err := run(ctx, 30*time.Second, "podman", "network", "disconnect", name, infraID); err != nil {
				return fmt.Errorf("resetting alias on %s for %s: %w", name, service, err)
			}
		}
		if _, ok := current[name]; !ok || !slices.Contains(current[name].Aliases, service) {
			if err := run(ctx, 30*time.Second, "podman", "network", "connect", "--alias", service, name, infraID); err != nil {
				return fmt.Errorf("connecting %s to %s: %w", service, name, err)
			}
		}
	}
	for name := range current {
		if !isPodmeNetworkName(name) || wanted[name] {
			continue
		}
		if err := run(ctx, 30*time.Second, "podman", "network", "disconnect", name, infraID); err != nil {
			return fmt.Errorf("disconnecting %s from %s: %w", service, name, err)
		}
	}
	return nil
}

// applyServiceNetworks updates a shared service pod unit and running pod so it
// is attached to exactly the requested Podme networks with its service alias.
// Callers hold the store lock.
func applyServiceNetworks(ctx context.Context, service string, desired []string) error {
	podFile, err := appPodFileName(service)
	if err != nil {
		return err
	}
	if podFile == "" {
		return nil
	}
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return err
	}
	for _, name := range desired {
		if name == sharedNetworkName {
			if err := ensureLegacyNetwork(ctx); err != nil {
				return err
			}
			continue
		}
		app := strings.TrimPrefix(name, appNetworkPrefix)
		if _, err := ensureAppNetwork(ctx, app); err != nil {
			return err
		}
	}
	podPath := filepath.Join(systemdDir, podFile)
	changed, err := patchPodNetworkFile(podPath, desired, service)
	if err != nil {
		return fmt.Errorf("updating the %s pod network unit: %w", service, err)
	}
	if changed {
		slog.Debug("service pod networks updated", slog.String("service", service), slog.Any("networks", desired))
	}
	if err := syncServiceLiveNetworks(ctx, podFile, service, desired); err != nil {
		return err
	}
	if changed {
		if err := daemonReload(ctx); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %w", err)
		}
	}
	return nil
}

func syncServiceNetworks(ctx context.Context, service string, extra []string, excludeApp string) error {
	desired, err := serviceDesiredNetworks(service, extra, excludeApp)
	if err != nil {
		return err
	}
	return applyServiceNetworks(ctx, service, desired)
}

func syncRequiredServices(ctx context.Context, requires []string, extra []string, excludeApp string) error {
	var errs []error
	seen := map[string]bool{}
	for _, service := range requires {
		if seen[service] {
			continue
		}
		seen[service] = true
		if slices.Contains(legacySharedServices, service) {
			continue
		}
		if _, ok := stackServices[service]; !ok {
			errs = append(errs, fmt.Errorf("unknown shared service %s", service))
			continue
		}
		if err := syncServiceNetworks(ctx, service, extra, excludeApp); err != nil {
			errs = append(errs, fmt.Errorf("syncing the %s service network: %w", service, err))
		}
	}
	return errors.Join(errs...)
}

// removeAppNetwork removes one app's network after its services and pod have
// been detached. Errors removing an existing network are returned.
func removeAppNetwork(ctx context.Context, app string) error {
	name, err := appNetworkName(app)
	if err != nil {
		return err
	}
	podFile, err := appPodFileName(app)
	if err != nil {
		return fmt.Errorf("locating %s pod unit: %w", app, err)
	}
	if podFile != "" {
		infraID, err := podInfraIDForPodFile(ctx, podFile)
		if err != nil {
			return fmt.Errorf("finding %s pod container: %w", app, err)
		}
		if infraID != "" {
			current, err := podInfraNetworks(ctx, infraID)
			if err != nil {
				return fmt.Errorf("reading networks for %s: %w", app, err)
			}
			if _, ok := current[name]; ok {
				if err := run(ctx, 30*time.Second, "podman", "network", "disconnect", name, infraID); err != nil {
					return fmt.Errorf("disconnecting %s from %s: %w", app, name, err)
				}
			}
		}
	}
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return err
	}
	unitPath := filepath.Join(systemdDir, name+".network")
	if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing network unit %s: %w", name+".network", err)
	}
	names, err := listNetworkNames(ctx)
	if err != nil {
		return fmt.Errorf("listing Podman networks: %w", err)
	}
	if slices.Contains(names, name) {
		if err := run(ctx, 30*time.Second, "podman", "network", "rm", name); err != nil {
			return fmt.Errorf("removing network %s: %w", name, err)
		}
	}
	return nil
}

// purgeAppNetworks detaches shared services from per-app networks, then
// removes those networks and their units. Services keep the shared legacy
// podme network as their anchor; the legacy network itself is left for apps
// that still use it.
func purgeAppNetworks(ctx context.Context) error {
	var errs []error
	services := append(slices.Clone(dbservice.Shared), legacySharedServices...)
	for _, service := range services {
		podFile, err := appPodFileName(service)
		if err != nil {
			errs = append(errs, fmt.Errorf("locating the %s pod unit: %w", service, err))
			continue
		}
		if podFile == "" {
			continue
		}
		if err := applyServiceNetworks(ctx, service, []string{sharedNetworkName}); err != nil {
			errs = append(errs, fmt.Errorf("detaching the %s service: %w", service, err))
		}
	}
	networkNames, err := listNetworkNames(ctx)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("listing Podman networks: %w", err))...)
	}
	apps := map[string]bool{}
	for _, name := range networkNames {
		if !strings.HasPrefix(name, appNetworkPrefix) || !isPodmeNetworkName(name) {
			continue
		}
		apps[strings.TrimPrefix(name, appNetworkPrefix)] = true
	}
	// Also remove stale app network units whose Podman network is already gone.
	if systemdDir, err := GetSystemdDir(); err == nil {
		if entries, readErr := os.ReadDir(systemdDir); readErr == nil {
			for _, entry := range entries {
				unit := entry.Name()
				if entry.IsDir() || !strings.HasSuffix(unit, ".network") {
					continue
				}
				name := strings.TrimSuffix(unit, ".network")
				if name == sharedNetworkName || !isPodmeNetworkName(name) {
					continue
				}
				apps[strings.TrimPrefix(name, appNetworkPrefix)] = true
			}
		}
	}
	for app := range apps {
		if err := removeAppNetwork(ctx, app); err != nil {
			errs = append(errs, fmt.Errorf("removing network %s: %w", appNetworkPrefix+app, err))
		}
	}
	if err := daemonReload(ctx); err != nil {
		errs = append(errs, fmt.Errorf("reloading systemd: %w", err))
	}
	return errors.Join(errs...)
}
