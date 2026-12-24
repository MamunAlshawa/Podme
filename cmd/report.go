package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/logging"
	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/spf13/cobra"
)

var reportLines int
var reportOut string

var reportCmd = &cobra.Command{
	Use:   "report",
	Short: "Write a diagnostic report for a problem report",
	Long: `Collect the PodmeCli version, host configuration, installed app names and
recent PodmeCli log lines into one text report for a GitHub issue. Known
secrets are redacted, but always review the report before sharing it.`,
	Example: `  podmecli report
  podmecli report --out ~/podme-report.txt
  podmecli report --lines 500`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if reportLines < 0 {
			return fmt.Errorf("--lines must be 0 or greater")
		}
		if reportLines > 2000 {
			reportLines = 2000
		}
		report := buildReport(cmd.Context())
		if reportOut == "" {
			fmt.Print(report)
			return nil
		}
		if err := writeReportFile(reportOut, report); err != nil {
			return fmt.Errorf("writing %s: %w", reportOut, err)
		}
		fmt.Printf("Report written to %s\n", reportOut)
		return nil
	},
}

func writeReportFile(path, report string) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".podme-report-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err = tmp.WriteString(report); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		return err
	}
	return nil
}

func buildReport(ctx context.Context) string {
	var b strings.Builder
	version := store.CurrentVersion()
	fmt.Fprintln(&b, "PodmeCli diagnostic report")
	fmt.Fprintf(&b, "Generated: %s\n", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "Version: %s\n", version.Version)
	if version.Prerelease != "" {
		fmt.Fprintf(&b, "Prerelease: %s\n", version.Prerelease)
	}
	fmt.Fprintf(&b, "Go: %s\n", runtime.Version())
	fmt.Fprintf(&b, "OS/Arch: %s/%s\n\n", runtime.GOOS, runtime.GOARCH)

	b.WriteString("Configuration:\n")
	if domain, ok := store.Domain(); ok {
		fmt.Fprintf(&b, "  domain: %s\n", domain)
	} else {
		b.WriteString("  domain: (not set)\n")
	}
	if timezone, ok := store.Timezone(); ok {
		fmt.Fprintf(&b, "  timezone: %s\n", timezone)
	} else {
		fmt.Fprintf(&b, "  timezone: %s (host default)\n", store.HostTimezone())
	}
	if tls, err := store.TLSMode(); err == nil {
		fmt.Fprintf(&b, "  tls: %s\n", tls)
	}
	if scheme, err := store.PublicScheme(); err == nil {
		fmt.Fprintf(&b, "  scheme: %s\n", scheme)
	}
	if bind, err := store.CaddyBind(); err == nil {
		fmt.Fprintf(&b, "  bind: %s\n", bind)
	}
	if passwordSet, err := store.PasswordSet(); err == nil {
		fmt.Fprintf(&b, "  ui password set: %t\n", passwordSet)
	}

	installed, err := store.InstalledAppNames()
	if err != nil {
		fmt.Fprintf(&b, "\nInstalled apps: error: %v\n", err)
	} else {
		names := make([]string, 0, len(installed))
		for name := range installed {
			names = append(names, name)
		}
		slices.Sort(names)
		if len(names) == 0 {
			b.WriteString("\nInstalled apps: none\n")
		} else {
			fmt.Fprintf(&b, "\nInstalled apps: %s\n", strings.Join(names, ", "))
		}
	}

	if leftovers, err := store.FindRollbackLeftovers(ctx); err != nil {
		fmt.Fprintf(&b, "\nLeftover rollback volumes: error: %v\n", err)
	} else if len(leftovers) > 0 {
		b.WriteString("\nLeftover rollback volumes from interrupted imports:\n")
		for _, item := range leftovers {
			if item.Destination != "" {
				fmt.Fprintf(&b, "  %s (old copy of %s)\n", item.Volume, item.Destination)
			} else {
				fmt.Fprintf(&b, "  %s\n", item.Volume)
			}
		}
	}

	logPath, err := logging.LogPath()
	if err != nil {
		fmt.Fprintf(&b, "\nLog file: unavailable: %v\n", err)
	} else {
		fmt.Fprintf(&b, "\nLog file: %s\n", logPath)
		lines, err := logging.Tail(logPath, reportLines)
		switch {
		case errors.Is(err, os.ErrNotExist):
			fmt.Fprintf(&b, "No log file at %s\n", logPath)
		case err != nil:
			fmt.Fprintf(&b, "Could not read log file: %v\n", err)
		case len(lines) == 0:
			b.WriteString("Log file is empty\n")
		default:
			fmt.Fprintf(&b, "--- recent logs (last %d lines) ---\n", len(lines))
			for _, line := range lines {
				b.WriteString(line)
				b.WriteByte('\n')
			}
		}
	}
	b.WriteString("\nReview this report for hostnames, paths or private data before posting.\n")
	return store.RedactSensitive(b.String())
}
