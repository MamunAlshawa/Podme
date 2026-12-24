package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
)

// Shared service pods stay single instances and join the per-app isolated
// networks of the apps that require them, with their app name as a network
// alias. There are no host ports.

// stackCreds are the credentials a stack service provisions for one app.
type stackCreds struct {
	user      string
	password  string
	database  string
	database2 string
}

// stackService is a shared store app that other apps depend on through
// @stack:<name>.* env tokens. Installing a dependent app makes sure the
// service is running and provisions credentials for that app. harden closes
// what the upstream image leaves open and runs whenever the service itself is
// installed.
type stackService struct {
	// port is the container port siblings connect to on the shared network.
	port string
	// dsn formats the "url" token field from an app's credentials.
	dsn func(stackCreds) string
	// creds returns an app's credentials, generating and saving the password
	// the first time.
	creds func(app string, cfg *appConfigFile) (stackCreds, error)
	// ready waits until the service answers.
	ready func(ctx context.Context) error
	// provision gives an app access to the service.
	provision func(ctx context.Context, app string, c stackCreds) error
	harden    func(ctx context.Context) error
}

var stackServices = map[string]stackService{
	dbservice.MariaDB: {
		port:  "3306",
		creds: mariadbCreds,
		ready: waitForMariaDB,
		dsn: func(c stackCreds) string {
			return fmt.Sprintf("mysql://%s:%s@mariadb:3306/%s?serverVersion=10.11.0-MariaDB&charset=utf8mb4",
				c.user, c.password, c.database)
		},
		provision: provisionMariaDB,
		harden:    hardenMariaDB,
	},
	dbservice.Postgres: {
		port:      "5432",
		creds:     postgresCreds,
		ready:     waitForPostgres,
		dsn:       postgresDSN,
		provision: provisionPostgres,
		harden:    waitForPostgres,
	},
	dbservice.Mongo: {
		port:      "27017",
		creds:     mongoCreds,
		ready:     waitForMongo,
		dsn:       mongoDSN,
		provision: provisionMongo,
		harden:    waitForMongo,
	},
	dbservice.Valkey: newRedisStack(redisSpec{container: "valkey", cli: "valkey-cli", passwordKey: "VALKEY_PASSWORD", credsKey: valkeyPasswordKey, port: "6379", scheme: "redis"}), //nolint:gosec // env key names, not credentials
	dbservice.Meilisearch: {
		port:      "7700",
		creds:     meilisearchCreds,
		ready:     waitForMeilisearch,
		dsn:       meilisearchDSN,
		provision: provisionMeilisearch,
		harden:    waitForMeilisearch,
	},
}

// isSharedServiceApp reports whether app is one of the shared service apps.
func isSharedServiceApp(app string) bool {
	_, ok := stackServices[app]
	return ok
}

// stackValue resolves one @stack token for an app.
func stackValue(app string, token envtoken.Token, cfg *appConfigFile) (string, error) {
	svc, ok := stackServices[token.Service]
	if !ok {
		return "", fmt.Errorf("the %s service cannot be provisioned", token.Service)
	}
	creds, err := svc.creds(app, cfg)
	if err != nil {
		return "", err
	}
	switch token.Field {
	case "host":
		return token.Service, nil
	case "port":
		return svc.port, nil
	case "database":
		return creds.database, nil
	case "database2":
		if creds.database2 == "" {
			return "", fmt.Errorf("the %s service has no second database for %s", token.Service, app)
		}
		return creds.database2, nil
	case "user":
		return creds.user, nil
	case "password":
		return creds.password, nil
	case "url":
		return svc.dsn(creds), nil
	case "authsource":
		source, ok := dbservice.AuthSources[token.Service]
		if !ok {
			return "", fmt.Errorf("the %s service has no authsource", token.Service)
		}
		return source, nil
	}
	return "", fmt.Errorf("unknown %s token field %q", token.Service, token.Field)
}

