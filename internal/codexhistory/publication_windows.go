package codexhistory

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/google/uuid"

	"golang.org/x/sys/windows"
)

func tryPublicationLock(f *os.File, shared bool) (bool, error) {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if !shared {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	// Rust std::fs::File::try_lock[_shared] 从偏移零起锁定 u64::MAX 个字节。
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, ^uint32(0), ^uint32(0), &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

func publicationChangeTime(f *os.File, _ os.FileInfo) (int64, error) {
	var basic struct {
		Creation, Access, Write, Change int64
		Attributes                      uint32
		Padding                         uint32
	}
	err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic)))
	return basic.Change, err
}

func replacementMetadata(f *os.File) (string, error) {
	h := windows.Handle(f.Fd())
	var eaSize uint32
	if err := windows.NtQueryInformationFile(h, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&eaSize)), 4, windows.FileEaInformation); err != nil {
		return "", err
	}
	if eaSize != 0 {
		return "", errors.New("日志含 Windows 扩展属性，无法保真替换")
	}
	var streams [4096]byte
	if err := windows.GetFileInformationByHandleEx(h, windows.FileStreamInfo, &streams[0], uint32(len(streams))); err != nil {
		return "", err
	}
	// FILE_STREAM_INFO 按链表返回，普通文件仅有默认的 ::$DATA 流。
	const defaultStream = "::$DATA"
	size := binary.LittleEndian.Uint32(streams[4:8])
	if binary.LittleEndian.Uint32(streams[:4]) != 0 || size != uint32(2*len(defaultStream)) {
		return "", errors.New("日志含命名数据流或流信息未知，无法保真替换")
	}
	for i, c := range defaultStream {
		if binary.LittleEndian.Uint16(streams[24+2*i:]) != uint16(c) {
			return "", errors.New("日志含命名数据流，无法保真替换")
		}
	}
	var data windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &data); err != nil {
		return "", err
	}
	if data.FileAttributes & ^uint32(windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_ATTRIBUTE_ARCHIVE|windows.FILE_ATTRIBUTE_READONLY) != 0 {
		return "", errors.New("日志含特殊文件属性，无法保真替换")
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	group, err := token.GetTokenPrimaryGroup()
	if err != nil {
		return "", err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return "", err
	}
	g, _, err := sd.Group()
	if err != nil {
		return "", err
	}
	if owner == nil || g == nil || !owner.Equals(user.User.Sid) || !g.Equals(group.PrimaryGroup) {
		return "", errors.New("日志属主或属组不同，无法保真替换")
	}
	control, _, err := sd.Control()
	if err != nil {
		return "", err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return "", err
	}
	if acl == nil || control&windows.SE_DACL_PROTECTED != 0 {
		return "", errors.New("日志 DACL 非继承，无法保真替换")
	}
	for i := uint16(0); i < acl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, uint32(i), &ace); err != nil {
			return "", err
		}
		if ace.Header.AceFlags&windows.INHERITED_ACE == 0 {
			return "", errors.New("日志含显式 ACL，无法保真替换")
		}
	}
	descriptor := sd.String()
	if descriptor == "" {
		return "", errors.New("无法核对日志安全描述符")
	}
	return descriptor, nil
}

func unlockPublication(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, ^uint32(0), ^uint32(0), &windows.Overlapped{})
}

// 此处只补充可选的版本证据；任何查询失败都保留未知状态，预览将跳过日志。
func observeWriterHome(ctx context.Context, home string, processes map[int]codexProcess) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return
	}
	defer root.Close()
	dir, err := openLockDirectory(root, "thread-writer-locks", false)
	if err != nil {
		return
	}
	defer dir.Close()
	list, err := dir.Open(".")
	if err != nil {
		return
	}
	defer list.Close()
	for ctx.Err() == nil {
		entries, readErr := list.ReadDir(64)
		var paths []string
		for _, entry := range entries {
			id, ok := strings.CutSuffix(entry.Name(), ".lock")
			if !ok || !entry.Type().IsRegular() {
				continue
			}
			if v, err := uuid.Parse(id); err != nil || v.String() != id {
				continue
			}
			paths = append(paths, filepath.Join(dir.Name(), entry.Name()))
		}
		if len(paths) > 0 {
			users, err := windowsFileUsers(ctx, paths)
			if err != nil {
				return
			}
			for _, u := range users {
				p, ok := processes[int(u.PID)]
				if !ok || p.writerHome != "" {
					continue
				}
				h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, u.PID)
				if err != nil {
					continue
				}
				var binary [32768]uint16
				n := uint32(len(binary))
				var start, exit, kernel, user windows.Filetime
				err = windows.GetProcessTimes(h, &start, &exit, &kernel, &user)
				if err == nil && start == u.StartTime {
					err = windows.QueryFullProcessImageName(h, 0, &binary[0], &n)
					if err == nil {
						p.executable = windows.UTF16ToString(binary[:n])
						p.writerHome = home
						processes[p.pid] = p
					}
				}
				windows.CloseHandle(h)
			}
		}
		if readErr != nil {
			return
		}
	}
}

func matchesRunningImage(_ context.Context, pid int, stamp writerBinary) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var start, exit, kernel, user windows.Filetime
	err = windows.GetProcessTimes(h, &start, &exit, &kernel, &user)
	startTicks := uint64(start.HighDateTime)<<32 | uint64(start.LowDateTime)
	return err == nil && uint64(stamp.Change) <= startTicks
}

// 发布前先确认目录支持实际刷盘，避免在修改原文件后才发现平台不支持。
// 权限不足或文件系统拒绝 FlushFileBuffers 时停止，不报告发布成功。
func preparePublicationDirectory(d *rolloutDisk) error { return syncPublicationDirectory(d) }
func syncPublicationDirectory(d *rolloutDisk) error {
	name, err := windows.UTF16PtrFromString(d.root.Name())
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fmt.Errorf("无法打开日志目录刷盘：%w", err)
	}
	f := os.NewFile(uintptr(h), d.root.Name())
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	current, err := d.root.Stat(".")
	if err != nil {
		return err
	}
	if !opened.IsDir() || !os.SameFile(current, opened) {
		return errRolloutChanged
	}
	if err := windows.FlushFileBuffers(h); err != nil {
		return fmt.Errorf("日志目录不支持安全刷盘：%w", err)
	}
	return nil
}
