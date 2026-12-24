package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
)

// postgresDSN is the postgres:// URL form of an app's credentials.
func postgresDSN(c stackCreds) string {
	return fmt.Sprintf("postgresql://%s:%s@postgres:5432/%s", c.user, c.password, c.database)
}

// postgresPSQL runs a psql statement as the container's postgres superuser
// over TCP, using the generated admin password. Arguments are passed directly
// to podman exec (no host shell), and identifiers/passwords are alphanumeric.
func postgresPSQL(ctx context.Context, db, statement string, tuplesOnly bool, secrets ...string) ([]byte, error) {
	password, err := stackAppValue("postgres", "POSTGRES_PASSWORD")
	if err != nil {
		return nil, err
	}
	args := []string{
		"podman", "exec", "-i", "--env", "PGPASSWORD",
		"postgres", "psql", "-h", "127.0.0.1", "-U", "postgres", "-d", db,
		"-v", "ON_ERROR_STOP=1",
	}
	if tuplesOnly {
		args = append(args, "-tA")
	}
	return runWithOptions(ctx, 30*time.Second, commandOptions{
		stdin:   strings.NewReader(statement),
		env:     []string{"PGPASSWORD=" + password},
		secrets: append([]string{password}, secrets...),
	}, args...)
}

func waitForPostgres(ctx context.Context) error {
	return retryStack(ctx, stackReadyTimeout, "postgres", func() error {
		out, err := postgresPSQL(ctx, "postgres", "SELECT 1", true)
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(out)) != "1" {
			return fmt.Errorf("unexpected reply %q", strings.TrimSpace(string(out)))
		}
		return nil
	})
}

// provisionPostgres gives an app a login role and a database it owns.
func provisionPostgres(ctx context.Context, app string, c stackCreds) error {
	// Identifiers are generated from app names with [a-z0-9_]; the password
	// alphabet is alphanumeric, so none of them can break the SQL literals.
	roleSQL := fmt.Sprintf(
		`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%s') THEN CREATE ROLE "%s" LOGIN PASSWORD '%s'; ELSE ALTER ROLE "%s" WITH LOGIN PASSWORD '%s'; END IF; END $$;`,
		c.user, c.user, c.password, c.user, c.password)
	if _, err := postgresPSQL(ctx, "postgres", roleSQL, false, c.password); err != nil {
		return fmt.Errorf("creating a role for %s: %w", app, err)
	}

	out, err := postgresPSQL(ctx, "postgres",
		fmt.Sprintf("SELECT 1 FROM pg_database WHERE datname = '%s'", c.database), true)
	if err != nil {
		return fmt.Errorf("checking the database for %s: %w", app, err)
	}
	if strings.TrimSpace(string(out)) != "1" {
		dbSQL := fmt.Sprintf(`CREATE DATABASE "%s" OWNER "%s"`, c.database, c.user)
		if _, err := postgresPSQL(ctx, "postgres", dbSQL, false); err != nil {
			return fmt.Errorf("creating the database for %s: %w", app, err)
		}
	}
	// PostgreSQL grants CONNECT and TEMPORARY to PUBLIC on new databases by
	// default. The app owns its database directly; other app roles must not be
	// able to open it.
	isolateSQL := fmt.Sprintf(
		`REVOKE ALL ON DATABASE "%s" FROM PUBLIC; GRANT CONNECT, TEMPORARY ON DATABASE "%s" TO "%s";`,
		c.database, c.database, c.user)
	if _, err := postgresPSQL(ctx, "postgres", isolateSQL, false); err != nil {
		return fmt.Errorf("restricting the database for %s: %w", app, err)
	}
	return provisionPostgresExtensions(ctx, app, c.database)
}

// provisionPostgresExtensions installs or upgrades the extensions declared by
// an app in its own database as the postgres superuser. The app role stays
// restricted; Immich's migrations skip create-if-exists when they already
// exist and only need to use them.
func provisionPostgresExtensions(ctx context.Context, app, database string) error {
	storeDir, err := GetStoreDir()
	if err != nil {
		return err
	}
	meta := ReadAppMeta(filepath.Join(storeDir, app))
	if err := dbservice.ValidatePostgresExtensions(meta.PostgresExtensions); err != nil {
		return fmt.Errorf("%s: %w", app, err)
	}
	for _, ext := range dbservice.OrderPostgresExtensions(meta.PostgresExtensions) {
		out, err := postgresPSQL(ctx, database,
			fmt.Sprintf("SELECT COALESCE(installed_version, ''), default_version FROM pg_available_extensions WHERE name = '%s'", ext), true)
		if err != nil {
			return fmt.Errorf("checking postgres extension %s for %s: %w", ext, app, err)
		}
		fields := strings.Split(strings.TrimSpace(string(out)), "|")
		if len(fields) != 2 {
			return fmt.Errorf("postgres extension %s is not available for %s", ext, app)
		}
		installed, available := fields[0], fields[1]
		switch {
		case installed == "":
			if _, err := postgresPSQL(ctx, database, fmt.Sprintf(`CREATE EXTENSION IF NOT EXISTS "%s"`, ext), false); err != nil {
				return fmt.Errorf("creating postgres extension %s for %s: %w", ext, app, err)
			}
		case installed != available:
			if _, err := postgresPSQL(ctx, database, fmt.Sprintf(`ALTER EXTENSION "%s" UPDATE`, ext), false); err != nil {
				return fmt.Errorf("updating postgres extension %s for %s: %w", ext, app, err)
			}
		}
	}
	return nil
}
