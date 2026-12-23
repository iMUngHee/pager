// Package codex speaks to the Codex installation of the user pager runs as:
// where it keeps its state, which threads its daemon has loaded, and what is
// queued for a thread. Both conversations use the app-server's JSON-RPC
// methods, over the managed daemon's socket or a child process's pipes.
//
// It knows nothing of pager's mail. None of these methods is a documented
// contract, so every failure is one the callers can live without.
package codex

import (
	"fmt"
	"os"
	"path/filepath"
)

// Home is the directory Codex keeps its state in: CODEX_HOME, or ~/.codex.
func Home() (string, error) {
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return home, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find Codex home: %w", err)
	}
	return filepath.Join(home, ".codex"), nil
}
