package cmd

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/spf13/cobra"
)

var setupDomain string
var setupTLS string
var setupEmail string
var setupStaging bool
var setupTimezone string

var setupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Set up the Podme caddy reverse proxy",
	Long: `Run the first-time setup: save the default domain and install the Podme
caddy reverse proxy as a podman quadlet systemd unit.

Caddy listens on 127.0.0.1:1212 and routes every request by domain, so each app
is reached at <app>.<domain>. Loopback-only exposure comes from a bind directive
rather than a published port, and opening a privileged port is deliberately left
to the user's own root-level proxy.

This command is idempotent, and it is required before installing apps.`,
	Example: `  podmecli setup
  podmecli setup --domain example.com --tls acme --email you@example.com`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if setupDomain != "" {
			if err := store.SaveDomain(setupDomain); err != nil {
				return fmt.Errorf("saving domain: %w", err)
			}
			fmt.Printf("Domain set to %s\n", setupDomain)
		}
		if setupTLS != "" {
			if err := store.SaveTLS(setupTLS); err != nil {
				return fmt.Errorf("saving tls mode: %w", err)
			}
			fmt.Printf("TLS mode set to %s\n", setupTLS)
		}
		if setupEmail != "" {
			if err := store.SaveEmail(setupEmail); err != nil {
				return fmt.Errorf("saving email: %w", err)
			}
		}
		if err := configureTimezone(setupTimezone); err != nil {
			return err
		}
		if setupStaging {
			if err := store.SaveACMEStaging(true); err != nil {
				return fmt.Errorf("saving acme staging: %w", err)
			}
		}
		if err := store.RequireDomain(); err != nil {
			return err
		}

		fmt.Println("Setting up the Podme caddy reverse proxy...")
		if err := store.InstallCaddy(cmd.Context()); err != nil {
			return fmt.Errorf("setting up podme caddy: %w", err)
		}
		fmt.Print("Podme caddy is running (unit: podme-caddy.service)\n\n")
		bind, err := store.CaddyBind()
		if err != nil {
			return err
		}
		fmt.Printf(`Podme caddy is listening on %[1]s:%[2]d and routes by domain.

Ports below 1024 stay closed to a rootless user, so the proxy never binds 80
or 443. With the default bind (127.0.0.1) run your own root-level proxy and
forward to loopback, keeping the Host header so the right app is picked:

    :80 {
        reverse_proxy 127.0.0.1:%[2]d {
            header_up Host {host}
        }
    }

To let requests from the network reach caddy directly, set
'podmecli config set-bind 0.0.0.0' and run 'podmecli setup' again.
`, bind, store.CaddyPort())

		mode, err := store.TLSMode()
		if err != nil {
			return err
		}
		scheme, err := store.PublicScheme()
		if err != nil {
			return err
		}
		switch mode {
		case store.TLSInternal:
			fmt.Printf(`
TLS: internal. Caddy signs with its local CA, so https://<app>.<domain> works
offline. Browsers warn until the CA is trusted on each client:

    podmecli tls ca --out podme-local-ca.crt
    sudo cp podme-local-ca.crt /etc/pki/ca-trust/source/anchors/
    sudo update-ca-trust

On Debian use /usr/local/share/ca-certificates plus 'update-ca-certificates';
on macOS and Windows import the file into the trust store.
`)
		case store.TLSAcme:
			email, _ := store.Email()
			staging, _ := store.ACMEStaging()
			fmt.Printf(`
TLS: acme. Caddy gets certificates from Let's Encrypt. The domain must resolve
to this host, and ports 80 and 443 must reach the proxy (install.sh forwards
them with firewalld). The ACME account email is %q.
`, email)
			if staging {
				fmt.Println("Staging is on: certificates are untrusted and only prove issuance works.")
			}
		}
		fmt.Printf("Public URLs: %s://<app>.<domain>\n", scheme)
		return nil
	},
}

// configureTimezone saves the zone asked for on the command line, or prompts
// once on a terminal when nothing is stored yet. A non-interactive first run
// falls back to the host zone instead of failing.
func configureTimezone(flagValue string) error {
	if flagValue != "" {
		if err := store.SaveTimezone(flagValue); err != nil {
			return fmt.Errorf("saving timezone: %w", err)
		}
		fmt.Printf("Timezone set to %s\n", flagValue)
		return nil
	}
	if _, ok := store.Timezone(); ok {
		return nil
	}

	choice := ""
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		fmt.Printf("Timezone [%s]: ", store.HostTimezone())
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		choice = strings.TrimSpace(line)
	}
	if choice == "" {
		choice = store.HostTimezone()
	}
	if err := store.SaveTimezone(choice); err != nil {
		return fmt.Errorf("saving timezone: %w", err)
	}
	fmt.Printf("Timezone set to %s\n", choice)
	return nil
}
