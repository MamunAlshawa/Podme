package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
)

const (
	valkeyDBKey       = "__valkey_db"
	valkeyDB2Key      = "__valkey_db2"
	valkeyResetKey    = "__valkey_db_reset"
	valkeyReset2Key   = "__valkey_db2_reset"
	valkeyPasswordKey = "__valkey_password" //nolint:gosec // env key name, not a credential
)

// redisSpec describes the Valkey shared service app. The implementation uses
// Valkey's logical databases plus ACL db= rules for per-app isolation.
type redisSpec struct {
	container   string
	cli         string
	passwordKey string
	credsKey    string
	port        string
	scheme      string
}

func newRedisStack(spec redisSpec) stackService {
	return stackService{
		port: spec.port,
		creds: func(app string, cfg *appConfigFile) (stackCreds, error) {
			return valkeyCreds(app, cfg, spec)
		},
		ready: func(ctx context.Context) error { return waitForRedis(ctx, spec) },
		dsn: func(c stackCreds) string {
			return fmt.Sprintf("%s://%s:%s@%s:%s/%s",
				spec.scheme, c.user, c.password, spec.container, spec.port, c.database)
		},
		provision: func(ctx context.Context, app string, c stackCreds) error {
			return provisionRedis(ctx, app, spec, c)
		},
		harden: func(ctx context.Context) error { return hardenRedis(ctx, spec) },
	}
}

