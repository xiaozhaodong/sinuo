package codexhistory

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func activeCodexProcesses(ctx context.Context) (map[int]codexProcess, error) {
	// -ww 取消 macOS 非 TTY 下的 80 列截断，避免长路径 CLI、IDE 扩展或 Framework 辅助进程漏检。
	out, err := exec.CommandContext(ctx, "/bin/ps", "-axwwo", "uid=,pid=,comm=").Output()
	if err != nil {
		return nil, err
	}
	return parseDarwinCodexProcesses(out, os.Getuid(), os.Getpid(), readDarwinLaunch), nil
}

func readDarwinLaunch(pid int) processLaunch {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return processLaunch{}
	}
	return parseDarwinLaunch(raw)
}

func parseDarwinCodexProcesses(out []byte, selfUID, selfPID int, launch func(int) processLaunch) map[int]codexProcess {
	processes := make(map[int]codexProcess)
	wantUID := strconv.Itoa(selfUID)
	for _, line := range strings.Split(string(out), "\n") {
		uid, left, _ := strings.Cut(strings.TrimSpace(line), " ")
		if uid != wantUID {
			continue
		}
		pidText, executable, _ := strings.Cut(strings.TrimSpace(left), " ")
		executable = strings.TrimSpace(executable)
		pid, err := strconv.Atoi(pidText)
		if err != nil || pid == selfPID || !isCodexExecutable(executable) {
			continue
		}
		process := codexProcess{pid: pid, executable: executable}
		if launch != nil {
			process.launch = launch(pid)
		}
		processes[pid] = process
	}
	return processes
}

func parseDarwinLaunch(buf []byte) processLaunch {
	if len(buf) < 4 {
		return processLaunch{}
	}
	argc := int(binary.NativeEndian.Uint32(buf[:4]))
	_, argv, found := bytes.Cut(buf[4:], []byte{0})
	if argc < 1 || !found {
		return processLaunch{}
	}
	parts := strings.Split(string(bytes.TrimLeft(argv, "\x00")), "\x00")
	if argc >= len(parts) {
		return processLaunch{}
	}
	return readProcessLaunch(parts[:argc], parts[argc:])
}

func codexOpenFiles(ctx context.Context, _ []Store) (map[int]codexProcess, []openedFile, error) {
	processes, err := activeCodexProcesses(ctx)
	if err != nil || len(processes) == 0 {
		return processes, nil, err
	}
	pids := make([]string, 0, len(processes))
	for pid := range processes {
		pids = append(pids, strconv.Itoa(pid))
	}
	slices.Sort(pids)
	files, dirs, err := lsofFiles(ctx, []string{"-p", strings.Join(pids, ",")})
	for pid, dir := range dirs {
		process := processes[pid]
		process.workDir = dir
		processes[pid] = process
	}
	return processes, files, err
}

func openedStoreFiles(ctx context.Context, paths []string) ([]openedFile, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	// 一次查询所有可见句柄，避免数千条路径超过系统命令行上限。
	files, _, err := lsofFiles(ctx, nil)
	wanted := make(map[string]bool, len(paths))
	for _, p := range paths {
		wanted[p] = true
	}
	return slices.DeleteFunc(files, func(f openedFile) bool { return !wanted[strings.TrimSuffix(f.path, " (deleted)")] }), err
}

func lsofFiles(ctx context.Context, selectors []string) ([]openedFile, map[int]string, error) {
	args := append([]string{"-nP", "-F0pcfatln"}, selectors...)
	cmd := exec.CommandContext(ctx, "/usr/sbin/lsof", args...)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		// lsof 以 1 报告无匹配。若存在诊断，则无法确认检查完整。
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(out) != 0 || len(bytes.TrimSpace(exit.Stderr)) != 0 {
			return nil, nil, fmt.Errorf("lsof 检查失败: %w", err)
		}
	}
	files, dirs := parseLsofFiles(out)
	return files, dirs, nil
}

func parseLsofFiles(out []byte) ([]openedFile, map[int]string) {
	var files []openedFile
	dirs := make(map[int]string)
	var pid int
	var command, fileKind, access, fileType, lock string
	for _, field := range bytes.Split(out, []byte{0}) {
		field = bytes.TrimLeft(field, "\n")
		if len(field) == 0 {
			continue
		}
		value := string(field[1:])
		switch field[0] {
		case 'p':
			pid, _ = strconv.Atoi(value)
			command, fileKind, access, fileType = "", "", "", ""
		case 'c':
			command = value
		case 'f':
			fileKind, access, fileType, lock = value, "", "", ""
		case 'a':
			access = value
		case 'l':
			lock = strings.TrimSpace(value)
		case 't':
			fileType = value
		case 'n':
			if fileKind == "cwd" {
				dirs[pid] = value
			} else if pid > 0 && fileType == "REG" && (filepath.Base(value) != ".sqlite-maintenance.lock" || lock != "") {
				files = append(files, openedFile{pid: pid, command: command, path: value, access: access})
			}
		}
	}
	return files, dirs
}
