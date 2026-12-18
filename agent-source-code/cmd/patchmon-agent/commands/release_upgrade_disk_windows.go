//go:build windows

package commands

import "errors"

// freeBytes is not needed on Windows, which has no Debian release upgrades.
func freeBytes(string) (uint64, error) {
	return 0, errors.New("not supported on Windows")
}
