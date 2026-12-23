package store

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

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

	slog.Debug("purging volumes")
	names, err := listVolumes(ctx, volumePrefix)
	if err != nil {
		return fmt.Errorf("podman volume ls: %w", err)
	}
	if len(names) == 0 {
		slog.Debug("no Podme volumes found")
		return nil
	}
	for _, name := range names {
		if err := removeVolume(ctx, name); err != nil {
			slog.Warn("failed to remove volume", slog.String("volume", name), slog.Any("error", err))
		}
	}
	return nil
}
