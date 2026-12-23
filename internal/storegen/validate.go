package storegen

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
	"github.com/MamunAlshawa/PodmeCli/internal/ports"
)

var (
	appName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	envKey  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func validate(m Manifest) error {
	seenName := map[string]bool{}
	seenPort := map[int]string{}
	seenImage := map[string]string{}
	for _, a := range m.Apps {
		switch {
		case a.Name == "":
			return fmt.Errorf("an entry has no name")
		case !appName.MatchString(a.Name):
			return fmt.Errorf("%s: name must be lowercase letters, digits, and hyphens", a.Name)
		case a.Tag == "":
			return fmt.Errorf("%s: no tag", a.Name)
		case a.Tag == "latest":
			return fmt.Errorf("%s: image tag must be pinned, not latest", a.Name)
		case a.Port < ports.Lowest || a.Port > ports.Highest:
			return fmt.Errorf("%s: port %d is out of range", a.Name, a.Port)
		case ports.Reserved(a.Port):
			return fmt.Errorf("%s: port %d is reserved by the proxy or the web UI", a.Name, a.Port)
		case a.ContainerPort < 1:
			return fmt.Errorf("%s: no containerPort", a.Name)
		case seenName[a.Name]:
			return fmt.Errorf("%s: duplicate name", a.Name)
		case seenPort[a.Port] != "":
			return fmt.Errorf("%s: port %d is already used by %s", a.Name, a.Port, seenPort[a.Port])
		case seenImage[a.imageRef()] != "":
			return fmt.Errorf("%s: image %s is already used by %s", a.Name, a.imageRef(), seenImage[a.imageRef()])
		}
		seenName[a.Name] = true
		seenPort[a.Port] = a.Name
		seenImage[a.imageRef()] = a.Name
		if err := validateMounts(a); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
		if err := validateEnvFields(a); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
	}
	return validateEnv(m)
}

func validateEnvFields(a App) error {
	seen := map[string]bool{}
	for _, field := range a.EnvFields {
		if !envKey.MatchString(field.Key) {
			return fmt.Errorf("envFields: %q is not a valid env key", field.Key)
		}
		if strings.HasPrefix(field.Key, "__") {
			return fmt.Errorf("envFields: env key %q is reserved", field.Key)
		}
		if seen[field.Key] {
			return fmt.Errorf("envFields: duplicate key %s", field.Key)
		}
		seen[field.Key] = true
		if strings.TrimSpace(field.Label) == "" {
			return fmt.Errorf("envFields: %s needs a label", field.Key)
		}
		raw, ok := a.Env[field.Key]
		if !ok {
			return fmt.Errorf("envFields: %s is not in env", field.Key)
		}
		token, err := envtoken.Parse(raw)
		if err != nil {
			return fmt.Errorf("envFields: %s: %w", field.Key, err)
		}
		if token.Kind != envtoken.Plain {
			return fmt.Errorf("envFields: %s must have a plain default, not the %q token", field.Key, raw)
		}
	}
	return nil
}

// validateEnv checks every @ token against what install can resolve, so a typo
// fails when the store is generated rather than on the user's host. A stack
// token must name a shared service app: one with noRoute, which other
// containers reach. A service app cannot itself depend on a stack.
func validateEnv(m Manifest) error {
	services := map[string]bool{}
	for _, a := range m.Apps {
		if a.NoRoute {
			services[a.Name] = true
		}
	}
	for _, name := range dbservice.Shared {
		found := false
		for _, a := range m.Apps {
			if a.Name != name {
				continue
			}
			found = true
			if !a.NoRoute {
				return fmt.Errorf("%s: the shared %s service must set noRoute: true", a.Name, name)
			}
			if !imageMatchesService(a, name) {
				return fmt.Errorf("%s: the shared %s service must use its own database image", a.Name, name)
			}
		}
		if !found {
			return fmt.Errorf("the store needs exactly one shared %s app (noRoute: true)", name)
		}
	}
	for _, a := range m.Apps {
		for _, key := range sortedKeys(a.Env) {
			token, err := envtoken.Parse(a.Env[key])
			if err != nil {
				return fmt.Errorf("%s: env %s: %w", a.Name, key, err)
			}
			if token.Kind != envtoken.Stack {
				continue
			}
			switch {
			case token.Field == "authsource" && dbservice.AuthSources[token.Service] == "":
				return fmt.Errorf("%s: env %s uses authsource, which %s does not support", a.Name, key, token.Service)
			case !dbservice.IsShared(token.Service):
				return fmt.Errorf("%s: env %s needs the %s service, which is not a shared service Podme can provision", a.Name, key, token.Service)
			case !services[token.Service]:
				return fmt.Errorf("%s: env %s needs the %s service, which is not a noRoute app in the manifest", a.Name, key, token.Service)
			case a.NoRoute:
				return fmt.Errorf("%s: a noRoute app cannot depend on a stack", a.Name)
			case a.Name == token.Service:
				return fmt.Errorf("%s: cannot depend on the %s shared service it is", a.Name, token.Service)
			}
		}
	}
	return validateDatabaseServices(m)
}

func imageBaseName(a App) string {
	name := a.Image
	if name == "" {
		name = "linuxserver/" + a.Name
	}
	if i := strings.IndexAny(name, ":@"); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return strings.ToLower(name)
}

func imageMatchesService(a App, service string) bool {
	return dbservice.ImageMatches(service, imageBaseName(a))
}

// validateDatabaseServices rejects a second database server in the catalogue.
// Only the shared service apps may run a database server; every other app uses
// its own database/credentials inside those shared services. MySQL server
// images are rejected everywhere: MySQL-protocol apps use MariaDB.
func validateDatabaseServices(m Manifest) error {
	for _, a := range m.Apps {
		if dbservice.IsShared(a.Name) {
			continue
		}
		if dbservice.IsServerImage(imageBaseName(a)) {
			return fmt.Errorf("%s: must not run its own database service; use the shared database service", a.Name)
		}
		for _, path := range a.volumes() {
			if dbservice.IsDataPath(path) {
				return fmt.Errorf("%s: must not declare a database data volume %s; use the shared database service", a.Name, path)
			}
		}
	}
	return nil
}

func validateMounts(a App) error {
	seenTarget := map[string]bool{}
	volumes := map[string]bool{}
	for _, v := range a.volumes() {
		volumes[v] = true
	}
	for _, m := range a.Mounts {
		switch {
		case m.Target == "" || !strings.HasPrefix(m.Target, "/"):
			return fmt.Errorf("mount target %q must be an absolute path", m.Target)
		case m.Target == "/":
			return errors.New("mount target cannot be /")
		case m.Label == "":
			return fmt.Errorf("mount %s has no label", m.Target)
		case volumes[m.Target]:
			return fmt.Errorf("mount target %s collides with a named volume", m.Target)
		case seenTarget[m.Target]:
			return fmt.Errorf("duplicate mount target %s", m.Target)
		}
		seenTarget[m.Target] = true
	}
	return nil
}
