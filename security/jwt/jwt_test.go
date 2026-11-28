package jwt

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"
)

var now = time.Unix(1_800_000_000, 0)

func setup(t *testing.T) (ed25519.PrivateKey, Verifier, Claims) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	v := Verifier{
		Issuer: "https://auth.example.test", Audience: "orders-api", Type: AccessTokenType,
		Keys: map[string]ed25519.PublicKey{"k1": pub}, Now: func() time.Time { return now },
	}
	c := Claims{
		Issuer: v.Issuer, Subject: "user-1", Audience: Audience{"orders-api"},
		ExpiresAt: now.Add(5 * time.Minute).Unix(), Scope: "orders:read orders:write",
	}
	return priv, v, c
}

func sign(t *testing.T, key ed25519.PrivateKey, kid, typ string, c Claims) string {
	t.Helper()
	tok, err := Sign(key, kid, typ, c)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestValidTokenYieldsItsClaims(t *testing.T) {
	key, v, c := setup(t)
	got, err := v.Verify(sign(t, key, "k1", AccessTokenType, c))
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != "user-1" || !got.HasScope("orders:read") || got.HasScope("orders") {
		t.Errorf("claims = %+v", got)
	}
}

func TestEveryClaimCheckIsEnforced(t *testing.T) {
	key, v, base := setup(t)
	for name, mutate := range map[string]func(*Claims){
		"other issuer":   func(c *Claims) { c.Issuer = "https://evil.example.test" },
		"other audience": func(c *Claims) { c.Audience = Audience{"billing-api"} },
		"no audience":    func(c *Claims) { c.Audience = nil },
		"no subject":     func(c *Claims) { c.Subject = "" },
		"no expiry":      func(c *Claims) { c.ExpiresAt = 0 },
		"expired":        func(c *Claims) { c.ExpiresAt = now.Unix() },
		"not yet valid":  func(c *Claims) { c.NotBefore = now.Add(time.Minute).Unix() },
	} {
		c := base
		mutate(&c)
		if _, err := v.Verify(sign(t, key, "k1", AccessTokenType, c)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestForgedAndMisusedTokensAreRejected(t *testing.T) {
	key, v, c := setup(t)
	good := sign(t, key, "k1", AccessTokenType, c)
	parts := strings.Split(good, ".")
	_, attacker, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enc := func(s string) string { return b64.EncodeToString([]byte(s)) }
	for name, token := range map[string]string{
		"alg none":         enc(`{"alg":"none","typ":"at+jwt","kid":"k1"}`) + "." + parts[1] + ".",
		"alg confusion":    enc(`{"alg":"HS256","typ":"at+jwt","kid":"k1"}`) + "." + parts[1] + "." + parts[2],
		"tampered claims":  parts[0] + "." + enc(`{"sub":"admin"}`) + "." + parts[2],
		"attacker key":     sign(t, attacker, "k1", AccessTokenType, c),
		"unknown kid":      sign(t, key, "k2", AccessTokenType, c),
		"wrong token type": sign(t, key, "k1", "JWT", c),
		"two segments":     parts[0] + "." + parts[1],
		"oversized":        good + strings.Repeat("a", maxLength),
		"empty":            "",
	} {
		if _, err := v.Verify(token); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestUnconfiguredVerifierRejectsEverything(t *testing.T) {
	key, v, c := setup(t)
	v.Audience = ""
	c.Audience = Audience{""}
	if _, err := v.Verify(sign(t, key, "k1", AccessTokenType, c)); err == nil {
		t.Error("verifier without an audience accepted a token")
	}
}

func TestLeewayToleratesSmallClockSkew(t *testing.T) {
	key, v, c := setup(t)
	c.ExpiresAt = now.Add(-10 * time.Second).Unix()
	v.Leeway = 30 * time.Second
	if _, err := v.Verify(sign(t, key, "k1", AccessTokenType, c)); err != nil {
		t.Errorf("within leeway: %v", err)
	}
}
