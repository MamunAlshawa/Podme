package store

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
	"github.com/MamunAlshawa/PodmeCli/internal/validate"
)

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// internalEnvPrefix marks saved values Podme needs but a user never sets,
// such as a stack password. They are hidden from the credentials dialog.
const internalEnvPrefix = "__"

// AppEnv returns the saved env values for an app that a user may need:
// generated secrets, stack credentials and overrides.
func AppEnv(app string) (map[string]string, error) {
	exists, err := appInStore(app)
	if err != nil {
		return nil, appErr(app, err)
	}
	if !exists {
		return nil, appErr(app, notInstalled(app))
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for k, v := range cfg.Env {
		if strings.HasPrefix(k, internalEnvPrefix) {
			continue
		}
		out[k] = v
	}
	return out, nil
}

// ParseEnvArgs parses repeatable --env KEY=value flags. Errors never echo a
// malformed argument: a mistyped secret must not reach stderr, the log file,
// or a diagnostic report.
func ParseEnvArgs(specs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, spec := range specs {
		key, value, ok := strings.Cut(spec, "=")
		key = strings.TrimSpace(key)
		if !ok {
			return nil, invalid(fmt.Errorf("invalid --env argument: expected KEY=value"))
		}
		if !envKeyPattern.MatchString(key) {
			return nil, invalid(fmt.Errorf("invalid --env key: keys must start with a letter or underscore and contain only letters, digits, and underscores"))
		}
		if strings.HasPrefix(key, internalEnvPrefix) {
			return nil, invalid(fmt.Errorf("env key %q is reserved", key))
		}
		if err := validate.EnvValue(value); err != nil {
			return nil, invalid(fmt.Errorf("env %s: %w", key, err))
		}
		out[key] = value
	}
	return out, nil
}

// ParseEnvFile reads KEY=value lines from a file so secrets need not appear
// in process arguments or shell history. Blank lines and # comments are
// ignored; values are taken verbatim after the first '='.
func ParseEnvFile(path string) (map[string]string, error) {
	const maxEnvFileSize = 64 << 10
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("reading env file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("env file is not a regular file")
	}
	if info.Size() > maxEnvFileSize {
		return nil, fmt.Errorf("env file is larger than %d bytes", maxEnvFileSize)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading env file: %w", err)
	}
	if !validate.SingleLine(string(data)) {
		return nil, fmt.Errorf("env file must contain single-line values without control characters")
	}
	out := map[string]string{}
	for i, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("env file line %d: expected KEY=value", i+1)
		}
		if !envKeyPattern.MatchString(key) {
			return nil, fmt.Errorf("env file line %d: invalid env key", i+1)
		}
		if strings.HasPrefix(key, internalEnvPrefix) {
			return nil, fmt.Errorf("env file line %d: env key is reserved", i+1)
		}
		if err := validate.EnvValue(value); err != nil {
			return nil, fmt.Errorf("env file line %d: %w", i+1, err)
		}
		out[key] = value
	}
	return out, nil
}

// siteValue resolves @domain, @url and @url/<path> against the current
// configuration.
func siteValue(app, domain string, token envtoken.Token) (string, error) {
	if token.Kind == envtoken.Domain {
		return app + "." + domain, nil
	}
	scheme, err := PublicScheme()
	if err != nil {
		return "", err
	}
	return scheme + "://" + app + "." + domain + token.Suffix, nil
}

// resolveEnvKey returns the effective value for one Env key, resolving
// @ tokens and saving newly generated values in cfg. It reports whether cfg
// changed.
func resolveEnvKey(app, key, raw, domain string, cfg *appConfigFile) (string, bool, error) {
	if err := validate.EnvValue(raw); err != nil {
		return "", false, fmt.Errorf("invalid token for %s: %w", key, err)
	}
	token, err := envtoken.Parse(raw)
	if err != nil {
		return "", false, err
	}
	// Stack values depend on the shared network and service config, so resolve
	// them from the current token instead of trusting an older saved host/port
	// or URL. The generated credentials themselves live under hidden keys and
	// are reused by stackValue.
	if token.Kind == envtoken.Stack {
		val, err := stackValue(app, token, cfg)
		if err != nil {
			return "", false, err
		}
		// A per-app Meilisearch key is created during ensureStack, after the
		// first token pass. Leave the saved value untouched until provisioned.
		if val == "" {
			return "", false, nil
		}
		if err := validate.EnvValue(val); err != nil {
			return "", false, fmt.Errorf("resolved %s: %w", key, err)
		}
		old := ""
		if cfg.Env != nil {
			old = cfg.Env[key]
		}
		if cfg.Env == nil {
			cfg.Env = map[string]string{}
		}
		cfg.Env[key] = val
		return val, old != val, nil
	}
	if cfg.Env != nil {
		if v := cfg.Env[key]; v != "" {
			if err := validate.EnvValue(v); err != nil {
				return "", false, fmt.Errorf("saved %s: %w", key, err)
			}
			return v, false, nil
		}
	}
	var val string
	switch token.Kind {
	case envtoken.Plain:
		if err := validate.EnvValue(raw); err != nil {
			return "", false, fmt.Errorf("%s: %w", key, err)
		}
		return raw, false, nil
	case envtoken.Domain, envtoken.URL:
		// Derived from the current configuration at every install, so a later
		// domain or scheme change reaches the app. It is deliberately not
		// saved: a stored value would be indistinguishable from an override.
		site, err := siteValue(app, domain, token)
		if err != nil {
			return "", false, err
		}
		if err := validate.EnvValue(site); err != nil {
			return "", false, fmt.Errorf("resolved %s: %w", key, err)
		}
		return site, false, nil
	case envtoken.Generate:
		val, err = envtoken.NewSecret(token.Generator)
	}
	if err != nil {
		return "", false, err
	}
	if err := validate.EnvValue(val); err != nil {
		return "", false, fmt.Errorf("generated %s: %w", key, err)
	}
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	cfg.Env[key] = val
	return val, true, nil
}

func storeMeta(app string) (AppMeta, error) {
	storeDir, err := GetStoreDir()
	if err != nil {
		return AppMeta{}, err
	}
	return ReadAppMeta(filepath.Join(storeDir, app)), nil
}

// resolveEnvTokens resolves every token in the app's podme-app.json Env map
// and saves the generated values, so its credentials exist before anything is
// installed. The caller holds the lock.
func resolveEnvTokens(app, domain string) error {
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	meta, err := storeMeta(app)
	if err != nil {
		return err
	}
	changed, err := allocateValkeyDatabasesUnlocked(app, meta, &cfg)
	if err != nil {
		return fmt.Errorf("allocating Valkey databases: %w", err)
	}
	for key, value := range meta.Env {
		_, ch, err := resolveEnvKey(app, key, value, domain, &cfg)
		if err != nil {
			return fmt.Errorf("resolving %s: %w", key, err)
		}
		changed = changed || ch
	}
	if !changed {
		return nil
	}
	return saveAppConfigUnlocked(app, cfg)
}
