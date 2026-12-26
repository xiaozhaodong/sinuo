//go:build !darwin || server

package trayui

import (
	"sinuo/internal/tray"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	trayMenuIcons      = false
	trayUseDarwinPanel = false
)

func installTrayPlatformHooks()                                          {}
func installDarwinTrayMenuHooks()                                        {}
func darwinTrayHasPermanentMenu() bool                                   { return false }
func traySystemEnding() bool                                             { return false }
func trayActivateForDialog()                                             {}
func trayReduceMotion() bool                                             { return false }
func setTrayWindowVisible(_ *application.WebviewWindow, _ bool)          {}
func registerDarwinTrayIcons()                                           {}
func syncDarwinTrayPanel(_ tray.PanelModel)                              {}
func bindDarwinTrayActionHandler(_ func(tray.Action))                    {}
func unbindDarwinTrayActionHandler()                                     {}
func bindDarwinTrayCopyHandler(_ func(string) bool)                      {}
func unbindDarwinTrayCopyHandler()                                       {}
func bindDarwinTrayRevealHandler(_ func(string, string) (string, error)) {}
func unbindDarwinTrayRevealHandler()                                     {}
func bindDarwinTrayCopyPrivacyHandler(_ func(string, string) error)      {}
func unbindDarwinTrayCopyPrivacyHandler()                                {}
func bindDarwinTrayRefreshHandler(_ func())                              {}
func unbindDarwinTrayRefreshHandler()                                    {}
