package webhook

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/b-entangled/projects/learnings/sdesign/clock"
)

var (
	current = bytes.Repeat([]byte("c"), 32)
	retired = bytes.Repeat([]byte("r"), 32)
	start   = time.Unix(1_800_000_000, 0)
)

func setup() (Verifier, *clock.Manual, Message) {
	clk := clock.NewManual(start)
	v := Verifier{Secrets: [][]byte{current, retired}, Tolerance: 5 * time.Minute, Clock: clk}
	return v, clk, Message{ID: "evt_1", Timestamp: start, Body: []byte(`{"paid":true}`)}
}

func TestGenuineMessagesVerifyUnderEitherActiveSecret(t *testing.T) {
	v, _, m := setup()
	for _, secret := range [][]byte{current, retired} {
		if err := v.Verify(m, Sign(secret, m)); err != nil {
			t.Errorf("Verify: %v", err)
		}
	}
}

func TestAnyChangeBreaksTheSignature(t *testing.T) {
	v, _, m := setup()
	sig := Sign(current, m)
	for name, mutate := range map[string]func(*Message){
		"body":      func(m *Message) { m.Body = []byte(`{"paid": true}`) }, // one space
		"id":        func(m *Message) { m.ID = "evt_2" },
		"timestamp": func(m *Message) { m.Timestamp = m.Timestamp.Add(time.Second) },
	} {
		changed := m
		mutate(&changed)
		if err := v.Verify(changed, sig); !errors.Is(err, ErrSignature) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for _, bad := range []string{"", "zz", Sign(bytes.Repeat([]byte("x"), 32), m)} {
		if err := v.Verify(m, bad); !errors.Is(err, ErrSignature) {
			t.Errorf("signature %q: err = %v", bad, err)
		}
	}
}

func TestOldAndFutureMessagesAreStale(t *testing.T) {
	v, clk, m := setup()
	sig := Sign(current, m)
	clk.Advance(5*time.Minute + time.Second)
	if err := v.Verify(m, sig); !errors.Is(err, ErrStale) {
		t.Errorf("old: %v", err)
	}
	future := m
	future.Timestamp = start.Add(time.Hour)
	if err := v.Verify(future, Sign(current, future)); !errors.Is(err, ErrStale) {
		t.Errorf("future: %v", err)
	}
}

func TestWeakSecretsNeverVerify(t *testing.T) {
	v, _, m := setup()
	v.Secrets = [][]byte{nil, []byte("short")}
	for _, secret := range v.Secrets {
		if err := v.Verify(m, Sign(secret, m)); err == nil {
			t.Error("weak secret accepted")
		}
	}
}
