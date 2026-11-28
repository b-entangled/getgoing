// Package password stores and checks passwords with a salted, slow
// hash. It uses PBKDF2-HMAC-SHA256 because that is in the Go standard
// library; where you can take a dependency, prefer the memory-hard
// Argon2id (golang.org/x/crypto/argon2).
//
// Design decisions made explicit here:
//
//   - A random salt per password, so equal passwords hash differently
//     and precomputed tables do not apply.
//   - The cost is stored with the hash, so it can be raised later; Check
//     reports when a stored hash should be upgraded at next login.
//   - Stored costs are bounded, so a corrupted or hostile record cannot
//     make one login consume unlimited CPU.
//   - Comparison is constant time.
//   - Length is limited, never composition: no "one symbol, one digit"
//     rules.
//
// Hashing slows offline guessing after a leak. It does nothing against
// online guessing, which needs rate limits and a second factor.
package password

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultIterations follows the OWASP Password Storage Cheat Sheet
	// figure for PBKDF2-HMAC-SHA256, checked November 2026.
	DefaultIterations = 600_000

	// MinLength is the NIST SP 800-63B-4 minimum for a password used as
	// the only factor.
	MinLength = 15
	maxBytes  = 1024

	scheme    = "pbkdf2-sha256"
	saltBytes = 16
	keyBytes  = 32
	maxStored = 10_000_000
)

var (
	// ErrWeak reports a password outside the length limits.
	ErrWeak = errors.New("password: too short or too long")
	// ErrMalformed reports an unreadable stored hash.
	ErrMalformed = errors.New("password: malformed stored hash")
)

var enc = base64.RawStdEncoding

// Hasher creates and checks hashes at a configured cost.
type Hasher struct{ Iterations int }

// New returns a Hasher with the default cost.
func New() Hasher { return Hasher{Iterations: DefaultIterations} }

// Hash returns "scheme$iterations$salt$key".
func (h Hasher) Hash(pw string) (string, error) {
	if utf8.RuneCountInString(pw) < MinLength || len(pw) > maxBytes {
		return "", ErrWeak
	}
	if h.Iterations < 1 || h.Iterations > maxStored {
		return "", fmt.Errorf("password: iterations %d out of range", h.Iterations)
	}
	salt := make([]byte, saltBytes)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pw, salt, h.Iterations, keyBytes)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s$%d$%s$%s", scheme, h.Iterations,
		enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// Check reports whether pw matches stored and, when it does, whether
// the hash should be recomputed at the current cost.
func (h Hasher) Check(pw, stored string) (ok, rehash bool, err error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != scheme {
		return false, false, ErrMalformed
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 1 || iterations > maxStored {
		return false, false, ErrMalformed
	}
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(salt) < saltBytes || len(want) != keyBytes {
		return false, false, ErrMalformed
	}
	if len(pw) > maxBytes {
		return false, false, nil
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iterations, keyBytes)
	if err != nil {
		return false, false, err
	}
	ok = subtle.ConstantTimeCompare(got, want) == 1
	return ok, ok && iterations < h.Iterations, nil
}
