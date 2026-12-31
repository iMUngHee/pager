package deliver

import (
	"context"
	"testing"
	"time"
)

func TestAwaitChecksHintsAgainstTheStore(t *testing.T) {
	hints := make(chan time.Time, 1)
	looks := 0
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	answer, err := Await(ctx, time.Now().Add(time.Hour), time.Hour, hints, func(context.Context) (bool, error) {
		looks++
		if looks == 3 {
			return true, nil
		}
		hints <- time.Now()
		return false, nil
	})
	if answer != Ready || err != nil || looks != 3 {
		t.Fatalf("got %q, %v after %d looks", answer, err, looks)
	}
}
