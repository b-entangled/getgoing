// Package jwt is a deliberately narrow JSON Web Token verifier that
// shows which checks a token needs before any claim in it may be
// believed. Production code should use a maintained library; the point
// here is to see what that library must be configured to enforce.
//
// Design decisions made explicit here:
//
//   - One algorithm, chosen by the verifier. Only EdDSA (Ed25519) is
//     accepted. The token's "alg" header is compared with it and never
//     used to pick an algorithm, which closes "alg":"none" and
//     public-key-as-HMAC-secret confusion.
//   - Keys come from the verifier's own set, selected by "kid". Keys or
//     key URLs embedded in a token are never used.
//   - Every token must name its issuer, audience, subject and expiry.
//     A token for another audience is rejected even though its
//     signature is perfect.
//   - The "typ" header must be the expected one, so a token minted for
//     one purpose cannot be replayed as another.
//   - The signature is verified before the claims are parsed.
//   - A valid token proves who issued it and for whom. It does not
//     prove it was not stolen or revoked, and it authorizes nothing by
//     itself.
package jwt

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// AccessTokenType is the "typ" of a JWT access token (RFC 9068).
const AccessTokenType = "at+jwt"

// ErrInvalid wraps every verification failure. Show callers only a
// generic message; log the detail.
var ErrInvalid = errors.New("jwt: invalid token")

// maxLength bounds the work an unauthenticated caller can cause.
const maxLength = 8 << 10

// Audience accepts the string or array forms of "aud".
type Audience []string

// UnmarshalJSON implements json.Unmarshaler.
func (a *Audience) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*a = Audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

// Claims are the registered claims this package checks, plus scope.
type Claims struct {
	Issuer    string   `json:"iss"`
	Subject   string   `json:"sub"`
	Audience  Audience `json:"aud"`
	ExpiresAt int64    `json:"exp"`
	NotBefore int64    `json:"nbf,omitempty"`
	IssuedAt  int64    `json:"iat,omitempty"`
	Scope     string   `json:"scope,omitempty"`
}

// HasScope reports whether the space-separated scope list contains s.
func (c Claims) HasScope(s string) bool {
	return slices.Contains(strings.Fields(c.Scope), s)
}

type header struct {
	Algorithm string   `json:"alg"`
	Type      string   `json:"typ"`
	KeyID     string   `json:"kid"`
	Critical  []string `json:"crit,omitempty"`
}

var b64 = base64.RawURLEncoding.Strict()

// Sign issues a token. It exists so the tests and examples can create
// them; an authorization server owns this in a real system.
func Sign(key ed25519.PrivateKey, kid, typ string, claims Claims) (string, error) {
	h, err := json.Marshal(header{Algorithm: "EdDSA", Type: typ, KeyID: kid})
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := b64.EncodeToString(h) + "." + b64.EncodeToString(c)
	return input + "." + b64.EncodeToString(ed25519.Sign(key, []byte(input))), nil
}

// Verifier holds everything the relying service decides for itself.
type Verifier struct {
	Issuer   string
	Audience string
	Type     string
	Keys     map[string]ed25519.PublicKey // by kid
	Leeway   time.Duration                // tolerated clock skew
	Now      func() time.Time             // nil means time.Now
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func decode(segment string, into any) error {
	raw, err := b64.DecodeString(segment)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	return dec.Decode(into)
}

// Verify returns the claims only if every check passes.
func (v Verifier) Verify(token string) (Claims, error) {
	var none Claims
	if v.Issuer == "" || v.Audience == "" || v.Type == "" {
		return none, invalid("verifier is not fully configured")
	}
	if len(token) > maxLength {
		return none, invalid("too long")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return none, invalid("want three segments")
	}
	var h header
	if err := decode(parts[0], &h); err != nil {
		return none, invalid("header: %v", err)
	}
	if h.Algorithm != "EdDSA" {
		return none, invalid("algorithm %q not allowed", h.Algorithm)
	}
	if h.Type != v.Type {
		return none, invalid("type %q, want %q", h.Type, v.Type)
	}
	if len(h.Critical) > 0 {
		return none, invalid("unsupported critical header")
	}
	key, ok := v.Keys[h.KeyID]
	if !ok || len(key) != ed25519.PublicKeySize {
		return none, invalid("unknown key %q", h.KeyID)
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || !ed25519.Verify(key, []byte(parts[0]+"."+parts[1]), sig) {
		return none, invalid("bad signature")
	}

	var c Claims
	if err := decode(parts[1], &c); err != nil {
		return none, invalid("claims: %v", err)
	}
	now := time.Now()
	if v.Now != nil {
		now = v.Now()
	}
	switch {
	case c.Issuer != v.Issuer:
		return none, invalid("wrong issuer")
	case !slices.Contains(c.Audience, v.Audience):
		return none, invalid("wrong audience")
	case c.Subject == "":
		return none, invalid("missing subject")
	case c.ExpiresAt == 0:
		return none, invalid("missing expiry")
	case !now.Before(time.Unix(c.ExpiresAt, 0).Add(v.Leeway)):
		return none, invalid("expired")
	case c.NotBefore != 0 && now.Add(v.Leeway).Before(time.Unix(c.NotBefore, 0)):
		return none, invalid("not yet valid")
	}
	return c, nil
}
