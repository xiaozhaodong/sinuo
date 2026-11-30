package codexhistory

import (
	"errors"
	"os"
	"path/filepath"
)

// FindExistingAncestor 返回首个 Lstat 成功的路径，以及从最末级向上排列的缺失路径段。
// 走到根仍未找到时，返回根路径的 Lstat 错误。调用方负责解析链接和检查目录类型。
func FindExistingAncestor(path string, validateSegment func(string) error) (string, []string, error) {
	var missing []string
	for {
		_, err := os.Lstat(path)
		if err == nil {
			return path, missing, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", nil, err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", nil, err
		}
		segment := filepath.Base(path)
		if validateSegment != nil {
			if err := validateSegment(segment); err != nil {
				return "", nil, err
			}
		}
		missing = append(missing, segment)
		path = parent
	}
}
