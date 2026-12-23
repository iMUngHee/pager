package presence

import (
	"context"
	"sync"

	"github.com/iMUngHee/pager/internal/codex"
	"github.com/iMUngHee/pager/internal/sessionref"
)

// ObserveHost observes only the recorded host process. It is enough wherever the
// question is whether a holder is gone, because Codex evidence never answers
// that (see Classify), and it cannot wait on a daemon.
func ObserveHost(_ context.Context, s Session) Evidence {
	return Evidence{Host: hostState(sessionref.AliveAt(s.HostPID, s.HostStart)), Thread: "unknown"}
}

func hostState(alive, known bool) string {
	switch {
	case !known:
		return "unknown"
	case alive:
		return "live"
	default:
		return "gone"
	}
}

// NewProbe takes one lazy Codex snapshot per operation, rather than one RPC
// connection per historical session. Failure preserves positive observations
// already returned; an absent thread remains unknown.
func NewProbe() Probe {
	return newProbe(sessionref.AliveAt, codex.ThreadStates)
}

func newProbe(host func(int, int64) (bool, bool), threads func(context.Context) (map[string]string, error)) Probe {
	var once sync.Once
	var states map[string]string
	return func(ctx context.Context, s Session) Evidence {
		e := Evidence{Host: hostState(host(s.HostPID, s.HostStart)), Thread: "unknown"}
		if s.Tool == "codex" {
			// Partial observations remain useful; failure leaves every missing ID unknown.
			once.Do(func() { states, _ = threads(ctx) })
			if state := states[s.ID]; state != "" {
				e.Thread = state
			}
		}
		return e
	}
}
