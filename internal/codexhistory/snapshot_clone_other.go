//go:build !darwin

package codexhistory

func cloneSnapshot(src, dst string) (bool, error) { return false, nil }
