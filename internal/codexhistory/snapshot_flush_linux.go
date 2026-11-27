package codexhistory

import (
	"os"

	"golang.org/x/sys/unix"
)

func flushSnapshotVolume(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return unix.Syncfs(int(dir.Fd()))
}
