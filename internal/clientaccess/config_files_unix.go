//go:build darwin || linux

package clientaccess

import (
	"os"
	"syscall"
)

const configOpenFlags = syscall.O_NONBLOCK
const configDefaultMode = 0600

func createPrivateConfigStage(dir string) (*os.File, error) {
	return os.CreateTemp(dir, ".sinuo-config-*")
}

func preserveConfigStageMode(stage *os.File, source configFile) error {
	return stage.Chmod(source.Mode)
}

func replaceConfigFile(stage, path string, exists bool) error {
	if !exists {
		return os.Link(stage, path)
	}
	return os.Rename(stage, path)
}
