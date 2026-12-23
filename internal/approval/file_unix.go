//go:build linux || darwin

package approval

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Path is where the keys are. No flag or variable changes it, because the
// sessions an approval protects against choose both.
const Path = "/etc/pager/approval-keys"

// maxFile bounds what is read from a file that should hold a few lines.
const maxFile = 64 << 10

// System reads the machine's key file. It refuses one that anybody but root
// could have changed.
func System() (Keys, error) { return load(Path, protected) }

// load reads the key file at path, asking check about the open file and every
// folder that leads to it.
func load(path string, check func(path string, info fs.FileInfo) error) (Keys, error) {
	// /etc is a link on macOS, so the folders to check are those of its target.
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no key file %s", path)
	}
	if err != nil {
		return nil, fmt.Errorf("find key file: %w", err)
	}
	for d := dir; ; d = filepath.Dir(d) {
		info, err := os.Lstat(d)
		if err != nil {
			return nil, fmt.Errorf("check key file: %w", err)
		}
		if err := check(d, info); err != nil {
			return nil, err
		}
		if d == filepath.Dir(d) {
			break
		}
	}

	// The checks below are on the open file, so it cannot be exchanged between
	// them and the read. NONBLOCK keeps a pipe in its place from hanging a hook.
	target := filepath.Join(dir, filepath.Base(path))
	f, err := os.OpenFile(target, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("there is no key file %s", path)
	case errors.Is(err, syscall.ELOOP):
		return nil, fmt.Errorf("key file %s is a link", target)
	case err != nil:
		return nil, fmt.Errorf("read key file: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("check key file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("key file %s is not a regular file", target)
	}
	if err := check(target, info); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	if len(data) > maxFile {
		return nil, fmt.Errorf("key file %s is larger than %d bytes", target, maxFile)
	}
	keys, err := ParseKeys(data)
	if err != nil {
		return nil, fmt.Errorf("key file %s: %w", target, err)
	}
	return keys, nil
}

// protected refuses what someone other than root could write to.
func protected(path string, info fs.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: its owner is unknown", path)
	}
	if st.Uid != 0 {
		return fmt.Errorf("%s belongs to user %d, not to root", path, st.Uid)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s can be written to by others (mode %04o)", path, info.Mode().Perm())
	}
	return nil
}
