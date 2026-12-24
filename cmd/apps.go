package cmd

import (
	"fmt"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/spf13/cobra"
)

var installDomain string
var installMounts []string
var installClearMounts bool
var installEnv []string
var installEnvFile string
var uninstallAll bool

var installCmd = lifecycleCmd(
	"install <app>",
	"Install an app from the store",
	`Install an app from the local store repository into the user's systemd
environment. The app's compose file is templated with environment values and
the configured domain, converted with podlet into a quadlet unit, and the
systemd user daemon is reloaded to pick it up.`,
	"installed",
	func(cmd *cobra.Command, app string) error {
		if installClearMounts && len(installMounts) > 0 {
			return fmt.Errorf("--clear-mounts and --mount cannot be used together")
		}
		opts := store.InstallOptions{Domain: installDomain}
		switch {
		case installClearMounts:
			opts.Mounts = []store.Mount{}
		case len(installMounts) > 0:
			mounts, err := store.ResolveMountArgs(app, installMounts)
			if err != nil {
				return err
			}
			opts.Mounts = mounts
		}
		if len(installEnv) > 0 || installEnvFile != "" {
			env, err := parseEnvFlags(installEnv, installEnvFile)
			if err != nil {
				return err
			}
			opts.Env = env
		}
		return store.InstallApp(cmd.Context(), app, opts)
	},
)
var uninstallCmd = lifecycleCmd(
	"uninstall <app>",
	"Uninstall an app",
	`Stop and remove an installed app: its systemd unit, cache directory, and
optionally all of its Podme volumes (--all).`,
	"uninstalled",
	func(cmd *cobra.Command, app string) error {
		return store.UninstallApp(cmd.Context(), app, uninstallAll)
	},
)

func lifecycleCmd(use, short, long, successVerb string, fn func(cmd *cobra.Command, app string) error) *cobra.Command {
	if long == "" {
		long = short + "."
	}
	return &cobra.Command{
		Use:     use,
		Short:   short,
		Long:    long,
		Example: "  podmecli " + strings.Fields(use)[0] + " ghost",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app := args[0]
			if err := fn(cmd, app); err != nil {
				return err
			}
			fmt.Printf("%s %s successfully.\n", app, successVerb)
			return nil
		},
	}
}

var startCmd = lifecycleCmd("start <app>", "Start an app", "", "started", func(cmd *cobra.Command, app string) error {
	return store.StartApp(cmd.Context(), app)
})
var stopCmd = lifecycleCmd("stop <app>", "Stop an app", "", "stopped", func(cmd *cobra.Command, app string) error {
	return store.StopApp(cmd.Context(), app)
})

var statusCmd = &cobra.Command{
	Use:     "status <app>",
	Short:   "Show the status of an app",
	Long:    "Show the current systemd active and sub-state of an installed app's pod service.",
	Example: "  podmecli status ghost",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		app := args[0]
		status, err := store.AppStatus(cmd.Context(), app)
		if err != nil {
			return err
		}
		fmt.Printf("App: %s\nStatus: %s (%s)\n", app, status.ActiveState, status.SubState)

		if store.AppMetaFor(app).NoRoute {
			fmt.Println("No web interface (service app).")
			return nil
		}
		if url, ok := store.AppURL(app); ok {
			scheme, err := store.PublicScheme()
			if err != nil {
				return err
			}
			fmt.Printf("Access URL: %s://%s\n", scheme, url)
		}
		return nil
	},
}

func listCommand(use, short, long, example, emptyMsg, errMsg string, list func() ([]store.AppMeta, error), desc func(store.AppMeta) string) *cobra.Command {
	return &cobra.Command{
		Use:     use,
		Short:   short,
		Long:    long,
		Example: example,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			apps, err := list()
			if err != nil {
				return fmt.Errorf("%s: %w", errMsg, err)
			}
			if len(apps) == 0 {
				fmt.Println(emptyMsg)
				return nil
			}
			for _, app := range apps {
				if d := desc(app); d != "" {
					fmt.Printf("%s -- %s\n", app.Name, d)
				} else {
					fmt.Println(app.Name)
				}
			}
			return nil
		},
	}
}

var appsCmd = listCommand(
	"apps",
	"List apps available in the store",
	`List the apps available in the local store repository. Run 'podmecli update'
first to fetch the store if it is not present.`,
	"  podmecli apps",
	"No apps found in the store. Run 'podmecli update' to refresh the store.",
	"listing apps",
	store.ListApps,
	func(a store.AppMeta) string { return a.Description },
)

var appsInstalledCmd = listCommand(
	"installed",
	"List installed apps",
	"List the apps currently installed on this machine (detected from the user systemd directory).",
	"",
	"No apps installed.",
	"listing installed apps",
	store.InstalledApps,
	func(a store.AppMeta) string { return a.Description },
)
