package store

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
)

var Version = "dev"

type VersionInfo struct {
	Version    string
	Prerelease string
	Message    string
}

func CurrentVersion() VersionInfo {
	v, err := semver.NewVersion(Version)
	if err != nil {
		return VersionInfo{Version: Version, Message: "development build"}
	}
	return VersionInfo{
		Version:    v.Original(),
		Prerelease: v.Prerelease(),
		Message:    "Podme is early pre-alpha and will change a lot, with no backward compatibility before 1.0. Do not use them in production.",
	}
}

// ReadAppIcon returns the store's PNG icon for an app. Icons are optional, so
// a missing icon is reported as fs.ErrNotExist and the UI falls back to a
// generic one. Only PNG is served; SVG is active content on the UI origin.
func ReadAppIcon(app string) ([]byte, string, error) {
	if err := validateAppName(app); err != nil {
		return nil, "", appErr(app, err)
	}
	storeDir, err := GetStoreDir()
	if err != nil {
		return nil, "", appErr(app, err)
	}
	icon, err := os.ReadFile(filepath.Join(storeDir, app, "icon.png"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, "", appErr(app, err)
		}
		return nil, "", appErr(app, fs.ErrNotExist)
	}
	if !bytes.HasPrefix(icon, []byte("\x89PNG\r\n\x1a\n")) {
		// Non-PNG store assets are treated as missing so the API returns a
		// safe 404 and the UI falls back to its generic icon.
		return nil, "", appErr(app, fs.ErrNotExist)
	}
	return icon, "image/png", nil
}

func appMeta(storeDir, appName string) AppMeta {
	meta := ReadAppMeta(filepath.Join(storeDir, appName))
	if meta.Name == "" {
		meta.Name = appName
	}
	if meta.AppNotes == "" {
		cacheDir, err := GetCacheDir(appName)
		if err != nil {
			slog.Warn("failed to locate the app cache directory", slog.String("app", appName), slog.Any("error", err))
			return meta
		}
		if notes := ReadAppMeta(cacheDir).AppNotes; notes != "" {
			meta.AppNotes = notes
		}
	}
	return meta
}

func appsWithMeta(storeDir string, names []string) []AppMeta {
	apps := make([]AppMeta, 0, len(names))
	for _, appName := range names {
		apps = append(apps, appMeta(storeDir, appName))
	}
	slices.SortFunc(apps, func(a, b AppMeta) int {
		return strings.Compare(a.Name, b.Name)
	})
	return apps
}

// StoreAppNames lists the app directory names in the store. These are the
// identifiers that install and uninstall take; AppMeta.Name is a display name
// and may differ.
func StoreAppNames() ([]string, error) {
	storeDir, err := GetStoreDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		if os.IsNotExist(err) {
			slog.Debug("store directory does not exist, run 'podmecli update' first", slog.String("path", storeDir))
			return nil, nil
		}
		return nil, err
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// The store also carries non-app directories such as upstreams/, so an
		// entry only counts when it has a compose file.
		if _, err := os.Stat(filepath.Join(storeDir, entry.Name(), composeFileName)); err != nil {
			continue
		}
		names = append(names, entry.Name())
	}
	return names, nil
}

// appInStore reports whether the app directory has the required compose file.
func appInStore(app string) (bool, error) {
	if err := validateAppName(app); err != nil {
		return false, err
	}
	storeDir, err := GetStoreDir()
	if err != nil {
		return false, err
	}
	_, err = os.Stat(filepath.Join(storeDir, app, composeFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// AppMetaFor resolves the store metadata for an app directory name, applying
// the same fallbacks as ListApps and InstalledApps.
func AppMetaFor(appID string) AppMeta {
	storeDir, err := GetStoreDir()
	if err != nil {
		slog.Warn("failed to locate the store directory", slog.String("app", appID), slog.Any("error", err))
		return AppMeta{Name: appID}
	}
	return appMeta(storeDir, appID)
}

func ListApps() ([]AppMeta, error) {
	storeDir, err := GetStoreDir()
	if err != nil {
		return nil, err
	}
	names, err := StoreAppNames()
	if err != nil {
		return nil, err
	}
	return appsWithMeta(storeDir, names), nil
}

func InstalledApps() ([]AppMeta, error) {
	installed, err := InstalledAppNames()
	if err != nil {
		return nil, err
	}

	storeDir, err := GetStoreDir()
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(installed))
	for appName := range installed {
		names = append(names, appName)
	}
	return appsWithMeta(storeDir, names), nil
}
