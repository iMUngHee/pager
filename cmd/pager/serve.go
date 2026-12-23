package main

import (
	"context"
	"os"

	"github.com/iMUngHee/pager/internal/hookio"
	"github.com/iMUngHee/pager/internal/mcpsrv"
)

// serveMCP runs the MCP stdio server until the client disconnects.
func serveMCP([]string) error {
	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	return mcpsrv.New(st, approvalKeys).Serve(ctx, os.Stdin, os.Stdout)
}

// hookCmd runs one hook invocation and always succeeds.
//
// Nothing it can encounter is worth failing over: a non-zero exit or a stray
// line on stderr reaches the host, and a paging system that disrupts the
// sessions it pages is worse than one that quietly delivers nothing. The
// timeout exists for the same reason — a wedged database must not hold the
// session open.
func hookCmd(args []string) error {
	var event string
	if len(args) > 0 {
		event = args[0]
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookio.Deadline)
	defer cancel()
	hookio.Run(ctx, event, os.Stdin, os.Stdout, approvalKeys)
	return nil
}
