package store

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/validate"
)

// EnvFieldSlot is an editable app variable with its current effective value.
// Declared fields are manifest presets; custom entries are user-added plain
// variables for apps with CustomEnv.
type EnvFieldSlot struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Value       string `json:"value"`
	Custom      bool   `json:"custom,omitempty"`
}

// AppEnvFields returns the optional variables declared by an app. Generated,
// derived and stack values are deliberately excluded.
func AppEnvFields(app string) ([]EnvFieldSlot, error) {
	exists, err := appInStore(app)
	if err != nil {
		return nil, appErr(app, err)
	}
	if !exists {
		return nil, appErr(app, notInstalled(app))
	}
	meta, err := storeMeta(app)
	if err != nil {
		return nil, appErr(app, err)
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return nil, appErr(app, err)
	}
	slots := make([]EnvFieldSlot, 0, len(meta.EnvFields))
	seen := make(map[string]bool, len(meta.EnvFields))
	for _, field := range meta.EnvFields {
		seen[field.Key] = true
		value := cfg.Env[field.Key]
		if value == "" {
			value = field.Default
		}
		slots = append(slots, EnvFieldSlot{
			Key: field.Key, Label: field.Label, Description: field.Description, Value: value,
		})
	}
	if meta.CustomEnv {
		custom := make([]string, 0, len(cfg.Env))
		for key, value := range cfg.Env {
			if strings.HasPrefix(key, internalEnvPrefix) || value == "" || seen[key] {
				continue
			}
			if _, managed := meta.Env[key]; managed {
				continue
			}
			custom = append(custom, key)
		}
		slices.Sort(custom)
		for _, key := range custom {
			slots = append(slots, EnvFieldSlot{
				Key: key, Label: key, Description: "Custom environment variable", Value: cfg.Env[key], Custom: true,
			})
		}
	}
	return slots, nil
}

func envFieldMap(meta AppMeta) map[string]EnvFieldDecl {
	out := make(map[string]EnvFieldDecl, len(meta.EnvFields))
	for _, field := range meta.EnvFields {
		out[field.Key] = field
	}
	return out
}

// validateEditableEnv checks declared optional fields plus, when enabled,
// custom plain variables. Managed manifest keys and internal keys are never
// editable.
func validateEditableEnv(app string, meta AppMeta, env map[string]string) error {
	fields := envFieldMap(meta)
	for key, value := range env {
		if !envKeyPattern.MatchString(key) {
			return invalid(fmt.Errorf("env key %q is not valid", key))
		}
		if strings.HasPrefix(key, internalEnvPrefix) {
			return invalid(fmt.Errorf("env key %q is reserved", key))
		}
		if err := validate.EnvValue(value); err != nil {
			return invalid(fmt.Errorf("env %s: %w", key, err))
		}
		if _, ok := fields[key]; ok {
			continue
		}
		if !meta.CustomEnv {
			return invalid(fmt.Errorf("env %s is not an optional setting for %s", key, app))
		}
		if _, managed := meta.Env[key]; managed {
			return invalid(fmt.Errorf("env %s is managed by %s and cannot be edited", key, app))
		}
	}
	return nil
}

// saveEditableEnvUnlocked stores declared optional fields and custom variables.
// Generated and stack values already in cfg.Env are preserved; an empty value
// (or the manifest default) clears a declared override, while an empty custom
// value removes the custom key.
func saveEditableEnvUnlocked(app string, meta AppMeta, env map[string]string) error {
	if _, err := appConfigPath(app); err != nil {
		return err
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	fields := envFieldMap(meta)
	for key, value := range env {
		if field, ok := fields[key]; ok {
			if value == "" || value == field.Default {
				delete(cfg.Env, key)
				continue
			}
		} else if value == "" {
			delete(cfg.Env, key)
			continue
		}
		if cfg.Env == nil {
			cfg.Env = map[string]string{}
		}
		cfg.Env[key] = value
	}
	return saveAppConfigUnlocked(app, cfg)
}

// UpdateAppEnv edits optional variables on an installed app, re-renders its
// compose and units without pulling images, and restarts it if it was active.
func UpdateAppEnv(ctx context.Context, app string, env map[string]string) error {
	if err := validateStoreApp(app); err != nil {
		return appErr(app, err)
	}
	meta, err := storeMeta(app)
	if err != nil {
		return appErr(app, err)
	}
	if len(meta.EnvFields) == 0 && !meta.CustomEnv {
		return appErr(app, invalid(fmt.Errorf("has no editable env settings")))
	}
	if err := validateEditableEnv(app, meta, env); err != nil {
		return appErr(app, err)
	}
	installed, err := InstalledAppNames()
	if err != nil {
		return appErr(app, err)
	}
	if !installed[app] {
		return appErr(app, notInstalled(app))
	}
	domain, err := ResolveDomain("")
	if err != nil {
		return appErr(app, err)
	}
	status, err := AppStatus(ctx, app)
	if err != nil {
		return appErr(app, err)
	}
	wasActive := status.ActiveState == "active"

	unlock, err := lockStore()
	if err != nil {
		return appErr(app, err)
	}
	err = saveEditableEnvUnlocked(app, meta, env)
	if err == nil {
		err = resolveEnvTokens(app, domain)
	}
	unlock()
	if err != nil {
		return appErr(app, err)
	}

	if err := ensureStack(ctx, meta.Requires, app, domain); err != nil {
		return appErr(app, err)
	}
	rendered, err := renderApp(app, domain)
	if err != nil {
		return appErr(app, err)
	}
	unlock, err = lockStore()
	if err != nil {
		return appErr(app, err)
	}
	err = registerApp(ctx, app, rendered)
	unlock()
	if err != nil {
		return appErr(app, err)
	}
	unlock, err = lockStore()
	if err != nil {
		return appErr(app, err)
	}
	defer unlock()
	if wasActive {
		if err := systemctlAction(ctx, app, "restart"); err != nil {
			return appErr(app, fmt.Errorf("updated, but failed to restart: %w", err))
		}
	}
	if meta.Meilisearch != nil {
		if err := revokeStaleMeilisearchKeys(ctx, app); err != nil {
			return appErr(app, fmt.Errorf("updated, but failed to revoke the previous Meilisearch key: %w", err))
		}
	}
	return nil
}
