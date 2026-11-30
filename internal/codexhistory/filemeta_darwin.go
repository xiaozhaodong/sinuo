package codexhistory

import (
	"fmt"
	"os"
	"syscall"
	"time"
)

const rolloutOpenFlags = syscall.O_NONBLOCK

func fileMetadata(path string) (string, time.Time, os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	identity := fmt.Sprintf("%x:%x:%x:%x", stat.Dev, stat.Ino, stat.Birthtimespec.Sec, stat.Birthtimespec.Nsec)
	return identity, time.Unix(stat.Atimespec.Sec, stat.Atimespec.Nsec), info, nil
}

func fileLinkCount(_ string, info os.FileInfo) (uint64, error) {
	return uint64(info.Sys().(*syscall.Stat_t).Nlink), nil
}

func fileIdentityFromFile(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("路径不是普通文件 %s", f.Name())
	}
	stat := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x:%x:%x:%x", stat.Dev, stat.Ino, stat.Birthtimespec.Sec, stat.Birthtimespec.Nsec), nil
}
