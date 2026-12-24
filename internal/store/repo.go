package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"github.com/MamunAlshawa/PodmeCli/internal/storegen"
	"github.com/Masterminds/semver/v3"
)

const (
	storeRepoURL = "https://github.com/MamunAlshawa/PodmeOfficialRepository.git"
	storeBranch  = "main"
	cloneDepth   = "1"
)

type AppVersion struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// EnvFieldDecl is one optional user-editable env variable generated from the
// store manifest. Automatic tokens are never listed here.
type EnvFieldDecl struct {
	Key         string `json:"Key"`
	Label       string `json:"Label"`
	Description string `json:"Description,omitempty"`
	Default     string `json:"Default,omitempty"`
}

// HelperMeta records one internal helper container declared by the manifest.
type HelperMeta struct {
	Name  string `json:"Name"`
	Image string `json:"Image"`
}

type AppMeta struct {
	Name        string `json:"Name"`
	Description string `json:"Description"`
	AppNotes    string `json:"AppNotes"`
	Version     string `json:"Version"`
	Port        string `json:"Port"`
	UpstreamTag string `json:"UpstreamTag"`
	// NoRoute marks a service that has no web UI, such as a database: the port
	// is published but no proxy site is generated.
	NoRoute bool `json:"NoRoute"`
	// Mounts are the host-folder slots declared by the app.
	Mounts    []MountDecl    `json:"Mounts"`
	EnvFields []EnvFieldDecl `json:"EnvFields,omitempty"`
	Requires  []string       `json:"Requires,omitempty"`
	// PostgresExtensions are installed into the app's database by the shared
	// postgres provisioner as the postgres superuser.
	PostgresExtensions []string `json:"PostgresExtensions,omitempty"`
	// Meilisearch declares the indexes/actions allowed on the app's per-app key.
	Meilisearch *dbservice.MeilisearchScope `json:"Meilisearch,omitempty"`
	// CustomEnv allows extra user-added plain environment variables.
	CustomEnv bool `json:"CustomEnv,omitempty"`
	// Env holds the ${VAR} values and @ tokens resolved at install.
	Env map[string]string `json:"Env,omitempty"`
	// Helpers are the internal helper containers the compose file may define.
	Helpers []HelperMeta `json:"Helpers,omitempty"`
}

func RefreshStore(ctx context.Context) error {
	if err := RequireTimezone(); err != nil {
		return err
	}
	storeDir, err := GetStoreDir()
	if err != nil {
		return err
	}
	parentDir := filepath.Dir(storeDir)
	if err := os.MkdirAll(parentDir, dirPerm); err != nil {
		return err
	}

	// Cloning touches nothing Podme reads, so it runs before the lock: a slow
	// network must not hold up every other operation.
	tempDir, err := os.MkdirTemp(parentDir, storeDirName+".tmp-")
	if err != nil {
		return err
	}
	slog.Debug("refreshing store", slog.String("storeDir", storeDir), slog.String("tempDir", tempDir))
	if err := cloneStore(ctx, tempDir); err != nil {
		removeDirWarn(tempDir, "failed to clean up temp directory")
		return err
	}
	if err := storegen.ValidateStore(tempDir); err != nil {
		removeDirWarn(tempDir, "failed to clean up temp directory")
		return fmt.Errorf("validating the refreshed store: %w", err)
	}

	unlock, err := lockStore()
	if err != nil {
		removeDirWarn(tempDir, "failed to clean up temp directory")
		return err
	}
	defer unlock()
	return swapStore(storeDir, tempDir)
}

// cloneStore makes a fresh shallow clone of the store in tempDir.
func cloneStore(ctx context.Context, tempDir string) error {
	output, err := runOut(ctx, 2*time.Minute, "git", "clone", "--depth", cloneDepth, "--single-branch", "--branch", storeBranch, storeRepoURL, tempDir)
	if err != nil {
		if text := strings.TrimSpace(string(output)); text != "" {
			return fmt.Errorf("cloning %s: %w: %s", storeRepoURL, err, text)
		}
		return err
	}
	if err := os.RemoveAll(filepath.Join(tempDir, ".git")); err != nil {
		slog.Warn("failed to remove .git directory", slog.Any("error", err))
	}
	return nil
}

