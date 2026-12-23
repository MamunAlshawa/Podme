package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
)

func SetCaddyRoute(ctx context.Context, app, domain string, port int) error {
	if err := requireCaddy(); err != nil {
		return err
	}
	if err := ensureCaddyRunning(ctx); err != nil {
		return err
	}
	bind, err := CaddyBind()
	if err != nil {
		return err
	}
	mode, err := TLSMode()
	if err != nil {
		return err
	}
	return writeCaddySite(ctx, app, caddySite(app, domain, port, bind, mode))
}

// regenerateRoutes rewrites every installed app's site file, so a TLS mode or
// bind change reaches apps that were installed earlier. Callers hold the store
// lock.
func regenerateRoutes(ctx context.Context) error {
	installed, err := InstalledAppNames()
	if err != nil {
		return err
	}
	if len(installed) == 0 {
		return nil
	}
	domain, ok := Domain()
	if !ok {
		return nil
	}
	mode, err := TLSMode()
	if err != nil {
		return err
	}
	bind, err := CaddyBind()
	if err != nil {
		return err
	}

	names := make([]string, 0, len(installed))
	for name := range installed {
		names = append(names, name)
	}
	slices.Sort(names)
	removed := false
	for _, app := range names {
		if AppMetaFor(app).NoRoute {
			path, err := caddySitePath(app)
			if err != nil {
				return err
			}
			if err := os.Remove(path); err == nil {
				removed = true
			} else if !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("removing a stale caddy site for %s: %w", app, err)
			}
			continue
		}
		port, err := AppPort(app)
		if err != nil {
			slog.Warn("skipping the route for an app without a usable port", slog.String("app", app), slog.Any("error", err))
			continue
		}
		if err := writeCaddySite(ctx, app, caddySite(app, domain, port, bind, mode)); err != nil {
			return err
		}
	}
	if removed {
		if err := reloadCaddy(ctx); err != nil {
			return err
		}
	}
	return nil
}
func RemoveCaddyRoute(ctx context.Context, app string) error {
	installed, err := caddyInstalled()
	if err != nil {
		return err
	}
	if !installed {
		slog.Debug("podme caddy is not set up, skipping route removal", slog.String("app", app))
		return nil
	}
	path, err := caddySitePath(app)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("failed to remove caddy site file: %w", err)
	}
	slog.Debug("caddy route removed", slog.String("app", app))
	if err := reloadCaddy(ctx); err != nil {
		slog.Warn("failed to reload caddy after route removal", slog.String("app", app), slog.Any("error", err))
	}
	return nil
}
func writeCaddySite(ctx context.Context, app, content string) error {
	path, err := caddySitePath(app)
	if err != nil {
		return err
	}
	previous, readErr := os.ReadFile(path)
	switch {
	case readErr == nil:
	case os.IsNotExist(readErr):
	default:
		return fmt.Errorf("failed to read the existing caddy site, refusing to overwrite it: %w", readErr)
	}

	if err := os.WriteFile(path, []byte(content), filePerm); err != nil {
		return fmt.Errorf("failed to write caddy site file: %w", err)
	}

	if err := reloadCaddy(ctx); err != nil {
		slog.Warn("caddy rejected the new configuration, rolling back", slog.String("app", app), slog.Any("error", err))
		if readErr != nil {
			if rmErr := os.Remove(path); rmErr != nil {
				slog.Error("caddy rejected the configuration and the new site file could not be removed",
					slog.String("app", app), slog.String("path", path), slog.Any("error", rmErr))
			}
		} else if writeErr := os.WriteFile(path, previous, filePerm); writeErr != nil {
			slog.Error("caddy rejected the configuration and the previous site file could not be restored",
				slog.String("app", app), slog.String("path", path), slog.Any("error", writeErr))
		}
		if reloadErr := reloadCaddy(ctx); reloadErr != nil {
			slog.Error("caddy failed to reload the restored configuration", slog.String("app", app), slog.Any("error", reloadErr))
		}
		return fmt.Errorf("caddy rejected the configuration: %w", err)
	}

	slog.Debug("caddy route registered", slog.String("app", app), slog.String("host", hostOf(content)))
	return nil
}
func hostOf(site string) string {
	if _, hosts, ok := strings.Cut(site, "://"); ok {
		if idx := strings.IndexAny(hosts, " \n{"); idx > 0 {
			return hosts[:idx]
		}
	}
	return "unknown"
}
