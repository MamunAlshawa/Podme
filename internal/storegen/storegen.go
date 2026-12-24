// Package storegen renders store apps from the official app catalog.
//
// The manifest (upstreams/catalog.yaml in the store) is the only hand-edited
// file: it names the pinned image tag, the host port, and the container port
// for each app. Everything under <store>/<app>/ is generated from it.
package storegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"go.yaml.in/yaml/v4"
)

// ManifestPath is where a store keeps the hand-edited catalogue.
const ManifestPath = "upstreams/catalog.yaml"

type Manifest struct {
	Upstream string `yaml:"upstream"`
	Catalog  string `yaml:"catalog"`
	Defaults struct {
		TZ   string `yaml:"tz"`
		PUID string `yaml:"puid"`
		PGID string `yaml:"pgid"`
	} `yaml:"defaults"`
	Apps []App `yaml:"apps"`
}

type App struct {
	Name          string `yaml:"name"`
	Image         string `yaml:"image"`
	Upstream      string `yaml:"upstream"`
	Tag           string `yaml:"tag"`
	Ref           string `yaml:"ref"`
	Port          int    `yaml:"port"`
	ContainerPort int    `yaml:"containerPort"`
	Website       string `yaml:"website"`
	Logo          string `yaml:"logo"`
	Description   string `yaml:"description"`
	// PUID/PGID override the manifest defaults; php-fpm refuses a root pool.
	PUID string `yaml:"puid"`
	PGID string `yaml:"pgid"`
	// Env is exposed through podme-app.json and referenced as ${KEY} in the
	// compose file.
	Env map[string]string `yaml:"env"`
	// EnvFields lists optional user-editable variables from Env. Required,
	// generated, derived and stack values are never listed here.
	EnvFields []EnvField `yaml:"envFields"`
	// Version is the catalogue version shown by update; upstream tags are not
	// always semver, so they live in UpstreamTag.
	Version string `yaml:"version"`
	// VolumePaths overrides the default config mount. Empty means /config.
	VolumePaths []string `yaml:"volumePaths"`
	// Command overrides the image command. Used by Valkey to enable a
	// password from Env; ${VAR} placeholders are substituted at install.
	Command []string `yaml:"command"`
	// Mounts declares host folders a user must supply for the app to be
	// useful (media, books, downloads). Podme installs them as bind mounts.
	Mounts []MountPoint `yaml:"mounts"`
	// Helpers are internal containers that run in the app pod and are hidden
	// from the store/UI. They have no route or published port of their own.
	Helpers []Helper `yaml:"helpers"`
	// PostgresExtensions are installed into the app's database by the shared
	// postgres provisioner as the postgres superuser before the app starts.
	PostgresExtensions []string `yaml:"postgresExtensions"`
	// Meilisearch declares the exact indexes and actions a per-app Meili key
	// may access. Required for apps with a @stack:meilisearch token.
	Meilisearch *dbservice.MeilisearchScope `yaml:"meilisearch"`
	// CustomEnv lets users add extra plain environment variables that are not
	// part of the manifest Env map. Managed/secrets keys remain off limits.
	CustomEnv bool `yaml:"customEnv"`
	NoRoute   bool `yaml:"noRoute"`
}

// Helper is an internal compose service under the main app entry. It shares
// the app pod's network namespace, so siblings use 127.0.0.1 to reach it.
type Helper struct {
	Name        string   `yaml:"name"`
	Image       string   `yaml:"image"`
	Tag         string   `yaml:"tag"`
	Command     []string `yaml:"command"`
	Init        bool     `yaml:"init"`
	VolumePaths []string `yaml:"volumePaths"`
}

func joinImageRef(repository, tag string) string {
	if strings.HasPrefix(tag, "sha256:") {
		return repository + "@" + tag
	}
	return repository + ":" + tag
}

func (h Helper) imageRef() string {
	return joinImageRef(h.Image, h.Tag)
}

func (h Helper) volumes() []string {
	return h.VolumePaths
}

// MountPoint is one host-folder slot declared in the store manifest.
type MountPoint struct {
	Target      string `yaml:"target" json:"Target"`
	Label       string `yaml:"label" json:"Label"`
	Description string `yaml:"description,omitempty" json:"Description,omitempty"`
	ReadOnly    bool   `yaml:"readOnly,omitempty" json:"ReadOnly,omitempty"`
	Required    bool   `yaml:"required,omitempty" json:"Required,omitempty"`
}

