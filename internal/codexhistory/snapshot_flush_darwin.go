//go:build darwin && cgo

package codexhistory

// #include <unistd.h>
import "C"

import "os"

// APFS 克隆和变更清单用同一个卷屏障落盘，等待数据及目录元数据完成。
func flushSnapshotVolume(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	rc, err := C.fsync_volume_np(C.int(dir.Fd()), C.SYNC_VOLUME_FULLSYNC|C.SYNC_VOLUME_WAIT)
	if rc != 0 {
		return err
	}
	return nil
}
