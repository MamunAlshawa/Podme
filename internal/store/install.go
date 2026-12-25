package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/validate"
)

// InstallOptions carries what a caller may choose for an install. The zero
// value keeps everything the app already has saved.
type InstallOptions struct {
	// Domain overrides the configured domain for this app.
	Domain string
	// Mounts replaces the saved host folders. Nil leaves them alone; an empty
	// slice removes them.
	Mounts []Mount
	// Env overrides individual env values; an empty value removes an override.
	Env map[string]string
}

// renderedApp is an install that is prepared but not registered yet.
type renderedApp struct {
	domain  string
	content string
	images  []string
	port    int
	// route is set when the app gets a proxy site.
	route bool
	// hostNetwork apps are installed as plain containers, not as a pod.
	hostNetwork bool
	// sharedService apps are the single shared service pods; their networks
	// are derived from the dependent apps that are installed.
	sharedService bool
	// appNetwork is the per-app isolated network for pod apps.
	appNetwork string
	// serviceAlias is the DNS name a shared service pod registers on networks.
	serviceAlias string
	// requires lists the shared services this app depends on.
	requires []string
}

// InstallApp installs an app from the store and starts it. The CLI and the
// web API both come through here, so they apply the same options and take the
// same locks.
func InstallApp(ctx context.Context, app string, opts InstallOptions) error {
	unlock, err := lockStackServiceIfNeeded(app)
	if err != nil {
		return appErr(app, err)
	}
	defer unlock()
	return installApp(ctx, app, opts)
}

// lockStackServiceIfNeeded serializes installing a shared service itself, so
// a direct install and an app that depends on it never race. installApp from
// ensureService runs with the stack lock already held.
func lockStackServiceIfNeeded(app string) (func(), error) {
	if _, ok := stackServices[app]; !ok {
		return func() {}, nil
	}
	return lockStackService(app)
}

// appHiddenEnvSnapshot captures hidden credentials/allocation values so an
// active app can be restarted when ensureStack rotated or assigned them.
func appHiddenEnvSnapshot(app string) string {
	cfg, err := loadAppConfig(app)
	if err != nil || cfg.Env == nil {
		return ""
	}
	values := make([]string, 0)
	for key, value := range cfg.Env {
		if strings.HasPrefix(key, internalEnvPrefix) {
			values = append(values, key+"="+value)
		}
	}
	slices.Sort(values)
	return strings.Join(values, "\x00")
}