// EnvField describes one optional variable exposed to the UI and CLI. All
// values are plain text; Default is the manifest value when omitted.
type EnvField struct {
	Key         string `yaml:"key" json:"Key"`
	Label       string `yaml:"label" json:"Label"`
	Description string `yaml:"description,omitempty" json:"Description,omitempty"`
	Default     string `yaml:"default,omitempty" json:"Default,omitempty"`
}

type helperMetaJSON struct {
	Name  string `json:"Name"`
	Image string `json:"Image"`
}

type appJSON struct {
	Version            string                      `json:"Version"`
	Description        string                      `json:"Description,omitempty"`
	AppNotes           string                      `json:"AppNotes,omitempty"`
	NoRoute            bool                        `json:"NoRoute,omitempty"`
	Port               string                      `json:"Port"`
	Website            string                      `json:"Website,omitempty"`
	Upstream           string                      `json:"Upstream"`
	UpstreamTag        string                      `json:"UpstreamTag"`
	Mounts             []MountPoint                `json:"Mounts,omitempty"`
	EnvFields          []EnvField                  `json:"EnvFields,omitempty"`
	Requires           []string                    `json:"Requires,omitempty"`
	PostgresExtensions []string                    `json:"PostgresExtensions,omitempty"`
	Meilisearch        *dbservice.MeilisearchScope `json:"Meilisearch,omitempty"`
	CustomEnv          bool                        `json:"CustomEnv,omitempty"`
	Env                map[string]string           `json:"Env,omitempty"`
	Helpers            []helperMetaJSON            `json:"Helpers,omitempty"`
}

// LoadManifest reads the catalogue.
func LoadManifest(path string) (Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	return m, nil
}

