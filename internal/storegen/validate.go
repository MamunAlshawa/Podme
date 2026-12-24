package storegen

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
	"github.com/MamunAlshawa/PodmeCli/internal/ports"
	inputcheck "github.com/MamunAlshawa/PodmeCli/internal/validate"
)

var (
	appName        = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	envKey         = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	usernameDigits = regexp.MustCompile(`^[0-9]+$`)
	timezoneName   = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)
)

// Reserved infrastructure names that no store app or generated volume may use.
const (
	caddyAppName    = "podme-caddy"
	caddyDataVolume = caddyAppName + "-data"
	caddyCfgVolume  = caddyAppName + "-config"
)

func validate(m Manifest) error {
	if err := validateManifestDefaults(m); err != nil {
		return err
	}
	seenName := map[string]bool{}
	seenPort := map[int]string{}
	seenImage := map[string]string{}
	seenContainer := map[string]string{caddyAppName: "the Podme proxy"}
	claimContainer := func(name, owner string) error {
		if previous := seenContainer[name]; previous != "" {
			return fmt.Errorf("%s: container name %s is already used by %s", owner, name, previous)
		}
		seenContainer[name] = owner
		return nil
	}
	for _, a := range m.Apps {
		switch {
		case a.Name == "":
			return fmt.Errorf("an entry has no name")
		case !appName.MatchString(a.Name):
			return fmt.Errorf("%s: name must be lowercase letters, digits, and hyphens", a.Name)
		case a.Name == caddyAppName:
			return fmt.Errorf("%s: name is reserved for the Podme proxy", a.Name)
		case a.Tag == "":
			return fmt.Errorf("%s: no tag", a.Name)
		case a.ContainerPort < 1 || a.ContainerPort > 65535:
			return fmt.Errorf("%s: containerPort %d is out of range", a.Name, a.ContainerPort)
		case a.Port < ports.Lowest || a.Port > ports.Highest:
			return fmt.Errorf("%s: port %d is out of range", a.Name, a.Port)
		case ports.Reserved(a.Port):
			return fmt.Errorf("%s: port %d is reserved by the proxy or the web UI", a.Name, a.Port)
		case seenName[a.Name]:
			return fmt.Errorf("%s: duplicate name", a.Name)
		case seenPort[a.Port] != "":
			return fmt.Errorf("%s: port %d is already used by %s", a.Name, a.Port, seenPort[a.Port])
		case seenImage[a.imageRef()] != "":
			return fmt.Errorf("%s: image %s is already used by %s", a.Name, a.imageRef(), seenImage[a.imageRef()])
		}
		if err := validateAppScalars(a); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
		if err := claimContainer(a.Name, a.Name); err != nil {
			return err
		}
		seenName[a.Name] = true
		seenPort[a.Port] = a.Name
		seenImage[a.imageRef()] = a.Name
		if err := validateHelpers(a); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
		for _, h := range a.Helpers {
			ref := h.imageRef()
			if seenImage[ref] != "" {
				return fmt.Errorf("%s: helper image %s is already used by %s", a.Name, ref, seenImage[ref])
			}
			seenImage[ref] = a.Name
			if err := claimContainer(helperContainerName(a.Name, h.Name), a.Name+"/"+h.Name); err != nil {
				return err
			}
		}
		if err := validateMounts(a); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
		if err := validateEnvFields(a); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
	}
	if err := validateVolumeNames(m); err != nil {
		return err
	}
	if err := validateMeilisearch(m); err != nil {
		return err
	}
	return validateEnv(m)
}

func validateManifestDefaults(m Manifest) error {
	if err := inputcheck.CheckText("upstream", m.Upstream, 256); err != nil {
		return err
	}
	if err := inputcheck.CheckText("catalog", m.Catalog, 2048); err != nil {
		return err
	}
	if m.Defaults.PUID != "" && !usernameDigits.MatchString(m.Defaults.PUID) {
		return fmt.Errorf("defaults: puid must be numeric")
	}
	if m.Defaults.PGID != "" && !usernameDigits.MatchString(m.Defaults.PGID) {
		return fmt.Errorf("defaults: pgid must be numeric")
	}
	if m.Defaults.TZ != "" && !timezoneName.MatchString(m.Defaults.TZ) {
		return fmt.Errorf("defaults: tz is not a valid timezone name")
	}
	return nil
}

