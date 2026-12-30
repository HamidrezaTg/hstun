// Package web is the hsub web panel: a login, a JSON API under a secret path prefix, and the page that uses it.
package web

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// pbkdf2Iterations is the work factor of the stored password hash (OWASP 2023: 600000 for PBKDF2-HMAC-SHA256); minIterations is the
// least a stored record may carry. Tests lower both so they do not spend minutes hashing.
var (
	pbkdf2Iterations = 600000
	minIterations    = 100000
)

// Auth is the admin account in auth_file: one user name and a salted PBKDF2 hash of the password.
type Auth struct {
	User    string `json:"user"`
	Salt    string `json:"salt"`
	Hash    string `json:"hash"`
	Iter    int    `json:"iter"`
	Updated int64  `json:"updated"`
}

// MinPassword is the shortest password the panel accepts.
const MinPassword = 10

// NewAuth makes the record for a user name and password.
func NewAuth(user, password string, now time.Time) (*Auth, error) {
	if err := checkUser(user); err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(password) < MinPassword {
		return nil, fmt.Errorf("the password must have at least %d characters", MinPassword)
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	h, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, 32)
	if err != nil {
		return nil, err
	}
	return &Auth{User: user, Salt: base64.RawStdEncoding.EncodeToString(salt), Hash: base64.RawStdEncoding.EncodeToString(h), Iter: pbkdf2Iterations, Updated: now.Unix()}, nil
}

func checkUser(u string) error {
	if len(u) < 1 || len(u) > 32 || strings.ContainsAny(u, " \t\r\n\x00:/\\") {
		return errors.New("the user name is 1-32 characters without spaces, colons or slashes")
	}
	return nil
}

// Check reports whether user and password match. It always does the full hash work, so the time does not tell a wrong user name from a
// wrong password.
func (a *Auth) Check(user, password string) bool {
	salt, err1 := base64.RawStdEncoding.DecodeString(a.Salt)
	want, err2 := base64.RawStdEncoding.DecodeString(a.Hash)
	iter := a.Iter
	if err1 != nil || err2 != nil || iter < minIterations {
		salt, want, iter = make([]byte, 16), make([]byte, 32), pbkdf2Iterations
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	if err != nil {
		return false
	}
	okPass := subtle.ConstantTimeCompare(got, want) == 1
	okUser := subtle.ConstantTimeCompare([]byte(user), []byte(a.User)) == 1
	return okPass && okUser
}

// ReadAuth loads auth_file. A missing file means no login is possible (the panel answers every request with the decoy).
func ReadAuth(path string) (*Auth, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var a Auth
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if a.User == "" || a.Hash == "" || a.Salt == "" {
		return nil, fmt.Errorf("%s is incomplete", path)
	}
	return &a, nil
}

// WriteAuth replaces auth_file atomically with mode 0600.
func WriteAuth(path string, a *Auth) error {
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".auth-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// RandomPassword returns a password of 20 URL-safe characters (about 120 bits).
func RandomPassword() (string, error) {
	b := make([]byte, 15)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// session is one logged-in browser.
type session struct {
	user    string
	csrf    string
	created time.Time
	expires time.Time
}
