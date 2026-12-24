package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
)

// MinPodmanVersion is the oldest Podman supported by Podme. Persistent import
// swaps rely on volume rename behavior in this series.
const MinPodmanVersion = "6.1"

var minPodmanVersion = semver.MustParse("6.1.0")

// CheckPodmanVersion verifies that the local Podman client is new enough for
// Podme. It fails closed when the binary is missing or its version cannot be
// parsed.
func CheckPodmanVersion(ctx context.Context) error {
	out, err := runOut(ctx, 15*time.Second, "podman", "--version")
	if err != nil {
		return fmt.Errorf("podman %s or newer is required; could not determine the installed version: %w", MinPodmanVersion, err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return fmt.Errorf("podman %s or newer is required; could not determine the installed version", MinPodmanVersion)
	}
	raw := strings.TrimPrefix(fields[len(fields)-1], "v")
	installed, err := semver.NewVersion(raw)
	if err != nil {
		return fmt.Errorf("podman %s or newer is required; could not parse version %q", MinPodmanVersion, raw)
	}
	if installed.LessThan(minPodmanVersion) {
		return fmt.Errorf("podman %s or newer is required (found %s)", MinPodmanVersion, raw)
	}
	return nil
}
