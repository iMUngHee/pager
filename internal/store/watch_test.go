package store

import (
	"testing"
	"time"
)

func TestWatchWritesFromAnotherConnection(t *testing.T) {
	reader, c := newStore(t)
	writer, err := Open(t.Context(), reader.path, c)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	changes, stop := reader.WatchWrites()
	defer stop()
	if _, err := writer.Exec(t.Context(), "CREATE TABLE signal_test (n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
	case <-time.After(3 * time.Second):
		t.Fatal("no recheck while both connections stayed open")
	}
}