func valkeyCreds(app string, cfg *appConfigFile, spec redisSpec) (stackCreds, error) {
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	password := cfg.Env[spec.credsKey]
	if password == "" {
		generated, err := envtoken.NewSecret("password")
		if err != nil {
			return stackCreds{}, err
		}
		password = generated
		cfg.Env[spec.credsKey] = password
	}
	database := cfg.Env[valkeyDBKey]
	if database == "" {
		return stackCreds{}, fmt.Errorf("%s has no Valkey database allocated; reinstall or update the app", app)
	}
	creds := stackCreds{user: stackIdent(app), password: password, database: database, database2: cfg.Env[valkeyDB2Key]}
	return creds, nil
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

// provisionRedis flushes newly assigned logical DBs, then creates or updates
// one per-app ACL user with only that app's DB and Pub/Sub channel permissions.
func provisionRedis(ctx context.Context, app string, spec redisSpec, c stackCreds) error {
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	needsClear := false
	for _, item := range []struct {
		db       string
		resetKey string
	}{
		{db: c.database, resetKey: valkeyResetKey},
		{db: c.database2, resetKey: valkeyReset2Key},
	} {
		if item.db == "" || cfg.Env == nil || cfg.Env[item.resetKey] != "1" {
			continue
		}
		if _, err := redisCLI(ctx, spec, 30*time.Second, nil, nil, "-n", item.db, "FLUSHDB"); err != nil {
			return fmt.Errorf("clearing newly assigned %s database %s for %s: %w", spec.container, item.db, app, err)
		}
		needsClear = true
	}
	args := append([]string{"-x"}, redisACLArgs(app, c)...)
	if _, err := redisCLI(ctx, spec, 30*time.Second, strings.NewReader(">"+c.password), []string{c.password}, args...); err != nil {
		return fmt.Errorf("creating a %s user for %s: %w", spec.container, app, err)
	}
	// ACL users live in memory unless the service has an aclfile configured;
	// save them so they survive a container restart.
	if _, err := redisCLI(ctx, spec, 30*time.Second, nil, nil, "ACL", "SAVE"); err != nil {
		return fmt.Errorf("saving %s ACLs for %s: %w", spec.container, app, err)
	}
	if needsClear {
		if err := clearValkeyResetFlags(app, spec); err != nil {
			return err
		}
	}
	return nil
}

func clearValkeyResetFlags(app string, spec redisSpec) error {
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	if cfg.Env == nil {
		return nil
	}
	changed := false
	for _, key := range []string{valkeyResetKey, valkeyReset2Key} {
		if _, ok := cfg.Env[key]; ok {
			delete(cfg.Env, key)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := saveAppConfigUnlocked(app, cfg); err != nil {
		return fmt.Errorf("clearing %s database reset markers for %s: %w", spec.container, app, err)
	}
	return nil
}

func redisACLArgs(app string, c stackCreds) []string {
	dbs := []string{c.database}
	if c.database2 != "" && c.database2 != c.database {
		dbs = append(dbs, c.database2)
	}
	args := []string{
		"ACL", "SETUSER", c.user, "reset", "on",
		"~*", "db=" + strings.Join(dbs, ","), "resetchannels",
	}
	args = append(args, redisChannelPatterns(app)...)
	args = append(args,
		"+@all", "-@admin",
		"-flushall", "-flushdb", "-swapdb", "-keys", "-sort", "-sort_ro",
		"-restore", "-migrate", "-debug", "-monitor", "-shutdown", "-acl",
		"-save", "-bgsave", "-bgrewriteaof",
	)
	return args
}

// redisChannelPatterns returns only the Pub/Sub channels each app actually
// uses. Unknown apps get no channel permissions.
func redisChannelPatterns(app string) []string {
	switch app {
	case "mastodon":
		return []string{"&timeline:*"}
	case "immich":
		return []string{"&immich:lock:released"}
	case "manyfold":
		return []string{"&_action_cable_internal", "&manyfold_production:*"}
	default:
		return nil
	}
}

// hardenRedis removes legacy unscoped podme_* ACL users left by the old
// shared Redis/Valkey implementation, then saves the ACL file.
func hardenRedis(ctx context.Context, spec redisSpec) error {
	if err := waitForRedis(ctx, spec); err != nil {
		return err
	}
	out, err := redisCLI(ctx, spec, 30*time.Second, nil, nil, "ACL", "LIST")
	if err != nil {
		return fmt.Errorf("listing %s ACLs: %w", spec.container, err)
	}
	var remove []string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "user" {
			continue
		}
		name := fields[1]
		if !strings.HasPrefix(name, "podme_") {
			continue
		}
		if !strings.Contains(line, " db=") {
			remove = append(remove, name)
		}
	}
	if len(remove) == 0 {
		return nil
	}
	for _, name := range remove {
		if _, err := redisCLI(ctx, spec, 30*time.Second, nil, nil, "ACL", "DELUSER", name); err != nil {
			return fmt.Errorf("removing unscoped %s user %s: %w", spec.container, name, err)
		}
		slog.Warn("removed legacy unscoped shared ACL user", slog.String("service", spec.container), slog.String("user", name))
	}
	if _, err := redisCLI(ctx, spec, 30*time.Second, nil, nil, "ACL", "SAVE"); err != nil {
		return fmt.Errorf("saving %s ACLs: %w", spec.container, err)
	}
	return nil
}

// allocateValkeyDatabasesUnlocked assigns persisted logical DB IDs to an app
// that uses @stack:valkey tokens. The caller holds the store lock.
func allocateValkeyDatabasesUnlocked(app string, meta AppMeta, cfg *appConfigFile) (bool, error) {
	usesValkey := false
	needsSecond := false
	for _, raw := range meta.Env {
		token, err := envtoken.Parse(raw)
		if err != nil || token.Kind != envtoken.Stack || token.Service != dbservice.Valkey {
			continue
		}
		usesValkey = true
		if token.Field == "database2" {
			needsSecond = true
		}
	}
	if !usesValkey {
		return false, nil
	}
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	used := map[int]string{}
	root, err := configRoot()
	if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "apps"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		other := strings.TrimSuffix(entry.Name(), ".json")
		if validateAppName(other) != nil || other == app {
			continue
		}
		otherCfg, err := loadAppConfig(other)
		if err != nil {
			return false, err
		}
		for _, key := range []string{valkeyDBKey, valkeyDB2Key} {
			if raw := otherCfg.Env[key]; raw != "" {
				id, err := parseValkeyDatabase(other, key, raw)
				if err != nil {
					return false, err
				}
				if previous, ok := used[id]; ok {
					return false, fmt.Errorf("%s and %s both use Valkey database %d", previous, other, id)
				}
				used[id] = other
			}
		}
	}
	changed := false
	choose := func(key, resetKey, label, otherKey string) error {
		existing := cfg.Env[key]
		if existing != "" {
			id, err := parseValkeyDatabase(app, key, existing)
			if err != nil {
				return err
			}
			if other, ok := used[id]; ok {
				return fmt.Errorf("%s %s database %d is also assigned to %s", app, label, id, other)
			}
			if other := cfg.Env[otherKey]; other != "" && other == existing {
				return fmt.Errorf("%s %s database %d duplicates its other logical database", app, label, id)
			}
			used[id] = app
			return nil
		}
		for id := dbservice.ValkeyFirstDatabase; id <= dbservice.ValkeyLastDatabase; id++ {
			if _, ok := used[id]; ok {
				continue
			}
			if other := cfg.Env[otherKey]; other != "" && other == strconv.Itoa(id) {
				continue
			}
			cfg.Env[key] = strconv.Itoa(id)
			cfg.Env[resetKey] = "1"
			used[id] = app
			changed = true
			return nil
		}
		return fmt.Errorf("%s: no free Valkey logical database remains", app)
	}
	if err := choose(valkeyDBKey, valkeyResetKey, "primary", valkeyDB2Key); err != nil {
		return false, err
	}
	if needsSecond {
		if err := choose(valkeyDB2Key, valkeyReset2Key, "secondary", valkeyDBKey); err != nil {
			return false, err
		}
	} else if _, ok := cfg.Env[valkeyDB2Key]; ok {
		delete(cfg.Env, valkeyDB2Key)
		delete(cfg.Env, valkeyReset2Key)
		changed = true
	}
	return changed, nil
}

func parseValkeyDatabase(app, key, raw string) (int, error) {
	id, err := strconv.Atoi(raw)
	if err != nil || id < dbservice.ValkeyFirstDatabase || id > dbservice.ValkeyLastDatabase {
		return 0, fmt.Errorf("%s: %s has invalid Valkey database %q", app, key, raw)
	}
	return id, nil
}
