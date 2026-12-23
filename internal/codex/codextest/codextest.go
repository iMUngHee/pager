// Package codextest stands in for the codex executable in tests.
package codextest

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	_ "modernc.org/sqlite" // the driver behind the fake queue
)

// ServeIfFixture turns this process into the fake codex when Queue's
// environment is set, and returns at once when it is not. A package whose
// tests call Queue calls it first thing in TestMain.
func ServeIfFixture() {
	if path := os.Getenv("PAGER_TEST_QUEUE_DB"); path != "" {
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			panic(err)
		}
		defer db.Close()
		add := func(thread, body string) int64 {
			payload, _ := json.Marshal([]map[string]string{{"type": "text", "text": body}})
			res, err := db.Exec("INSERT INTO fixture_queue(thread,input) VALUES(?,?)", thread, string(payload))
			if err != nil {
				panic(err)
			}
			id, _ := res.LastInsertId()
			return id
		}
		if len(os.Args) > 1 && os.Args[1] == "queue" {
			add(os.Args[3], os.Args[5]) // old unconditional CLI path
			return
		}
		dec, enc := json.NewDecoder(bufio.NewReader(os.Stdin)), json.NewEncoder(os.Stdout)
		for {
			var req struct {
				ID     any    `json:"id"`
				Method string `json:"method"`
				Params struct {
					Thread     string `json:"threadId"`
					Submission string `json:"queuedSubmissionId"`
					Input      []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"input"`
				} `json:"params"`
			}
			if err := dec.Decode(&req); err != nil {
				return
			}
			if req.ID == nil {
				continue
			}
			var result any = map[string]any{}
			switch req.Method {
			case "thread/queue/list":
				if os.Getenv("PAGER_TEST_BAD_QUEUE_LIST") != "" {
					enc.Encode(map[string]any{"id": req.ID, "error": map[string]any{"code": -32601, "message": "unsupported queue protocol"}})
					continue
				}
				rows, err := db.Query("SELECT id,input FROM fixture_queue WHERE thread=? ORDER BY id", req.Params.Thread)
				if err != nil {
					panic(err)
				}
				data := []map[string]any{}
				for rows.Next() {
					var id int64
					var raw string
					rows.Scan(&id, &raw)
					var input any
					json.Unmarshal([]byte(raw), &input)
					data = append(data, map[string]any{"id": strconv.FormatInt(id, 10), "input": input})
				}
				rows.Close()
				result = map[string]any{"data": data, "nextCursor": nil}
			case "thread/queue/add":
				add(req.Params.Thread, req.Params.Input[0].Text)
			case "thread/queue/delete":
				if _, err := db.Exec("DELETE FROM fixture_queue WHERE thread=? AND id=?", req.Params.Thread, req.Params.Submission); err != nil {
					panic(err)
				}
			}
			if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
				return
			}
		}
	}
}

// Queue puts a fake codex first on PATH, with an empty queue of its own, and
// returns the database that holds the queue: fixture_queue(id, thread, input).
//
// The fake is a copy of the running test binary, so the same subprocess
// boundary works on Windows and Unix without touching a real client or inbox.
func Queue(t *testing.T) *sql.DB {
	t.Helper()
	root := filepath.Join(t.TempDir(), "codex home")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "queue-fixture.sqlite")
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("CREATE TABLE fixture_queue(id INTEGER PRIMARY KEY,thread TEXT,input TEXT)"); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "codex"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(root, name), os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	dst.Close()
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CODEX_HOME", root)
	t.Setenv("PAGER_TEST_QUEUE_DB", path)
	return db
}
