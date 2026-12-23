package cmd

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/logging"
	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/spf13/cobra"
)

var logLevelName = "info"

var verbose bool

var fileLog *slog.Logger
var closeLog func()

var rootCmd = &cobra.Command{
	Use:   "podmecli",
	Short: "A CLI tool for managing local containerized applications",
	Long: `PodmeCli is a standalone CLI tool for managing local containerized applications
using a git-backed app store. Apps are installed as user systemd units backed
by podman quadlet files, configured with a shared domain.`,
	Example: `  podmecli install ghost
  podmecli config set-domain example.com
  podmecli backup export`,
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		consoleLevel := slog.LevelInfo
		if verbose {
			consoleLevel = slog.LevelDebug
		} else {
			_ = consoleLevel.UnmarshalText([]byte(logLevelName))
		}
		loggers := logging.New(consoleLevel, cmd.CommandPath(), store.CurrentVersion().Version)
		if loggers.Err != nil {
			fmt.Fprintf(os.Stderr, "warning: file logging disabled: %v\n", loggers.Err)
		}
		slog.SetDefault(loggers.Logger)
		fileLog = loggers.File
		closeLog = loggers.Close
		slog.Debug("command started")
	},
	SilenceUsage:  true,
	SilenceErrors: true,
}

func Execute() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	start := time.Now()
	err := rootCmd.ExecuteContext(ctx)
	if fileLog != nil {
		if err != nil {
			fileLog.Error("command failed",
				slog.String("error", err.Error()),
				slog.Duration("duration", time.Since(start)))
		} else {
			fileLog.Info("command completed", slog.Duration("duration", time.Since(start)))
		}
	}
	if closeLog != nil {
		closeLog()
		closeLog = nil
		fileLog = nil
	}
	return err
}
