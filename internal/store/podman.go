package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// appVolumeNames returns the exact top-level volume names for an installed
// app. The cached rendered compose is authoritative; fall back to the store
// compose for an app whose cache compose is missing.
func appVolumeNames(app string) ([]string, error) {
	cacheDir, err := GetCacheDir(app)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(cacheDir, composeFileName))
	if errors.Is(err, os.ErrNotExist) {
		storeDir, storeErr := GetStoreDir()
		if storeErr != nil {
			return nil, storeErr
		}
		data, err = os.ReadFile(filepath.Join(storeDir, app, composeFileName))
	}
	if err != nil {
		return nil, err
	}
	names, err := composeVolumeNames(string(data))
	if err != nil {
		return nil, fmt.Errorf("reading compose volumes: %w", err)
	}
	return names, nil
}

func listVolumes(ctx context.Context, prefix string) ([]string, error) {
	out, err := runOut(ctx, 30*time.Second, "podman", "volume", "ls", "--format", "{{.Name}}")
	if err != nil {
		return nil, err
	}
	var names []string
	for line := range strings.SplitSeq(string(out), "\n") {
		name := strings.TrimSpace(line)
		if name == "" || !strings.HasPrefix(name, prefix) {
			continue
		}
		names = append(names, name)
	}
	return names, nil
}

func removeVolume(ctx context.Context, name string) error {
	return run(ctx, 30*time.Second, "podman", "volume", "rm", name)
}

// removeVolumeForce also removes a volume still referenced by a container.
// Podman removes that container; the app pod or unit definition stays, so a
// reinstall recreates it.
func removeVolumeForce(ctx context.Context, name string) error {
	return run(ctx, 30*time.Second, "podman", "volume", "rm", "--force", name)
}

func isCaddyVolume(name string) bool {
	return name == caddyDataVolume || name == caddyCfgVolume
}

func PurgeVolumes(ctx context.Context) error {
	return purgeVolumes(ctx, true)
}

// PurgeVolumesDeferCaddy removes networks and app data but leaves Caddy's
// volumes for PurgeCaddyVolumes. The web API uses it so it can send its
// response through Caddy before removing the Caddy container.
func PurgeVolumesDeferCaddy(ctx context.Context) error {
	return purgeVolumes(ctx, false)
}

func purgeVolumes(ctx context.Context, includeCaddy bool) error {
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	var cleanupErrs []error
	if err := purgeAppNetworks(ctx); err != nil {
		slog.Warn("failed to purge app networks", slog.Any("error", err))
		cleanupErrs = append(cleanupErrs, fmt.Errorf("purging app networks: %w", err))
	}
	cleanupErrs = append(cleanupErrs, stopInstalledAppsLocked(ctx)...)
	if includeCaddy {
		if err := stopCaddyLocked(ctx); err != nil {
			cleanupErrs = append(cleanupErrs, err)
		}
	}

	slog.Debug("purging volumes", slog.Bool("caddy", includeCaddy))
	err = removeMatchingVolumes(ctx, func(name string) bool {
		return includeCaddy || !isCaddyVolume(name)
	})
	if err != nil {
		cleanupErrs = append(cleanupErrs, err)
	}
	return errors.Join(cleanupErrs...)
}

// stopInstalledAppsLocked stops every app unit so systemd's Restart=always does
// not recreate a stopped container and its volume while purge runs. The caller
// holds the store lock.
func stopInstalledAppsLocked(ctx context.Context) []error {
	installed, err := InstalledAppNames()
	if err != nil {
		return []error{fmt.Errorf("listing installed apps: %w", err)}
	}
	names := make([]string, 0, len(installed))
	for name := range installed {
		if name != caddyComposeName {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var errs []error
	for _, app := range names {
		if err := stopApp(ctx, app); err != nil && !strings.Contains(err.Error(), "service not found") {
			errs = append(errs, fmt.Errorf("stopping %s: %w", app, err))
		}
	}
	return errs
}

func stopCaddyLocked(ctx context.Context) error {
	installed, err := caddyInstalled()
	if err != nil {
		return fmt.Errorf("checking caddy: %w", err)
	}
	if !installed {
		return nil
	}
	if err := run(ctx, 2*time.Minute, "systemctl", "--user", "stop", caddyUnit); err != nil {
		return fmt.Errorf("stopping caddy: %w", err)
	}
	return nil
}

func PurgeCaddyVolumes(ctx context.Context) error {
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	var cleanupErrs []error
	if err := stopCaddyLocked(ctx); err != nil {
		cleanupErrs = append(cleanupErrs, err)
	}
	if err := removeMatchingVolumes(ctx, isCaddyVolume); err != nil {
		cleanupErrs = append(cleanupErrs, err)
	}
	return errors.Join(cleanupErrs...)
}

func removeMatchingVolumes(ctx context.Context, match func(string) bool) error {
	names, err := listVolumes(ctx, volumePrefix)
	if err != nil {
		return fmt.Errorf("podman volume ls: %w", err)
	}
	var cleanupErrs []error
	for _, name := range names {
		if !match(name) {
			continue
		}
		if err := removeVolumeForce(ctx, name); err != nil {
			slog.Warn("failed to remove volume", slog.String("volume", name), slog.Any("error", err))
			cleanupErrs = append(cleanupErrs, fmt.Errorf("removing volume %s: %w", name, err))
		}
	}
	return errors.Join(cleanupErrs...)
}
