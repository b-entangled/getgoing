// Package webhook authenticates server-to-server callbacks with an HMAC
// signature — how a receiver knows a request came from the sender it
// shares a secret with, unmodified and recent.
//
// Design decisions made explicit here:
//
//   - The MAC covers the message ID, the timestamp and the exact raw
//     body bytes, each unambiguously delimited. Verify before parsing:
//     re-serialized JSON is a different byte string.
//   - A timestamp window bounds replay, and the caller records message
//     IDs to reject replays inside the window.
//   - Several secrets may be active at once, so they can be rotated
//     without dropping deliveries.
//   - Comparison is constant time (hmac.Equal).
//
// The wire format is this package's own; follow your provider's
// documentation when verifying theirs.
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/b-entangled/projects/learnings/sdesign/clock"
)

var (
	// ErrSignature reports a missing or wrong signature.
	ErrSignature = errors.New("webhook: signature mismatch")
	// ErrStale reports a timestamp outside the accepted window.
	ErrStale = errors.New("webhook: timestamp outside the window")
)

// minSecret is the shortest secret accepted, in bytes.
const minSecret = 32

// Message is what the sender transmits: the ID and timestamp in
// headers, the body as is.
type Message struct {
	ID        string
	Timestamp time.Time
	Body      []byte
}

// Sign returns the hex signature of m under secret.
func Sign(secret []byte, m Message) string {
	mac := hmac.New(sha256.New, secret)
	// Length-prefixing the ID stops ("ab", "1...") and ("a", "b1...")
	// from producing the same input.
	mac.Write([]byte(strconv.Itoa(len(m.ID)) + ":" + m.ID + "." +
		strconv.FormatInt(m.Timestamp.Unix(), 10) + "."))
	mac.Write(m.Body)
	return hex.EncodeToString(mac.Sum(nil))
}

// Verifier checks incoming messages.
type Verifier struct {
	Secrets   [][]byte // current first, then any still being retired
	Tolerance time.Duration
	Clock     clock.Clock // nil means the real clock
}

// Verify accepts m if signature is valid under any active secret and
// the timestamp is within Tolerance of now.
func (v Verifier) Verify(m Message, signature string) error {
	got, err := hex.DecodeString(strings.TrimSpace(signature))
	if err != nil || m.ID == "" {
		return ErrSignature
	}
	matched := false
	for _, secret := range v.Secrets {
		if len(secret) < minSecret {
			continue // refuse weak or empty secrets
		}
		want, _ := hex.DecodeString(Sign(secret, m))
		if hmac.Equal(got, want) {
			matched = true
		}
	}
	if !matched {
		return ErrSignature
	}
	var clk clock.Clock = clock.Real{}
	if v.Clock != nil {
		clk = v.Clock
	}
	if age := clk.Now().Sub(m.Timestamp); age > v.Tolerance || age < -v.Tolerance {
		return ErrStale
	}
	return nil
}
