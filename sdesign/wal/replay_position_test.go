package wal

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

// A replay that stops early must not leave the write position in the
// middle of the log: the next Append would overwrite durable records.
func TestAppendAfterAbortedReplayKeepsEveryRecord(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, r := range []string{"one", "two", "three"} {
		if err := l.Append([]byte(r)); err != nil {
			t.Fatal(err)
		}
	}

	stop := errors.New("stop")
	if err := l.Replay(func([]byte) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("Replay error = %v, want %v", err, stop)
	}
	if err := l.Append([]byte("four")); err != nil {
		t.Fatal(err)
	}

	var got []string
	if err := l.Replay(func(r []byte) error { got = append(got, string(r)); return nil }); err != nil {
		t.Fatal(err)
	}
	if want := []string{"one", "two", "three", "four"}; !slices.Equal(got, want) {
		t.Fatalf("records = %q, want %q", got, want)
	}
}
