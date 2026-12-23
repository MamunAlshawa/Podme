package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type commandOptions struct {
	stdin   io.Reader
	env     []string
	secrets []string
}

// maxCommandOutput caps buffered command output so a noisy container or
// command cannot exhaust the CLI/server memory.
const maxCommandOutput = 8 << 20

type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
			b.truncated = true
		} else {
			_, _ = b.buf.Write(p)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := b.buf.String()
	if b.truncated {
		text += "\n[output truncated]"
	}
	return text
}

func run(ctx context.Context, timeout time.Duration, args ...string) error {
	_, err := runWithOptions(ctx, timeout, commandOptions{}, args...)
	return err
}

type CmdError struct {
	Args    []string
	Output  string
	Timeout time.Duration
	Err     error
}

func (e *CmdError) Error() string {
	cmdLine := strings.Join(e.Args, " ")
	switch {
	case e.Timeout > 0:
		return fmt.Sprintf("%s: timed out (%s)", cmdLine, e.Timeout)
	case e.Output != "":
		return fmt.Sprintf("%s: %s | %s", cmdLine, e.Err, e.Output)
	default:
		return fmt.Sprintf("%s: %s", cmdLine, e.Err)
	}
}

// Brief describes the failure without the command's output, which can carry
// host paths: the program, its subcommand and why it stopped.
func (e *CmdError) Brief() string {
	command := e.Args[0]
	if len(e.Args) > 1 {
		command += " " + e.Args[1]
	}
	if e.Timeout > 0 {
		return command + ": timed out"
	}
	return command + ": " + e.Err.Error()
}

func (e *CmdError) Unwrap() error { return e.Err }

func runOut(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	return runWithOptions(ctx, timeout, commandOptions{}, args...)
}

func runWithOptions(ctx context.Context, timeout time.Duration, opts commandOptions, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	if opts.stdin != nil {
		cmd.Stdin = opts.stdin
	}
	if len(opts.env) > 0 {
		cmd.Env = append(os.Environ(), opts.env...)
	}
	out := &limitedBuffer{limit: maxCommandOutput}
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()
	data := []byte(out.String())
	if err == nil {
		return data, nil
	}
	if ctx.Err() == context.DeadlineExceeded {
		return data, &CmdError{
			Args:    redactArgs(args, opts.secrets),
			Timeout: timeout,
			Err:     context.DeadlineExceeded,
		}
	}
	return data, &CmdError{
		Args:   redactArgs(args, opts.secrets),
		Output: redactText(strings.TrimSpace(string(data)), opts.secrets),
		Err:    err,
	}
}

func redactArgs(args, secrets []string) []string {
	out := make([]string, len(args))
	for i, arg := range args {
		out[i] = redactText(arg, secrets)
	}
	return out
}

// redactText removes known secret values from diagnostics before they reach
// errors, CLI output, or logs.
func redactText(text string, secrets []string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	ordered := append([]string(nil), secrets...)
	slices.SortFunc(ordered, func(a, b string) int {
		return len(b) - len(a)
	})
	for _, secret := range ordered {
		if secret == "" {
			continue
		}
		text = strings.ReplaceAll(text, secret, "[REDACTED]")
	}
	return text
}

func runTo(ctx context.Context, timeout time.Duration, stdout, stderr io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &CmdError{Args: args, Timeout: timeout, Err: context.DeadlineExceeded}
		}
		return &CmdError{Args: args, Err: err}
	}
	return nil
}

func runStream(ctx context.Context, timeout time.Duration, args ...string) error {
	return runTo(ctx, timeout, os.Stdout, os.Stderr, args...)
}

func lookPodlet() (string, error) {
	if podlet, err := exec.LookPath("podlet"); err == nil {
		return podlet, nil
	}
	// A user unit can start with a minimal PATH, so check the places the
	// installer writes to before giving up.
	home, _ := os.UserHomeDir()
	for _, dir := range []string{filepath.Join(home, ".local/bin"), "/usr/local/bin", "/usr/bin"} {
		candidate := filepath.Join(dir, "podlet")
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("podlet binary not found: install from https://github.com/containers/podlet/releases")
}

func daemonReload(ctx context.Context) error {
	return run(ctx, 30*time.Second, "systemctl", "--user", "daemon-reload")
}
