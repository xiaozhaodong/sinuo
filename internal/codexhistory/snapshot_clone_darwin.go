//go:build darwin

package codexhistory

import (
	"errors"

	"golang.org/x/sys/unix"
)

func cloneSnapshot(src, dst string) (bool, error) {
	err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EXDEV) || errors.Is(err, unix.ENOSYS) {
		return false, nil
	}
	return err == nil, err
}
