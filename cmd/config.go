package cmd

import (
	"fmt"
	"os"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/spf13/cobra"
)

var setTimezoneCmd = &cobra.Command{
	Use:   "set-timezone <area/city>",
	Short: "Set the timezone installed apps run in",
	Long: `Save the IANA timezone used as TZ for installed apps. The value must exist in
/usr/share/zoneinfo. It applies to apps installed after the change; reinstall an
app to move it.`,
	Example: "  podmecli config set-timezone Europe/Istanbul",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := store.SaveTimezone(args[0]); err != nil {
			return fmt.Errorf("saving timezone: %w", err)
		}
		fmt.Printf("Timezone set to %s\n", args[0])
		return nil
	},
}

var setEnvSpecs []string
var setEnvFile string

var setEnvCmd = &cobra.Command{
	Use:   "set-env <app>",
	Short: "Update editable environment variables for an installed app",
	Long: `Save editable environment variables for an installed app and restart it when
active. Pass --env KEY=value once per variable. An empty value resets a
declared optional setting to its default, or removes a custom variable.
Declared presets work on apps that expose them; apps with custom env support
also accept new plain keys. Managed secrets, database settings and URLs cannot
be edited.`,
	Example: `  podmecli config set-env linkwarden --env ALLOW_PRIVATE_NETWORK_ACCESS=true
  podmecli config set-env karakeep --env OPENAI_API_KEY=sk-...`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(setEnvSpecs) == 0 && setEnvFile == "" {
			return fmt.Errorf("at least one --env KEY=value or --env-file is required")
		}
		env, err := parseEnvFlags(setEnvSpecs, setEnvFile)
		if err != nil {
			return err
		}
		if err := store.UpdateAppEnv(cmd.Context(), args[0], env); err != nil {
			return err
		}
		fmt.Printf("%s environment updated.\n", args[0])
		return nil
	},
}

var removeEnvCmd = &cobra.Command{
	Use:   "remove-env <app> KEY...",
	Short: "Remove custom env vars or reset optional settings",
	Long: `Remove custom environment variables or reset declared optional settings to
their defaults for an installed app, then restart it when active.`,
	Example: "  podmecli config remove-env karakeep OPENAI_API_KEY",
	Args:    cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		env := make(map[string]string, len(args)-1)
		for _, key := range args[1:] {
			env[key] = ""
		}
		if err := store.UpdateAppEnv(cmd.Context(), args[0], env); err != nil {
			return err
		}
		fmt.Printf("%s environment updated.\n", args[0])
		return nil
	},
}

var showTimezoneCmd = &cobra.Command{
	Use:   "show-timezone",
	Short: "Show the timezone installed apps will use",
	Long:  "Print the configured timezone, or the host's zone when none is saved.",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if timezone, ok := store.Timezone(); ok {
			fmt.Println(timezone)
			return nil
		}
		fmt.Printf("%s (host default)\n", store.HostTimezone())
		return nil
	},
}

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage podmecli configuration",
	Long:  "View and update configuration: install domain, proxy bind address, TLS mode, public URL scheme, timezone, and app env values.",
}

var setDomainCmd = &cobra.Command{
	Use:   "set-domain <domain>",
	Short: "Set the default domain for installed apps",
	Long: `Save the domain used by default when installing apps, unless overridden with
'install --domain'.`,
	Example: "  podmecli config set-domain example.com",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		domain := args[0]
		if err := store.SaveDomain(domain); err != nil {
			return fmt.Errorf("saving domain: %w", err)
		}
		fmt.Printf("Domain set to %s\n", domain)
		return nil
	},
}

var setBindCmd = &cobra.Command{
	Use:   "set-bind <address>",
	Short: "Set the address the Podme caddy listens on",
	Long: `Set the bind address for the Podme caddy proxy. The default, 127.0.0.1,
keeps it on loopback and expects your own proxy on top. Use 0.0.0.0 to let
requests from the network reach caddy directly.

Run 'podmecli setup' afterwards to rewrite the Caddyfile.`,
	Example: "  podmecli config set-bind 0.0.0.0",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		addr := args[0]
		if err := store.SaveBind(addr); err != nil {
			return fmt.Errorf("saving bind address: %w", err)
		}
		fmt.Printf("Bind address set to %s\n", addr)
		return nil
	},
}

