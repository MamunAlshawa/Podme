package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const minUIPasswordLength = 8

func promptf(tty *os.File, format string, args ...any) error {
	_, err := fmt.Fprintf(tty, format, args...)
	return err
}

func promptNewPassword() (string, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", fmt.Errorf("opening the terminal for the password prompt: %w", err)
	}
	defer func() { _ = tty.Close() }()

	for {
		if err := promptf(tty, "Web UI password (at least %d characters): ", minUIPasswordLength); err != nil {
			return "", err
		}
		first, err := term.ReadPassword(int(tty.Fd()))
		if writeErr := promptf(tty, "\n"); err == nil {
			err = writeErr
		}
		if err != nil {
			return "", fmt.Errorf("reading the password: %w", err)
		}
		if len(first) < minUIPasswordLength {
			if err := promptf(tty, "Password must be at least %d characters.\n", minUIPasswordLength); err != nil {
				return "", err
			}
			continue
		}

		if err := promptf(tty, "Confirm password: "); err != nil {
			return "", err
		}
		second, err := term.ReadPassword(int(tty.Fd()))
		if writeErr := promptf(tty, "\n"); err == nil {
			err = writeErr
		}
		if err != nil {
			return "", fmt.Errorf("reading the password confirmation: %w", err)
		}
		if string(first) != string(second) {
			if err := promptf(tty, "Passwords do not match.\n"); err != nil {
				return "", err
			}
			continue
		}
		return string(first), nil
	}
}

func setInitialPassword() error {
	set, err := store.PasswordSet()
	if err != nil {
		return err
	}
	if set {
		return nil
	}
	password, err := promptNewPassword()
	if err != nil {
		return err
	}
	if err := store.SetPassword(password); err != nil {
		if errors.Is(err, store.ErrPasswordSet) {
			return nil
		}
		return err
	}
	return nil
}

var changePasswordCmd = &cobra.Command{
	Use:   "change-password",
	Short: "Change the web UI password and sign out all sessions",
	Long: `Choose a new password for the Podme web UI.

The password is read from the terminal without echo. Changing it rehashes the
password, rotates the session signing secret, and increments the session
version so every existing browser cookie stops working. If you are locked out,
delete ~/.config/podme/auth.json and run 'podmecli config set-password' again.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		set, err := store.PasswordSet()
		if err != nil {
			return err
		}
		if !set {
			return fmt.Errorf("no web UI password is set; run 'podmecli config set-password' first")
		}
		password, err := promptNewPassword()
		if err != nil {
			return err
		}
		if err := store.ChangePassword(password); err != nil {
			return err
		}
		fmt.Println("Web UI password changed. All existing sessions were signed out.")
		return nil
	},
}

var setPasswordCmd = &cobra.Command{
	Use:   "set-password",
	Short: "Set the web UI password",
	Long: `Choose the password for the Podme web UI before the server starts.

The installer runs this before starting podmecli-serve, and podmecli serve prompts
for it when no password is set. The password is read from the terminal without
echo. If a password already exists this command leaves it unchanged.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		set, err := store.PasswordSet()
		if err != nil {
			return err
		}
		if set {
			fmt.Println("Web UI password is already set.")
			return nil
		}
		if err := setInitialPassword(); err != nil {
			return err
		}
		fmt.Println("Web UI password set.")
		return nil
	},
}
