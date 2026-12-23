package store

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
)

const nextcloudInstallWait = 5 * time.Minute

// bootstrapNextcloud finishes the first-run wizard with occ. On a fresh
// install that creates the database schema and the admin account; on a
// reinstall it only refreshes the trusted domain and public URL.
func bootstrapNextcloud(ctx context.Context, app, domain string, env map[string]string) error {
	installed, err := waitForNextcloud(ctx, app)
	if err != nil {
		return err
	}
	if !installed {
		script, envList, secrets, err := nextcloudInstallScript(env)
		if err != nil {
			return err
		}
		args := []string{"podman", "exec", "-i"}
		for _, entry := range envList {
			key, _, _ := strings.Cut(entry, "=")
			args = append(args, "--env", key)
		}
		args = append(args, app, "php")
		out, err := runWithOptions(ctx, nextcloudInstallWait, commandOptions{
			stdin:   strings.NewReader(script),
			env:     envList,
			secrets: secrets,
		}, args...)
		if err != nil {
			return fmt.Errorf("installing nextcloud: %w", err)
		}
		if !strings.Contains(string(out), "successfully installed") {
			return fmt.Errorf("installing nextcloud did not report success: %s", redactText(strings.TrimSpace(string(out)), secrets))
		}
		slog.Info("nextcloud installed against the shared mariadb service", slog.String("app", app))
	}

	site, err := siteValue(app, domain, envtoken.Token{Kind: envtoken.Domain})
	if err != nil {
		return err
	}
	scheme, err := PublicScheme()
	if err != nil {
		return err
	}
	settings := [][]string{
		{"config:system:set", "trusted_domains", "0", "--value=" + site},
		{"config:system:set", "overwriteprotocol", "--value=" + scheme},
		{"config:system:set", "overwrite.cli.url", "--value=" + scheme + "://" + site},
	}
	for _, setting := range settings {
		if _, err := runOut(ctx, 2*time.Minute, append([]string{"podman", "exec", app, "occ"}, setting...)...); err != nil {
			return fmt.Errorf("setting nextcloud %s: %w", setting[1], err)
		}
	}
	return nil
}

// waitForNextcloud waits for this container start's init script, then polls
// occ until Nextcloud can answer. It reports whether Nextcloud is already
// installed.
func waitForNextcloud(ctx context.Context, app string) (bool, error) {
	if err := waitForLinuxServerInit(ctx, app, bootstrapReadyTimeout); err != nil {
		return false, err
	}
	deadline := time.Now().Add(bootstrapReadyTimeout)
	var lastErr error
	for {
		out, err := runOut(ctx, 30*time.Second, "podman", "exec", app, "occ", "status")
		if err == nil {
			return strings.Contains(string(out), "installed: true"), nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return false, fmt.Errorf("waiting for nextcloud: %w", lastErr)
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// nextcloudInstallScript builds a PHP stdin wrapper that invokes occ with
// in-memory arguments from environment variables, so passwords never appear
// in host or container process arguments.
func nextcloudInstallScript(env map[string]string) (script string, envList, secrets []string, err error) {
	for _, key := range []string{
		"DB_HOST", "DB_PORT", "DB_USERNAME", "DB_PASSWORD", "DB_DATABASE",
		"NEXTCLOUD_ADMIN_PASSWORD",
	} {
		if env[key] == "" {
			return "", nil, nil, fmt.Errorf("missing %s in its saved env", key)
		}
	}
	adminUser := env["NEXTCLOUD_ADMIN_USER"]
	if adminUser == "" {
		adminUser = "admin"
	}
	envList = []string{
		"PODME_DB_DATABASE=" + env["DB_DATABASE"],
		"PODME_DB_HOST=" + env["DB_HOST"],
		"PODME_DB_PORT=" + env["DB_PORT"],
		"PODME_DB_USERNAME=" + env["DB_USERNAME"],
		"PODME_DB_PASSWORD=" + env["DB_PASSWORD"],
		"PODME_NEXTCLOUD_ADMIN_USER=" + adminUser,
		"PODME_NEXTCLOUD_ADMIN_PASSWORD=" + env["NEXTCLOUD_ADMIN_PASSWORD"],
	}
	secrets = []string{env["DB_PASSWORD"], env["NEXTCLOUD_ADMIN_PASSWORD"]}
	script = `<?php
$args = [
    'occ',
    'maintenance:install',
    '--database=mysql',
    '--database-name=' . getenv('PODME_DB_DATABASE'),
    '--database-host=' . getenv('PODME_DB_HOST'),
    '--database-port=' . getenv('PODME_DB_PORT'),
    '--database-user=' . getenv('PODME_DB_USERNAME'),
    '--database-pass=' . getenv('PODME_DB_PASSWORD'),
    '--admin-user=' . getenv('PODME_NEXTCLOUD_ADMIN_USER'),
    '--admin-pass=' . getenv('PODME_NEXTCLOUD_ADMIN_PASSWORD'),
    '--data-dir=/data',
    '--no-interaction',
];
$_SERVER['argv'] = $args;
$_SERVER['argc'] = count($args);
$argv = $args;
$argc = count($args);
$occ = '/app/www/public/occ';
if (!is_file($occ)) {
    $found = trim((string) @shell_exec('command -v occ'));
    if ($found !== '') {
        $occ = $found;
    }
}
if (!is_file($occ)) {
    fwrite(STDERR, "occ not found\n");
    exit(1);
}
require $occ;
`
	return script, envList, secrets, nil
}
