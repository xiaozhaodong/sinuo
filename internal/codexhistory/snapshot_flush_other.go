//go:build windows || (darwin && !cgo)

package codexhistory

import (
	"os"
	"path/filepath"
)

// 没有可用卷屏障时，在备份阶段末尾逐份刷盘。
func flushSnapshotVolume(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		f, err := os.OpenFile(filepath.Join(path, entry.Name()), os.O_RDWR, 0)
		if err != nil {
			return err
		}
		err = f.Sync()
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return syncHistoryBackupDirectory(path)
}