func validateAppScalars(a App) error {
	if a.Image != "" && !inputcheck.OCIRepository(a.Image) {
		return fmt.Errorf("image %q is not a valid OCI repository name", a.Image)
	}
	if err := inputcheck.PinnedTag(a.Tag); err != nil {
		return fmt.Errorf("tag: %w", err)
	}
	if err := inputcheck.ImageRef(a.imageRef()); err != nil {
		return err
	}
	for field, value := range map[string]string{
		"upstream": a.Upstream,
		"ref":      a.Ref,
		"version":  a.Version,
	} {
		if err := inputcheck.CheckText(field, value, 512); err != nil {
			return err
		}
	}
	if err := inputcheck.CheckText("description", a.Description, 4096); err != nil {
		return err
	}
	if a.PUID != "" && !usernameDigits.MatchString(a.PUID) {
		return fmt.Errorf("puid must be numeric")
	}
	if a.PGID != "" && !usernameDigits.MatchString(a.PGID) {
		return fmt.Errorf("pgid must be numeric")
	}
	if a.Website != "" {
		if err := validateURL("website", a.Website); err != nil {
			return err
		}
	}
	if a.Logo != "" {
		if err := validateURL("logo", a.Logo); err != nil {
			return err
		}
		u, _ := url.Parse(a.Logo)
		if !strings.EqualFold(u.Scheme, "https") {
			return fmt.Errorf("logo URL must use https")
		}
	}
	if err := validateCommand("command", a.Command); err != nil {
		return err
	}
	for _, path := range a.volumes() {
		if err := inputcheck.AbsolutePathError("volumePath", path); err != nil {
			return err
		}
	}
	keys := make([]string, 0, len(a.Env))
	for key := range a.Env {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if !envKey.MatchString(key) {
			return fmt.Errorf("env key %q is not valid", key)
		}
		if strings.HasPrefix(key, "__") {
			return fmt.Errorf("env key %q is reserved", key)
		}
		if err := validateEnvRaw("env "+key, a.Env[key]); err != nil {
			return err
		}
	}
	return nil
}

func validateCommand(field string, command []string) error {
	for i, arg := range command {
		if err := inputcheck.CheckText(fmt.Sprintf("%s[%d]", field, i), arg, 8192); err != nil {
			return err
		}
	}
	return nil
}

func validateURL(field, raw string) error {
	if err := inputcheck.CheckText(field+" URL", raw, 2048); err != nil {
		return err
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%s is not a valid http(s) URL", field)
	}
	if u.User != nil {
		return fmt.Errorf("%s URL must not contain credentials", field)
	}
	return nil
}

func validateEnvRaw(field, raw string) error {
	if err := inputcheck.CheckText(field, raw, 64<<10); err != nil {
		return err
	}
	if err := inputcheck.EnvValue(raw); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	token, err := envtoken.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if token.Kind == envtoken.URL && !inputcheck.SingleLine(token.Suffix) {
		return fmt.Errorf("%s: URL suffix is not a single line", field)
	}
	return nil
}

