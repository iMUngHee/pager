//go:build !linux && !darwin

package approval

import "errors"

// Path is where the keys would be. Whether only an administrator can change a
// file is a question for its access control list here, and pager does not read
// those.
const Path = ""

// System has no key file to read on this system.
func System() (Keys, error) {
	return nil, errors.New("pager cannot check signatures on this system")
}
