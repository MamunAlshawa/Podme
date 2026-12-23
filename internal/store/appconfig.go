package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

type appConfigFile struct {
	Mounts []Mount           `json:"mounts,omitempty"`
	Env    map[string]string `json:"env,omitempty"`
}

func loadAppConfig(app string) (appConfigFile, error) {
	path, err := appConfigPath(app)
	if err != nil {
		return appConfigFile{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return appConfigFile{}, nil
		}
		return appConfigFile{}, err
	}
	var file appConfigFile
	if err := json.Unmarshal(data, &file); err != nil {
		return appConfigFile{}, fmt.Errorf("reading saved app config: %w", err)
	}
	return file, nil
}

// saveAppConfigUnlocked writes an app config while the caller holds the lock.
func saveAppConfigUnlocked(app string, cfg appConfigFile) error {
	path, err := appConfigPath(app)
	if err != nil {
		return err
	}
	if len(cfg.Mounts) == 0 && len(cfg.Env) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, filePerm)
}

func appConfigPath(app string) (string, error) {
	if err := validateAppName(app); err != nil {
		return "", err
	}
	return configPathFor("apps", app+".json")
}
