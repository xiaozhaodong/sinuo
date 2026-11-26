package codexhistory

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func restoreRolloutHandleTimes(file *os.File, atime, mtime time.Time) error {
	handle, err := file.SyscallConn()
	if err != nil {
		return err
	}
	access := windows.NsecToFiletime(atime.UnixNano())
	modified := windows.NsecToFiletime(mtime.UnixNano())
	var operationErr error
	err = handle.Control(func(fd uintptr) {
		operationErr = windows.SetFileTime(windows.Handle(fd), nil, &access, &modified)
	})
	return errors.Join(err, operationErr)
}
