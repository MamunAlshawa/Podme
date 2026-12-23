package store

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
)

// projectsendInstallScript builds the PHP run inside the container that writes
// sys.config.php and creates the schema and admin user with ProjectSend's own
// installer queries. The values come from validated identifiers, generated
// alphanumeric passwords and the validated domain, so they are safe in PHP
// single-quoted strings.
func projectsendInstallScript(env map[string]string, baseURL string) (string, error) {
	for _, key := range []string{
		"DB_HOST", "DB_PORT", "DB_USERNAME", "DB_PASSWORD", "DB_DATABASE",
		"PROJECTSEND_ADMIN_PASSWORD", "PROJECTSEND_ENCRYPTION_KEY",
	} {
		if env[key] == "" {
			return "", fmt.Errorf("missing %s in its saved env", key)
		}
	}
	config := fmt.Sprintf(`<?php
define('DB_DRIVER', 'mysql');
define('DB_NAME', '%[1]s');
define('DB_HOST', '%[2]s');
define('DB_PORT', '%[3]s');
define('DB_USER', '%[4]s');
define('DB_PASSWORD', '%[5]s');
define('TABLES_PREFIX', 'tbl_');
define('SITE_LANG', 'en');
define('MAX_FILESIZE', 2048);
define('EMAIL_ENCODING', 'utf-8');
define('DEBUG', false);
define('UPDATE_CHANNEL', 'stable');
define('ENCRYPTION_MASTER_KEY', '%[6]s');
`, env["DB_DATABASE"], env["DB_HOST"], env["DB_PORT"], env["DB_USERNAME"], env["DB_PASSWORD"], env["PROJECTSEND_ENCRYPTION_KEY"])

	adminPassword := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(env["PROJECTSEND_ADMIN_PASSWORD"])
	script := fmt.Sprintf(`file_put_contents('/config/projectsend/sys.config.php', %s);
chmod('/config/projectsend/sys.config.php', 0600);
define('IS_INSTALL', true);
require_once '/app/www/public/bootstrap.php';
if (is_projectsend_installed()) { echo 'PPS_INSTALLED'; exit(0); }
require_once '/app/www/public/install/database.php';
$pass = password_hash('%s', PASSWORD_DEFAULT, ['cost' => HASH_COST_LOG2]);
$queries = get_install_base_queries([
  'base_uri' => '%s',
  'install_title' => 'ProjectSend',
  'admin' => ['name' => 'Administrator', 'username' => 'admin', 'email' => 'admin@example.com', 'pass' => $pass],
]);
if (!try_queries($queries)) { fwrite(STDERR, 'install queries failed'); exit(1); }
echo 'PPS_INSTALLED';
`, phpSingleQuoted(config), adminPassword, baseURL)
	return script, nil
}

// phpSingleQuoted escapes a value for a PHP single-quoted string.
func phpSingleQuoted(value string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(value) + "'"
}

// bootstrapProjectsend writes ProjectSend's config file from the provisioned
// MariaDB credentials and runs its installer once.
func bootstrapProjectsend(ctx context.Context, app, domain string, env map[string]string) error {
	if err := waitForLinuxServerInit(ctx, app, bootstrapReadyTimeout); err != nil {
		return err
	}
	for _, key := range []string{"DB_HOST", "DB_PORT", "DB_USERNAME", "DB_PASSWORD", "DB_DATABASE", "PROJECTSEND_ADMIN_PASSWORD", "PROJECTSEND_ENCRYPTION_KEY"} {
		if env[key] == "" {
			return fmt.Errorf("missing %s in its saved env", key)
		}
	}
	// Check whether a completed install already exists before writing/installing.
	check := `define('IS_INSTALL', true); require_once '/app/www/public/bootstrap.php'; echo is_projectsend_installed() ? '1' : '0';`
	if out, err := runOut(ctx, 60*time.Second, "podman", "exec", "--user", "abc", app, "php", "-r", check); err == nil && strings.TrimSpace(string(out)) == "1" {
		return nil
	}
	scheme, err := PublicScheme()
	if err != nil {
		return err
	}
	site, err := siteValue(app, domain, envtoken.Token{Kind: envtoken.Domain})
	if err != nil {
		return err
	}
	script, err := projectsendInstallScript(env, scheme+"://"+site+"/")
	if err != nil {
		return err
	}
	secrets := []string{env["DB_PASSWORD"], env["PROJECTSEND_ADMIN_PASSWORD"], env["PROJECTSEND_ENCRYPTION_KEY"]}
	out, err := runWithOptions(ctx, 2*time.Minute, commandOptions{
		stdin:   strings.NewReader("<?php\n" + script),
		secrets: secrets,
	}, "podman", "exec", "-i", "--user", "abc", app, "php")
	if err != nil {
		return fmt.Errorf("installing projectsend: %w", err)
	}
	if !strings.Contains(string(out), "PPS_INSTALLED") {
		return fmt.Errorf("installing projectsend did not report success: %s", redactText(strings.TrimSpace(string(out)), secrets))
	}
	slog.Info("projectsend installed against the shared mariadb service", slog.String("app", app))
	return nil
}
