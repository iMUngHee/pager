package wake

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func dialClaude(ctx context.Context, path string) (net.Conn, error) {
	// Claude Code on Windows publishes a named pipe, not an AF_UNIX socket.
	if strings.HasPrefix(strings.ToLower(path), `\\.\pipe\`) {
		conn, err := winio.DialPipeContext(ctx, path)
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			// Only a pipe that exists denies access, and Windows has no EACCES
			// for classify to see.
			return nil, fmt.Errorf("%w: %v", ErrRefused, err)
		}
		return conn, err
	}
	// Preserve AF_UNIX support for hosts and tests that use Unix sockets.
	var dialer net.Dialer
	return dialer.DialContext(ctx, "unix", path)
}
