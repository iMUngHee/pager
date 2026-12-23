package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/iMUngHee/pager/internal/store"
)

// export writes the whole database to stdout as JSONL.
//
// It takes no flags on purpose. Prune's archive uses the same record shape, so
// filtering is jq's job and saving is the shell's:
//
//	pager export > backup.jsonl
//	pager export | jq 'select(.alias == "gupa")'
//	cat ~/.pager/archive.jsonl <(pager export) | awk '!seen[$0]++'
//
// Nor is there a session to resolve: this dumps one local user's database
// whole, so there is nobody to attribute the call to.
//
// Unknown arguments are refused rather than ignored. Quietly dumping everything
// in response to `pager export --since 3d` would look like the flag worked.
func export(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("export takes no arguments (got %q) — filter the output with jq instead", args[0])
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	_, err = st.ExportAll(ctx, os.Stdout)
	return err
}

// prune deletes messages past the retention window.
func prune(args []string) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "report what would be deleted, delete nothing")
	if err := fs.Parse(permute(fs, args)); err != nil {
		return err
	}

	ctx := context.Background()
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := st.PruneNow(ctx, store.DefaultRetention, *dryRun)
	if err != nil {
		return err
	}
	if *dryRun {
		fmt.Printf("%d message(s) would be deleted\n", res.Deleted)
		return nil
	}
	// A prune under way holds the lease, and joining it would mean two processes
	// appending to the archive at the same offset. Saying so beats printing "0
	// message(s) deleted", which reads as "nothing was expired".
	if !res.Ran {
		fmt.Println("another prune is already running — nothing was deleted")
		return nil
	}
	fmt.Printf("%d message(s) deleted\n", res.Deleted)
	return nil
}
