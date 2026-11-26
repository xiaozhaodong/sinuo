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
	identity := fmt.Sprintf("%x:%x", stat.Dev, stat.Ino)
	return identity, time.Unix(int64(stat.Atim.Sec), int64(stat.Atim.Nsec)), info, nil
}

func fileLinkCount(_ string, info os.FileInfo) (uint64, error) {
	return uint64(info.Sys().(*syscall.Stat_t).Nlink), nil
}
