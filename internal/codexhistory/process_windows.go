package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	restartManager   = windows.NewLazySystemDLL("Rstrtmgr.dll")
	rmStartSession   = restartManager.NewProc("RmStartSession")
	rmRegister       = restartManager.NewProc("RmRegisterResources")
	rmGetList        = restartManager.NewProc("RmGetList")
	rmEndSession     = restartManager.NewProc("RmEndSession")
	getPackageFamily = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetPackageFamilyName")
)

type rmProcessInfo struct {
	PID         uint32
	StartTime   windows.Filetime
	Name        [256]uint16
	Service     [64]uint16
	Type        uint32
	Status      uint32
	Session     uint32
	Restartable int32
}

func activeCodexProcesses(ctx context.Context) (map[int]codexProcess, error) {
	processes := make(map[int]codexProcess)
	var currentSession uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &currentSession); err != nil {
		return nil, err
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid := int(entry.ProcessID)
		exe := windows.UTF16ToString(entry.ExeFile[:])
		var session uint32
		if pid == 0 || pid == os.Getpid() {
			continue
		}
		sessionErr := windows.ProcessIdToSessionId(entry.ProcessID, &session)
		if sessionErr == nil && session != currentSession {
			continue
		}
		if p, found := windowsCodexProcess(pid, exe); found {
			processes[pid] = p
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return processes, nil
}

// Toolhelp 只提供文件名。用内核报告的 MSIX 包族覆盖宿主及不同名称的 Helper，
// 用映像路径与启动参数区分独立 CLI、IDE 的前台 app-server 和托管守护进程。
func windowsCodexProcess(pid int, name string) (codexProcess, bool) {
	p := codexProcess{pid: pid, executable: name}
	candidate := isCodexExecutable(name)
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		p.unverified = "无法读取进程映像和桌面包标识"
		return p, candidate && !errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(h)
	var family [128]uint16
	size := uint32(len(family))
	rc, _, _ := getPackageFamily.Call(uintptr(h), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&family[0])))
	p.desktop = rc == 0 && codexDesktopFamily(windows.UTF16ToString(family[:]))
	image := make([]uint16, windows.MAX_PATH)
	size = uint32(len(image))
	err = windows.QueryFullProcessImageName(h, 0, &image[0], &size)
	if errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		image = make([]uint16, 32768)
		size = uint32(len(image))
		err = windows.QueryFullProcessImageName(h, 0, &image[0], &size)
	}
	if err != nil {
		p.unverified = "无法读取可执行文件完整路径"
		return p, p.desktop || candidate
	}
	p.executable = windows.UTF16ToString(image[:size])
	if desktopBundle(p.executable) || p.desktop && !isCodexExecutable(p.executable) {
		return p, true
	}
	if !p.desktop && !candidate {
		return p, false
	}
	if rc != 0 && syscall.Errno(rc) != windows.APPMODEL_ERROR_NO_PACKAGE {
		p.unverified = "无法核对桌面包标识"
		return p, true
	}
	if !isCodexExecutable(p.executable) {
		return p, false // 路径和包身份已排除同名的其他程序。
	}
	// 内核返回 PID 对应的命令行；不读取进程环境，也不推断其配置。
	var buf [65536 + 32]byte
	var used uint32
	if err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &used); err != nil {
		p.unverified = "无法核对 CLI 或 app-server 的启动参数"
		return p, true
	}
	line := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
	first := uintptr(unsafe.Pointer(&buf[0]))
	offset := uintptr(unsafe.Pointer(line.Buffer)) - first
	if used > uint32(len(buf)) || line.Length == 0 || line.Length%2 != 0 ||
		offset < unsafe.Sizeof(*line) || offset > uintptr(used) || uintptr(line.Length) > uintptr(used)-offset {
		p.unverified = "无法解析进程命令行"
		return p, true
	}
	args, err := windows.DecomposeCommandLine(windows.UTF16ToString(unsafe.Slice(line.Buffer, int(line.Length)/2)))
	if err != nil || len(args) == 0 {
		p.unverified = "无法解析进程命令行"
		return p, true
	}
	p.launch = readProcessLaunch(args, nil)
	p.launch.known = false // 仅有参数，不具备盘点所需的进程环境。
	return p, true
}

func codexOpenFiles(ctx context.Context, stores []Store) (map[int]codexProcess, []openedFile, error) {
	processes, err := activeCodexProcesses(ctx)
	if err != nil || len(processes) == 0 {
		return processes, nil, err
	}
	var files []openedFile
	// Restart Manager 按注册文件报告进程，只能观测已找到的候选库。
	for _, store := range stores {
		for _, path := range append([]string{store.Path}, store.Aliases...) {
			paths, err := storeResources([]Store{{Path: path}})
			if err != nil {
				return nil, nil, err
			}
			users, err := windowsFileUsers(ctx, paths)
			if err != nil {
				return nil, nil, err
			}
			for _, user := range users {
				pid := int(user.PID)
				if process, found := processes[pid]; found {
					files = append(files, openedFile{pid: pid, command: process.executable, path: path})
				}
			}
		}
	}
	return processes, files, nil
}

func openedStoreFiles(ctx context.Context, paths []string) ([]openedFile, error) {
	var protected []string
	for _, p := range paths {
		if filepath.Base(p) == ".sqlite-maintenance.lock" {
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				return nil, err
			}
			err = acquireJournalFileLock(f)
			f.Close()
			if err == nil {
				continue
			}
			if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
				return nil, err
			}
		}
		protected = append(protected, p)
	}
	paths = protected
	users, err := windowsFileUsers(ctx, paths)
	if err != nil {
		return nil, err
	}
	var files []openedFile
	for _, user := range users {
		files = append(files, openedFile{
			pid: int(user.PID), command: windows.UTF16ToString(user.Name[:]),
			// Restart Manager 不报告句柄访问模式。
			path: "所选数据库、会话日志或维护锁",
		})
	}
	return files, nil
}

func windowsFileUsers(ctx context.Context, paths []string) ([]rmProcessInfo, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, proc := range []*windows.LazyProc{rmStartSession, rmRegister, rmGetList, rmEndSession} {
		if err := proc.Find(); err != nil {
			return nil, err
		}
	}
	var session uint32
	var key [33]uint16
	rc, _, _ := rmStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0])))
	if rc != 0 {
		return nil, fmt.Errorf("Restart Manager RmStartSession: %w", syscall.Errno(rc))
	}
	defer rmEndSession.Call(uintptr(session))
	names := make([]*uint16, len(paths))
	for i, path := range paths {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return nil, err
		}
		names[i] = name
	}
	rc, _, _ = rmRegister.Call(uintptr(session), uintptr(len(names)), uintptr(unsafe.Pointer(&names[0])), 0, 0, 0, 0)
	runtime.KeepAlive(names)
	if rc != 0 {
		return nil, fmt.Errorf("Restart Manager RmRegisterResources: %w", syscall.Errno(rc))
	}
	var needed, count, reasons uint32
	var records []rmProcessInfo
	var data *rmProcessInfo
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rc, _, _ = rmGetList.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(data)), uintptr(unsafe.Pointer(&reasons)))
		runtime.KeepAlive(records)
		switch syscall.Errno(rc) {
		case 0:
			return records[:count], nil
		case windows.ERROR_MORE_DATA:
			count = needed
			records = make([]rmProcessInfo, count)
			data = nil
			if count > 0 {
				data = &records[0]
			}
		default:
			return nil, fmt.Errorf("Restart Manager RmGetList: %w", syscall.Errno(rc))
		}
	}
	return nil, fmt.Errorf("Restart Manager 的文件使用者列表持续变化")
}
