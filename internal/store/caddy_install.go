package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"
)

// CaddyRunning reports whether the proxy unit is active. A missing unit or a
// systemctl failure reads as "not running", which is what the UI needs.
func CaddyRunning(ctx context.Context) bool {
	status, err := unitStatus(ctx, caddyUnit)
	return err == nil && status.ActiveState == "active"
}
func caddyCompose(dir string) string {
	var b strings.Builder
	b.WriteString("name: " + caddyComposeName + "\n\n")
	b.WriteString("services:\n  " + caddyComposeName + ":\n")
	b.WriteString("    image: " + caddyImage + "\n")
	b.WriteString("    restart: unless-stopped\n")
	b.WriteString("    network_mode: host\n")
	b.WriteString("    security_opt:\n")
	b.WriteString("      - label:level:s0\n")
	b.WriteString("    volumes:\n")
	b.WriteString("      - " + filepath.Join(dir, "Caddyfile") + ":" + caddyContainerPath + ":ro,z\n")
	b.WriteString("      - " + filepath.Join(dir, "conf.d") + ":" + caddyConfDir + ":ro,z\n")
	b.WriteString("      - " + filepath.Join(dir, caddyAdminDir) + ":/run/caddy:z\n")
	b.WriteString("      - " + caddyDataVolume + ":/data\n")
	b.WriteString("      - " + caddyCfgVolume + ":/config\n")
	b.WriteString("\nvolumes:\n")
	b.WriteString("  " + caddyDataVolume + ":\n")
	b.WriteString("  " + caddyCfgVolume + ":\n")
	return b.String()
}
func caddyInstalled() (bool, error) {
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(filepath.Join(systemdDir, caddyComposeName+".container")); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
func requireCaddy() error {
	installed, err := caddyInstalled()
	if err != nil {
		return err
	}
	if !installed {
		slog.Warn("podme caddy is not set up", slog.String("unit", caddyUnit))
		return ErrCaddySetupRequired
	}
	return nil
}

// warnACMEReadiness names the two silent failures for Let's Encrypt: a proxy
// only reachable on loopback, and a domain that does not resolve. Neither can
// be fixed from here, so they stay warnings.
func warnACMEReadiness(ctx context.Context, bind, domain string) {
	if bind == defaultCaddyBind {
		slog.Warn("acme cannot reach a loopback-only proxy, set 'podmecli config set-bind 0.0.0.0'", slog.String("bind", bind))
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := net.DefaultResolver.LookupHost(lookupCtx, domain); err != nil {
		slog.Warn("acme needs a public DNS record for the domain", slog.String("domain", domain), slog.Any("error", err))
	}
}
func InstallCaddy(ctx context.Context) error {
	if err := runStream(ctx, 10*time.Minute, "podman", "pull", caddyImage); err != nil {
		return fmt.Errorf("podman pull %s: %w", caddyImage, err)
	}
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	dir, err := getCaddyDir()
	if err != nil {
		return err
	}
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return err
	}
	composePath := filepath.Join(dir, composeFileName)
	caddyPath := filepath.Join(dir, "Caddyfile")
	unitPath := filepath.Join(systemdDir, caddyComposeName+".container")
	compose := caddyCompose(dir)
	previousCompose, _ := os.ReadFile(composePath)
	previousUnit, _ := os.ReadFile(unitPath)
	caddyWasRunning := CaddyRunning(ctx)
	restartNeeded := !caddyWasRunning || string(previousCompose) != compose

	slog.Debug("setting up podme caddy", slog.String("dir", dir), slog.Int("port", caddyPort))

	if err := os.MkdirAll(filepath.Join(dir, "conf.d"), dirPerm); err != nil {
		return fmt.Errorf("failed to create caddy directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, caddyAdminDir), dirPerm); err != nil {
		return fmt.Errorf("failed to create the caddy admin directory: %w", err)
	}
	if err := EnsureServeTLS(); err != nil {
		return fmt.Errorf("preparing the UI backend certificate: %w", err)
	}

	// Ensure systemd directory exists before podlet writes unit files
	if err := os.MkdirAll(systemdDir, dirPerm); err != nil {
		return fmt.Errorf("failed to create systemd directory: %w", err)
	}

	// Use 0644 so container can read under SELinux; combined with :z mounts
	bind, err := CaddyBind()
	if err != nil {
		return err
	}
	mode, err := TLSMode()
	if err != nil {
		return err
	}
	email, err := Email()
	if err != nil {
		return err
	}
	staging, err := ACMEStaging()
	if err != nil {
		return err
	}
	domain, _ := Domain()
	if mode == TLSAcme {
		warnACMEReadiness(ctx, bind, domain)
	}
	caddyfile := fmt.Sprintf(caddyFileTemplate,
		caddyPort, caddyTLSPort,
		caddyGlobalOptions(mode, email, staging),
		caddyConfDir, bind,
		caddyUISite(domain, bind, mode))
	if err := os.WriteFile(caddyPath, []byte(caddyfile), 0o644); err != nil {
		return fmt.Errorf("failed to write Caddyfile: %w", err)
	}

	if err := os.WriteFile(composePath, []byte(compose), 0o644); err != nil {
		return fmt.Errorf("failed to write caddy compose file: %w", err)
	}

	podlet, err := lookPodlet()
	if err != nil {
		return err
	}

	slog.Info("running podlet", slog.String("compose", composePath))
	if err := run(ctx, 2*time.Minute, podlet, "--unit-directory", "--overwrite", "--install", "compose", composePath); err != nil {
		return fmt.Errorf("podlet caddy compose: %w", err)
	}
	if currentUnit, readErr := os.ReadFile(unitPath); readErr == nil && string(currentUnit) != string(previousUnit) {
		restartNeeded = true
	}

	if err := daemonReload(ctx); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %w", err)
	}

	// Restart when the container definition changed or the proxy is down. On a
	// plain config change keep the running proxy and apply the new Caddyfile
	// through the admin API: restarting it from a request it is proxying would
	// cancel that request before the response is delivered.
	if restartNeeded {
		if err := run(ctx, 2*time.Minute, "systemctl", "--user", "restart", caddyUnit); err != nil {
			return fmt.Errorf("systemctl restart %s: %w", caddyUnit, err)
		}
	}

	// Verify service is actually active (not just start requested)
	status, err := unitStatus(ctx, caddyUnit)
	if err != nil {
		return fmt.Errorf("checking the caddy service after the restart: %w", err)
	}
	if status.ActiveState != "active" {
		return fmt.Errorf("caddy service failed to start (state: %s)", status.ActiveState)
	}

	// A running proxy keeps the old Caddyfile until it reloads; setup rewrites
	// the file, so apply it now instead of waiting for the next restart.
	if err := reloadCaddy(ctx); err != nil {
		return fmt.Errorf("reloading caddy: %w", err)
	}

	// Installed apps have their own site files, so a mode or bind change has to
	// reach them too.
	if err := regenerateRoutes(ctx); err != nil {
		return err
	}

	warnIfNotLingering(ctx)

	slog.Debug("podme caddy started", slog.String("unit", caddyUnit))

	return nil
}

// ensureCaddyRunning starts the proxy when it is installed but not running, so
// an install never reports success against a dead proxy.
func ensureCaddyRunning(ctx context.Context) error {
	status, err := unitStatus(ctx, caddyUnit)
	if err != nil {
		return fmt.Errorf("checking the caddy service: %w", err)
	}
	if status.ActiveState == "active" {
		return nil
	}
	slog.Info("starting podme caddy", slog.String("state", status.ActiveState))
	if err := run(ctx, 2*time.Minute, "systemctl", "--user", "start", caddyUnit); err != nil {
		return fmt.Errorf("starting the caddy service: %w", err)
	}
	return nil
}

// warnIfNotLingering points at the one setting that keeps user units from
// starting before a login. The account comes from the process credentials,
// not $USER, which a systemd service does not set.
func warnIfNotLingering(ctx context.Context) {
	account, err := user.Current()
	if err != nil {
		return
	}
	out, err := runOut(ctx, 15*time.Second, "loginctl", "show-user", account.Username, "-p", "Linger")
	if err != nil || strings.Contains(string(out), "Linger=yes") {
		return
	}
	slog.Warn("user services will not start at boot until the user manager lingers; run 'loginctl enable-linger " + account.Username + "'") //nolint:gosec // the local account, not remote input
}
func caddyContainerID(ctx context.Context) (string, error) {
	out, err := runOut(ctx, 30*time.Second, "podman", "ps", "--quiet", "--filter", "label=PODMAN_SYSTEMD_UNIT="+caddyUnit)
	if err != nil {
		return "", fmt.Errorf("podman ps: %w", err)
	}
	id := strings.TrimSpace(string(out))
	if id == "" {
		return "", fmt.Errorf("no running container for %s", caddyUnit)
	}
	return id, nil
}
func reloadCaddy(ctx context.Context) error {
	out, err := runOut(ctx, 30*time.Second, "systemctl", "--user", "is-active", caddyUnit)
	if err != nil || strings.TrimSpace(string(out)) != "active" {
		slog.Debug("podme caddy is not running, configuration will apply on next start", slog.String("state", strings.TrimSpace(string(out))))
		return nil
	}
	id, err := caddyContainerID(ctx)
	if err != nil {
		return err
	}
	if _, err := runOut(ctx, time.Minute, "podman", "exec", id, "caddy", "reload", "--config", caddyContainerPath, "--address", "unix//"+caddyAdminSocket, "--force"); err != nil {
		return fmt.Errorf("caddy reload: %w", err)
	}
	slog.Debug("podme caddy reloaded", slog.String("container", id))
	return nil
}
