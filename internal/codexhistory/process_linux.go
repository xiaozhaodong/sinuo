package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const procRoot = "/proc"

func activeCodexProcesses(ctx context.Context) (map[int]codexProcess, error) {
	processes := make(map[int]codexProcess)
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !entry.IsDir() || pid == os.Getpid() {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			continue
		}
		base := filepath.Join(procRoot, entry.Name())
		exe, _ := os.Readlink(filepath.Join(base, "exe"))
		exe = strings.TrimSuffix(exe, " (deleted)")
		if !isCodexExecutable(exe) {
			raw, err := os.ReadFile(filepath.Join(base, "comm"))
			if err != nil || !isCodexExecutable(strings.TrimSpace(string(raw))) {
				continue
			}
			exe = strings.TrimSpace(string(raw))
		}
		p := codexProcess{pid: pid, executable: exe}
		p.workDir, _ = os.Readlink(filepath.Join(base, "cwd"))
		argv, argvErr := os.ReadFile(filepath.Join(base, "cmdline"))
		env, envErr := os.ReadFile(filepath.Join(base, "environ"))
		if argvErr == nil && envErr == nil && len(argv) != 0 {
			p.launch = readProcessLaunch(strings.Split(string(argv), "\x00"), strings.Split(string(env), "\x00"))
		}
		processes[pid] = p
	}
	return processes, nil
}

func codexOpenFiles(ctx context.Context, stores []Store) (map[int]codexProcess, []openedFile, error) {
	processes, err := activeCodexProcesses(ctx)
	if err != nil {
		return nil, nil, err
	}
	var files []openedFile
	for pid, process := range processes {
		dir := filepath.Join(procRoot, strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, nil, fmt.Errorf("读取 Codex PID %d 的数据库句柄: %w", pid, err)
		}
		for _, entry := range entries {
			path, err := os.Readlink(filepath.Join(dir, entry.Name()))
			if err == nil && filepath.IsAbs(path) && (looksLikeStateDB(path) || isKnownStorePath(statePathForHandle(path), stores)) {
				files = append(files, openedFile{pid: pid, command: process.executable, path: path})
			}
		}
	}
	return processes, files, ctx.Err()
}

func openedStoreFiles(ctx context.Context, paths []string) ([]openedFile, error) {
	return linuxOpenResources(ctx, procRoot, paths)
}

func linuxOpenResources(ctx context.Context, root string, paths []string) ([]openedFile, error) {
	identities := make(map[string]string, len(paths))
	for _, path := range paths {
		identity, _, _, err := fileMetadata(path)
		if err != nil {
			return nil, err
		}
		identities[identity] = path
	}
	procs, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var files []openedFile
	for _, entry := range procs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !entry.IsDir() || pid == os.Getpid() {
			continue
		}
		base := filepath.Join(root, entry.Name())
		dir := filepath.Join(base, "fd")
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			fdPath := filepath.Join(dir, fd.Name())
			path, err := os.Readlink(fdPath)
			if err != nil || !filepath.IsAbs(path) {
				continue
			}
			identity, _, info, err := fileMetadata(fdPath)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			resource, tracked := identities[identity]
			if !tracked {
				continue
			}
			comm, _ := os.ReadFile(filepath.Join(base, "comm"))
			var access string
			if raw, err := os.ReadFile(filepath.Join(base, "fdinfo", fd.Name())); err == nil {
				if filepath.Base(resource) == ".sqlite-maintenance.lock" && !strings.Contains(string(raw), "lock:") {
					continue
				}
				access = linuxAccessMode(string(raw))
			}
			files = append(files, openedFile{pid: pid, command: strings.TrimSpace(string(comm)), path: resource, access: access})
		}
	}
	return files, nil
}

func linuxAccessMode(info string) string {
	for _, line := range strings.Split(info, "\n") {
		if raw, ok := strings.CutPrefix(line, "flags:"); ok {
			flags, err := strconv.ParseUint(strings.TrimSpace(raw), 8, 64)
			if err != nil {
				break
			}
			switch flags & syscall.O_ACCMODE {
			case syscall.O_RDONLY:
				return "r"
			case syscall.O_WRONLY:
				return "w"
			case syscall.O_RDWR:
				return "u"
			}
		}
	}
	return ""
}
