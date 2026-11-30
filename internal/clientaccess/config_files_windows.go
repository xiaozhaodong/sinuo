package clientaccess

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const configOpenFlags = 0
const configDefaultMode = 0666

var procReOpenFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

func reopenHandleForAccess(orig windows.Handle, desiredAccess uint32) (windows.Handle, error) {
	r1, _, err := procReOpenFile.Call(
		uintptr(orig),
		uintptr(desiredAccess),
		uintptr(windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE),
		0,
	)
	h := windows.Handle(r1)
	if h == windows.InvalidHandle {
		if err == nil || err == windows.ERROR_SUCCESS {
			err = windows.ERROR_ACCESS_DENIED
		}
		return windows.InvalidHandle, err
	}
	return h, nil
}

func createPrivateConfigStage(dirRoot *os.Root) (*os.File, string, error) {
	f, name, err := openPrivateStageInRoot(dirRoot)
	if err != nil {
		return nil, "", err
	}
	// 在写入任何配置字节前，将临时文件的 DACL 收窄至当前用户。
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err == nil {
		sid := user.User.Sid.String()
		var sd *windows.SECURITY_DESCRIPTOR
		sd, err = windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + sid + ")")
		if err == nil {
			err = setConfigStageDACL(f, sd)
		}
	}
	if err != nil {
		_ = f.Close()
		_ = dirRoot.Remove(name)
		return nil, "", err
	}
	return f, name, nil
}

func preserveConfigStageMode(dirRoot *os.Root, f *os.File, source configFile) error {
	if source.Identity == "" {
		return nil
	}
	src, err := dirRoot.Open(filepath.Base(source.Path))
	if err != nil {
		return err
	}
	readHandle, err := reopenHandleForAccess(windows.Handle(src.Fd()), windows.READ_CONTROL)
	if err != nil {
		_ = src.Close()
		return err
	}
	sd, err := windows.GetSecurityInfo(readHandle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	_ = windows.CloseHandle(readHandle)
	_ = src.Close()
	if err != nil {
		return err
	}
	if err := setConfigStageDACL(f, sd); err != nil {
		return err
	}
	return f.Chmod(source.Mode)
}

func setConfigStageDACL(file *os.File, sd *windows.SECURITY_DESCRIPTOR) error {
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		flags = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	dacHandle, err := reopenHandleForAccess(windows.Handle(file.Fd()), windows.WRITE_DAC)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(dacHandle)
	return windows.SetSecurityInfo(dacHandle, windows.SE_FILE_OBJECT, flags, nil, nil, dacl, nil)
}

func replaceConfigFile(dirRoot *os.Root, stageName, targetName string, exists bool) (stageRemoved bool, err error) {
	if !exists {
		err := dirRoot.Link(stageName, targetName)
		if err == nil {
			return false, nil
		}
		if !errors.Is(err, windows.ERROR_NOT_SUPPORTED) && !errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			return false, err
		}
		return renameConfigFileNoReplace(dirRoot, stageName, targetName)
	}
	err = dirRoot.Rename(stageName, targetName)
	return err == nil, err
}

// renameConfigFileNoReplace 仅在卷不支持硬链接时回退到按路径调用 MoveFileEx。
// 这一步没有使用前面固定的目录句柄，提交前的 verifyConfigDirIdentity 已核对目录身份，残余风险较低。
func renameConfigFileNoReplace(dirRoot *os.Root, stageName, targetName string) (bool, error) {
	from, err := windows.UTF16PtrFromString(filepath.Join(dirRoot.Name(), stageName))
	if err != nil {
		return false, err
	}
	to, err := windows.UTF16PtrFromString(filepath.Join(dirRoot.Name(), targetName))
	if err != nil {
		return false, err
	}
	// 不传 MOVEFILE_REPLACE_EXISTING，使不支持硬链接的卷（如 FAT32/exFAT）在目标并发新建时原子失败而不覆盖。
	if err := windows.MoveFileEx(from, to, 0); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
			return false, os.ErrExist
		}
		return false, err
	}
	return true, nil
}