// ensureStack starts every service the app requires and provisions the app's
// access to each. Callers hold no lock: installing a service takes it.
func ensureStack(ctx context.Context, requires []string, app, domain string) error {
	if len(requires) == 0 {
		return nil
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	for _, name := range requires {
		svc, ok := stackServices[name]
		if !ok {
			return fmt.Errorf("requires the %s service, which Podme cannot provision", name)
		}
		if name == app {
			return fmt.Errorf("cannot depend on the %s service: it is that service", name)
		}
		if err := ensureService(ctx, name, domain); err != nil {
			return fmt.Errorf("preparing the required %s service: %w", name, err)
		}
		if err := svc.ready(ctx); err != nil {
			return fmt.Errorf("waiting for the %s service: %w", name, err)
		}
		creds, err := svc.creds(app, &cfg)
		if err != nil {
			return err
		}
		if err := svc.provision(ctx, app, creds); err != nil {
			return fmt.Errorf("provisioning %s in the %s service: %w", app, name, err)
		}
	}
	return nil
}

// ensureService installs a shared service the first time an app needs it and
// starts it afterwards. The stack lock makes the check and install one step:
// two apps that need the service at once still get the one shared instance.
func ensureService(ctx context.Context, name, domain string) error {
	unlock, err := lockStackService(name)
	if err != nil {
		return err
	}
	defer unlock()

	installed, err := InstalledAppNames()
	if err != nil {
		return err
	}
	if !installed[name] {
		return installApp(ctx, name, InstallOptions{Domain: domain})
	}
	unlockStore, err := lockStore()
	if err != nil {
		return err
	}
	defer unlockStore()
	if err := startApp(ctx, name); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if name == dbservice.Valkey {
		if svc, ok := stackServices[name]; ok {
			if err := svc.harden(ctx); err != nil {
				return fmt.Errorf("hardening the %s service: %w", name, err)
			}
		}
	}
	return nil
}

var nonIdent = regexp.MustCompile(`[^a-z0-9]+`)

// stackIdent derives an app's database, role and user name. They share it, so
// a credential pair is always app-specific inside a shared service.
func stackIdent(app string) string {
	lower := strings.ToLower(app)
	safe := nonIdent.ReplaceAllString(lower, "_")
	safe = strings.Trim(safe, "_")
	if safe == "" {
		safe = "app"
	}
	// Keep the existing identifier for ordinary short app names. Names that
	// would collapse together after truncation or repeated hyphen folding get a
	// hash suffix so two apps never share a role, database or password.
	canonical := app == lower &&
		strings.ReplaceAll(app, "-", "_") == safe &&
		len(safe) <= 20
	if canonical {
		return "podme_" + safe
	}
	sum := sha256.Sum256([]byte(app))
	suffix := hex.EncodeToString(sum[:6])
	if len(safe) > 40 {
		safe = safe[:40]
	}
	safe = strings.TrimRight(safe, "_")
	if safe == "" {
		safe = "app"
	}
	return "podme_" + safe + "_" + suffix
}

// stackCredsWithPassword gives an app a generated password saved under a
// hidden key, plus its app-specific user and database. An empty database uses
// the user name.
func stackCredsWithPassword(app string, cfg *appConfigFile, passwordKey, database string) (stackCreds, error) {
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	password := cfg.Env[passwordKey]
	if password == "" {
		generated, err := envtoken.NewSecret("password")
		if err != nil {
			return stackCreds{}, err
		}
		password = generated
		cfg.Env[passwordKey] = password
	}
	ident := stackIdent(app)
	if database == "" {
		database = ident
	}
	return stackCreds{user: ident, password: password, database: database}, nil
}

func postgresCreds(app string, cfg *appConfigFile) (stackCreds, error) {
	return stackCredsWithPassword(app, cfg, "__postgres_password", "")
}

func mongoCreds(app string, cfg *appConfigFile) (stackCreds, error) {
	return stackCredsWithPassword(app, cfg, "__mongo_password", "")
}

// stackAppValue reads a saved env value of a shared service app, such as the
// admin password the image needs to provision app accounts.
func stackAppValue(app, key string) (string, error) {
	cfg, err := loadAppConfig(app)
	if err != nil {
		return "", err
	}
	if cfg.Env == nil || cfg.Env[key] == "" {
		return "", fmt.Errorf("%s: saved env %s is missing", app, key)
	}
	return cfg.Env[key], nil
}

// stackReadyTimeout bounds how long install waits for a shared service.
const stackReadyTimeout = 90 * time.Second

// retryStack runs a readiness probe until it succeeds or the timeout passes.
func retryStack(ctx context.Context, timeout time.Duration, what string, probe func() error) error {
	deadline := time.Now().Add(timeout)
	for {
		err := probe()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s service did not become ready: %w", what, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
