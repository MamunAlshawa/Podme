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

// writeFileAtomic writes via temp+rename so a crash never truncates the target.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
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
