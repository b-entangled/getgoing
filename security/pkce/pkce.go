// Package pkce implements Proof Key for Code Exchange (RFC 7636), which
// binds an OAuth authorization code to the client instance that asked
// for it. An attacker who steals the code cannot redeem it without the
// verifier, which never travels through the browser redirect.
//
// Design decisions made explicit here:
//
//   - Only the S256 method exists. The "plain" method sends the verifier
//     itself in the front channel and protects against much less.
//   - Verifiers come from crypto/rand with 256 bits of entropy.
//   - The comparison runs in constant time.
package pkce

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
)

// Method is the code_challenge_method this package supports.
const Method = "S256"

// NewVerifier returns a fresh 43-character code_verifier.
func NewVerifier() string {
	b := make([]byte, 32)
	rand.Read(b) // never returns an error since Go 1.24
	return base64.RawURLEncoding.EncodeToString(b)
}

// Challenge derives the code_challenge sent with the authorization
// request.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Verify is the authorization server's check at the token endpoint.
func Verify(verifier, challenge string) bool {
	if !wellFormed(verifier) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(Challenge(verifier)), []byte(challenge)) == 1
}

// wellFormed applies the length and alphabet rules of RFC 7636 §4.1.
func wellFormed(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for _, c := range []byte(v) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '.', c == '_', c == '~':
		default:
			return false
		}
	}
	return true
}
