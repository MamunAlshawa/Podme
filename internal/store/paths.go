package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const configFileName = "config.json"

const (
	dirPerm  os.FileMode = 0o750
	filePerm os.FileMode = 0o600
)

const (
	composeFileName = "podman-compose.yml"
	metaFileName    = "podme-app.json"
	volumePrefix    = "podme-"
	lockFileName    = ".lock"
)

func configRoot() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locating the home directory: %w", err)
	}
	return filepath.Join(homeDir, ".config", "podme"), nil
}

func configPath() (string, error) {
	return configPathFor(configFileName)
}

// configPathFor builds a path below the config root from validated segments.
func configPathFor(parts ...string) (string, error) {
	root, err := configRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{root}, parts...)...), nil
}

// writeFileAtomic writes via a synced temp file + rename so a crash or power
// loss never truncates the target.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return syncDir(dir)
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Sync()
}

func getCacheRoot() (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locating the cache directory: %w", err)
	}
	return filepath.Join(cacheDir, "podme"), nil
}

func GetStoreDir() (string, error) {
	root, err := getCacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, storeDirName), nil
}

func validateAppName(app string) error {
	if !dnsLabelPattern.MatchString(app) {
		return invalid(errors.New("is not a valid app name"))
	}
	return nil
}

func GetCacheDir(app string) (string, error) {
	if err := validateAppName(app); err != nil {
		return "", err
	}
	root, err := getCacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, app), nil
}

func GetSystemdDir() (string, error) {
	root, err := configRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(root), "containers", "systemd"), nil
}

const storeDirName = "PodmeOfficialRepository"
