package store

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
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

func saveAppEnvUnlocked(app string, env map[string]string) error {
	if _, err := appConfigPath(app); err != nil {
		return err
	}
	for k := range env {
		if !envKeyPattern.MatchString(k) {
			return invalid(fmt.Errorf("env key %q is not valid", k))
		}
		if strings.HasPrefix(k, internalEnvPrefix) {
			return invalid(fmt.Errorf("env key %q is reserved", k))
		}
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	for k, v := range env {
		if v == "" {
			if !strings.HasPrefix(k, internalEnvPrefix) {
				delete(cfg.Env, k)
			}
			continue
		}
		cfg.Env[k] = v
	}
	return saveAppConfigUnlocked(app, cfg)
}

// ParseEnvArgs parses repeatable --env KEY=value flags.
func ParseEnvArgs(specs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, spec := range specs {
		key, value, ok := strings.Cut(spec, "=")
		key = strings.TrimSpace(key)
		if !ok || !envKeyPattern.MatchString(key) {
			return nil, invalid(fmt.Errorf("env %q must look like KEY=value", spec))
		}
		if strings.HasPrefix(key, internalEnvPrefix) {
			return nil, invalid(fmt.Errorf("env key %q is reserved", key))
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
			return v, false, nil
		}
	}
	var val string
	switch token.Kind {
	case envtoken.Plain:
		return raw, false, nil
	case envtoken.Domain, envtoken.URL:
		// Derived from the current configuration at every install, so a later
		// domain or scheme change reaches the app. It is deliberately not
		// saved: a stored value would be indistinguishable from an override.
		site, err := siteValue(app, domain, token)
		return site, false, err
	case envtoken.Generate:
		val, err = envtoken.NewSecret(token.Generator)
	}
	if err != nil {
		return "", false, err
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
	changed := false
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