func installApp(ctx context.Context, app string, opts InstallOptions) error {
	if err := RequireTimezone(); err != nil {
		return err
	}
	if err := validateStoreApp(app); err != nil {
		return appErr(app, err)
	}
	meta, err := storeMeta(app)
	if err != nil {
		return appErr(app, err)
	}
	beforeHidden := appHiddenEnvSnapshot(app)
	domain, err := ResolveDomain(opts.Domain)
	if err != nil {
		return appErr(app, err)
	}
	if domain == "" {
		return appErr(app, errors.New("domain is required but not provided"))
	}
	if err := validateDomain(domain); err != nil {
		return appErr(app, err)
	}
	if !meta.NoRoute {
		if err := requireCaddy(); err != nil {
			return appErr(app, err)
		}
		if err := validateSiteHost(app, domain); err != nil {
			return appErr(app, fmt.Errorf("cannot be published: %w", err))
		}
	}

	unlock, err := lockStore()
	if err != nil {
		return appErr(app, err)
	}
	err = prepareAppConfig(app, meta, opts, domain)
	unlock()
	if err != nil {
		return appErr(app, err)
	}

	if err := ensureStack(ctx, meta.Requires, app, domain); err != nil {
		return appErr(app, err)
	}
	afterHidden := appHiddenEnvSnapshot(app)
	meiliStale := false
	if meta.Meilisearch != nil {
		meiliStale, err = hasStaleMeilisearchKeys(ctx, app)
		if err != nil {
			return appErr(app, err)
		}
	}

	// Rendering and pulling touch no shared state, so they run outside the
	// lock: a slow pull must not hold up every other operation.
	rendered, err := renderApp(app, domain)
	if err != nil {
		return appErr(app, err)
	}
	for _, img := range rendered.images {
		slog.Info("pulling image", slog.String("app", app), slog.String("image", img))
		if err := runStream(ctx, 10*time.Minute, "podman", "pull", img); err != nil {
			return appErr(app, fmt.Errorf("podman pull %s: %w", img, err))
		}
	}

	unlock, err = lockStore()
	if err != nil {
		return appErr(app, err)
	}
	beforeNetworks, beforeNetErr := appCurrentNetworks(app)
	err = registerApp(ctx, app, rendered)
	afterNetworks, afterNetErr := appCurrentNetworks(app)
	unlock()
	if err != nil {
		return appErr(app, err)
	}

	// Serialize start/restart and post-start hooks with backup/import/uninstall
	// so a concurrent stop cannot race volume export or import.
	unlock, err = lockStore()
	if err != nil {
		return appErr(app, err)
	}
	defer unlock()

	// Single-click install: start what was just installed. A failed start
	// leaves the app installed and reports why. A legacy active app whose pod
	// unit moved to its isolated network must be restarted so the running pod
	// actually migrates; shared services are updated live without a restart.
	restarted := false
	networkChanged := beforeNetErr == nil && afterNetErr == nil &&
		len(afterNetworks) > 0 && !slices.Equal(beforeNetworks, afterNetworks)
	needsRestart := networkChanged || (beforeHidden != "" && beforeHidden != afterHidden) || meiliStale
	if needsRestart && !rendered.sharedService {
		status, statErr := AppStatus(ctx, app)
		if statErr != nil {
			return appErr(app, fmt.Errorf("installed, but failed to check whether it must restart: %w", statErr))
		}
		if status.ActiveState == "active" {
			if err := systemctlAction(ctx, app, "restart"); err != nil {
				return appErr(app, fmt.Errorf("installed, but failed to restart with updated configuration: %w", err))
			}
			restarted = true
		}
	}
	if !restarted {
		if err := startApp(ctx, app); err != nil {
			return appErr(app, fmt.Errorf("installed, but failed to start: %w", err))
		}
	}
	if meta.Meilisearch != nil {
		if err := revokeStaleMeilisearchKeys(ctx, app); err != nil {
			return appErr(app, fmt.Errorf("installed and started, but failed to revoke the previous Meilisearch key: %w", err))
		}
	}
	// Some apps still need their own first-run wizard steps done from inside
	// the container; the hook is idempotent and skipped when already done.
	if err := bootstrapApp(ctx, app, domain); err != nil {
		return appErr(app, fmt.Errorf("installed and started, but first-run setup failed: %w", err))
	}
	// Provisioning closes this for every app that uses a service; this covers
	// installing the service on its own.
	if svc, ok := stackServices[app]; ok {
		if err := svc.harden(ctx); err != nil {
			return appErr(app, fmt.Errorf("installed and started, but could not harden it: %w", err))
		}
	}
	return nil
}

// prepareAppConfig applies the caller's options, makes sure every required
// host folder has a path and resolves every env token of the app's
// podme-app.json Env map. Generated values are saved now, so the same secrets
// serve this install and every later one. The caller holds the lock.
func prepareAppConfig(app string, meta AppMeta, opts InstallOptions, domain string) error {
	if opts.Mounts != nil {
		if err := saveAppMountsUnlocked(app, opts.Mounts); err != nil {
			return err
		}
	}
	if len(opts.Env) > 0 {
		if len(meta.EnvFields) == 0 && !meta.CustomEnv {
			return invalid(fmt.Errorf("has no editable env settings"))
		}
		if err := validateEditableEnv(app, meta, opts.Env); err != nil {
			return err
		}
		if err := saveEditableEnvUnlocked(app, meta, opts.Env); err != nil {
			return err
		}
	}
	if _, err := prepareMounts(app); err != nil {
		return err
	}
	return resolveEnvTokens(app, domain)
}

