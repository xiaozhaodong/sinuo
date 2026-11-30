package clientaccess

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"sinuo/internal/codexhistory"
)

// resolveMissingConfigPath 在配置文件及其末级目录（如全新机器的 ~/.codex）尚未创建时，
// 向上解析最近已存在的祖先目录并验证其为有效目录，同时拒绝悬空软链接。
func resolveMissingConfigPath(logical string) (string, error) {
	dir := filepath.Dir(logical)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(resolved, filepath.Base(logical)), nil
	} else if _, lerr := os.Lstat(dir); !errors.Is(lerr, os.ErrNotExist) {
		return "", err
	}

	cur, missing, err := codexhistory.FindExistingAncestor(dir, validateConfigDirSegment)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("配置上级路径不是目录")
	}
	parts := make([]string, 0, len(missing)+2)
	parts = append(parts, resolved)
	for _, seg := range slices.Backward(missing) {
		parts = append(parts, seg)
	}
	parts = append(parts, filepath.Base(logical))
	return filepath.Join(parts...), nil
}

// openVerifiedConfigDir 从已核验的祖先目录打开或逐级创建安全目标目录的 *os.Root 句柄，
// 并将该句柄持续固定到暂存、设权、链接/替换或删除完成（原生防 macOS/Linux 软链与 Windows junction 穿越）。
func openVerifiedConfigDir(before configFile, createMissing bool) (*os.Root, os.FileInfo, error) {
	if createMissing && before.Identity == "" {
		// 创建任何目录前先复核逻辑路径解析结果未改变，避免祖先软链改指后在错误目录建目录。
		resolved, err := resolveMissingConfigPath(before.LogicalPath)
		if err != nil {
			return nil, nil, err
		}
		if resolved != before.Path {
			return nil, nil, fmt.Errorf("配置 %s 的目标路径在写入前已变化，请重新预览", before.LogicalPath)
		}
	}
	dir := filepath.Clean(filepath.Dir(before.Path))
	cur, missing, err := codexhistory.FindExistingAncestor(dir, validateConfigDirSegment)
	if err != nil {
		return nil, nil, err
	}

	root, err := openConfigAncestor(cur)
	if err != nil {
		return nil, nil, err
	}
	if len(missing) > 0 && !createMissing {
		_ = root.Close()
		return nil, nil, os.ErrNotExist
	}
	root, err = openMissingConfigDirs(root, cur, missing)
	if err != nil {
		return nil, nil, err
	}
	dirInfo, err := verifyOpenedConfigDir(root, dir)
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	return root, dirInfo, nil
}

func validateConfigDirSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." {
		return errors.New("配置目录路径无效")
	}
	return nil
}

func openConfigAncestor(cur string) (*os.Root, error) {
	resolvedAncestor, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return nil, err
	}
	if resolvedAncestor != cur {
		return nil, fmt.Errorf("配置祖先目录 %s 在创建或写入前已变化", cur)
	}
	ancestorInfo, err := os.Stat(resolvedAncestor)
	if err != nil {
		return nil, err
	}
	if !ancestorInfo.IsDir() {
		return nil, fmt.Errorf("配置路径 %s 不是目录", cur)
	}

	root, err := os.OpenRoot(resolvedAncestor)
	if err != nil {
		return nil, fmt.Errorf("打开配置祖先目录 %s: %w", resolvedAncestor, err)
	}
	return root, nil
}

func openMissingConfigDirs(root *os.Root, ancestor string, missing []string) (*os.Root, error) {
	for _, seg := range slices.Backward(missing) {
		if mkErr := root.Mkdir(seg, 0o700); mkErr != nil {
			if !errors.Is(mkErr, os.ErrExist) {
				_ = root.Close()
				return nil, fmt.Errorf("创建配置目录 %s: %w", filepath.Join(ancestor, seg), mkErr)
			}
			info, stErr := root.Lstat(seg)
			if stErr != nil {
				_ = root.Close()
				return nil, stErr
			}
			if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				_ = root.Close()
				return nil, fmt.Errorf("配置路径 %s 不是安全目录", seg)
			}
		}
		nextRoot, openErr := root.OpenRoot(seg)
		_ = root.Close()
		if openErr != nil {
			return nil, fmt.Errorf("打开配置子目录 %s: %w", seg, openErr)
		}
		root = nextRoot
	}
	return root, nil
}

func verifyOpenedConfigDir(root *os.Root, dir string) (os.FileInfo, error) {
	dirInfo, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	if !dirInfo.IsDir() {
		return nil, fmt.Errorf("配置路径 %s 不是目录", dir)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	if resolved != dir {
		return nil, fmt.Errorf("配置目录 %s 在创建或写入前已变化", dir)
	}
	pathInfo, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if !pathInfo.IsDir() || !os.SameFile(dirInfo, pathInfo) {
		return nil, fmt.Errorf("配置目录 %s 身份在创建或写入前已变化", dir)
	}
	return dirInfo, nil
}

func verifyConfigDirIdentity(dir string, expected os.FileInfo) error {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if resolved != dir {
		return fmt.Errorf("配置目录 %s 在提交前已变化", dir)
	}
	actual, err := os.Stat(resolved)
	if err != nil {
		return err
	}
	if !actual.IsDir() || !os.SameFile(expected, actual) {
		return fmt.Errorf("配置目录 %s 身份在提交前已变化，请重新预览", dir)
	}
	return nil
}
