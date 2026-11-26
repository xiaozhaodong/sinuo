//go:build darwin || linux

package codexhistory

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func makePrivateJournalDirectory(path string) error {
	return os.Mkdir(path, 0o700)
}

func checkPrivateJournalDirectory(path string, info os.FileInfo) error {
	if !hasPrivateMode(info, 0o700) {
		return fmt.Errorf("批次目录须归当前用户所有且权限为 0700 %s", path)
	}
	return nil
}

func checkPrivateJournalFile(file *os.File, info os.FileInfo) error {
	if !hasPrivateMode(info, 0o600) {
		return fmt.Errorf("批次文件须归当前用户所有且权限为 0600 %s", file.Name())
	}
	return nil
}

func hasPrivateMode(info os.FileInfo, permission os.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm() == permission
}

func acquireJournalFileLock(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}