// renderApp produces the compose file that registerApp installs, with env
// values and host folders applied. It writes nothing. prepareAppConfig has
// always run first, so every token is already saved and no secret is
// generated here.
func validateStoreApp(app string) error {
	if err := validateAppName(app); err != nil {
		return err
	}
	storeDir, err := GetStoreDir()
	if err != nil {
		return err
	}
	if _, err := os.Stat(storeDir); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("reading the store directory %s: %w", storeDir, err)
		}
		return fmt.Errorf("store not found: run 'podmecli update' first (%w)", err)
	}
	storeComposePath := filepath.Join(storeDir, app, composeFileName)
	if _, err := os.Stat(storeComposePath); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("reading %s: %w", storeComposePath, err)
		}
		return errors.New("is not in the store: run 'podmecli apps' to see what is available")
	}
	return nil
}

func renderApp(app, domain string) (renderedApp, error) {
	if err := validateStoreApp(app); err != nil {
		return renderedApp{}, err
	}
	storeDir, err := GetStoreDir()
	if err != nil {
		return renderedApp{}, err
	}
	storeComposePath := filepath.Join(storeDir, app, composeFileName)
	data, err := os.ReadFile(storeComposePath)
	if err != nil {
		return renderedApp{}, fmt.Errorf("failed to read compose file: %w", err)
	}
	if domain == "" {
		return renderedApp{}, fmt.Errorf("domain is required but not provided")
	}
	if err := validateDomain(domain); err != nil {
		return renderedApp{}, err
	}
	content := string(data)
	meta := ReadAppMeta(filepath.Join(storeDir, app))

	// Compose placeholders are resolved from the Env map in podme-app.json in
	// one pass, so a value containing "${OTHER}" cannot trigger a second
	// substitution. Every resolved value is re-checked for control and Unicode
	// line separators before it can reach YAML.
	_, hasDomainEnv := meta.Env["DOMAIN"]
	keys := envKeys(content, hasDomainEnv)
	values := make(map[string]string, len(keys)+1)
	if len(keys) > 0 {
		if len(meta.Env) == 0 {
			return renderedApp{}, fmt.Errorf("store metadata has no Env values; run 'podmecli update' to refresh the store")
		}
		envVars := make(map[string]string, len(meta.Env))
		for key, value := range meta.Env {
			envVars[key] = value
		}
		// The configured zone wins over the manifest default, so one setting
		// covers every app without regenerating the store.
		if tz, _ := Timezone(); tz != "" {
			envVars["TZ"] = tz
		}
		cfg, err := loadAppConfig(app)
		if err != nil {
			return renderedApp{}, err
		}
		var missing []string
		for _, key := range keys {
			raw, ok := envVars[key]
			if !ok {
				missing = append(missing, key)
				continue
			}
			value, _, err := resolveEnvKey(app, key, raw, domain, &cfg)
			if err != nil {
				return renderedApp{}, fmt.Errorf("resolving %s: %w", key, err)
			}
			if err := validate.EnvValue(value); err != nil {
				return renderedApp{}, fmt.Errorf("resolved %s: %w", key, err)
			}
			values[key] = value
		}
		if len(missing) > 0 {
			return renderedApp{}, fmt.Errorf("is missing %s in its podme-app.json env", strings.Join(missing, ", "))
		}
		slog.Debug("env substitutions applied", slog.Int("count", len(keys)), slog.String("app", app))
	}
	if _, ok := values["DOMAIN"]; !ok {
		values["DOMAIN"] = domain
	}
	content, err = substituteCompose(content, values)
	if err != nil {
		return renderedApp{}, err
	}
	if left := unresolvedPlaceholder.FindAllString(content, -1); len(left) > 0 {
		return renderedApp{}, fmt.Errorf("has unresolved placeholders in its compose file: %s", strings.Join(left, ", "))
	}

	route := !meta.NoRoute
	if route {
		if err := requireCaddy(); err != nil {
			return renderedApp{}, err
		}
		if err := validateSiteHost(app, domain); err != nil {
			return renderedApp{}, fmt.Errorf("cannot be published: %w", err)
		}
	}
	port, err := AppPort(app)
	if err != nil {
		return renderedApp{}, err
	}

	cfg, err := loadAppConfig(app)
	if err != nil {
		return renderedApp{}, err
	}
	content, err = injectMounts(content, cfg.Mounts)
	if err != nil {
		return renderedApp{}, fmt.Errorf("applying host folders: %w", err)
	}
	content, err = injectEnv(content, app, meta, cfg)
	if err != nil {
		return renderedApp{}, fmt.Errorf("applying custom env: %w", err)
	}
	if err := validateRenderedCompose(content, app, port, meta, cfg); err != nil {
		return renderedApp{}, err
	}

	hostNetwork := composeUsesHostNetwork(content)
	sharedService := isSharedServiceApp(app)
	if hostNetwork && (sharedService || len(meta.Requires) > 0) {
		return renderedApp{}, fmt.Errorf("uses host networking and cannot join Podman networks")
	}
	appNetwork := ""
	serviceAlias := ""
	if sharedService {
		serviceAlias = app
	} else if !hostNetwork {
		appNetwork, err = appNetworkName(app)
		if err != nil {
			return renderedApp{}, err
		}
	}
	requires := slices.Clone(meta.Requires)
	return renderedApp{
		domain:        domain,
		content:       content,
		images:        composeImages(content),
		port:          port,
		route:         route,
		hostNetwork:   hostNetwork,
		sharedService: sharedService,
		appNetwork:    appNetwork,
		serviceAlias:  serviceAlias,
		requires:      requires,
	}, nil
}

