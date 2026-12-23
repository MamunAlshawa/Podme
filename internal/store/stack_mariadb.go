package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// mariadbCreds gives an app a database and a user of the same name. The
// password is generated once and kept under a hidden key.
func mariadbCreds(app string, cfg *appConfigFile) (stackCreds, error) {
	return stackCredsWithPassword(app, cfg, "__mariadb_password", "")
}

// mariadbReadyTimeout bounds how long install waits for the server.
const mariadbReadyTimeout = stackReadyTimeout

func waitForMariaDB(ctx context.Context) error {
	if err := mariadbRoot(ctx, "SELECT 1"); err != nil {
		return fmt.Errorf("mariadb service did not become ready: %w", err)
	}
	return nil
}

// serverUnreachable reports a failed mariadbRoot run that only means "try
// again": the server is not accepting connections yet.
func serverUnreachable(err error) bool {
	var cmdErr *CmdError
	if !errors.As(err, &cmdErr) {
		return false
	}
	for _, sign := range []string{
		"ERROR 2002", "ERROR 2003", "ERROR 2006", "ERROR 2013", // cannot connect, lost connection
		"no container with name", "is not running", // the service has not started yet
	} {
		if strings.Contains(cmdErr.Output, sign) {
			return true
		}
	}
	return false
}

// provisionMariaDB gives an app its own database and login. The password
// alphabet is alphanumeric, so it cannot break the statement.
func provisionMariaDB(ctx context.Context, app string, c stackCreds) error {
	err := hardenMariaDB(ctx)
	if err == nil {
		err = mariadbRoot(ctx, fmt.Sprintf(
			"CREATE DATABASE IF NOT EXISTS `%s`; CREATE USER IF NOT EXISTS '%s'@'%%' IDENTIFIED BY '%s'; ALTER USER '%s'@'%%' IDENTIFIED BY '%s'; GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%%'; FLUSH PRIVILEGES;",
			c.database, c.user, c.password, c.user, c.password, c.database, c.user), c.password)
	}
	if err != nil {
		return fmt.Errorf("creating a database for %s: %w", app, err)
	}
	return nil
}

// hardenMariaDB removes the remote root login the upstream image creates from
// MYSQL_ROOT_PASSWORD. Podme administers the server through the container's
// unix socket, and the published port is reachable from every container on
// the host, so nothing needs that account. The image only creates it when it
// first initialises its volume, so dropping it once is enough.
func hardenMariaDB(ctx context.Context) error {
	if err := waitForMariaDB(ctx); err != nil {
		return err
	}
	if err := mariadbRoot(ctx, "DROP USER IF EXISTS 'root'@'%'"); err != nil {
		return fmt.Errorf("removing the remote root login: %w", err)
	}
	return nil
}

// mariadbRoot runs a statement as the server's local root, which authenticates
// through the unix socket inside the container. It retries while the server
// cannot be reached: on a new volume the image first runs a short-lived server
// to create its accounts, so a probe can succeed and the socket disappear
// again until the real server is up. Pass idempotent statements only.
func mariadbRoot(ctx context.Context, statement string, secrets ...string) error {
	deadline := time.Now().Add(mariadbReadyTimeout)
	for {
		_, err := runWithOptions(ctx, 30*time.Second, commandOptions{
			stdin:   strings.NewReader(statement),
			secrets: secrets,
		}, "podman", "exec", "-i", "mariadb", "mariadb", "-uroot")
		if err == nil || !serverUnreachable(err) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