var setSchemeCmd = &cobra.Command{
	Use:   "set-scheme <http|https>",
	Short: "Set the public URL scheme for app links",
	Long: `Set the scheme shown in app URLs. It is derived from the TLS mode, so this is
only needed when a proxy in front terminates TLS while caddy speaks plain HTTP.`,
	Example: "  podmecli config set-scheme https",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		scheme := args[0]
		if err := store.SaveScheme(scheme); err != nil {
			return fmt.Errorf("saving scheme: %w", err)
		}
		fmt.Printf("Public scheme set to %s\n", scheme)
		return nil
	},
}

var setTLSCmd = &cobra.Command{
	Use:   "set-tls <internal|acme>",
	Short: "Set how the proxy terminates TLS",
	Long: `Choose the TLS mode for every published site:

  internal  Caddy's local CA, for a home server (default)
  acme      Let's Encrypt certificates, for a public server

acme needs a domain that resolves to this host and ports 80 and 443 that reach
the proxy. internal works offline; clients warn until they trust the CA from
'podmecli tls ca'.

Run 'podmecli setup' afterwards to rewrite the Caddyfile and every app site.`,
	Example: "  podmecli config set-tls internal",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		mode := args[0]
		if err := store.SaveTLS(mode); err != nil {
			return fmt.Errorf("saving tls mode: %w", err)
		}
		fmt.Printf("TLS mode set to %s. Run 'podmecli setup' to apply it.\n", mode)
		return nil
	},
}

var setEmailCmd = &cobra.Command{
	Use:   "set-email <address>",
	Short: "Set the ACME account email",
	Long: `Set the email registered with Let's Encrypt. It only matters in TLS mode
acme, where Let's Encrypt sends expiry notices. An empty value clears it.`,
	Example: "  podmecli config set-email you@example.com",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := store.SaveEmail(args[0]); err != nil {
			return fmt.Errorf("saving email: %w", err)
		}
		fmt.Printf("ACME email set to %s\n", args[0])
		return nil
	},
}

var setACMEStagingCmd = &cobra.Command{
	Use:   "set-acme-staging <on|off>",
	Short: "Use the Let's Encrypt staging directory",
	Long: `Point Caddy at Let's Encrypt staging, whose certificates are not trusted
anywhere. Use it to test issuance without spending production quota.

Run 'podmecli setup' afterwards to apply it.`,
	Example: "  podmecli config set-acme-staging on",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		staging, err := parseOnOff(args[0])
		if err != nil {
			return err
		}
		if err := store.SaveACMEStaging(staging); err != nil {
			return fmt.Errorf("saving acme staging: %w", err)
		}
		fmt.Printf("ACME staging set to %s\n", args[0])
		return nil
	},
}

func parseOnOff(value string) (bool, error) {
	switch value {
	case "on", "true", "yes":
		return true, nil
	case "off", "false", "no":
		return false, nil
	}
	return false, fmt.Errorf("%q is not on or off", value)
}

var tlsCmd = &cobra.Command{
	Use:   "tls",
	Short: "TLS helpers for the local certificate authority",
}

var tlsCAOut string

var tlsCACmd = &cobra.Command{
	Use:   "ca",
	Short: "Print or save Caddy's local root CA",
	Long: `Write the root certificate of Caddy's local authority. TLS mode internal
signs every site with it, so each client must trust this file before https
works without a warning.

Caddy creates the CA the first time it issues a certificate, so open the UI or
an app over https once before exporting it.`,
	Example: `  podmecli tls ca
  podmecli tls ca --out podme-local-ca.crt`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cert, err := store.RootCA(cmd.Context())
		if err != nil {
			return err
		}
		if tlsCAOut == "" {
			_, err := os.Stdout.Write(cert)
			return err
		}
		if err := os.WriteFile(tlsCAOut, cert, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", tlsCAOut, err)
		}
		fmt.Printf("Local CA written to %s\n", tlsCAOut)
		return nil
	},
}

var showTLSCmd = &cobra.Command{
	Use:   "show-tls",
	Short: "Show the effective TLS mode",
	Long: `Print the TLS mode in effect: acme or internal. An unset mode prints
internal, which is the default.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		mode, err := store.TLSMode()
		if err != nil {
			return err
		}
		fmt.Println(mode)
		return nil
	},
}

var showDomainCmd = &cobra.Command{
	Use:   "show-domain",
	Short: "Show the currently configured domain",
	Long:  "Print the currently configured default install domain, if any.",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		domain, ok := store.Domain()
		if !ok {
			fmt.Println("Domain is not configured.")
			return nil
		}
		fmt.Println(domain)
		return nil
	},
}