// ensureNoVolumeCollision rejects a rendered compose whose top-level volumes
// collide with another installed app or the Caddy volumes. It catches stores
// generated outside the catalog validator.
func ensureNoVolumeCollision(app, content string) error {
	names, err := composeVolumeNames(content)
	if err != nil {
		return fmt.Errorf("reading compose volumes: %w", err)
	}
	if len(names) == 0 {
		return nil
	}
	owners := map[string]string{
		caddyDataVolume: caddyComposeName,
		caddyCfgVolume:  caddyComposeName,
	}
	installed, err := InstalledAppNames()
	if err != nil {
		return err
	}
	for other := range installed {
		if other == app {
			continue
		}
		otherNames, err := appVolumeNames(other)
		if err != nil {
			return fmt.Errorf("reading volumes for %s: %w", other, err)
		}
		for _, name := range otherNames {
			owners[name] = other
		}
	}
	for _, name := range names {
		if owner := owners[name]; owner != "" {
			return fmt.Errorf("volume %s is already owned by %s", name, owner)
		}
	}
	return nil
}

// registerApp writes the rendered compose, the proxy route and the systemd
// units, in that order, and records the units once they are live. A failure
// removes the route and units it created, and for a fresh install first detaches
// services and removes the app network. The caller holds the lock.
func registerApp(ctx context.Context, app string, rendered renderedApp) (err error) {
	if err := ensureNoVolumeCollision(app, rendered.content); err != nil {
		return err
	}
	storeDir, err := GetStoreDir()
	if err != nil {
		return err
	}
	cacheDir, err := GetCacheDir(app)
	if err != nil {
		return err
	}
	cacheComposePath := filepath.Join(cacheDir, composeFileName)

	if err := os.MkdirAll(cacheDir, dirPerm); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}
	if err := os.WriteFile(cacheComposePath, []byte(rendered.content), filePerm); err != nil {
		return fmt.Errorf("failed to write compose file: %w", err)
	}
	if rendered.route {
		warnPortDrift(app, rendered.port, rendered.content)
	}

	// The route comes before the units: a site Caddy rejects aborts the
	// install with no half-written quadlets behind.
	if rendered.route {
		routePath, err := caddySitePath(app)
		if err != nil {
			return err
		}
		_, statErr := os.Stat(routePath)
		newRoute := errors.Is(statErr, fs.ErrNotExist)
		if err := SetCaddyRoute(ctx, app, rendered.domain, rendered.port); err != nil {
			return err
		}
		if newRoute {
			defer func() {
				if err == nil {
					return
				}
				if rmErr := RemoveCaddyRoute(ctx, app); rmErr != nil {
					slog.Warn("failed to remove the route after a failed install", slog.String("app", app), slog.Any("error", rmErr))
				}
			}()
		}
	}

	podlet, err := lookPodlet()
	if err != nil {
		return err
	}
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(systemdDir, dirPerm); err != nil {
		return fmt.Errorf("failed to create systemd directory: %w", err)
	}
	previousUnits, err := readQuadletRecord(app)
	if err != nil {
		return fmt.Errorf("reading the previous unit record: %w", err)
	}
	installedBefore, err := InstalledAppNames()
	if err != nil {
		return fmt.Errorf("checking installed apps: %w", err)
	}
	freshInstall := !installedBefore[app]

	var units []string
	defer func() {
		if err == nil {
			return
		}
		if freshInstall {
			if len(rendered.requires) > 0 {
				if syncErr := syncRequiredServices(ctx, rendered.requires, nil, app); syncErr != nil {
					slog.Warn("failed to detach services after a failed install", slog.String("app", app), slog.Any("error", syncErr))
				}
			}
			if rendered.appNetwork != "" {
				if rmErr := removeAppNetwork(ctx, app); rmErr != nil {
					slog.Warn("failed to remove the app network after a failed install", slog.String("app", app), slog.Any("error", rmErr))
				}
			}
		}
		for _, name := range units {
			if rmErr := os.Remove(filepath.Join(systemdDir, name)); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
				slog.Warn("failed to remove a copied unit after a failed install", slog.String("app", app), slog.String("unit", name), slog.Any("error", rmErr))
			}
		}
	}()

	// Shared services stay single instances and join the networks of the apps
	// that require them. Normal pod apps always get their own strict network,
	// even when they do not use a shared service.
	var networks []string
	networkAlias := ""
	if rendered.sharedService {
		networks, err = serviceDesiredNetworks(app, nil, "")
		if err != nil {
			return err
		}
		for _, name := range networks {
			if name == sharedNetworkName {
				if err := ensureLegacyNetwork(ctx); err != nil {
					return err
				}
				continue
			}
			if _, err := ensureAppNetwork(ctx, strings.TrimPrefix(name, appNetworkPrefix)); err != nil {
				return err
			}
		}
		networkAlias = rendered.serviceAlias
		if networkAlias == "" {
			networkAlias = app
		}
	} else if rendered.appNetwork != "" {
		if _, err := ensureAppNetwork(ctx, app); err != nil {
			return err
		}
		networks = []string{rendered.appNetwork}
	}

	slog.Debug("converting compose file to quadlet units", slog.String("app", app), slog.String("podlet", podlet))
	units, err = generateQuadlets(ctx, podlet, cacheComposePath, systemdDir, !rendered.hostNetwork, networks, networkAlias)
	if err != nil {
		return err
	}

	// A store update can rename or drop a service. Without this, the old unit
	// files stay on disk and daemon-reload keeps activating them.
	for _, name := range previousUnits {
		if slices.Contains(units, name) {
			continue
		}
		file := filepath.Join(systemdDir, name)
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("failed to remove a unit from a previous install", slog.String("app", app), slog.String("file", file), slog.Any("error", err))
			continue
		}
		slog.Debug("removed a stale unit from a previous install", slog.String("app", app), slog.String("unit", name))
	}

	if err := daemonReload(ctx); err != nil {
		return err
	}
	slog.Debug("daemon-reload completed", slog.String("app", app))

	if rendered.sharedService {
		if podFile := podFileNameFromUnits(units); podFile != "" {
			if err := syncServiceLiveNetworks(ctx, podFile, app, networks); err != nil {
				return err
			}
		}
	} else if len(rendered.requires) > 0 {
		var extra []string
		if rendered.appNetwork != "" {
			extra = []string{rendered.appNetwork}
		}
		if err := syncRequiredServices(ctx, rendered.requires, extra, ""); err != nil {
			return err
		}
	}

	if err := writeQuadletRecord(app, units); err != nil {
		return fmt.Errorf("failed to record the generated units: %w", err)
	}
	if err := copyFile(filepath.Join(storeDir, app, metaFileName), filepath.Join(cacheDir, metaFileName)); err != nil {
		slog.Warn("failed to copy podme-app.json to cache", slog.String("app", app), slog.Any("error", err))
	}
	slog.Debug("app installed", slog.String("app", app), slog.String("output", cacheComposePath))
	return nil
}
