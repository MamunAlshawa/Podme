package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/validate"
	"go.yaml.in/yaml/v4"
)

// Mount is a host directory bound into an app container. It is stored per app
// under the config root so a reinstall keeps the user's folders.
type Mount struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

// MountDecl is one host-folder slot declared by an app's podme-app.json.
type MountDecl struct {
	Target      string `json:"Target"`
	Label       string `json:"Label"`
	Description string `json:"Description,omitempty"`
	ReadOnly    bool   `json:"ReadOnly,omitempty"`
	Required    bool   `json:"Required,omitempty"`
}

// MountSlot is a declared mount combined with the user's saved source, for
// the install dialog and CLI.
type MountSlot struct {
	Source      string `json:"source"`
	Target      string `json:"target"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// DeclaredMounts reads the mount slots from the app's store metadata.
func declaredMounts(app string) ([]MountDecl, error) {
	storeDir, err := GetStoreDir()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(storeDir, app)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return ReadAppMeta(filepath.Join(storeDir, app)).Mounts, nil
}

// AppMountSlots merges declared slots with the saved host folders. Required
// slots without a saved path show the default folder that install will create.
func AppMountSlots(app string) ([]MountSlot, error) {
	exists, err := appInStore(app)
	if err != nil {
		return nil, appErr(app, err)
	}
	if !exists {
		return nil, appErr(app, notInstalled(app))
	}
	decls, err := declaredMounts(app)
	if err != nil {
		return nil, err
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return nil, err
	}
	saved := cfg.Mounts
	byTarget := map[string]Mount{}
	for _, m := range saved {
		byTarget[m.Target] = m
	}
	slots := make([]MountSlot, 0, len(decls))
	if len(decls) == 0 {
		for _, m := range saved {
			slots = append(slots, MountSlot{
				Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly, Label: m.Target,
			})
		}
		return slots, nil
	}
	for _, d := range decls {
		m, ok := byTarget[d.Target]
		ro := d.ReadOnly
		source := ""
		if ok {
			ro = m.ReadOnly
			source = m.Source
		} else if d.Required {
			source = defaultMountSource(app, d.Target)
		}
		slots = append(slots, MountSlot{
			Source: source, Target: d.Target, ReadOnly: ro, Label: d.Label,
			Description: d.Description, Required: d.Required,
		})
	}
	return slots, nil
}

// defaultMountSource is where Podme creates a folder a required mount did not
// specify, so zero-config installs still have a persistent folder.
func defaultMountSource(app, target string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	slug := strings.Trim(target, "/")
	slug = strings.ReplaceAll(slug, "/", "-")
	if slug == "" {
		slug = "data"
	}
	return filepath.Join(home, "Podme", app, slug)
}

// saveAppMountsUnlocked stores host folders while the caller holds the lock.
func saveAppMountsUnlocked(app string, mounts []Mount) error {
	if _, err := appConfigPath(app); err != nil {
		return err
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	if len(mounts) == 0 {
		cfg.Mounts = nil
		return saveAppConfigUnlocked(app, cfg)
	}
	decls, err := declaredMounts(app)
	if err != nil {
		return err
	}
	declByTarget := map[string]MountDecl{}
	for _, d := range decls {
		declByTarget[d.Target] = d
	}
	seen := map[string]bool{}
	for i := range mounts {
		m := &mounts[i]
		m.Source = filepath.Clean(m.Source)
		m.Target = filepath.Clean(m.Target)
		if err := validateMount(*m); err != nil {
			// The prefilled default folder of a declared slot may not exist
			// yet; create it so accepting the prefilled path just works.
			_, declared := declByTarget[m.Target]
			if !declared || m.Source != defaultMountSource(app, m.Target) ||
				os.MkdirAll(m.Source, dirPerm) != nil || validateMount(*m) != nil {
				return fmt.Errorf("saving mounts: %w", err)
			}
		}
		if len(decls) > 0 {
			if _, ok := declByTarget[m.Target]; !ok {
				return fmt.Errorf("container path %s is not declared by the app", m.Target)
			}
		}
		if seen[m.Target] {
			return fmt.Errorf("container path %s is mounted twice", m.Target)
		}
		seen[m.Target] = true
	}
	cfg.Mounts = mounts
	return saveAppConfigUnlocked(app, cfg)
}

func parseMountSpec(spec string) (Mount, bool, error) {
	parts := strings.Split(spec, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return Mount{}, false, fmt.Errorf("mount %q must look like /host/folder:/container/folder[:ro]", spec)
	}
	m := Mount{Source: parts[0], Target: parts[1]}
	modeGiven := false
	if len(parts) == 3 {
		modeGiven = true
		switch parts[2] {
		case "ro":
			m.ReadOnly = true
		case "rw":
			m.ReadOnly = false
		default:
			return Mount{}, false, fmt.Errorf("mount %q: mode must be ro or rw", spec)
		}
	}
	if err := validateMount(m); err != nil {
		return Mount{}, false, err
	}
	return m, modeGiven, nil
}

// ResolveMountArgs turns install --mount flags into mounts. A bare host path
// fills the app's only declared slot; /host:/target is needed when the app
// declares more than one folder.
func ResolveMountArgs(app string, specs []string) ([]Mount, error) {
	decls, err := declaredMounts(app)
	if err != nil {
		return nil, err
	}
	declByTarget := map[string]MountDecl{}
	targets := make([]string, 0, len(decls))
	for _, d := range decls {
		declByTarget[d.Target] = d
		targets = append(targets, d.Target)
	}
	mounts := make([]Mount, 0, len(specs))
	for _, spec := range specs {
		if strings.Contains(spec, ":") {
			m, modeGiven, err := parseMountSpec(spec)
			if err != nil {
				return nil, err
			}
			if len(decls) > 0 {
				d, ok := declByTarget[m.Target]
				if !ok {
					return nil, fmt.Errorf("%s does not declare a mount at %s (declared: %s)", app, m.Target, strings.Join(targets, ", "))
				}
				if !modeGiven {
					m.ReadOnly = d.ReadOnly
				}
			}
			mounts = append(mounts, m)
			continue
		}
		if len(decls) == 0 {
			return nil, fmt.Errorf("mount %q needs a container path: use /host/folder:/container/folder", spec)
		}
		if len(decls) > 1 {
			return nil, fmt.Errorf("%s needs a target for each folder (declared: %s); use /host/folder:/target", app, strings.Join(targets, ", "))
		}
		d := decls[0]
		m := Mount{Source: spec, Target: d.Target, ReadOnly: d.ReadOnly}
		if err := validateMount(m); err != nil {
			return nil, err
		}
		mounts = append(mounts, m)
	}
	return mounts, nil
}

// prepareMounts validates saved mounts against the app's declarations and
// creates the default folder for every required slot the user did not supply.
func prepareMounts(app string) ([]Mount, error) {
	cfg, err := loadAppConfig(app)
	if err != nil {
		return nil, err
	}
	mounts := cfg.Mounts
	decls, err := declaredMounts(app)
	if err != nil {
		return nil, err
	}
	byTarget := map[string]Mount{}
	for _, m := range mounts {
		if err := validateMount(m); err != nil {
			return nil, fmt.Errorf("saved mounts: %w", err)
		}
		byTarget[m.Target] = m
	}
	if len(decls) == 0 {
		return mounts, nil
	}
	declByTarget := map[string]MountDecl{}
	for _, d := range decls {
		declByTarget[d.Target] = d
	}
	for _, m := range mounts {
		if _, ok := declByTarget[m.Target]; !ok {
			return nil, fmt.Errorf("saved mount %s is not declared by %s", m.Target, app)
		}
	}
	changed := false
	for _, d := range decls {
		if _, ok := byTarget[d.Target]; ok {
			continue
		}
		if !d.Required {
			continue
		}
		src := defaultMountSource(app, d.Target)
		if err := os.MkdirAll(src, dirPerm); err != nil {
			return nil, fmt.Errorf("creating default folder for %s: %w", d.Target, err)
		}
		m := Mount{Source: src, Target: d.Target, ReadOnly: d.ReadOnly}
		if err := validateMount(m); err != nil {
			return nil, fmt.Errorf("default folder for %s: %w", d.Target, err)
		}
		mounts = append(mounts, m)
		byTarget[d.Target] = m
		changed = true
	}
	if changed {
		cfg.Mounts = mounts
		if err := saveAppConfigUnlocked(app, cfg); err != nil {
			return nil, err
		}
	}
	return mounts, nil
}

// checkMountPaths validates mount paths without touching the host filesystem.
// Restore preflight uses it before any path is created or mounted, and regular
// saves run the same rules so imported config cannot smuggle host paths.
func checkMountPaths(m Mount) error {
	if err := validate.CheckText("mount source", m.Source, 4096); err != nil {
		return err
	}
	if m.Source == "" || !filepath.IsAbs(m.Source) || filepath.Clean(m.Source) != m.Source {
		return fmt.Errorf("mount source must be a clean absolute path")
	}
	if m.Source == "/" {
		return errors.New("mount source cannot be /")
	}
	if strings.Contains(m.Source, ":") {
		return errors.New("mount source cannot contain ':'")
	}
	if isSensitiveMountSource(m.Source) {
		return fmt.Errorf("mount source %s is a protected host location", m.Source)
	}
	if err := validate.AbsolutePathError("mount target", m.Target); err != nil {
		return err
	}
	return nil
}

func isSensitiveMountSource(source string) bool {
	source = filepath.Clean(source)
	system := []string{"/etc", "/proc", "/sys", "/dev", "/boot", "/root", "/run", "/usr", "/bin", "/sbin", "/lib", "/lib64"}
	for _, prefix := range system {
		if source == prefix || strings.HasPrefix(source, prefix+"/") {
			return true
		}
	}
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		home = filepath.Clean(home)
		if source == home || source == filepath.Dir(home) {
			return true
		}
		for _, rel := range []string{
			".ssh", ".gnupg", ".config", ".config/containers", ".config/podme",
			".local/share/containers", ".cache/podme",
		} {
			protected := filepath.Join(home, filepath.FromSlash(rel))
			if source == protected || strings.HasPrefix(source, protected+"/") {
				return true
			}
		}
	}
	if root, err := configRoot(); err == nil && (source == root || strings.HasPrefix(source, root+"/")) {
		return true
	}
	if cache, err := getCacheRoot(); err == nil && (source == cache || strings.HasPrefix(source, cache+"/")) {
		return true
	}
	return false
}

func validateMount(m Mount) error {
	if err := checkMountPaths(m); err != nil {
		return err
	}
	info, err := os.Stat(m.Source)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("mount source %s does not exist", m.Source)
		}
		return fmt.Errorf("mount source %s: %w", m.Source, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("mount source %s is not a directory", m.Source)
	}
	return nil
}

// injectMounts adds bind lines to the single service in a rendered compose
// file. The cache copy is rewritten on every install, so the saved mounts are
// applied here rather than in the generated store files.
func injectMounts(content string, mounts []Mount) (string, error) {
	if len(mounts) == 0 {
		return content, nil
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return "", fmt.Errorf("reading compose file: %w", err)
	}
	services, ok := doc["services"].(map[string]any)
	if !ok || len(services) != 1 {
		return "", errors.New("compose file must define exactly one service")
	}
	var svc map[string]any
	for _, v := range services {
		svc, _ = v.(map[string]any)
	}
	if svc == nil {
		return "", errors.New("compose service is not a mapping")
	}
	vols, _ := svc["volumes"].([]any)
	existing := map[string]bool{}
	for _, v := range vols {
		s, _ := v.(string)
		parts := strings.Split(s, ":")
		if len(parts) >= 2 {
			existing[filepath.Clean(parts[1])] = true
		}
	}
	for _, m := range mounts {
		if existing[m.Target] {
			return "", fmt.Errorf("container path %s is already mounted", m.Target)
		}
		// :z relabels the folder for SELinux hosts; without it rootless podman
		// cannot read a home directory on enforcing systems.
		opts := "z"
		if m.ReadOnly {
			opts = "ro,z"
		}
		vols = append(vols, m.Source+":"+m.Target+":"+opts)
		existing[m.Target] = true
	}
	svc["volumes"] = vols
	out, err := yaml.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("writing compose file: %w", err)
	}
	return string(out), nil
}