// stackRequires lists the shared services referenced by @stack:<name>.* env
// tokens. The installer ensures each service is running before the app.
func (a App) stackRequires() []string {
	seen := map[string]bool{}
	for _, value := range a.Env {
		if !strings.HasPrefix(value, "@stack:") {
			continue
		}
		rest := strings.TrimPrefix(value, "@stack:")
		if i := strings.Index(rest, "."); i > 0 {
			seen[rest[:i]] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func (a App) imageRef() string {
	name := a.Image
	if name == "" {
		name = "linuxserver/" + a.Name
	}
	first, _, hasSlash := strings.Cut(name, "/")
	if hasSlash && (strings.Contains(first, ".") || strings.Contains(first, ":") || first == "localhost") {
		return joinImageRef(name, a.Tag)
	}
	if !hasSlash {
		name = "linuxserver/" + name
	}
	return joinImageRef("lscr.io/"+name, a.Tag)
}

func (a App) catalogVersion() string {
	if a.Version != "" {
		return a.Version
	}
	return "0.0.1"
}

func (a App) volumes() []string {
	if len(a.VolumePaths) > 0 {
		return a.VolumePaths
	}
	return []string{"/config"}
}

// publishSpec is the compose port mapping. The proxy shares the host network
// and dials 127.0.0.1:<port>, so an app with a site never needs its port on
// another interface. Shared service apps (NoRoute) publish no host port at all;
// they live on Podme's dedicated Podman network and are reached by DNS alias.
func (a App) publishSpec() string {
	return fmt.Sprintf("127.0.0.1:%d:%d", a.Port, a.ContainerPort)
}

func volumeSlug(path string) string {
	slug := strings.Trim(strings.ReplaceAll(path, "/", "-"), "-")
	slug = strings.TrimPrefix(slug, "data-")
	if slug == "" {
		slug = "data"
	}
	return slug
}

func volumeName(appName, path string) string {
	return "podme-" + appName + "-" + volumeSlug(path)
}

func helperVolumeName(appName, helperName, path string) string {
	return "podme-" + appName + "-" + helperName + "-" + volumeSlug(path)
}

func helperContainerName(appName, helperName string) string {
	return appName + "-" + helperName
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// envValues returns the defaults and manifest values the app receives through
// podme-app.json Env and references as ${KEY} in the compose file.
func (a App) envValues(m Manifest) map[string]string {
	puid, pgid := m.Defaults.PUID, m.Defaults.PGID
	if a.PUID != "" {
		puid = a.PUID
	}
	if a.PGID != "" {
		pgid = a.PGID
	}
	env := make(map[string]string, len(a.Env)+3)
	env["PUID"] = puid
	env["PGID"] = pgid
	env["TZ"] = m.Defaults.TZ
	for key, value := range a.Env {
		env[key] = value
	}
	return env
}

func (a App) upstream(m Manifest) string {
	if a.Upstream != "" {
		return a.Upstream
	}
	return m.Upstream
}

func (a App) envFields() []EnvField {
	if len(a.EnvFields) == 0 {
		return nil
	}
	fields := make([]EnvField, len(a.EnvFields))
	for i, field := range a.EnvFields {
		if field.Default == "" {
			field.Default = a.Env[field.Key]
		}
		fields[i] = field
	}
	return fields
}

type composeService struct {
	Image         string            `yaml:"image"`
	ContainerName string            `yaml:"container_name"`
	Restart       string            `yaml:"restart"`
	Environment   map[string]string `yaml:"environment"`
	Command       []string          `yaml:"command,omitempty"`
	Ports         []string          `yaml:"ports,omitempty"`
	Volumes       []string          `yaml:"volumes,omitempty"`
	Init          bool              `yaml:"init,omitempty"`
}

type composeFile struct {
	Name     string                    `yaml:"name"`
	Services map[string]composeService `yaml:"services"`
	Volumes  map[string]struct{}       `yaml:"volumes"`
}

func marshalCompose(doc composeFile) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Render returns the generated files for one app, keyed by relative path.
// Compose is marshalled from typed values, never built by string formatting,
// so manifest rows can never break out of a YAML scalar.
func Render(m Manifest, a App, storeDir string) map[string][]byte {
	helperMeta := make([]helperMetaJSON, 0, len(a.Helpers))
	for _, h := range a.Helpers {
		helperMeta = append(helperMeta, helperMetaJSON{Name: h.Name, Image: h.imageRef()})
	}
	meta, err := json.MarshalIndent(appJSON{
		Version:            a.catalogVersion(),
		Description:        a.Description,
		AppNotes:           readNotes(storeDir, a.Name),
		NoRoute:            a.NoRoute,
		Port:               fmt.Sprint(a.Port),
		Website:            a.Website,
		Upstream:           a.upstream(m),
		UpstreamTag:        a.imageRef(),
		Mounts:             a.Mounts,
		EnvFields:          a.envFields(),
		Requires:           a.stackRequires(),
		PostgresExtensions: a.PostgresExtensions,
		Meilisearch:        a.Meilisearch,
		CustomEnv:          a.CustomEnv,
		Env:                a.envValues(m),
		Helpers:            helperMeta,
	}, "", "  ")
	if err != nil {
		panic(err)
	}

	mainEnv := map[string]string{
		"PUID": "${PUID}",
		"PGID": "${PGID}",
		"TZ":   "${TZ}",
	}
	for _, key := range sortedKeys(a.Env) {
		mainEnv[key] = "${" + key + "}"
	}
	mainService := composeService{
		Image:         a.imageRef(),
		ContainerName: a.Name,
		Restart:       "unless-stopped",
		Environment:   mainEnv,
		Command:       a.Command,
	}
	if !a.NoRoute {
		mainService.Ports = []string{a.publishSpec()}
	}
	for _, path := range a.volumes() {
		mainService.Volumes = append(mainService.Volumes, volumeName(a.Name, path)+":"+path)
	}

	services := map[string]composeService{a.Name: mainService}
	volumes := map[string]struct{}{}
	for _, path := range a.volumes() {
		volumes[volumeName(a.Name, path)] = struct{}{}
	}
	for _, h := range a.Helpers {
		svc := composeService{
			Image:         h.imageRef(),
			ContainerName: helperContainerName(a.Name, h.Name),
			Restart:       "unless-stopped",
			Environment: map[string]string{
				"PUID": "${PUID}",
				"PGID": "${PGID}",
				"TZ":   "${TZ}",
			},
			Command: h.Command,
			Init:    h.Init,
		}
		for _, path := range h.volumes() {
			svc.Volumes = append(svc.Volumes, helperVolumeName(a.Name, h.Name, path)+":"+path)
			volumes[helperVolumeName(a.Name, h.Name, path)] = struct{}{}
		}
		services[h.Name] = svc
	}
	compose, err := marshalCompose(composeFile{
		Name:     a.Name,
		Services: services,
		Volumes:  volumes,
	})
	if err != nil {
		panic(err)
	}

	return map[string][]byte{
		"podman-compose.yml": compose,
		"podme-app.json":     append(meta, '\n'),
	}
}

// ValidateStore checks that a store checkout's catalogue passes every
// validator rule and that its generated compose/metadata files match the
// catalogue exactly. Runtime calls this after cloning so a compromised store
// cannot ship unvalidated compose or metadata.
func ValidateStore(storeDir string) error {
	m, err := LoadManifest(filepath.Join(storeDir, ManifestPath))
	if err != nil {
		return err
	}
	if len(m.Apps) == 0 {
		return fmt.Errorf("%s has no apps", ManifestPath)
	}
	if err := validate(m); err != nil {
		return err
	}
	for _, a := range m.Apps {
		for rel, want := range Render(m, a, storeDir) {
			path := filepath.Join(storeDir, a.Name, rel)
			got, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("%s is missing generated file %s: %w", a.Name, rel, err)
			}
			if !bytes.Equal(got, want) {
				return fmt.Errorf("%s: generated file %s does not match the catalog; run store gen", a.Name, rel)
			}
		}
	}
	return nil
}

// requireCheckout refuses to write into a directory that is not a git checkout.
// The cache clone that 'update' maintains looks like a store but is replaced on
// every refresh, so generated files there would be lost.
func requireCheckout(storeDir string) error {
	if _, err := os.Stat(filepath.Join(storeDir, ".git")); err != nil {
		return fmt.Errorf("%s is not a git checkout; point --store at a store clone, not the cache copy", storeDir)
	}
	return nil
}

// GenerateAll renders every app in the manifest. With check it writes nothing
// and reports drift; with icons it refreshes icon.png from the manifest logo.
func GenerateAll(manifestPath, storeDir string, check, icons bool) (int, error) {
	if err := requireCheckout(storeDir); err != nil {
		return 0, err
	}
	m, err := LoadManifest(manifestPath)
	if err != nil {
		return 0, err
	}
	if len(m.Apps) == 0 {
		return 0, fmt.Errorf("%s has no apps", manifestPath)
	}
	if err := validate(m); err != nil {
		return 0, err
	}

	changed := 0
	for _, a := range m.Apps {
		for rel, content := range Render(m, a, storeDir) {
			path := filepath.Join(storeDir, a.Name, rel)
			current, err := os.ReadFile(path)
			if err == nil && bytes.Equal(current, content) {
				continue
			}
			changed++
			if check {
				fmt.Printf("would update %s\n", path)
				continue
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return changed, fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
			}
			if err := os.WriteFile(path, content, 0o644); err != nil {
				return changed, fmt.Errorf("writing %s: %w", path, err)
			}
			fmt.Printf("wrote %s\n", path)
		}

		if icons && a.Logo != "" && !check {
			if err := fetchIcon(a.Logo, filepath.Join(storeDir, a.Name, "icon.png")); err != nil {
				// A missing upstream logo is not worth failing a bulk run over.
				fmt.Fprintf(os.Stderr, "store gen: %s: skipping logo: %v\n", a.Name, err)
			}
		}
	}

	if check && changed > 0 {
		return changed, fmt.Errorf("%d file(s) out of date; run without --check", changed)
	}
	return changed, nil
}

// readNotes returns upstreams/notes/<app>.md when the store has one. Notes are
// hand-written because upstream setup blocks are HTML, not install steps.
func readNotes(storeDir, app string) string {
	data, err := os.ReadFile(filepath.Join(storeDir, "upstreams", "notes", app+".md"))
	if err != nil {
		return ""
	}
	return string(data)
}

func fetchIcon(url, path string) error {
	data, err := httpGetIcon(url)
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		return fmt.Errorf("logo is not a PNG image")
	}
	return os.WriteFile(path, data, 0o644)
}
