package store

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

// redisSpec describes one Redis-protocol shared service app. Redis and Valkey
// use the same protocol, so one implementation provisions both.
type redisSpec struct {
	container   string // store app name and container name
	cli         string // redis-cli or valkey-cli inside the image
	passwordKey string // saved env key of the service's own admin password
	credsKey    string // hidden per-app password key in app config
	port        string // published host port
	scheme      string // redis:// (Valkey also speaks redis://)
}

func newRedisStack(spec redisSpec) stackService {
	return stackService{
		port: spec.port,
		creds: func(app string, cfg *appConfigFile) (stackCreds, error) {
			// Redis has no separate database name; a logical DB index is
			// selected by the URL. Per-app ACL users provide the identity.
			return stackCredsWithPassword(app, cfg, spec.credsKey, "0")
		},
		ready: func(ctx context.Context) error { return waitForRedis(ctx, spec) },
		dsn: func(c stackCreds) string {
			return fmt.Sprintf("%s://%s:%s@%s:%s/%s",
				spec.scheme, c.user, c.password, spec.container, spec.port, c.database)
		},
		provision: func(ctx context.Context, app string, c stackCreds) error {
			return provisionRedis(ctx, app, spec, c)
		},
		harden: func(ctx context.Context) error { return waitForRedis(ctx, spec) },
	}
}

// redisCLI runs a client command with the service's admin password only in
// the environment (REDISCLI_AUTH), never in process arguments.
func redisCLI(ctx context.Context, spec redisSpec, timeout time.Duration, stdin io.Reader, secrets []string, args ...string) ([]byte, error) {
	password, err := stackAppValue(spec.container, spec.passwordKey)
	if err != nil {
		return nil, err
	}
	command := []string{
		"podman", "exec", "-i", "--env", "REDISCLI_AUTH",
		spec.container, spec.cli, "--no-auth-warning",
	}
	command = append(command, args...)
	return runWithOptions(ctx, timeout, commandOptions{
		stdin:   stdin,
		env:     []string{"REDISCLI_AUTH=" + password},
		secrets: append([]string{password}, secrets...),
	}, command...)
}

func waitForRedis(ctx context.Context, spec redisSpec) error {
	return retryStack(ctx, stackReadyTimeout, spec.container, func() error {
		out, err := redisCLI(ctx, spec, 30*time.Second, nil, nil, "PING")
		if err != nil {
			return err
		}
		if !strings.Contains(string(out), "PONG") {
			return fmt.Errorf("unexpected reply %q", strings.TrimSpace(string(out)))
		}
		return nil
	})
}

// provisionRedis creates or updates a per-app ACL user with its own password.
// The key pattern is open (~*) because apps choose their own key names; the
// service is still one shared instance with per-app logins.
func provisionRedis(ctx context.Context, app string, spec redisSpec, c stackCreds) error {
	args := append([]string{"-x"}, redisACLArgs(c)...)
	if _, err := redisCLI(ctx, spec, 30*time.Second, strings.NewReader(">"+c.password), []string{c.password}, args...); err != nil {
		return fmt.Errorf("creating a %s user for %s: %w", spec.container, app, err)
	}
	// ACL users live in memory unless the service has an aclfile configured;
	// save them so they survive a container restart.
	if _, err := redisCLI(ctx, spec, 30*time.Second, nil, nil, "ACL", "SAVE"); err != nil {
		return fmt.Errorf("saving %s ACLs for %s: %w", spec.container, app, err)
	}
	return nil
}

// redisACLArgs creates or updates one app's ACL user. &* grants access to all
// pub/sub channels and Lua script channels; Redis 8 refuses scripts without it.
// The password itself is appended by redis-cli's -x from stdin.
func redisACLArgs(c stackCreds) []string {
	return []string{
		"ACL", "SETUSER", c.user, "reset", "on",
		"~*", "&*", "+@all", "-@admin",
		"-flushall", "-flushdb", "-swapdb", "-keys", "-sort", "-sort_ro",
		"-restore", "-migrate", "-debug", "-monitor", "-shutdown", "-acl",
		"-save", "-bgsave", "-bgrewriteaof",
	}
}
