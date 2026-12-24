package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func runAppLocked(app string, fn func() error) error {
	unlock, err := lockStore()
	if err != nil {
		return appErr(app, err)
	}
	defer unlock()
	return appErr(app, fn())
}

func StartApp(ctx context.Context, app string) error {
	return runAppLocked(app, func() error { return startApp(ctx, app) })
}

// startApp assumes the caller holds the store lock.
func startApp(ctx context.Context, app string) error { //nolint:dupl // start and stop deliberately mirror each other
	status, err := AppStatus(ctx, app)
	if err != nil {
		return err
	}
	changed, err := ensureInstalledSELinuxLabels(app)
	if err != nil {
		return err
	}
	if changed {
		if err := daemonReload(ctx); err != nil {
			return err
		}
	}
	if err := relabelAppVolumes(ctx, app); err != nil {
		return err
	}
	if status.ActiveState == "active" {
		slog.Debug("app is already running, skipping start", slog.String("app", app))
		return nil
	}
	// Images were pulled at install time, so start needs no registry and works
	// offline.
	return systemctlAction(ctx, app, "start")
}
func StopApp(ctx context.Context, app string) error {
	return runAppLocked(app, func() error { return stopApp(ctx, app) })
}

// stopApp assumes the caller holds the store lock.
func stopApp(ctx context.Context, app string) error { //nolint:dupl // start and stop deliberately mirror each other
	status, err := AppStatus(ctx, app)
	if err != nil {
		return err
	}
	if status.ActiveState == "inactive" {
		slog.Debug("app is already stopped, skipping stop", slog.String("app", app))
		return nil
	}
	return systemctlAction(ctx, app, "stop")
}
func UninstallApp(ctx context.Context, app string, allVolumes bool) error {
	unlock, err := lockStore()
	if err != nil {
		return appErr(app, err)
	}
	defer unlock()
	return appErr(app, uninstallApp(ctx, app, allVolumes))
}
func uninstallApp(ctx context.Context, app string, allVolumes bool) error {
	if app == caddyComposeName {
		return errors.New("is the Podme reverse proxy, not an app; remove it by deleting its unit")
	}

	cacheDir, err := GetCacheDir(app)
	if err != nil {
		return err
	}
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return err
	}

	quadlets, err := appQuadlets(app)
	if err != nil {
		return fmt.Errorf("looking up the units: %w", err)
	}
	if len(quadlets) == 0 {
		if _, err := os.Stat(cacheDir); err != nil {
			if os.IsNotExist(err) {
				return notInstalled(app)
			}
			return fmt.Errorf("checking whether it is installed: %w", err)
		}
	}

	var ownedVolumes map[string]bool
	if allVolumes {
		names, err := appVolumeNames(app)
		if err != nil {
			return fmt.Errorf("collecting volumes for %s: %w", app, err)
		}
		ownedVolumes = make(map[string]bool, len(names))
		for _, name := range names {
			ownedVolumes[name] = true
		}
	}

	if len(quadlets) > 0 {
		if err := systemctlAction(ctx, app, "stop"); err != nil {
			return fmt.Errorf("stopping it before uninstalling, nothing has been removed: %w", err)
		}
	}

	cleanupErrs := make([]error, 0)
	requires := installedAppRequires(app)
	detachFailed := false
	if len(requires) > 0 {
		if err := syncRequiredServices(ctx, requires, nil, app); err != nil {
			slog.Warn("failed to detach services before uninstall", slog.String("app", app), slog.Any("error", err))
			cleanupErrs = append(cleanupErrs, fmt.Errorf("detaching services: %w", err))
			detachFailed = true
		}
	}
	if !detachFailed {
		if err := removeAppNetwork(ctx, app); err != nil {
			slog.Warn("failed to remove app network", slog.String("app", app), slog.Any("error", err))
			cleanupErrs = append(cleanupErrs, fmt.Errorf("removing app network: %w", err))
		}
	}

	slog.Debug("running daemon-reload", slog.String("app", app))
	if err := daemonReload(ctx); err != nil {
		slog.Warn("daemon-reload failed", slog.String("app", app), slog.Any("error", err))
		cleanupErrs = append(cleanupErrs, fmt.Errorf("reloading systemd: %w", err))
	}

	if err := os.RemoveAll(cacheDir); err != nil {
		slog.Warn("failed to remove cache dir", slog.String("app", app), slog.String("path", cacheDir), slog.Any("error", err))
		cleanupErrs = append(cleanupErrs, fmt.Errorf("removing cache directory: %w", err))
	}

	for _, quadlet := range quadlets {
		file := filepath.Join(systemdDir, quadlet)
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("failed to remove file", slog.String("app", app), slog.String("file", file), slog.Any("error", err))
			cleanupErrs = append(cleanupErrs, fmt.Errorf("removing unit %s: %w", quadlet, err))
		}
	}

	if err := RemoveCaddyRoute(ctx, app); err != nil {
		slog.Warn("failed to remove caddy route", slog.String("app", app), slog.Any("error", err))
		cleanupErrs = append(cleanupErrs, fmt.Errorf("removing proxy route: %w", err))
	}

	if allVolumes {
		slog.Debug("removing volumes", slog.String("app", app))
		volumes, err := listVolumes(ctx, volumePrefix)
		if err != nil {
			slog.Warn("failed to list volumes", slog.String("app", app), slog.Any("error", err))
			cleanupErrs = append(cleanupErrs, fmt.Errorf("listing volumes: %w", err))
		} else {
			for _, name := range volumes {
				if !ownedVolumes[name] {
					continue
				}
				if err := removeVolume(ctx, name); err != nil {
					slog.Warn("failed to remove volume", slog.String("app", app), slog.String("volume", name), slog.Any("error", err))
					cleanupErrs = append(cleanupErrs, fmt.Errorf("removing volume %s: %w", name, err))
				}
			}
		}
	}

	slog.Debug("app uninstalled", slog.String("app", app))
	if len(cleanupErrs) > 0 {
		return fmt.Errorf("uninstalled with cleanup errors: %w", errors.Join(cleanupErrs...))
	}
	return nil
}

func AppStatus(ctx context.Context, app string) (AppServiceStatus, error) {
	units, err := appUnits(app)
	if err != nil {
		return AppServiceStatus{}, appErr(app, err)
	}
	if len(units) == 0 {
		return AppServiceStatus{}, appErr(app, notInstalled(app))
	}

	var status AppServiceStatus
	for i, unit := range units {
		state, err := unitStatus(ctx, unit)
		if err != nil {
			return AppServiceStatus{}, appErr(app, err)
		}
		if i == 0 || state.ActiveState == "active" {
			status = state
		}
	}

	slog.Debug("status retrieved", slog.String("app", app), slog.String("activeState", status.ActiveState), slog.String("subState", status.SubState), slog.Any("units", units))
	return status, nil
}
func unitStatus(ctx context.Context, unit string) (AppServiceStatus, error) {
	out, err := runOut(ctx, 15*time.Second, "systemctl", "--user", "show", unit, "--no-pager")
	if err != nil {
		return AppServiceStatus{}, fmt.Errorf("systemctl show %s: %w", unit, err)
	}

	props := make(map[string]string)
	for line := range strings.SplitSeq(string(out), "\n") {
		if idx := strings.Index(line, "="); idx > 0 {
			props[line[:idx]] = line[idx+1:]
		}
	}

	if props["ActiveState"] == "" {
		return AppServiceStatus{}, fmt.Errorf("service not found")
	}
	return AppServiceStatus{ActiveState: props["ActiveState"], SubState: props["SubState"]}, nil
}
