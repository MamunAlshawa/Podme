package store

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
)

// lockStore serializes operations that write Caddy routes, systemd units, or
// podman volumes. Without it two terminals, or the CLI and a served web UI,
// race on the same files and on daemon-reload.
//
// Callers take the lock at the exported function boundary only: nested calls
// must use the unexported variants, because flock is not recursive.
func lockStore() (func(), error) {
	root, err := configRoot()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, dirPerm); err != nil {
		return nil, fmt.Errorf("creating the config directory: %w", err)
	}
	return lockFile(filepath.Join(root, lockFileName), "store")
}

// lockStackService serializes the first install of a shared service, so two
// apps installed at the same time still create one service and one volume.
// It is a separate file from the store lock because installing the service
// takes the store lock itself; nested use of the same flock would deadlock.
func lockStackService(name string) (func(), error) {
	if err := validateAppName(name); err != nil {
		return nil, err
	}
	root, err := configRoot()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, dirPerm); err != nil {
		return nil, fmt.Errorf("creating the config directory: %w", err)
	}
	return lockFile(filepath.Join(root, ".stack-"+name+".lock"), name+" stack")
}

func lockFile(path, label string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, fmt.Errorf("opening the lock file: %w", err)
	}

	slog.Debug("waiting for the "+label+" lock", slog.String("path", path))
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	slog.Debug(label+" lock acquired", slog.String("path", path))

	return func() {
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_UN); err != nil {
			slog.Warn("failed to release the lock", slog.String("lock", label), slog.String("path", path), slog.Any("error", err))
		}
		if err := file.Close(); err != nil {
			slog.Warn("failed to close the lock file", slog.String("lock", label), slog.String("path", path), slog.Any("error", err))
		}
	}, nil
}
