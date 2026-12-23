package store

import (
	"errors"
	"fmt"
	"regexp"
)

type AppServiceStatus struct {
	ActiveState string
	SubState    string
}

type AppError struct {
	App string
	Err error
}

// ErrNotInstalled marks an app that has no units on this host. The web API
// maps it to 404.
var ErrNotInstalled = errors.New("is not installed")

// ValidationError marks user input that the web API maps to 400.
type ValidationError struct {
	Err error
}

func (e *ValidationError) Error() string { return e.Err.Error() }
func (e *ValidationError) Unwrap() error { return e.Err }

func invalid(err error) error {
	if err == nil {
		return nil
	}
	var validation *ValidationError
	if errors.As(err, &validation) {
		return err
	}
	return &ValidationError{Err: err}
}

// notInstalled is the error every missing-app path returns.
func notInstalled(app string) error {
	return fmt.Errorf("%w (run 'podmecli install %s')", ErrNotInstalled, app)
}

var (
	envPlaceholder        = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
	unresolvedPlaceholder = regexp.MustCompile(`\$\{[^}]+\}`)
)

func appErr(app string, err error) error {
	if err == nil {
		return nil
	}
	var attributed *AppError
	if errors.As(err, &attributed) {
		return err
	}
	return &AppError{App: app, Err: err}
}

func (e *AppError) Error() string { return e.App + ": " + e.Err.Error() }

func (e *AppError) Unwrap() error { return e.Err }
