package main

import (
	"errors"
	"flag"
	"fmt"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/display"
)

// approvalKeys is where signed answers are judged from. Tests replace it; no
// flag or variable does.
var approvalKeys approval.Source = approval.System

// approvalCmd shows whose signature counts on this machine. It never writes the
// key file: whoever could make pager add a key could approve for the person.
func approvalCmd(args []string) error {
	fs := flag.NewFlagSet("approval", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: pager approval")
	}
	keys, err := approvalKeys()
	if err != nil {
		return fmt.Errorf("no signed answer can be checked here: %w", err)
	}
	fmt.Println("file:", approval.Path)
	for _, k := range keys {
		fmt.Printf("key:  %s %s\n", k.Fingerprint(), display.Line(k.Name))
	}
	return nil
}
