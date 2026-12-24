package cmd

import (
	"fmt"
	"slices"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/spf13/cobra"
)

var backupCmd = &cobra.Command{
	Use:   "backup",
	Short: "Backup and restore Podme volumes",
	Long: `Export Podme volumes to a zstd archive, and restore them from one. Import
validates the complete archive before stopping apps or replacing any volume.`,
}

var backupExportCmd = &cobra.Command{
	Use:   "export [dest]",
	Short: "Export all Podme volumes to a zstd archive",
	Long: `Export every Podme volume into the given destination as a zstd-compressed tar
archive, together with config.json and the saved per-app settings (generated
secrets, database credentials, host folders). The archive therefore holds
secrets and is readable only by you. Apps are stopped for a consistent
snapshot and left stopped; restart them manually afterwards. When dest is
omitted, ~/Podme/backup/podme.tar.zst is used.`,
	Example: `  podmecli backup export
  podmecli backup export ~/backup.tar.zst`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dest := ""
		if len(args) == 1 {
			dest = args[0]
		}
		result, err := store.BackupExport(cmd.Context(), dest)
		if err != nil {
			reportLeftovers(result.Leftovers)
			reportStopped(result.Stopped, "exporting")
			return fmt.Errorf("exporting backup: %w", err)
		}
		reportLeftovers(result.Leftovers)
		if len(result.Volumes) == 0 {
			fmt.Println("No Podme volumes found to backup.")
			return nil
		}
		if dest == "" {
			dest = store.DefaultBackupPath()
		}
		fmt.Printf("Backup exported to %s (%d volumes, settings for %d apps)\n", dest, len(result.Volumes), len(result.Apps))
		reportStopped(result.Stopped, "exporting")
		return nil
	},
}

func reportLeftovers(items []store.RollbackLeftover) {
	if len(items) == 0 {
		return
	}
	fmt.Println("\nRollback volumes kept by an interrupted import:")
	for _, item := range items {
		if item.Destination != "" {
			fmt.Printf("  %s (old copy of %s)\n", item.Volume, item.Destination)
		} else {
			fmt.Printf("  %s\n", item.Volume)
		}
	}
	fmt.Println("Inspect or remove them explicitly after confirming you no longer need the old data.")
}

func reportStopped(stopped []string, action string) {
	if len(stopped) == 0 {
		return
	}
	slices.Sort(stopped)
	fmt.Printf("\nThese apps were stopped for a consistent snapshot and were left stopped:\n  %s\nRestart them yourself when ready (for example: podmecli start %s).\n",
		strings.Join(stopped, ", "), stopped[0])
}

var backupImportCmd = &cobra.Command{
	Use:   "import <file>",
	Short: "Restore Podme volumes from a zstd archive",
	Long: `Restore Podme volumes and the saved configuration from a zstd archive created
by 'podmecli backup export'.

The complete archive is validated before apps are stopped. Volume data is then
staged before idle destination volumes are replaced, with the old volumes kept
for rollback until the import finishes. Volumes still in use (for example
Caddy's) cannot be renamed and are merged non-atomically; they may keep old
files or receive partial new files if the merge is interrupted.

Rollback volumes left by an interrupted import are reported and kept. Units are
not part of a backup: run 'podmecli setup' and reinstall the listed apps
afterwards, which reattaches their restored volumes.`,
	Example: "  podmecli backup import ~/backup.tar.zst",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := store.BackupImport(cmd.Context(), args[0])
		reportLeftovers(result.Leftovers)
		if err != nil {
			reportStopped(result.Stopped, "restoring")
			return fmt.Errorf("importing backup: %w", err)
		}
		fmt.Printf("Imported %d volume(s) and the settings of %d app(s)\n", len(result.Volumes), len(result.Apps))
		if len(result.Apps) > 0 {
			fmt.Printf("\nReinstall the apps to recreate their units:\n  podmecli install %s\n", strings.Join(result.Apps, " "))
		}
		reportStopped(result.Stopped, "restoring")
		return nil
	},
}
