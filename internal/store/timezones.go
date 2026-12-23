package store

import (
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
)

const zoneinfoDir = "/usr/share/zoneinfo"

// Timezones lists every zone name in the host's zoneinfo database, sorted.
// Reading the database instead of baking in a list keeps the dropdown, the
// validator and what a container can resolve in step.
func Timezones() []string {
	zones := []string{"Etc/UTC"}
	err := filepath.WalkDir(zoneinfoDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == zoneinfoDir {
				return err
			}
			return nil
		}
		if d.IsDir() {
			// right/ and posix/ hold alternate copies of the same zones.
			if path != zoneinfoDir && (d.Name() == "right" || d.Name() == "posix") {
				return fs.SkipDir
			}
			return nil
		}
		name, err := filepath.Rel(zoneinfoDir, path)
		if err == nil && isZoneFile(path, name) {
			zones = append(zones, name)
		}
		return nil
	})
	if err != nil {
		slog.Warn("failed to list timezones", slog.String("dir", zoneinfoDir), slog.Any("error", err))
	}
	slices.Sort(zones)
	return slices.Compact(zones)
}

// isZoneFile filters the database down to actual zone entries: TZif files,
// minus the two names that are host state rather than zones.
func isZoneFile(path, name string) bool {
	switch name {
	case "localtime", "posixrules":
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return string(magic[:]) == "TZif"
}
