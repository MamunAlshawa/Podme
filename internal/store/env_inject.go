package store

import (
	"fmt"
	"slices"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/validate"
	"go.yaml.in/yaml/v4"
)

// injectEnv adds saved custom environment variables to every container in the
// app's compose file. Declared manifest keys are already substituted as
// ${VAR} placeholders before this runs; custom keys are not in the manifest,
// so they are merged into each service's environment map here. The cache copy
// is rewritten on every install/update, so removals disappear automatically.
func injectEnv(content, app string, meta AppMeta, cfg appConfigFile) (string, error) {
	if !meta.CustomEnv {
		return content, nil
	}
	custom := map[string]string{}
	for key, value := range cfg.Env {
		if strings.HasPrefix(key, internalEnvPrefix) || value == "" {
			continue
		}
		if _, managed := meta.Env[key]; managed {
			continue
		}
		if !validate.EnvKey(key) {
			return "", fmt.Errorf("custom env key %q is not valid", key)
		}
		if err := validate.EnvValue(value); err != nil {
			return "", fmt.Errorf("custom env %s: %w", key, err)
		}
		custom[key] = value
	}
	if len(custom) == 0 {
		return content, nil
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return "", fmt.Errorf("reading compose file: %w", err)
	}
	services, ok := doc["services"].(map[string]any)
	if !ok || len(services) == 0 {
		return "", fmt.Errorf("compose file defines no services")
	}
	keys := make([]string, 0, len(custom))
	for key := range custom {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for name, raw := range services {
		svc, ok := raw.(map[string]any)
		if !ok {
			return "", fmt.Errorf("compose service %s is not a mapping", name)
		}
		env, _ := svc["environment"].(map[string]any)
		if env == nil {
			env = map[string]any{}
		}
		for _, key := range keys {
			env[key] = custom[key]
		}
		svc["environment"] = env
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("writing compose file: %w", err)
	}
	return string(out), nil
}
