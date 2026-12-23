package cmd

import (
	"fmt"
	"path/filepath"

	"github.com/MamunAlshawa/PodmeCli/internal/storegen"

	"github.com/spf13/cobra"
)

var (
	storeGenImage    string
	storeGenManifest string
	storeGenDir      string
	storeGenCheck    bool
	storeGenIcons    bool
)

var storeCmd = &cobra.Command{
	Use:   "store",
	Short: "Work on a store checkout",
}

var storeGenCmd = &cobra.Command{
	Use:   "gen",
	Short: "Generate store apps from the official catalog",
	Long: `Generate the files a store app needs from the official app catalog.

The manifest, upstreams/catalog.yaml, is the only hand-edited file: it names the
pinned image tag, the host port, and the container port for each app. This
command turns it into podman-compose.yml, podme-app.json, and icon.png. Apps
from linuxserver.io are added with --image; other pinned official images can be
declared in the manifest.

Point --store at a git checkout of the store. The cache clone that 'update'
maintains is not a valid target: it is replaced on every refresh.

With --image, one new app is added to the manifest on the next free port from
9300. Without it, every app in the manifest is regenerated.`,
	Example: `  podmecli store gen --image linuxserver/sonarr --store ../PodmeStore
  podmecli store gen --store ../PodmeStore
  podmecli store gen --store ../PodmeStore --check`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := filepath.Abs(storeGenDir)
		if err != nil {
			return err
		}
		if storeGenImage != "" {
			if storeGenManifest != "" || storeGenCheck {
				return fmt.Errorf("--image works on its own; drop --manifest and --check")
			}
			return storegen.AddImage(storeGenImage, dir)
		}
		manifest := storeGenManifest
		if manifest == "" {
			manifest = filepath.Join(dir, storegen.ManifestPath)
		}
		changed, err := storegen.GenerateAll(manifest, dir, storeGenCheck, storeGenIcons)
		if err != nil {
			return err
		}
		if changed == 0 {
			fmt.Println("store is up to date")
		}
		return nil
	},
}
