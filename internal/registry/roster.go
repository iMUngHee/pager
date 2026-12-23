package registry

import (
	"context"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/iMUngHee/pager/internal/display"
	"github.com/iMUngHee/pager/internal/presence"
	"github.com/iMUngHee/pager/internal/store"
)

// RosterEntry is one session as `pager who` shows it.
type RosterEntry struct {
	State     presence.State
	SessionID string
	// Name is what the session is addressed by: the name it is known by, or
	// its session id when it has none yet. The fallback matches SenderLabel,
	// so the roster never shows an address that would not work.
	Name string
	Tool string
	Root string
	// LastSeen is the last heartbeat, which is not liveness. It advances only
	// when a hook runs, so it answers "have I heard from this session lately"
	// and nothing more.
	LastSeen int64
	// HostPid and HostStart identify the recorded process, which may host
	// multiple Codex threads. Missing identity is unknown, not gone.
	HostPid   int
	HostStart int64
	// Purpose is the last thing a person asked this session to do, folded to
	// one line by Purpose. It is empty for a session that has not been prompted
	// since the column shipped, and for one whose only prompts were pokes.
	//
	// Root says where a session is and this says what it is on: two sessions in
	// one repository are indistinguishable without it, which is the case that
	// stops an agent from working out who owns the thing it just changed.
	Purpose string
}

// RosterView includes the visible rows and a count of old unknown sessions.
type RosterView struct {
	Entries       []RosterEntry
	HiddenUnknown int
}

// RosterOptions adjusts what Roster returns.
type RosterOptions struct {
	// All keeps the sessions a default view hides.
	All bool
}

// Roster separates recorded hook age from runtime evidence. All retains history;
// otherwise old unknown rows are counted, never described as terminated.
func Roster(ctx context.Context, st *store.Store, staleAfter time.Duration, probe presence.Probe, opts RosterOptions) (RosterView, error) {
	rows, err := st.QueryContext(ctx, `
  SELECT s.session_id,
         COALESCE((SELECT a.alias FROM aliases a WHERE a.session_id = s.session_id
                    `+PrimaryAliasOrder+` LIMIT 1), s.session_id),
         s.tool, s.root, s.heartbeat_at,
         COALESCE(s.host_pid, 0), COALESCE(s.host_start, 0),
         COALESCE(s.purpose, '')
    FROM sessions s
   ORDER BY s.heartbeat_at DESC, s.session_id`)
	if err != nil {
		return RosterView{}, fmt.Errorf("list sessions: %w", err)
	}
	var entries []RosterEntry
	for rows.Next() {
		var e RosterEntry
		if err := rows.Scan(&e.SessionID, &e.Name, &e.Tool, &e.Root, &e.LastSeen, &e.HostPid, &e.HostStart, &e.Purpose); err != nil {
			rows.Close()
			return RosterView{}, fmt.Errorf("list sessions: %w", err)
		}
		entries = append(entries, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return RosterView{}, err
	}
	var view RosterView
	now := st.Now()
	for _, e := range entries {
		session := presence.Session{ID: e.SessionID, Tool: e.Tool, Heartbeat: e.LastSeen, HostPID: e.HostPid, HostStart: e.HostStart}
		e.State = presence.Classify(session, probe(ctx, session), now, staleAfter)
		if opts.All || e.State.Visible() {
			view.Entries = append(view.Entries, e)
		} else if !e.State.Gone {
			view.HiddenUnknown++
		}
	}
	return view, nil
}

// FormatRoster is shared by CLI and MCP. Existing HOST/LAST positions are kept;
// THREAD describes the observed Codex thread, independently of its host process.
func FormatRoster(view RosterView, now int64, withPurpose bool) string {
	var sb strings.Builder
	if len(view.Entries) == 0 {
		sb.WriteString("no recent or confirmed available sessions\n")
	} else {
		tw := tabwriter.NewWriter(&sb, 0, 0, 2, ' ', 0)
		header := "NAME\tTOOL\tROOT\tHOST\tLAST\tTHREAD"
		if withPurpose {
			header += "\tPURPOSE"
		}
		fmt.Fprintln(tw, header)
		for _, e := range view.Entries {
			row := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s", display.Line(e.Name), display.Line(e.Tool), display.Line(e.Root), e.State.Host, display.Ago(now, e.LastSeen), e.State.Thread)
			if withPurpose {
				row += "\t" + display.Line(e.Purpose)
			}
			fmt.Fprintln(tw, row)
		}
		tw.Flush()
	}
	if view.HiddenUnknown > 0 {
		fmt.Fprintf(&sb, "%d older session(s) have unknown presence; use pager who --all or an exact alias. Old hooks do not prove termination.\n", view.HiddenUnknown)
	}
	return sb.String()
}