// swapStore replaces the current store with the fresh clone. The old store
// stays until the new one is in place, so a failure never leaves the host
// without a store. The caller holds the lock.
func swapStore(storeDir, tempDir string) error {
	oldDir := storeDir + ".old"
	if err := os.RemoveAll(oldDir); err != nil {
		slog.Warn("failed to remove a leftover store backup", slog.String("path", oldDir), slog.Any("error", err))
	}
	if _, err := os.Stat(storeDir); err == nil {
		if err := os.Rename(storeDir, oldDir); err != nil {
			removeDirWarn(tempDir, "failed to clean up temp directory")
			return err
		}
	}
	if err := os.Rename(tempDir, storeDir); err != nil {
		if restoreErr := os.Rename(oldDir, storeDir); restoreErr != nil {
			slog.Error("failed to restore the previous store", slog.String("from", oldDir), slog.String("to", storeDir), slog.Any("error", restoreErr))
		}
		removeDirWarn(tempDir, "failed to clean up temp directory")
		return err
	}
	if err := os.RemoveAll(oldDir); err != nil {
		slog.Warn("failed to remove the previous store", slog.String("path", oldDir), slog.Any("error", err))
	}
	return nil
}

func removeDirWarn(path, message string) {
	if err := os.RemoveAll(path); err != nil {
		slog.Warn(message, slog.String("path", path), slog.Any("error", err))
	}
}

func readMetaFile(path string) AppMeta {
	var m AppMeta
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &m); err != nil {
			slog.Warn("failed to parse app metadata", slog.String("path", path), slog.Any("error", err))
		}
	}
	return m
}

func ReadAppMeta(appDir string) AppMeta {
	return readMetaFile(filepath.Join(appDir, metaFileName))
}

func InstalledAppNames() (map[string]bool, error) {
	systemdDir, err := GetSystemdDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(systemdDir)
	if err != nil {
		if os.IsNotExist(err) {
			slog.Debug("systemd directory does not exist, no installed apps", slog.String("path", systemdDir))
			return nil, nil
		}
		return nil, err
	}

	apps := make(map[string]bool)
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".pod") {
			apps[strings.TrimSuffix(entry.Name(), ".pod")] = true
		}
	}

	cacheRoot, err := getCacheRoot()
	if err != nil {
		return nil, err
	}
	cacheEntries, err := os.ReadDir(cacheRoot)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("reading the cache directory: %w", err)
	}
	for _, entry := range cacheEntries {
		if !entry.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(cacheRoot, entry.Name(), quadletRecord)); err == nil {
			apps[entry.Name()] = true
		}
	}
	slog.Debug("found installed apps", slog.Int("count", len(apps)), slog.Any("apps", apps))
	return apps, nil
}

func CheckAppUpdates() ([]AppVersion, error) {
	storeDir, err := GetStoreDir()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(storeDir); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("reading the store directory %s: %w", storeDir, err)
		}
		slog.Debug("store directory does not exist, skipping update check", slog.String("storeDir", storeDir))
		return nil, nil
	}

	installedApps, err := InstalledAppNames()
	if err != nil {
		return nil, err
	}

	if len(installedApps) == 0 {
		slog.Debug("no installed apps found")
		return nil, nil
	}

	slog.Debug("checking app updates", slog.Int("installed_count", len(installedApps)))
	updates := make([]AppVersion, 0)
	for appName := range installedApps {
		cacheDir, err := GetCacheDir(appName)
		if err != nil {
			return nil, err
		}
		installedVersion := readMetaFile(filepath.Join(cacheDir, metaFileName)).Version
		storeVersion := readMetaFile(filepath.Join(storeDir, appName, metaFileName)).Version

		slog.Debug("checking app version",
			slog.String("app", appName),
			slog.String("installed_version", installedVersion),
			slog.String("store_version", storeVersion),
		)

		if installedVersion == "" || storeVersion == "" {
			slog.Warn("missing version info, skipping update check", slog.String("app", appName))
			continue
		}

		installedSemver, errInst := semver.NewVersion(installedVersion)
		storeSemver, errStore := semver.NewVersion(storeVersion)

		switch {
		case errInst != nil || errStore != nil:
			slog.Warn("version parsing failed, skipping update check",
				slog.String("app", appName),
				slog.String("installed", installedVersion),
				slog.String("store", storeVersion),
				slog.Any("parse_error_installed", errInst),
				slog.Any("parse_error_store", errStore),
			)
		case storeSemver.GreaterThan(installedSemver):
			slog.Debug("update available",
				slog.String("app", appName),
				slog.String("installed", installedVersion),
				slog.String("available", storeVersion))
			updates = append(updates, AppVersion{Name: appName, Version: storeVersion})
		default:
			slog.Debug("app is up to date", slog.String("app", appName), slog.String("version", installedVersion))
		}
	}

	slog.Debug("update check complete", slog.Int("updates_available", len(updates)))
	slices.SortFunc(updates, func(a, b AppVersion) int {
		return strings.Compare(a.Name, b.Name)
	})

	return updates, nil
}
