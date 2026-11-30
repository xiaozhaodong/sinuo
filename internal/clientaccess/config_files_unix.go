//go:build darwin || linux

package clientaccess

import (
	"os"
	"syscall"
)

const configOpenFlags = syscall.O_NONBLOCK
const configDefaultMode = 0600

func createPrivateConfigStage(dirRoot *os.Root) (*os.File, string, error) {
	return openPrivateStageInRoot(dirRoot)
}

func preserveConfigStageMode(_ *os.Root, stage *os.File, source configFile) error {
	return stage.Chmod(source.Mode)
}

func replaceConfigFile(dirRoot *os.Root, stageName, targetName string, exists bool) (stageRemoved bool, err error) {
	if !exists {
		return false, dirRoot.Link(stageName, targetName)
	}
	err = dirRoot.Rename(stageName, targetName)
	return err == nil, err
}
