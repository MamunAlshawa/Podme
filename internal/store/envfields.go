package store

import (
	"context"
	"fmt"
	"strings"
)

// EnvFieldSlot is an optional app variable with its current effective value.
// All values are plain text and editable by the user.
type EnvFieldSlot struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Value       string `json:"value"`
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
	for _, field := range meta.EnvFields {
		value := cfg.Env[field.Key]
		if value == "" {
			value = field.Default
		}
		slots = append(slots, EnvFieldSlot{
			Key: field.Key, Label: field.Label, Description: field.Description, Value: value,
		})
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

// validateOptionalEnv rejects keys that are not declared optional fields on an
// app that exposes envFields. Apps without fields keep their existing full
// override behaviour.
func validateOptionalEnv(app string, meta AppMeta, env map[string]string) error {
	if len(meta.EnvFields) == 0 {
		return nil
	}
	allowed := envFieldMap(meta)
	for key, value := range env {
		if _, ok := allowed[key]; !ok {
			return invalid(fmt.Errorf("env %s is not an optional setting for %s", key, app))
		}
		if strings.ContainsAny(value, "\r\n\x00") {
			return invalid(fmt.Errorf("env %s must be a single line of text", key))
		}
	}
	return nil
}

// saveOptionalEnvUnlocked stores only declared optional fields. Generated and
// stack values already in cfg.Env are preserved; an empty value (or the
// manifest default) clears the override.
func saveOptionalEnvUnlocked(app string, meta AppMeta, env map[string]string) error {
	if _, err := appConfigPath(app); err != nil {
		return err
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	fields := envFieldMap(meta)
	for key, value := range env {
		field, ok := fields[key]
		if !ok {
			return invalid(fmt.Errorf("env %s is not an optional setting for %s", key, app))
		}
		if value == "" || value == field.Default {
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
	if len(meta.EnvFields) == 0 {
		return appErr(app, invalid(fmt.Errorf("has no optional env settings")))
	}
	if err := validateOptionalEnv(app, meta, env); err != nil {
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
	err = saveOptionalEnvUnlocked(app, meta, env)
	unlock()
	if err != nil {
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
	if wasActive {
		if err := systemctlAction(ctx, app, "restart"); err != nil {
			return appErr(app, fmt.Errorf("updated, but failed to restart: %w", err))
		}
	}
	return nil
}
