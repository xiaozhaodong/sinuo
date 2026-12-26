//go:build darwin && !server

package trayui

/*
#cgo CFLAGS: -mmacosx-version-min=12.0 -fobjc-arc -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework QuartzCore
#include <stdlib.h>
#include "tray_panel_darwin.h"
*/
import "C"

import (
	"encoding/json"
	"errors"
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
	darwinTrayActionMu           sync.RWMutex
	darwinTrayActionHandler      func(tray.Action)
	darwinTrayCopyHandler        func(string) bool
	darwinTrayRevealHandler      func(token, entryID string) (string, error)
	darwinTrayCopyPrivacyHandler func(token, entryID string) error
	darwinTrayRefreshHandler     func()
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

func testDarwinRevealCardCopyForTest(token, entryID, masked string) []byte {
	ctok, cid, cmasked := C.CString(token), C.CString(entryID), C.CString(masked)
	defer C.free(unsafe.Pointer(ctok))
	defer C.free(unsafe.Pointer(cid))
	defer C.free(unsafe.Pointer(cmasked))
	out := C.trayPanelTestRevealCardCopyForTest(ctok, cid, cmasked)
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

func bindDarwinTrayRevealHandler(handler func(token, entryID string) (string, error)) {
	darwinTrayActionMu.Lock()
	darwinTrayRevealHandler = handler
	darwinTrayActionMu.Unlock()
}

func unbindDarwinTrayRevealHandler() {
	darwinTrayActionMu.Lock()
	darwinTrayRevealHandler = nil
	darwinTrayActionMu.Unlock()
}

func bindDarwinTrayCopyPrivacyHandler(handler func(token, entryID string) error) {
	darwinTrayActionMu.Lock()
	darwinTrayCopyPrivacyHandler = handler
	darwinTrayActionMu.Unlock()
}

func unbindDarwinTrayCopyPrivacyHandler() {
	darwinTrayActionMu.Lock()
	darwinTrayCopyPrivacyHandler = nil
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

func dispatchDarwinTrayRevealPrivacyValue(token, entryID string) (string, error) {
	if token == "" || entryID == "" {
		return "", errors.New("参数无效")
	}
	darwinTrayActionMu.RLock()
	handler := darwinTrayRevealHandler
	darwinTrayActionMu.RUnlock()
	if handler == nil {
		return "", errors.New("托盘服务未就绪")
	}
	return handler(token, entryID)
}

//export goTrayPanelRevealPrivacyValue
func goTrayPanelRevealPrivacyValue(token, entryID *C.char) *C.char {
	if token == nil || entryID == nil {
		return C.CString(`{"error":"参数无效"}`)
	}
	value, err := dispatchDarwinTrayRevealPrivacyValue(C.GoString(token), C.GoString(entryID))
	payload := struct {
		Value string `json:"value,omitempty"`
		Error string `json:"error,omitempty"`
	}{}
	if err != nil {
		payload.Error = err.Error()
	} else {
		payload.Value = value
	}
	raw, mErr := json.Marshal(payload)
	if mErr != nil {
		return C.CString(`{"error":"编码失败"}`)
	}
	return C.CString(string(raw))
}

func dispatchDarwinTrayCopyPrivacyValue(token, entryID string) error {
	if token == "" || entryID == "" {
		return errors.New("参数无效")
	}
	darwinTrayActionMu.RLock()
	handler := darwinTrayCopyPrivacyHandler
	darwinTrayActionMu.RUnlock()
	if handler == nil {
		return errors.New("托盘服务未就绪")
	}
	return handler(token, entryID)
}

//export goTrayPanelCopyPrivacyValue
func goTrayPanelCopyPrivacyValue(token, entryID *C.char) *C.char {
	if token == nil || entryID == nil {
		return C.CString(`{"error":"参数无效"}`)
	}
	err := dispatchDarwinTrayCopyPrivacyValue(C.GoString(token), C.GoString(entryID))
	payload := struct {
		OK         bool   `json:"ok,omitempty"`
		CopyFailed bool   `json:"copy_failed,omitempty"`
		Error      string `json:"error,omitempty"`
	}{}
	switch {
	case err == nil:
		payload.OK = true
	case errors.Is(err, errTrayCopyFailed):
		payload.CopyFailed = true
	default:
		payload.Error = err.Error()
	}
	raw, mErr := json.Marshal(payload)
	if mErr != nil {
		return C.CString(`{"error":"编码失败"}`)
	}
	return C.CString(string(raw))
}
