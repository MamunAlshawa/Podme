package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// appVolumeNames returns the exact top-level volume names for an installed
// app. The cached rendered compose is authoritative; fall back to the store
// compose for an app whose cache compose is missing.
func appVolumeNames(app string) ([]string, error) {
	cacheDir, err := GetCacheDir(app)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(cacheDir, composeFileName))
	if errors.Is(err, os.ErrNotExist) {
		storeDir, storeErr := GetStoreDir()
		if storeErr != nil {
			return nil, storeErr
		}
		data, err = os.ReadFile(filepath.Join(storeDir, app, composeFileName))
	}
	if err != nil {
		return nil, err
	}
	names, err := composeVolumeNames(string(data))
	if err != nil {
		return nil, fmt.Errorf("reading compose volumes: %w", err)
	}
	return names, nil
}

func listVolumes(ctx context.Context, prefix string) ([]string, error) {
	out, err := runOut(ctx, 30*time.Second, "podman", "volume", "ls", "--format", "{{.Name}}")
	if err != nil {
		return nil, err
	}
	var names []string
	for line := range strings.SplitSeq(string(out), "\n") {
		name := strings.TrimSpace(line)
		if name == "" || !strings.HasPrefix(name, prefix) {
			continue
		}
		names = append(names, name)
	}
	return names, nil
}

func removeVolume(ctx context.Context, name string) error {
	return run(ctx, 30*time.Second, "podman", "volume", "rm", name)
}

func PurgeVolumes(ctx context.Context) error {
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	var cleanupErrs []error
	if err := purgeAppNetworks(ctx); err != nil {
		slog.Warn("failed to purge app networks", slog.Any("error", err))
		cleanupErrs = append(cleanupErrs, fmt.Errorf("purging app networks: %w", err))
	}

	slog.Debug("purging volumes")
	names, err := listVolumes(ctx, volumePrefix)
	if err != nil {
		cleanupErrs = append(cleanupErrs, fmt.Errorf("podman volume ls: %w", err))
		return errors.Join(cleanupErrs...)
	}
	for _, name := range names {
		if err := removeVolume(ctx, name); err != nil {
			slog.Warn("failed to remove volume", slog.String("volume", name), slog.Any("error", err))
			cleanupErrs = append(cleanupErrs, fmt.Errorf("removing volume %s: %w", name, err))
		}
	}
	return errors.Join(cleanupErrs...)
}
