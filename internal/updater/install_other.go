//go:build !darwin

package updater

func appUpdateDirectoryWritable(string) bool { return false }
