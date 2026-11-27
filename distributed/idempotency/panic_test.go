package idempotency

import (
	"context"
	"testing"
	"time"
)

// A panicking attempt must not wedge its key: the panic reaches the
// executing caller and the next caller gets a fresh attempt.
func TestPanickingAttemptDoesNotWedgeTheKey(t *testing.T) {
	d := New[int](time.Minute, nil)

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic did not reach the executing caller")
			}
		}()
		_, _ = d.Do(context.Background(), "k", func(context.Context) (int, error) { panic("boom") })
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err := d.Do(ctx, "k", func(context.Context) (int, error) { return 7, nil })
	if err != nil || got != 7 {
		t.Fatalf("Do after panic = %d, %v; want 7, nil", got, err)
	}
}
