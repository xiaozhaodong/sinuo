package codexhistory

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func publicationChangeTime(_ *os.File, info os.FileInfo) (int64, error) {
	return info.Sys().(*syscall.Stat_t).Ctimespec.Nano(), nil
}

func checkPlatformACL(f *os.File, stat *syscall.Stat_t) error {
	if stat.Flags != 0 {
		return errors.New("日志含 macOS 文件标志，无法保真替换")
	}
	// XNU 对没有 ACL 的 vnode 返回长度为零的 attrreference。
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	var result struct {
		Length     uint32
		Offset     int32
		DataLength uint32
	}
	_, _, errno := unix.Syscall6(unix.SYS_FGETATTRLIST, f.Fd(), uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&result)), unsafe.Sizeof(result), 0, 0)
	if errno != 0 {
		return errno
	}
	if result.Length < uint32(unsafe.Sizeof(result)) || result.DataLength != 0 {
		return errors.New("日志含 macOS ACL 或无法确认权限，无法保真替换")
	}
	return nil
}

// lsof 按 vnode 匹配指定的路径，只接受这个 PID 实际映射的程序文件。
// 替换安装目录后，同名程序的磁盘版本不能替旧进程提供版本凭证。
func matchesRunningImage(ctx context.Context, pid int, stamp writerBinary) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	id := strconv.Itoa(pid)
	out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-a", "-p", id, "-d", "txt", "-Fp", "--", stamp.Path).Output()
	return err == nil && slices.Contains(strings.Fields(string(out)), "p"+id)
}
