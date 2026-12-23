//go:build linux || darwin

package approval

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// exampleLine is the key of testdata/vector.json.
const exampleLine = "example BAPMmK47n1AOaY/0b8AOabiraF06WqxBpvq53j7dSnxwWvpkrMnxthvOK3uEwOiwCrZ6vChjmzWF0fM/3VSEmCI=\n"

func anyone(string, fs.FileInfo) error { return nil }

func TestLoadChecksEveryFolderOfTheRealPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "private", "pager")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keys"), []byte(exampleLine), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("private", filepath.Join(root, "etc")); err != nil {
		t.Fatal(err)
	}
	var seen []string
	keys, err := load(filepath.Join(root, "etc", "pager", "keys"), func(path string, _ fs.FileInfo) error {
		seen = append(seen, path)
		return nil
	})
	if err != nil || len(keys) != 1 {
		t.Fatalf("load = %d keys, %v", len(keys), err)
	}
	for _, want := range []string{filepath.Join(dir, "keys"), dir, filepath.Join(root, "private"), root, "/"} {
		if !slices.Contains(seen, want) {
			t.Errorf("%s was not checked; checked %v", want, seen)
		}
	}

	refuse := errors.New("no")
	for _, path := range seen {
		if _, err := load(filepath.Join(dir, "keys"), func(p string, _ fs.FileInfo) error {
			if p == path {
				return refuse
			}
			return nil
		}); !errors.Is(err, refuse) {
			t.Errorf("a refused %s gave %v", path, err)
		}
	}
}

func TestLoadRefusesWhatIsNoKeyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keys")
	for _, tc := range []struct {
		name, want string
		make       func() error
	}{
		{"missing", "there is no key file " + path, func() error { return nil }},
		{"folder", "not a regular file", func() error { return os.Mkdir(path, 0o755) }},
		// Opening a pipe nobody writes to would wait for ever.
		{"pipe", "not a regular file", func() error { return syscall.Mkfifo(path, 0o644) }},
		{"link", "is a link", func() error {
			if err := os.WriteFile(path+".real", []byte(exampleLine), 0o644); err != nil {
				return err
			}
			return os.Symlink(path+".real", path)
		}},
		{"too large", "larger than", func() error {
			return os.WriteFile(path, []byte(exampleLine+strings.Repeat("#", maxFile)), 0o644)
		}},
		{"mistake", "line 1", func() error { return os.WriteFile(path, []byte("x\n"), 0o644) }},
	} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := tc.make(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := load(path, anyone); done <- err }()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: load did not return", tc.name)
		}
	}
	full := exampleLine + strings.Repeat("#\n", maxFile)
	if err := os.WriteFile(path, []byte(full[:maxFile]), 0o644); err != nil {
		t.Fatal(err)
	}
	if keys, err := load(path, anyone); err != nil || len(keys) != 1 {
		t.Errorf("a file of the largest size: %d keys, %v", len(keys), err)
	}
	if _, err := load(filepath.Join(dir, "none", "keys"), anyone); err == nil || !strings.Contains(err.Error(), "there is no key file") {
		t.Errorf("missing folder: %v", err)
	}
}

// info is what a stat would say.
type info struct {
	fs.FileInfo
	mode fs.FileMode
	sys  any
}

func (i info) Mode() fs.FileMode { return i.mode }
func (i info) Sys() any          { return i.sys }

func TestProtectedWantsRootAlone(t *testing.T) {
	root, user := &syscall.Stat_t{Uid: 0}, &syscall.Stat_t{Uid: 1000}
	for _, tc := range []struct {
		info info
		ok   bool
	}{
		{info{mode: 0o644, sys: root}, true},
		{info{mode: fs.ModeDir | 0o755, sys: root}, true},
		{info{mode: 0o600, sys: root}, true},
		{info{mode: 0o664, sys: root}, false},
		{info{mode: 0o646, sys: root}, false},
		{info{mode: fs.ModeDir | fs.ModeSticky | 0o777, sys: root}, false},
		{info{mode: 0o644, sys: user}, false},
		{info{mode: 0o644}, false},
	} {
		if err := protected("/etc/x", tc.info); (err == nil) != tc.ok {
			t.Errorf("mode %v owner %+v: %v", tc.info.mode, tc.info.sys, err)
		} else if err != nil && !strings.Contains(err.Error(), "/etc/x") {
			t.Errorf("the reason does not name the path: %v", err)
		}
	}
}
