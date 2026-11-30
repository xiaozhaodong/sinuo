package codexhistory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"sinuo/internal/appdir"
)

func PrivateRecordDir(name string) string {
	return filepath.Join(appdir.GetAppDataDir(), "private", name)
}

func ReadPrivateRecord(dir, name string, dst any) error {
	if !validRecordName(name) {
		return errors.New("无效的私有记录名称")
	}
	root, err := privateDir(dir, false)
	if err != nil {
		return err
	}
	defer root.Close()
	return readJournalJSON(root, name, dst)
}

func WritePrivateRecord(dir, name string, value any) error {
	if !validRecordName(name) {
		return errors.New("无效的私有记录名称")
	}
	root, err := privateDir(dir, true)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := openJournalFile(root, name, os.O_RDONLY)
	if err == nil {
		err = f.Close()
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	return saveJSON(filepath.Join(root.Name(), name), value)
}

func validRecordName(name string) bool {
	return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, `:/\`)
}

// FileIdentity 返回目标普通文件的稳定文件身份。
func FileIdentity(path string) (string, error) {
	id, _, info, err := fileMetadata(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("路径不是普通文件 %s", path)
	}
	return id, nil
}

// FileIdentityFromFile 基于已打开的普通文件句柄返回稳定文件身份。
func FileIdentityFromFile(f *os.File) (string, error) {
	if f == nil {
		return "", os.ErrInvalid
	}
	return fileIdentityFromFile(f)
}

func SyncDirectory(path string) error { return syncHistoryBackupDirectory(path) }
