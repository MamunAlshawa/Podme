package cmd

import (
	"github.com/MamunAlshawa/PodmeCli/internal/storegen"
	"github.com/MamunAlshawa/PodmeCli/internal/web"
)

func init() {
	rootCmd.CompletionOptions.DisableDefaultCmd = true

	rootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "Log debug-level diagnostics to stderr")

	installCmd.Example = `  podmecli install ghost
  podmecli install nextcloud --domain example.com
  podmecli install jellyfin --mount /home/you/media:/media:ro`
	installCmd.Flags().StringVar(&installDomain, "domain", "", "Domain to use for the app (overrides config)")
	installCmd.Flags().StringArrayVar(&installMounts, "mount", nil, "Bind a host folder: /host/folder when the app declares one, else /host/folder:/container/folder[:ro] (repeatable, replaces saved mounts)")
	installCmd.Flags().BoolVar(&installClearMounts, "clear-mounts", false, "Remove all saved host folders for the app")
	installCmd.Flags().StringArrayVar(&installEnv, "env", nil, "Set an app env var: KEY=value (repeatable)")
	installCmd.Flags().StringVar(&installEnvFile, "env-file", "", "Read app env KEY=value lines from a file")
	rootCmd.AddCommand(installCmd)

	setupCmd.Flags().StringVar(&setupDomain, "domain", "", "Domain to use for installed apps (saved to config)")
	setupCmd.Flags().StringVar(&setupTLS, "tls", "", "TLS mode to save before applying: acme or internal")
	setupCmd.Flags().StringVar(&setupEmail, "email", "", "ACME account email (saved to config)")
	setupCmd.Flags().BoolVar(&setupStaging, "acme-staging", false, "Use the Let's Encrypt staging directory")
	setupCmd.Flags().StringVar(&setupTimezone, "timezone", "", "IANA timezone for installed apps (saved to config, asked when omitted)")
	rootCmd.AddCommand(setupCmd)

	uninstallCmd.Aliases = []string{"remove"}
	uninstallCmd.Example = `  podmecli uninstall ghost
  podmecli remove ghost --all`
	uninstallCmd.Flags().BoolVar(&uninstallAll, "all", false, "Remove all volumes associated with the app")
	rootCmd.AddCommand(uninstallCmd)

	rootCmd.AddCommand(startCmd)
	rootCmd.AddCommand(stopCmd)
	rootCmd.AddCommand(statusCmd)
	rootCmd.AddCommand(updateCmd)
	rootCmd.AddCommand(purgeCmd)
	rootCmd.AddCommand(serveCmd)
	reportCmd.Flags().IntVar(&reportLines, "lines", 200, "Number of recent log lines to include (0 disables)")
	reportCmd.Flags().StringVar(&reportOut, "out", "", "Write the report to this file instead of stdout")
	rootCmd.AddCommand(reportCmd)
	serveCmd.Flags().StringVar(&serveAddr, "addr", web.DefaultAddr, "HTTPS address to listen on (loopback recommended)")
	upgradeCmd.Flags().BoolVar(&upgradeCheck, "check", false, "Only report whether a newer release exists")
	rootCmd.AddCommand(versionCmd)
	rootCmd.AddCommand(upgradeCmd)
	rootCmd.AddCommand(appsCmd)

	storeGenCmd.Flags().StringVar(&storeGenImage, "image", "", "Upstream image to add, for example linuxserver/sonarr")
	storeGenCmd.Flags().StringVar(&storeGenManifest, "manifest", "", "Manifest to regenerate (default <store>/"+storegen.ManifestPath+")")
	storeGenCmd.Flags().StringVar(&storeGenDir, "store", ".", "Store checkout to write into")
	storeGenCmd.Flags().BoolVar(&storeGenCheck, "check", false, "Report drift without writing; exits non-zero")
	storeGenCmd.Flags().BoolVar(&storeGenIcons, "icons", false, "Download icon.png from the manifest logo URLs")
	storeCmd.AddCommand(storeGenCmd)
	rootCmd.AddCommand(storeCmd)
	rootCmd.AddCommand(backupCmd)

	appsCmd.AddCommand(appsInstalledCmd)

	backupCmd.AddCommand(backupExportCmd)
	backupCmd.AddCommand(backupImportCmd)

	configCmd.AddCommand(setDomainCmd)
	configCmd.AddCommand(setBindCmd)
	configCmd.AddCommand(setSchemeCmd)
	configCmd.AddCommand(setTLSCmd)
	configCmd.AddCommand(setEmailCmd)
	configCmd.AddCommand(setACMEStagingCmd)
	configCmd.AddCommand(showDomainCmd)
	configCmd.AddCommand(setTimezoneCmd)
	configCmd.AddCommand(showTimezoneCmd)
	configCmd.AddCommand(setEnvCmd)
	configCmd.AddCommand(removeEnvCmd)
	configCmd.AddCommand(setPasswordCmd)
	configCmd.AddCommand(changePasswordCmd)
	setEnvCmd.Flags().StringArrayVar(&setEnvSpecs, "env", nil, "Set an env var: KEY=value (repeatable)")
	setEnvCmd.Flags().StringVar(&setEnvFile, "env-file", "", "Read env KEY=value lines from a file")
	configCmd.AddCommand(showTLSCmd)
	rootCmd.AddCommand(configCmd)

	tlsCACmd.Flags().StringVar(&tlsCAOut, "out", "", "Write the certificate to a file instead of stdout")
	tlsCmd.AddCommand(tlsCACmd)
	rootCmd.AddCommand(tlsCmd)
}
