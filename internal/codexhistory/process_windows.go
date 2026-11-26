package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	restartManager = windows.NewLazySystemDLL("Rstrtmgr.dll")
	rmStartSession = restartManager.NewProc("RmStartSession")
	rmRegister     = restartManager.NewProc("RmRegisterResources")
	rmGetList      = restartManager.NewProc("RmGetList")
	rmEndSession   = restartManager.NewProc("RmEndSession")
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
		if pid != os.Getpid() && isCodexExecutable(exe) &&
			windows.ProcessIdToSessionId(entry.ProcessID, &session) == nil && session == currentSession {
			// 不读取其他进程的地址空间来推测其 CODEX_HOME 或配置。
			processes[pid] = codexProcess{pid: pid, executable: exe}
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return processes, nil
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
	users, err := windowsFileUsers(ctx, paths)
	if err != nil {
		return nil, err
	}
	var files []openedFile
	for _, user := range users {
		files = append(files, openedFile{
			pid: int(user.PID), command: windows.UTF16ToString(user.Name[:]),
			// Restart Manager 不报告句柄访问模式。
			path: paths[0],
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
