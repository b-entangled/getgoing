package pkce

import (
	"strings"
	"testing"
)

// The example pair published in RFC 7636 appendix B.
func TestChallengeMatchesTheRFCVector(t *testing.T) {
	const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	const want = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if got := Challenge(verifier); got != want {
		t.Fatalf("Challenge = %q, want %q", got, want)
	}
}

func TestOnlyTheMatchingVerifierRedeems(t *testing.T) {
	v := NewVerifier()
	if !Verify(v, Challenge(v)) {
		t.Error("genuine verifier rejected")
	}
	if Verify(NewVerifier(), Challenge(v)) {
		t.Error("another verifier accepted")
	}
	if Verify(Challenge(v), Challenge(v)) {
		t.Error("the challenge itself redeemed the code")
	}
}

func TestMalformedVerifiersAreRejected(t *testing.T) {
	for _, v := range []string{"", strings.Repeat("a", 42), strings.Repeat("a", 129), strings.Repeat("a", 42) + "!"} {
		if Verify(v, Challenge(v)) {
			t.Errorf("accepted %q", v)
		}
	}
}

func TestVerifiersAreFresh(t *testing.T) {
	a, b := NewVerifier(), NewVerifier()
	if a == b || len(a) != 43 {
		t.Errorf("verifiers %q and %q", a, b)
	}
}
