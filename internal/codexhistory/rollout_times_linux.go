package codexhistory

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func restoreRolloutHandleTimes(file *os.File, atime, mtime time.Time) error {
	handle, err := file.SyscallConn()
	if err != nil {
		return err
	}
	times := []unix.Timespec{unix.NsecToTimespec(atime.UnixNano()), unix.NsecToTimespec(mtime.UnixNano())}
	var operationErr error
	err = handle.Control(func(fd uintptr) {
		operationErr = unix.UtimesNanoAt(int(fd), "", times, unix.AT_EMPTY_PATH)
	})
	return errors.Join(err, operationErr)
}
