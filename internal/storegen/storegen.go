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
	// Command overrides the image command. Used by Redis/Valkey to enable a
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

func (h Helper) imageRef() string {
	return h.Image + ":" + h.Tag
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

type appJSON struct {
	Version            string            `json:"Version"`
	Description        string            `json:"Description,omitempty"`
	AppNotes           string            `json:"AppNotes,omitempty"`
	NoRoute            bool              `json:"NoRoute,omitempty"`
	Port               string            `json:"Port"`
	Website            string            `json:"Website,omitempty"`
	Upstream           string            `json:"Upstream"`
	UpstreamTag        string            `json:"UpstreamTag"`
	Mounts             []MountPoint      `json:"Mounts,omitempty"`
	EnvFields          []EnvField        `json:"EnvFields,omitempty"`
	Requires           []string          `json:"Requires,omitempty"`
	PostgresExtensions []string          `json:"PostgresExtensions,omitempty"`
	CustomEnv          bool              `json:"CustomEnv,omitempty"`
	Env                map[string]string `json:"Env,omitempty"`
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
		return name + ":" + a.Tag
	}
	if !hasSlash {
		name = "linuxserver/" + name
	}
	return "lscr.io/" + name + ":" + a.Tag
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

// Render returns the generated files for one app, keyed by relative path.
func Render(m Manifest, a App, storeDir string) map[string][]byte {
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
		CustomEnv:          a.CustomEnv,
		Env:                a.envValues(m),
	}, "", "  ")
	if err != nil {
		panic(err)
	}

	var yamlBuf bytes.Buffer
	fmt.Fprintf(&yamlBuf, "name: %s\nservices:\n  %s:\n", a.Name, a.Name)
	fmt.Fprintf(&yamlBuf, "    image: %s\n", a.imageRef())
	fmt.Fprintf(&yamlBuf, "    container_name: %s\n", a.Name)
	yamlBuf.WriteString("    restart: unless-stopped\n")
	yamlBuf.WriteString("    environment:\n")
	yamlBuf.WriteString("      PUID: ${PUID}\n")
	yamlBuf.WriteString("      PGID: ${PGID}\n")
	yamlBuf.WriteString("      TZ: ${TZ}\n")
	for _, key := range sortedKeys(a.Env) {
		fmt.Fprintf(&yamlBuf, "      %s: ${%s}\n", key, key)
	}
	if len(a.Command) > 0 {
		yamlBuf.WriteString("    command:\n")
		for _, arg := range a.Command {
			fmt.Fprintf(&yamlBuf, "      - %q\n", arg)
		}
	}
	if !a.NoRoute {
		yamlBuf.WriteString("    ports:\n")
		fmt.Fprintf(&yamlBuf, "      - %q\n", a.publishSpec())
	}
	yamlBuf.WriteString("    volumes:\n")
	for _, path := range a.volumes() {
		fmt.Fprintf(&yamlBuf, "      - %s:%s\n", volumeName(a.Name, path), path)
	}
	for _, h := range a.Helpers {
		fmt.Fprintf(&yamlBuf, "  %s:\n", h.Name)
		fmt.Fprintf(&yamlBuf, "    image: %s\n", h.imageRef())
		fmt.Fprintf(&yamlBuf, "    container_name: %s\n", helperContainerName(a.Name, h.Name))
		yamlBuf.WriteString("    restart: unless-stopped\n")
		if h.Init {
			yamlBuf.WriteString("    init: true\n")
		}
		yamlBuf.WriteString("    environment:\n")
		yamlBuf.WriteString("      PUID: ${PUID}\n")
		yamlBuf.WriteString("      PGID: ${PGID}\n")
		yamlBuf.WriteString("      TZ: ${TZ}\n")
		if len(h.Command) > 0 {
			yamlBuf.WriteString("    command:\n")
			for _, arg := range h.Command {
				fmt.Fprintf(&yamlBuf, "      - %q\n", arg)
			}
		}
		if len(h.volumes()) > 0 {
			yamlBuf.WriteString("    volumes:\n")
			for _, path := range h.volumes() {
				fmt.Fprintf(&yamlBuf, "      - %s:%s\n", helperVolumeName(a.Name, h.Name, path), path)
			}
		}
	}
	yamlBuf.WriteString("volumes:\n")
	for _, path := range a.volumes() {
		fmt.Fprintf(&yamlBuf, "  %s:\n", volumeName(a.Name, path))
	}
	for _, h := range a.Helpers {
		for _, path := range h.volumes() {
			fmt.Fprintf(&yamlBuf, "  %s:\n", helperVolumeName(a.Name, h.Name, path))
		}
	}

	return map[string][]byte{
		"podman-compose.yml": yamlBuf.Bytes(),
		"podme-app.json":     append(meta, '\n'),
	}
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
	data, err := httpGet(url)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
