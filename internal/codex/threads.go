package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// observeTimeout bounds one look at the daemon, which a person waits for. A
// daemon that is well answers in about a millisecond; one that has not after
// this is taken not to know, which every caller has to allow for anyway.
const observeTimeout = 250 * time.Millisecond

// ThreadStates observes loaded threads on the existing managed daemon.
// It never starts a server or loads a thread. Missing entries are unknown;
// an error can accompany useful partial observations.
func ThreadStates(ctx context.Context) (map[string]string, error) {
	states := make(map[string]string)
	ctx, cancel := context.WithTimeout(ctx, observeTimeout)
	defer cancel()
	rpc, hangUp, err := dialDaemon(ctx)
	if err != nil {
		return states, err
	}
	defer hangUp()
	var cursor *string
	seenCursors := make(map[string]bool)
	seenThreads := make(map[string]bool)
	var failures []error
	for page := 0; page < 64; page++ {
		raw, err := rpc.call(ctx, "thread/loaded/list", struct {
			Cursor *string `json:"cursor,omitempty"`
			Limit  int     `json:"limit"`
		}{cursor, 100})
		if err != nil {
			return states, errors.Join(append(failures, err)...)
		}
		var result struct {
			Data       *[]string `json:"data"`
			NextCursor *string   `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return states, errors.Join(append(failures, fmt.Errorf("decode Codex loaded threads: %w", err))...)
		}
		if result.Data == nil {
			return states, errors.Join(append(failures, errors.New("codex loaded threads omitted data"))...)
		}
		for _, id := range *result.Data {
			if strings.TrimSpace(id) == "" {
				failures = append(failures, errors.New("codex loaded thread has an empty id"))
				continue
			}
			if seenThreads[id] {
				continue
			}
			seenThreads[id] = true
			raw, err := rpc.call(ctx, "thread/read", struct {
				ThreadID     string `json:"threadId"`
				IncludeTurns bool   `json:"includeTurns"`
			}{id, false})
			if err != nil {
				failures = append(failures, err)
				if ctx.Err() != nil {
					return states, errors.Join(failures...)
				}
				continue
			}
			var read struct {
				Thread struct {
					ID     string `json:"id"`
					Status struct {
						Type string `json:"type"`
					} `json:"status"`
				} `json:"thread"`
			}
			if err := json.Unmarshal(raw, &read); err != nil {
				failures = append(failures, fmt.Errorf("decode Codex thread %s: %w", id, err))
			} else if read.Thread.ID != id || strings.TrimSpace(read.Thread.Status.Type) == "" {
				failures = append(failures, fmt.Errorf("invalid Codex thread identity or status for %s", id))
			} else {
				states[id] = read.Thread.Status.Type
			}
		}
		cursor = result.NextCursor
		if cursor == nil {
			return states, errors.Join(failures...)
		}
		if seenCursors[*cursor] {
			return states, errors.Join(append(failures, errors.New("codex loaded threads repeated a cursor"))...)
		}
		seenCursors[*cursor] = true
	}
	return states, errors.Join(append(failures, errors.New("codex loaded threads exceeded page limit"))...)
}

// dialDaemon opens a conversation with the daemon that is already running. It
// never starts one. The caller ends it with hangUp.
func dialDaemon(ctx context.Context) (c *client, hangUp func(), err error) {
	home, err := Home()
	if err != nil {
		return nil, nil, err
	}
	socket := filepath.Join(home, "app-server-control", "app-server-control.sock")
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	conn, _, err := websocket.Dial(ctx, "ws://localhost/", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		transport.CloseIdleConnections()
		return nil, nil, fmt.Errorf("connect to existing Codex daemon: %w", err)
	}
	hangUp = func() {
		_ = conn.CloseNow()
		transport.CloseIdleConnections()
	}
	conn.SetReadLimit(1 << 20)
	if c, err = newClient(ctx, frames{conn}); err != nil {
		hangUp()
		return nil, nil, err
	}
	return c, hangUp, nil
}

// frames is the daemon's WebSocket, one message per text frame.
type frames struct{ conn *websocket.Conn }

func (f frames) write(ctx context.Context, message []byte) error {
	return f.conn.Write(ctx, websocket.MessageText, message)
}

func (f frames) read(ctx context.Context) ([]byte, error) {
	kind, raw, err := f.conn.Read(ctx)
	if err == nil && kind != websocket.MessageText {
		err = errors.New("codex sent a non-text message")
	}
	return raw, err
}
