// Package envtoken defines the @ tokens a store podme-app.json Env map can
// use. storegen validates them when the store is generated and store resolves
// them when an app is installed, so both share one definition.
package envtoken

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
)

// Generators are the secret formats @generate:<name> produces.
var Generators = []string{"base64-32", "base64-raw-32", "base32", "hex32", "hex64", "hex128", "password"}

// StackFields are the values @stack:<service>.<field> resolves to.
var StackFields = []string{"host", "port", "database", "database2", "user", "password", "url", "authsource"}

// Kind says what a token derives its value from.
type Kind int

const (
	// Plain is a value without a token; it is used as it is.
	Plain Kind = iota
	// Domain is the app's host name.
	Domain
	// URL is the app's public address.
	URL
	// Generate is a secret, generated once and then saved.
	Generate
	// Stack is a value from a shared service the app depends on.
	Stack
)

// Token is a parsed env token.
type Token struct {
	Kind      Kind
	Generator string // Generate: which secret format
	Service   string // Stack: the shared service's store name
	Field     string // Stack: which of StackFields
	Suffix    string // URL: optional path appended to the public address
}

// Parse classifies an env value. A value that does not start with @ is Plain.
// An unknown token is an error, so a typo fails when the store is generated
// rather than inside a running app.
func Parse(value string) (Token, error) {
	if !strings.HasPrefix(value, "@") {
		return Token{Kind: Plain}, nil
	}
	switch {
	case value == "@domain":
		return Token{Kind: Domain}, nil
	case value == "@url":
		return Token{Kind: URL}, nil
	case strings.HasPrefix(value, "@url/"):
		suffix := strings.TrimPrefix(value, "@url")
		if strings.ContainsAny(suffix, " \t\r\n") {
			return Token{}, fmt.Errorf("url suffix contains whitespace")
		}
		return Token{Kind: URL, Suffix: suffix}, nil
	case strings.HasPrefix(value, "@generate:"):
		generator := strings.TrimPrefix(value, "@generate:")
		if !slices.Contains(Generators, generator) {
			return Token{}, fmt.Errorf("unknown generator")
		}
		return Token{Kind: Generate, Generator: generator}, nil
	case strings.HasPrefix(value, "@stack:"):
		service, field, ok := strings.Cut(strings.TrimPrefix(value, "@stack:"), ".")
		if !ok || !slices.Contains(StackFields, field) {
			return Token{}, fmt.Errorf("stack token must look like @stack:<service>.<field>")
		}
		return Token{Kind: Stack, Service: service, Field: field}, nil
	}
	return Token{}, fmt.Errorf("unknown token")
}

// NewSecret returns a new secret in the named format.
func NewSecret(generator string) (string, error) {
	switch generator {
	case "base64-32":
		raw, err := randomBytes(32)
		if err != nil {
			return "", err
		}
		return "base64:" + base64.StdEncoding.EncodeToString(raw), nil
	case "hex32":
		raw, err := randomBytes(16)
		if err != nil {
			return "", err
		}
		return hex.EncodeToString(raw), nil
	case "hex64":
		raw, err := randomBytes(32)
		if err != nil {
			return "", err
		}
		return hex.EncodeToString(raw), nil
	case "hex128":
		raw, err := randomBytes(64)
		if err != nil {
			return "", err
		}
		return hex.EncodeToString(raw), nil
	case "base64-raw-32":
		raw, err := randomBytes(32)
		if err != nil {
			return "", err
		}
		return base64.StdEncoding.EncodeToString(raw), nil
	case "base32":
		raw, err := randomBytes(20)
		if err != nil {
			return "", err
		}
		return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), nil
	case "password":
		// Letters and digits only: the result is safe in YAML, SQL and URLs.
		const alphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
		b := make([]byte, 24)
		max := big.NewInt(int64(len(alphabet)))
		for i := range b {
			v, err := rand.Int(rand.Reader, max)
			if err != nil {
				return "", err
			}
			b[i] = alphabet[v.Int64()]
		}
		return string(b), nil
	}
	return "", fmt.Errorf("unknown generator %q", generator)
}

var generatedPassword = regexp.MustCompile(`^[A-Za-z0-9]{24}$`)

// ValidGenerated reports whether value has the exact format NewSecret
// produces for generator. Restore validation uses it to keep generated app
// secrets from being replaced by arbitrary values.
func ValidGenerated(generator, value string) bool {
	switch generator {
	case "password":
		return generatedPassword.MatchString(value)
	case "hex32":
		return decodeHexLen(value, 16)
	case "hex64":
		return decodeHexLen(value, 32)
	case "hex128":
		return decodeHexLen(value, 64)
	case "base64-32":
		if !strings.HasPrefix(value, "base64:") {
			return false
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "base64:"))
		return err == nil && len(raw) == 32
	case "base64-raw-32":
		raw, err := base64.StdEncoding.DecodeString(value)
		return err == nil && len(raw) == 32
	case "base32":
		raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(value)
		return err == nil && len(raw) == 20
	}
	return false
}

func decodeHexLen(value string, want int) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == want
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}
