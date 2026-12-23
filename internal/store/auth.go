package store

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const authFileName = "auth.json"

// SessionTTL is how long a browser stays signed in. Sessions are stateless
// cookies, so a restart of the server does not sign anyone out.
const SessionTTL = 7 * 24 * time.Hour

// ErrPasswordSet is returned when a password already exists.
var ErrPasswordSet = errors.New("a password is already set")

// ErrWeakPassword is returned for passwords shorter than the minimum.
var ErrWeakPassword = errors.New("password must be at least 8 characters")

type authFile struct {
	Hash string `json:"hash"`
	// Secret signs session cookies. Rotating it invalidates every session.
	Secret string `json:"secret"`
}

func authPath() (string, error) {
	return configPathFor(authFileName)
}

func loadAuth() (*authFile, error) {
	path, err := authPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &authFile{}, nil
		}
		return nil, err
	}
	var auth authFile
	if err := json.Unmarshal(data, &auth); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return &auth, nil
}

// PasswordSet reports whether the user has chosen a password. There is no
// HTTP first-run setup; the CLI installs or prompts for the initial password.
func PasswordSet() (bool, error) {
	auth, err := loadAuth()
	if err != nil {
		return false, err
	}
	return auth.Hash != "", nil
}

// SetPassword stores a bcrypt hash and a fresh session secret. The secret
// rotation signs out every browser that still holds a cookie. It runs under the
// store lock and writes via temp+rename, like the config.
func SetPassword(password string) error {
	if len(password) < 8 {
		return ErrWeakPassword
	}
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	auth, err := loadAuth()
	if err != nil {
		return err
	}
	if auth.Hash != "" {
		return ErrPasswordSet
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}

	updated := authFile{Hash: string(hash), Secret: base64.RawURLEncoding.EncodeToString(secret)}
	data, err := json.MarshalIndent(updated, "", "  ") //nolint:gosec // random HMAC key, written to a 0600 file
	if err != nil {
		return err
	}
	path, err := authPath()
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, filePerm)
}

// CheckPassword compares a candidate against the stored bcrypt hash. A missing
// password never matches.
func CheckPassword(password string) (bool, error) {
	auth, err := loadAuth()
	if err != nil || auth.Hash == "" {
		return false, err
	}
	return bcrypt.CompareHashAndPassword([]byte(auth.Hash), []byte(password)) == nil, nil
}

// IssueSession returns a cookie value of the form "<expiry>.<signature>". It is
// verified without server-side state, so sessions survive a restart.
func IssueSession(now time.Time) (string, error) {
	auth, err := loadAuth()
	if err != nil {
		return "", err
	}
	if auth.Secret == "" {
		return "", errors.New("no password is set")
	}
	payload := strconv.FormatInt(now.Add(SessionTTL).Unix(), 10)
	return payload + "." + base64.RawURLEncoding.EncodeToString(signSession(auth.Secret, payload)), nil
}

// SessionValid reports whether token was issued by this installation and has
// not expired.
func SessionValid(token string, now time.Time) bool {
	payload, encoded, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	expiry, err := strconv.ParseInt(payload, 10, 64)
	if err != nil || now.Unix() >= expiry {
		return false
	}
	auth, err := loadAuth()
	if err != nil || auth.Secret == "" {
		return false
	}
	signature, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	return hmac.Equal(signature, signSession(auth.Secret, payload))
}

func signSession(secret, payload string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}
