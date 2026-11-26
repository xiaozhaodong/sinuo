package clientaccess

import (
	"os"

	"golang.org/x/sys/windows"
)

const configOpenFlags = 0
const configDefaultMode = 0666

func createPrivateConfigStage(dir string) (*os.File, error) {
	f, err := os.CreateTemp(dir, ".sinuo-config-*")
	if err != nil {
		return nil, err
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
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}

func preserveConfigStageMode(f *os.File, source configFile) error {
	if source.Identity == "" {
		return nil
	}
	sd, err := windows.GetNamedSecurityInfo(source.Path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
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
	return windows.SetNamedSecurityInfo(file.Name(), windows.SE_FILE_OBJECT, flags, nil, nil, dacl, nil)
}

func replaceConfigFile(stage, path string, exists bool) error {
	source, err := windows.UTF16PtrFromString(stage)
	if err != nil {
		return err
	}
	dest, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if exists {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	return windows.MoveFileEx(source, dest, flags)
}
