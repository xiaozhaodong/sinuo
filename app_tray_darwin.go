//go:build darwin && !server

package main

/*
#cgo CFLAGS: -mmacosx-version-min=12.0 -fobjc-arc -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework QuartzCore
#include <stdlib.h>
#include "tray_panel_darwin.h"
*/
import "C"

import (
	"encoding/json"
	"sync"
	"unsafe"

	"sinuo/internal/tray"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	trayMenuIcons      = true
	trayUseDarwinPanel = true
)

var (
	darwinTrayActionMu       sync.RWMutex
	darwinTrayActionHandler  func(tray.Action)
	darwinTrayCopyHandler    func(string) bool
	darwinTrayRefreshHandler func()
)

func installTrayPlatformHooks() {
	C.trayObservePowerOff()
	C.trayPanelInstallHooks()
}

func installDarwinTrayMenuHooks() {
	C.trayPanelInstallHooks()
}

func darwinTrayHasPermanentMenu() bool {
	return C.trayPanelHasPermanentMenu() != 0
}

func traySystemEnding() bool { return C.trayIsPowerOff() != 0 }
func trayActivateForDialog() { C.trayActivateForDialog() }
func trayReduceMotion() bool { return C.trayReduceMotion() != 0 }

func setTrayWindowVisible(window *application.WebviewWindow, visible bool) {
	value := C.int(0)
	if visible {
		value = 1
	}
	C.traySetWindowVisible(window.NativeWindow(), value)
}

func registerDarwinTrayIcons() {
	for _, name := range tray.MenuIconNames() {
		png := tray.MenuIcon(name)
		if len(png) == 0 {
			continue
		}
		cname := C.CString(name)
		C.trayPanelRegisterIcon(cname, (*C.uchar)(unsafe.Pointer(&png[0])), C.int(len(png)))
		C.free(unsafe.Pointer(cname))
	}
}

func syncDarwinTrayPanel(model tray.PanelModel) {
	raw, err := json.Marshal(model)
	if err != nil || len(raw) == 0 {
		return
	}
	C.trayPanelSetModel((*C.char)(unsafe.Pointer(&raw[0])), C.int(len(raw)))
}

func inspectDarwinTrayMenuForTest(model tray.PanelModel) []byte {
	raw, err := json.Marshal(model)
	if err != nil || len(raw) == 0 {
		return nil
	}
	out := C.trayPanelInspectMenuForTest((*C.char)(unsafe.Pointer(&raw[0])), C.int(len(raw)))
	if out == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(out))
	return []byte(C.GoString(out))
}

func bindDarwinTrayActionHandler(handler func(tray.Action)) {
	darwinTrayActionMu.Lock()
	darwinTrayActionHandler = handler
	darwinTrayActionMu.Unlock()
}

func unbindDarwinTrayActionHandler() {
	darwinTrayActionMu.Lock()
	darwinTrayActionHandler = nil
	darwinTrayActionMu.Unlock()
}

func bindDarwinTrayCopyHandler(handler func(string) bool) {
	darwinTrayActionMu.Lock()
	darwinTrayCopyHandler = handler
	darwinTrayActionMu.Unlock()
}

func unbindDarwinTrayCopyHandler() {
	darwinTrayActionMu.Lock()
	darwinTrayCopyHandler = nil
	darwinTrayActionMu.Unlock()
}

func bindDarwinTrayRefreshHandler(handler func()) {
	darwinTrayActionMu.Lock()
	darwinTrayRefreshHandler = handler
	darwinTrayActionMu.Unlock()
}

func unbindDarwinTrayRefreshHandler() {
	darwinTrayActionMu.Lock()
	darwinTrayRefreshHandler = nil
	darwinTrayActionMu.Unlock()
}

func dispatchDarwinTrayRefreshBeforeOpen() {
	darwinTrayActionMu.RLock()
	handler := darwinTrayRefreshHandler
	darwinTrayActionMu.RUnlock()
	if handler != nil {
		handler()
	}
}

//export goTrayPanelRefreshBeforeOpen
func goTrayPanelRefreshBeforeOpen() {
	dispatchDarwinTrayRefreshBeforeOpen()
}

func dispatchDarwinTrayCopyText(text string) bool {
	if text == "" {
		return false
	}
	darwinTrayActionMu.RLock()
	handler := darwinTrayCopyHandler
	darwinTrayActionMu.RUnlock()
	if handler == nil {
		return false
	}
	return handler(text)
}

//export goTrayPanelCopyText
func goTrayPanelCopyText(text *C.char) C.int {
	if text == nil {
		return 0
	}
	if dispatchDarwinTrayCopyText(C.GoString(text)) {
		return 1
	}
	return 0
}

func dispatchDarwinTrayActionJSON(raw string) bool {
	var action tray.Action
	if err := json.Unmarshal([]byte(raw), &action); err != nil || action.Kind == "" {
		return false
	}
	darwinTrayActionMu.RLock()
	handler := darwinTrayActionHandler
	darwinTrayActionMu.RUnlock()
	if handler == nil {
		return false
	}
	handler(action)
	return true
}

//export goTrayPanelAction
func goTrayPanelAction(actionJSON *C.char) {
	if actionJSON == nil {
		return
	}
	dispatchDarwinTrayActionJSON(C.GoString(actionJSON))
}
