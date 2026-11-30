package codexhistory

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

const rolloutOpenFlags = 0

func fileMetadata(path string) (string, time.Time, os.FileInfo, error) {
	stat, info, err := windowsFileMetadata(path)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	identity := fmt.Sprintf("%x:%08x%08x:%x", stat.VolumeSerialNumber, stat.FileIndexHigh, stat.FileIndexLow, stat.CreationTime.Nanoseconds())
	return identity, time.Unix(0, stat.LastAccessTime.Nanoseconds()), info, nil
}

func fileLinkCount(path string, info os.FileInfo) (uint64, error) {
	stat, current, err := windowsFileMetadata(path)
	if err != nil {
		return 0, err
	}
	if !os.SameFile(info, current) {
		return 0, fmt.Errorf("文件身份已变化: %s", path)
	}
	return uint64(stat.NumberOfLinks), nil
}

func fileIdentityFromFile(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("路径不是普通文件 %s", f.Name())
	}
	var stat windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &stat); err != nil {
		return "", &os.PathError{Op: "读取文件身份", Path: f.Name(), Err: err}
	}
	return fmt.Sprintf("%x:%08x%08x:%x", stat.VolumeSerialNumber, stat.FileIndexHigh, stat.FileIndexLow, stat.CreationTime.Nanoseconds()), nil
}

func windowsFileMetadata(path string) (windows.ByHandleFileInformation, os.FileInfo, error) {
	var stat windows.ByHandleFileInformation
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return stat, nil, err
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return stat, nil, &os.PathError{Op: "读取文件属性", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	if err := windows.GetFileInformationByHandle(handle, &stat); err != nil {
		return stat, nil, &os.PathError{Op: "读取文件身份", Path: path, Err: err}
	}
	info, err := file.Stat()
	return stat, info, err
}
