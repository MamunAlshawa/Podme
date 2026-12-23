package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const mongoRootUser = "root"

func mongoDSN(c stackCreds) string {
	return fmt.Sprintf("mongodb://%s:%s@mongo:27017/%s?authSource=admin",
		c.user, c.password, c.database)
}

// mongoEval runs a mongosh snippet as the root user created by the official
// image's MONGO_INITDB_ROOT_* variables. The root password is prompted on
// stdin and the app password is read from the child environment, so neither
// appears in host or container process arguments.
func mongoEval(ctx context.Context, scratch string, timeout time.Duration, env, secrets []string) ([]byte, error) {
	password, err := stackAppValue("mongo", "MONGO_INITDB_ROOT_PASSWORD")
	if err != nil {
		return nil, err
	}
	args := []string{"podman", "exec", "-i"}
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		args = append(args, "--env", key)
	}
	args = append(args,
		"mongo", "mongosh", "--quiet",
		"--username", mongoRootUser, "--authenticationDatabase", "admin",
		"--eval", scratch, "--password",
	)
	return runWithOptions(ctx, timeout, commandOptions{
		stdin:   strings.NewReader(password + "\n"),
		env:     env,
		secrets: append([]string{password}, secrets...),
	}, args...)
}

func waitForMongo(ctx context.Context) error {
	return retryStack(ctx, stackReadyTimeout, "mongo", func() error {
		out, err := mongoEval(ctx, "db.adminCommand({ ping: 1 }).ok", 30*time.Second, nil, nil)
		if err != nil {
			return err
		}
		if !strings.Contains(string(out), "1") {
			return fmt.Errorf("unexpected reply %q", strings.TrimSpace(string(out)))
		}
		return nil
	})
}

// provisionMongo creates an app login in the admin auth database with access
// to the app's database. The extra _stat/_audit/_restore names match what
// Unifi creates and are harmless for other Mongo apps.
func provisionMongo(ctx context.Context, app string, c stackCreds) error {
	roles := []map[string]string{{"role": "dbOwner", "db": c.database}}
	if app == "unifi-network-application" {
		// Unifi creates its own statistics/audit/restore databases beside the
		// configured one. Other Mongo apps only receive their own dbOwner grant.
		roles = append(roles,
			map[string]string{"role": "clusterMonitor", "db": "admin"},
			map[string]string{"role": "dbOwner", "db": c.database + "_stat"},
			map[string]string{"role": "dbOwner", "db": c.database + "_audit"},
			map[string]string{"role": "dbOwner", "db": c.database + "_restore"},
		)
	}
	roleJSON, err := json.Marshal(roles)
	if err != nil {
		return err
	}
	script := fmt.Sprintf(
		`const adminDb = db.getSiblingDB("admin"); const appPassword = process.env.PODME_MONGO_APP_PASSWORD; const roles = %s; if (adminDb.getUser(%q)) { adminDb.updateUser(%q, {pwd: appPassword, roles: roles}); } else { adminDb.createUser({user: %q, pwd: appPassword, roles: roles}); }`,
		string(roleJSON), c.user, c.user, c.user)
	if _, err := mongoEval(ctx, script, 60*time.Second, []string{"PODME_MONGO_APP_PASSWORD=" + c.password}, []string{c.password}); err != nil {
		return fmt.Errorf("creating a mongo user for %s: %w", app, err)
	}
	return nil
}
