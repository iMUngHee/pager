package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/iMUngHee/pager/internal/version"
)

// transport carries whole JSON-RPC messages, one per call.
type transport interface {
	write(ctx context.Context, message []byte) error
	read(ctx context.Context) ([]byte, error)
}

// client is one app-server conversation. Calls are sequential.
type client struct {
	conn transport
	id   int
}

// newClient performs the handshake every conversation starts with.
func newClient(ctx context.Context, conn transport) (*client, error) {
	c := &client{conn: conn}
	if _, err := c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "pager", "version": version.Version},
		"capabilities": map[string]bool{"experimentalApi": true},
	}); err != nil {
		return nil, err
	}
	if err := conn.write(ctx, []byte(`{"jsonrpc":"2.0","method":"initialized","params":{}}`)); err != nil {
		return nil, fmt.Errorf("write Codex initialized: %w", err)
	}
	return c, nil
}

// call sends one request and returns its result, skipping the notifications
// and unrelated responses that arrive in between. Each caller validates the
// raw result itself.
func (c *client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.id++
	request, err := json.Marshal(struct {
		Version string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{"2.0", c.id, method, params})
	if err != nil {
		return nil, err
	}
	if err := c.conn.write(ctx, request); err != nil {
		return nil, fmt.Errorf("write Codex %s: %w", method, err)
	}
	for {
		raw, err := c.conn.read(ctx)
		if err != nil {
			return nil, fmt.Errorf("read Codex %s: %w", method, err)
		}
		var response struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &response); err != nil {
			return nil, fmt.Errorf("decode Codex %s response: %w", method, err)
		}
		if response.Method != "" || string(response.ID) != strconv.Itoa(c.id) {
			continue
		}
		if response.Error != nil {
			return nil, fmt.Errorf("codex %s: %s (%d)", method, response.Error.Message, response.Error.Code)
		}
		if len(response.Result) == 0 || string(response.Result) == "null" {
			return nil, errors.New("codex " + method + " omitted its result")
		}
		return response.Result, nil
	}
}
