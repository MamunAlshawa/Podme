package cmd

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/store"
	"github.com/MamunAlshawa/PodmeCli/internal/web"

	"github.com/spf13/cobra"
)

var serveAddr string

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Refresh the store and check for app updates",
	Long: `Re-clone the app store repository into the cache directory, then compare the
stored versions of all installed apps against the versions now available and
report which apps have updates.`,
	Example: "  podmecli update",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Println("Checking for updates...")

		fmt.Println("Refreshing app store...")
		if err := store.RefreshStore(cmd.Context()); err != nil {
			return fmt.Errorf("refreshing store: %w", err)
		}
		fmt.Println("Store refreshed successfully.")

		fmt.Println("Checking for available updates...")
		updates, err := store.CheckAppUpdates()
		if err != nil {
			return fmt.Errorf("checking updates: %w", err)
		}

		if len(updates) == 0 {
			fmt.Println("All apps are up to date.")
			return nil
		}

		fmt.Println("\nAvailable updates:")
		for _, u := range updates {
			fmt.Printf("  - %s: %s\n", u.Name, u.Version)
		}
		return nil
	},
}

var purgeCmd = &cobra.Command{
	Use:   "purge",
	Short: "Purge all Podme volumes and per-app networks",
	Long: `Remove every podman volume whose name starts with "podme-" and every
per-app Podman network after detaching shared services from them. The shared
"podme" network used by legacy apps is left in place. This is irreversible:
make a backup first with 'podmecli backup export'.`,
	Example: "  podmecli purge",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := store.PurgeVolumes(cmd.Context()); err != nil {
			return fmt.Errorf("purging volumes and app networks: %w", err)
		}
		fmt.Printf("All Podme volumes and app networks purged.\n")
		return nil
	},
}

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Serve the web UI and its JSON API",
	Long: `Serve the web UI bundled into this binary, together with the JSON API it uses.

The API is internal to the UI and requires a password session. When no password
is configured, serve prompts for one on a terminal before listening; a service
without a terminal refuses to start so setup is never exposed over HTTP. The
backend listens on loopback with a Podme-generated TLS certificate; Caddy trusts
only that certificate, so another local user cannot preempt the port and capture
the password or spoof health checks. Use --addr only for local development.`,
	Example: `  podmecli serve
  podmecli serve --addr 127.0.0.1:8090`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if !web.IsLoopback(serveAddr) {
			fmt.Fprintf(os.Stderr, "warning: %s is not a loopback address; the TLS backend should stay on loopback behind Caddy\n", serveAddr)
		}
		if err := setInitialPassword(); err != nil {
			return fmt.Errorf("no web UI password is set; run 'podmecli config set-password' from a terminal, then restart the server: %w", err)
		}
		fmt.Printf("Podme web UI: https://%s (TLS backend; Caddy serves https://%s/)\n", serveAddr, configuredDomainOr("your domain"))
		return web.Serve(cmd.Context(), serveAddr)
	},
}

func rollbackUpgrade(current, target string, cause error) error {
	if err := store.RollbackRelease(); err != nil {
		return fmt.Errorf("failed to activate %s (%v) and rollback failed: %w", target, cause, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := store.RestartServeService(ctx, false); err != nil {
		return fmt.Errorf("failed to activate %s (%v); restored %s but restarting the service failed: %w", target, cause, current, err)
	}
	return fmt.Errorf("failed to activate %s (%v); restored %s", target, cause, current)
}

func configuredDomainOr(fallback string) string {
	if domain, ok := store.Domain(); ok {
		return domain
	}
	return fallback
}

var versionCmd = &cobra.Command{
	Use:     "version",
	Short:   "Show the PodmeCli version",
	Long:    "Print the PodmeCli version, including prerelease information and warnings.",
	Example: "  podmecli version",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		info := store.CurrentVersion()
		fmt.Printf("PodmeCli %s\n", info.Version)
		if info.Prerelease != "" {
			fmt.Printf("Prerelease: %s\n", info.Prerelease)
		}
		if info.Message != "" {
			fmt.Println(info.Message)
		}
	},
}

var upgradeCheck bool

var upgradeCmd = &cobra.Command{
	Use:   "upgrade",
	Short: "Update podmecli from the latest GitHub release",
	Long: `Check GitHub for a newer Podme release and replace this binary in place.

The binary must be writable by your user; install.sh puts it in ~/.local/bin.
If the podmecli-serve user service is active, it is restarted automatically and
the command waits for it to report the new version.`,
	Example: `  podmecli upgrade --check
  podmecli upgrade`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		current := store.CurrentVersion().Version

		release, available, err := store.UpdateAvailable(cmd.Context())
		if err != nil {
			return err
		}
		if !available {
			fmt.Printf("PodmeCli %s is the latest release.\n", current)
			return nil
		}

		fmt.Printf("PodmeCli %s -> %s\n", current, release.Version)
		if upgradeCheck {
			return nil
		}
		if err := store.InstallRelease(cmd.Context(), release); err != nil {
			return err
		}
		restarted, err := store.RestartServeService(cmd.Context(), false)
		if err != nil {
			return rollbackUpgrade(current, release.Version, err)
		}
		if restarted {
			if err := store.WaitForServeVersion(cmd.Context(), release.Version); err != nil {
				return rollbackUpgrade(current, release.Version, err)
			}
			fmt.Printf("Updated to %s. Restarted podmecli-serve.\n", release.Version)
			return nil
		}
		fmt.Printf("Updated to %s.\n", release.Version)
		return nil
	},
}
