package codexhistory

import (
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func makePrivateJournalDirectory(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sid := user.User.Sid.String()
	// 创建时即使用受保护、对子目录和文件可继承的当前用户权限。
	descriptor, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attr := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attr.Length = uint32(unsafe.Sizeof(attr))
	if err := windows.CreateDirectory(name, &attr); err != nil {
		return &os.PathError{Op: "创建私有批次目录", Path: path, Err: err}
	}
	return nil
}

func checkPrivateJournalDirectory(path string, expected os.FileInfo) error {
	name, err := windows.UTF16PtrFromString(filepath.Clean(path))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return &os.PathError{Op: "检查批次目录权限", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(h), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	var attrs windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &attrs); err != nil {
		return err
	}
	if !os.SameFile(info, expected) || attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("批次目录已被替换或为重解析点 %s", path)
	}
	return checkJournalDACL(h, path, true)
}

func checkPrivateJournalFile(file *os.File, _ os.FileInfo) error {
	return checkJournalDACL(windows.Handle(file.Fd()), file.Name(), false)
}

func checkJournalDACL(h windows.Handle, path string, directory bool) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	security, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := security.Owner()
	if err != nil {
		return err
	}
	control, _, err := security.Control()
	if err != nil {
		return err
	}
	dacl, _, err := security.DACL()
	if err != nil {
		return err
	}
	if owner != nil && owner.Equals(user.User.Sid) && dacl != nil && dacl.AceCount == 1 {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, 0, &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user.User.Sid) {
			if !directory && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 {
				return nil
			}
			if directory && control&windows.SE_DACL_PROTECTED != 0 && ace.Header.AceFlags == windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE {
				return nil
			}
		}
	}
	return fmt.Errorf("批次路径须仅授权当前用户，根目录须将权限继承给批次和备份 %s", path)
}

func acquireJournalFileLock(file *os.File) error {
	var offset windows.Overlapped
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset)
}