func validateVolumeNames(m Manifest) error {
	type owner struct {
		app    string
		helper string
		path   string
	}
	seen := map[string]owner{
		caddyDataVolume: {app: caddyAppName, path: "/data"},
		caddyCfgVolume:  {app: caddyAppName, path: "/config"},
	}
	claim := func(volume, app, helper, path string) error {
		label := app
		if helper != "" {
			label = app + "/" + helper
		}
		if previous, ok := seen[volume]; ok {
			prevLabel := previous.app
			if previous.helper != "" {
				prevLabel += "/" + previous.helper
			}
			return fmt.Errorf("%s: volume path %s collides with %s volume path %s on volume %s", label, path, prevLabel, previous.path, volume)
		}
		seen[volume] = owner{app: app, helper: helper, path: path}
		return nil
	}
	for _, a := range m.Apps {
		seenPaths := map[string]bool{}
		for _, path := range a.volumes() {
			if seenPaths[path] {
				return fmt.Errorf("%s: duplicate volume path %s", a.Name, path)
			}
			seenPaths[path] = true
			if err := claim(volumeName(a.Name, path), a.Name, "", path); err != nil {
				return err
			}
		}
		for _, h := range a.Helpers {
			seenPaths = map[string]bool{}
			for _, path := range h.volumes() {
				if seenPaths[path] {
					return fmt.Errorf("%s/%s: duplicate volume path %s", a.Name, h.Name, path)
				}
				seenPaths[path] = true
				if err := claim(helperVolumeName(a.Name, h.Name, path), a.Name, h.Name, path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateMeilisearch(m Manifest) error {
	seenIndexes := map[string]string{}
	for _, a := range m.Apps {
		usesMeili := false
		for _, raw := range a.Env {
			token, err := envtoken.Parse(raw)
			if err == nil && token.Kind == envtoken.Stack && token.Service == dbservice.Meilisearch {
				usesMeili = true
				break
			}
		}
		if !usesMeili {
			if a.Meilisearch != nil {
				return fmt.Errorf("%s: Meilisearch declaration requires a @stack:meilisearch env token", a.Name)
			}
			continue
		}
		if a.Meilisearch == nil {
			return fmt.Errorf("%s: Meilisearch app needs a meilisearch index/action declaration", a.Name)
		}
		if err := dbservice.ValidateMeilisearchScope(a.Meilisearch); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
		for _, index := range a.Meilisearch.Indexes {
			if previous := seenIndexes[index]; previous != "" {
				return fmt.Errorf("%s: Meilisearch index %q is already claimed by %s", a.Name, index, previous)
			}
			seenIndexes[index] = a.Name
		}
	}
	return nil
}

func validateHelpers(a App) error {
	seen := map[string]bool{}
	for _, h := range a.Helpers {
		switch {
		case !appName.MatchString(h.Name):
			return fmt.Errorf("helper name %q must be lowercase letters, digits, and hyphens", h.Name)
		case h.Name == a.Name:
			return fmt.Errorf("helper name %q collides with the app name", h.Name)
		case seen[h.Name]:
			return fmt.Errorf("duplicate helper name %q", h.Name)
		case h.Image == "":
			return fmt.Errorf("helper %s has no image", h.Name)
		case !inputcheck.OCIRepository(h.Image):
			return fmt.Errorf("helper %s image %q is not a valid OCI repository", h.Name, h.Image)
		case h.Tag == "":
			return fmt.Errorf("helper %s has no tag", h.Name)
		}
		if err := inputcheck.ImageRef(h.imageRef()); err != nil {
			return fmt.Errorf("helper %s: %w", h.Name, err)
		}
		if err := inputcheck.PinnedTag(h.Tag); err != nil {
			return fmt.Errorf("helper %s tag: %w", h.Name, err)
		}
		if err := validateCommand("helper "+h.Name+" command", h.Command); err != nil {
			return err
		}
		if dbservice.IsServerImage(imageBase(h.Image, h.Name)) {
			return fmt.Errorf("helper %s must not run a database server image", h.Name)
		}
		seenPaths := map[string]bool{}
		for _, path := range h.volumes() {
			if err := inputcheck.AbsolutePathError("helper "+h.Name+" volumePath", path); err != nil {
				return err
			}
			if seenPaths[path] {
				return fmt.Errorf("helper %s has duplicate volume path %s", h.Name, path)
			}
			seenPaths[path] = true
			if dbservice.IsDataPath(path) {
				return fmt.Errorf("helper %s must not declare a database data volume %s", h.Name, path)
			}
		}
		seen[h.Name] = true
	}
	return nil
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
		if err := inputcheck.CheckText("envFields "+field.Key+" label", field.Label, 256); err != nil {
			return err
		}
		if err := inputcheck.CheckText("envFields "+field.Key+" description", field.Description, 2048); err != nil {
			return err
		}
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
		if field.Default != "" && field.Default != raw {
			return fmt.Errorf("envFields: %s default must match its env value", field.Key)
		}
		if err := inputcheck.CheckText("envFields "+field.Key+" default", field.Default, 64<<10); err != nil {
			return err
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
			repository := inputcheck.ImageRepositoryName(a.imageRef())
			if !dbservice.RepositoryMatches(name, repository) {
				return fmt.Errorf("%s: the shared %s service must use an allowlisted repository (%s), not %s",
					a.Name, name, strings.Join(dbservice.Repositories[name], ", "), repository)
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
			case token.Field == "database2" && !dbservice.SupportsSecondDatabase(token.Service):
				return fmt.Errorf("%s: env %s uses database2, which %s does not support", a.Name, key, token.Service)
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
		if err := validatePostgresExtensions(a); err != nil {
			return err
		}
	}
	return validateDatabaseServices(m)
}

func validatePostgresExtensions(a App) error {
	if len(a.PostgresExtensions) == 0 {
		return nil
	}
	if !slices.Contains(a.stackRequires(), dbservice.Postgres) {
		return fmt.Errorf("%s: postgresExtensions requires a @stack:postgres env token", a.Name)
	}
	if err := dbservice.ValidatePostgresExtensions(a.PostgresExtensions); err != nil {
		return fmt.Errorf("%s: %w", a.Name, err)
	}
	return nil
}

func imageBaseName(a App) string {
	return imageBase(a.Image, a.Name)
}

func imageBase(image, appName string) string {
	name := image
	if name == "" {
		name = "linuxserver/" + appName
	}
	if i := strings.IndexAny(name, ":@"); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return strings.ToLower(name)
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
		if err := inputcheck.AbsolutePathError("mount target", m.Target); err != nil {
			return err
		}
		if err := inputcheck.CheckText("mount "+m.Target+" label", m.Label, 256); err != nil {
			return err
		}
		if err := inputcheck.CheckText("mount "+m.Target+" description", m.Description, 2048); err != nil {
			return err
		}
		if strings.TrimSpace(m.Label) == "" {
			return fmt.Errorf("mount %s has no label", m.Target)
		}
		if volumes[m.Target] {
			return fmt.Errorf("mount target %s collides with a named volume", m.Target)
		}
		if seenTarget[m.Target] {
			return fmt.Errorf("duplicate mount target %s", m.Target)
		}
		seenTarget[m.Target] = true
	}
	return nil
}
