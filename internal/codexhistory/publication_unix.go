//go:build darwin || linux

package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func tryPublicationLock(f *os.File, shared bool) (bool, error) {
	lock := unix.LOCK_EX
	if shared {
		lock = unix.LOCK_SH
	}
	err := unix.Flock(int(f.Fd()), lock|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

func replacementMetadata(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Geteuid()) || stat.Gid != uint32(os.Getegid()) {
		return "", fmt.Errorf("日志属主或属组不同，无法保真替换")
	}
	n, err := unix.Flistxattr(int(f.Fd()), nil)
	if err != nil && !errors.Is(err, unix.ENOTSUP) {
		return "", err
	}
	if n > 0 {
		return "", errors.New("日志含扩展属性或 ACL，无法保真替换")
	}
	return "", checkPlatformACL(f, stat)
}

func unlockPublication(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_UN) }

// Unix 已从进程环境获得 home。
func observeWriterHome(context.Context, string, map[int]codexProcess) {}

func preparePublicationDirectory(*rolloutDisk) error { return nil }
func syncPublicationDirectory(d *rolloutDisk) error  { return d.sync() }
