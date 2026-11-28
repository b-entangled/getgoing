package password

import (
	"errors"
	"strings"
	"testing"
)

// a low cost keeps the tests fast; production uses DefaultIterations
var fast = Hasher{Iterations: 1000}

const pw = "correct horse battery staple"

func TestHashIsSaltedAndVerifies(t *testing.T) {
	a, err := fast.Hash(pw)
	if err != nil {
		t.Fatal(err)
	}
	b, err := fast.Hash(pw)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Error("two hashes of one password are identical: salt is not random")
	}
	if strings.Contains(a, pw) {
		t.Error("stored value contains the password")
	}
	if ok, _, err := fast.Check(pw, a); !ok || err != nil {
		t.Errorf("Check = %v, %v", ok, err)
	}
	if ok, _, _ := fast.Check(pw+"!", a); ok {
		t.Error("wrong password accepted")
	}
}

func TestRaisingTheCostFlagsOldHashesAfterSuccessOnly(t *testing.T) {
	old, err := fast.Hash(pw)
	if err != nil {
		t.Fatal(err)
	}
	stronger := Hasher{Iterations: 2000}
	if ok, rehash, _ := stronger.Check(pw, old); !ok || !rehash {
		t.Errorf("ok=%v rehash=%v, want true true", ok, rehash)
	}
	if _, rehash, _ := stronger.Check("wrong password entirely", old); rehash {
		t.Error("a failed check asked for a rehash")
	}
}

func TestLengthIsTheOnlyPolicy(t *testing.T) {
	if _, err := fast.Hash(strings.Repeat("a", MinLength-1)); !errors.Is(err, ErrWeak) {
		t.Errorf("short password: %v", err)
	}
	if _, err := fast.Hash(strings.Repeat("a", maxBytes+1)); !errors.Is(err, ErrWeak) {
		t.Errorf("huge password: %v", err)
	}
	if _, err := fast.Hash("all lower case words only"); err != nil {
		t.Errorf("composition rule imposed: %v", err)
	}
}

func TestHostileStoredValuesAreRejected(t *testing.T) {
	for _, stored := range []string{
		"", "plaintext", "pbkdf2-sha256$0$AAAA$AAAA",
		"pbkdf2-sha256$999999999$AAAAAAAAAAAAAAAAAAAAAA$AAAA",
		"md5$1$AAAA$AAAA", "pbkdf2-sha256$1000$!!$??",
	} {
		if _, _, err := fast.Check(pw, stored); !errors.Is(err, ErrMalformed) {
			t.Errorf("%q: err = %v", stored, err)
		}
	}
}
