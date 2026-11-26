package codexhistory

import (
	"errors"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func restoreRolloutHandleTimes(file *os.File, atime, mtime time.Time) error {
	handle, err := file.SyscallConn()
	if err != nil {
		return err
	}
	attributes := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_MODTIME | unix.ATTR_CMN_ACCTIME}
	// fsetattrlist 要求属性按位号升序排列。
	times := [2]unix.Timespec{unix.NsecToTimespec(mtime.UnixNano()), unix.NsecToTimespec(atime.UnixNano())}
	var operationErr error
	err = handle.Control(func(fd uintptr) {
		_, _, errno := unix.Syscall6(unix.SYS_FSETATTRLIST, fd, uintptr(unsafe.Pointer(&attributes)), uintptr(unsafe.Pointer(&times)), unsafe.Sizeof(times), 0, 0)
		if errno != 0 {
			operationErr = errno
		}
	})
	return errors.Join(err, operationErr)
}
