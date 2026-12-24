package store

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/validate"
	"go.yaml.in/yaml/v4"
)

var composePublishedPort = regexp.MustCompile(`^127\.0\.0\.1:([0-9]{1,5}):([0-9]{1,5})$`)

// validateRenderedCompose enforces the podlet allowlist at runtime. The store
// catalog is untrusted input, so even a compose file that bypassed storegen
// must only contain the exact services, images, environment keys, ports, and
// mounts the manifest permits. Everything else (privileged, cap_add, devices,
// pid/ipc, host network, host binds, extra services) is rejected.
func validateRenderedCompose(content, app string, port int, meta AppMeta, cfg appConfigFile) error {
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(content), &raw); err != nil {
		return fmt.Errorf("rendered compose is not valid YAML: %w", err)
	}
	for key := range raw {
		if key != "name" && key != "services" && key != "volumes" {
			return fmt.Errorf("rendered compose contains unsupported top-level field %q", key)
		}
	}
	if name, ok := raw["name"].(string); !ok || name != app {
		return fmt.Errorf("rendered compose name must be %q", app)
	}
	services, ok := raw["services"].(map[string]any)
	if !ok || len(services) == 0 {
		return fmt.Errorf("rendered compose defines no services")
	}

	expectedImages := map[string]string{app: meta.UpstreamTag}
	expectedContainers := map[string]string{app: app}
	if meta.UpstreamTag == "" || validate.ImageRef(meta.UpstreamTag) != nil {
		return fmt.Errorf("store metadata for %s has no valid pinned image; run 'podmecli update'", app)
	}
	for _, h := range meta.Helpers {
		if h.Name == "" || h.Name == app || strings.ContainsAny(h.Name, "/:") {
			return fmt.Errorf("store metadata for %s has an invalid helper name %q", app, h.Name)
		}
		if validate.ImageRef(h.Image) != nil {
			return fmt.Errorf("store metadata for %s helper %s has no valid pinned image", app, h.Name)
		}
		expectedImages[h.Name] = h.Image
		expectedContainers[h.Name] = app + "-" + h.Name
	}
	if len(services) != len(expectedImages) {
		return fmt.Errorf("rendered compose defines %d services, expected %d", len(services), len(expectedImages))
	}

	customKeys := map[string]bool{}
	if meta.CustomEnv {
		for key, value := range cfg.Env {
			if strings.HasPrefix(key, internalEnvPrefix) || value == "" {
				continue
			}
			if _, managed := meta.Env[key]; managed {
				continue
			}
			if !validate.EnvKey(key) {
				return fmt.Errorf("custom env key %q is not valid", key)
			}
			if err := validate.EnvValue(value); err != nil {
				return fmt.Errorf("custom env %s: %w", key, err)
			}
			customKeys[key] = true
		}
	}
	mainEnvKeys := make(map[string]bool, len(meta.Env)+len(customKeys))
	for key := range meta.Env {
		mainEnvKeys[key] = true
	}
	for key := range customKeys {
		mainEnvKeys[key] = true
	}
	helperEnvKeys := map[string]bool{"PUID": true, "PGID": true, "TZ": true}
	for key := range customKeys {
		helperEnvKeys[key] = true
	}

	expectedMounts := map[string]bool{}
	for _, m := range cfg.Mounts {
		if filepath.Clean(m.Source) != m.Source || filepath.Clean(m.Target) != m.Target {
			return fmt.Errorf("saved mount paths must be clean")
		}
		opts := "z"
		if m.ReadOnly {
			opts = "ro,z"
		}
		expectedMounts[m.Source+":"+m.Target+":"+opts] = true
	}
	appliedMounts := map[string]bool{}

	topVolumes := map[string]bool{}
	if rawVolumes, exists := raw["volumes"]; exists && rawVolumes != nil {
		vols, ok := rawVolumes.(map[string]any)
		if !ok {
			return fmt.Errorf("rendered compose volumes must be a mapping")
		}
		for name, value := range vols {
			if !strings.HasPrefix(name, volumePrefix) {
				return fmt.Errorf("rendered compose declares unexpected volume %q", name)
			}
			switch v := value.(type) {
			case nil:
			case map[string]any:
				if len(v) != 0 {
					return fmt.Errorf("rendered compose volume %s must not set driver options", name)
				}
			default:
				return fmt.Errorf("rendered compose volume %s must be empty", name)
			}
			topVolumes[name] = true
		}
	}

	usedNamedVolumes := map[string]bool{}
	foundMain := false
	for serviceName, rawService := range services {
		expectedImage, known := expectedImages[serviceName]
		if !known {
			return fmt.Errorf("rendered compose contains undeclared service %q", serviceName)
		}
		svc, ok := rawService.(map[string]any)
		if !ok {
			return fmt.Errorf("rendered compose service %s is not a mapping", serviceName)
		}
		for key := range svc {
			switch key {
			case "image", "container_name", "restart", "environment", "command", "ports", "volumes", "init":
			default:
				return fmt.Errorf("rendered compose service %s contains unsupported field %q", serviceName, key)
			}
		}
		image, ok := svc["image"].(string)
		if !ok || image != expectedImage {
			return fmt.Errorf("rendered compose service %s image must be %s", serviceName, expectedImage)
		}
		container, ok := svc["container_name"].(string)
		if !ok || container != expectedContainers[serviceName] {
			return fmt.Errorf("rendered compose service %s container_name must be %s", serviceName, expectedContainers[serviceName])
		}
		if restart, ok := svc["restart"].(string); !ok || restart != "unless-stopped" {
			return fmt.Errorf("rendered compose service %s restart must be unless-stopped", serviceName)
		}

		env, ok := svc["environment"].(map[string]any)
		if !ok {
			return fmt.Errorf("rendered compose service %s has no environment mapping", serviceName)
		}
		allowedEnv := mainEnvKeys
		if serviceName != app {
			allowedEnv = helperEnvKeys
		}
		if len(env) != len(allowedEnv) {
			return fmt.Errorf("rendered compose service %s has an unexpected environment key set", serviceName)
		}
		for key, rawValue := range env {
			if !allowedEnv[key] {
				return fmt.Errorf("rendered compose service %s contains unexpected environment key %q", serviceName, key)
			}
			value, ok := yamlScalar(rawValue)
			if !ok {
				return fmt.Errorf("rendered compose service %s env %s is not a scalar", serviceName, key)
			}
			if err := validate.EnvValue(value); err != nil {
				return fmt.Errorf("rendered compose service %s env %s: %w", serviceName, key, err)
			}
		}

		if command, exists := svc["command"]; exists {
			args, ok := command.([]any)
			if !ok {
				return fmt.Errorf("rendered compose service %s command must be a list", serviceName)
			}
			for i, rawArg := range args {
				arg, ok := yamlScalar(rawArg)
				if !ok || !validate.SingleLine(arg) {
					return fmt.Errorf("rendered compose service %s command[%d] is invalid", serviceName, i)
				}
			}
		}
		if init, exists := svc["init"]; exists {
			if _, ok := init.(bool); !ok {
				return fmt.Errorf("rendered compose service %s init must be a boolean", serviceName)
			}
		}

		if ports, exists := svc["ports"]; exists {
			if serviceName != app {
				return fmt.Errorf("rendered compose helper %s must not publish ports", serviceName)
			}
			list, ok := ports.([]any)
			if !ok || len(list) != 1 {
				return fmt.Errorf("rendered compose service %s must publish exactly one port", serviceName)
			}
			entry, ok := yamlScalar(list[0])
			if !ok {
				return fmt.Errorf("rendered compose service %s port is invalid", serviceName)
			}
			match := composePublishedPort.FindStringSubmatch(entry)
			if match == nil || match[1] != strconv.Itoa(port) || match[2] == "" {
				return fmt.Errorf("rendered compose service %s port %q must bind 127.0.0.1:%d", serviceName, entry, port)
			}
		} else if serviceName == app && !meta.NoRoute {
			// The generated store always publishes a loopback port for routed
			// apps; a missing port means the compose came from somewhere else.
			return fmt.Errorf("rendered compose service %s has no published port", serviceName)
		}
		if serviceName == app && meta.NoRoute {
			if _, exists := svc["ports"]; exists {
				return fmt.Errorf("rendered compose NoRoute service %s must not publish ports", serviceName)
			}
		}

		if rawVolumes, exists := svc["volumes"]; exists {
			list, ok := rawVolumes.([]any)
			if !ok {
				return fmt.Errorf("rendered compose service %s volumes must be a list", serviceName)
			}
			targets := map[string]bool{}
			for _, rawVolume := range list {
				spec, ok := yamlScalar(rawVolume)
				if !ok {
					return fmt.Errorf("rendered compose service %s has an invalid volume entry", serviceName)
				}
				parts := strings.Split(spec, ":")
				switch {
				case len(parts) == 2 && strings.HasPrefix(parts[0], volumePrefix):
					if err := validate.AbsolutePathError("volume target", parts[1]); err != nil {
						return fmt.Errorf("rendered compose service %s: %w", serviceName, err)
					}
					if !topVolumes[parts[0]] {
						return fmt.Errorf("rendered compose service %s mounts undeclared volume %s", serviceName, parts[0])
					}
					usedNamedVolumes[parts[0]] = true
				case len(parts) == 3:
					if !expectedMounts[spec] {
						return fmt.Errorf("rendered compose service %s contains an undeclared host bind mount", serviceName)
					}
					if err := validate.AbsolutePathError("mount target", parts[1]); err != nil {
						return fmt.Errorf("rendered compose service %s: %w", serviceName, err)
					}
					appliedMounts[spec] = true
				default:
					return fmt.Errorf("rendered compose service %s contains an invalid volume entry %q", serviceName, spec)
				}
				if targets[parts[1]] {
					return fmt.Errorf("rendered compose service %s mounts %s twice", serviceName, parts[1])
				}
				targets[parts[1]] = true
			}
		}
		if serviceName == app {
			foundMain = true
		}
	}
	if !foundMain {
		return fmt.Errorf("rendered compose is missing the main service")
	}
	if len(usedNamedVolumes) != len(topVolumes) {
		return fmt.Errorf("rendered compose declares an unused top-level volume")
	}
	for spec := range expectedMounts {
		if !appliedMounts[spec] {
			return fmt.Errorf("saved mount %s was not applied", spec)
		}
	}
	return nil
}

func yamlScalar(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64), true
	default:
		return "", false
	}
}
