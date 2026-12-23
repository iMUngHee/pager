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
	return Evidence{Host: hostState(sessionref.Alive(sessionref.Instance{Pid: s.HostPID, Start: s.HostStart})), Thread: "unknown"}
}

// hostState names what a liveness probe found, in the one word every HOST
// column prints. It reports and does not filter: whether to hide an inbox
// nobody is behind is up to whatever displays it.
//
// "unknown" is a third answer, not a soft "gone". It covers a session with no
// recorded host process, which happens when detection failed at attach time or
// when an alias has outlived its session. Nothing has been learned about that
// mail, so calling it abandoned would tell a caller to hide a live
// notification.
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
	return newProbe(ObserveHost, codex.ThreadStates)
}

func newProbe(host Probe, threads func(context.Context) (map[string]string, error)) Probe {
	var once sync.Once
	var states map[string]string
	return func(ctx context.Context, s Session) Evidence {
		e := host(ctx, s)
		if s.Tool == sessionref.Codex {
			// Partial observations remain useful; failure leaves every missing ID unknown.
			once.Do(func() { states, _ = threads(ctx) })
			if state := states[s.ID]; state != "" {
				e.Thread = state
			}
		}
		return e
	}
}
