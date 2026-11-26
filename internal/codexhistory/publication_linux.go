package codexhistory

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

func publicationChangeTime(_ *os.File, info os.FileInfo) (int64, error) {
	return info.Sys().(*syscall.Stat_t).Ctim.Nano(), nil
}

// Linux 的 POSIX ACL 由 system.posix_acl_access 扩展属性表示。
func checkPlatformACL(_ *os.File, _ *syscall.Stat_t) error { return nil }

func matchesRunningImage(_ context.Context, pid int, stamp writerBinary) bool {
	// 包括可执行文件已更新、进程仍映射旧 inode 的情况。
	id, _, _, err := fileMetadata(filepath.Join(procRoot, strconv.Itoa(pid), "exe"))
	return err == nil && id == stamp.Identity
}
