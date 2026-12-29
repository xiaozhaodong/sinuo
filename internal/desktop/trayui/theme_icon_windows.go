package trayui

import (
	"errors"
	"fmt"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

// Windows 的 App.SetIcon 是空实现。主线程同时替换窗口大、小图标，
// 仅回收自己创建的句柄，不释放 Wails 启动时从程序资源加载的图标。
func (t *Controller) newApplicationIconSetter() func([]byte) error {
	var large, small w32.HICON
	release := func(icon w32.HICON) {
		if icon != 0 && !w32.DestroyIcon(icon) {
			t.trayLogger().Warn("释放窗口图标失败")
		}
	}
	t.host.Wails.OnShutdown(func() {
		if hwnd := w32.HWND(t.window.NativeWindow()); hwnd != 0 && large != 0 {
			w32.SendMessage(hwnd, w32.WM_SETICON, w32.ICON_BIG, 0)
			w32.SendMessage(hwnd, w32.WM_SETICON, w32.ICON_SMALL, 0)
		}
		release(large)
		release(small)
	})
	return func(png []byte) error {
		hwnd := w32.HWND(t.window.NativeWindow())
		if hwnd == 0 {
			return errors.New("主窗口句柄不可用")
		}
		nextLarge, err := w32.CreateLargeHIconFromImage(png)
		if err != nil {
			return fmt.Errorf("创建窗口大图标: %w", err)
		}
		nextSmall, err := w32.CreateSmallHIconFromImage(png)
		if err != nil {
			release(nextLarge)
			return fmt.Errorf("创建窗口小图标: %w", err)
		}
		w32.SendMessage(hwnd, w32.WM_SETICON, w32.ICON_BIG, nextLarge)
		w32.SendMessage(hwnd, w32.WM_SETICON, w32.ICON_SMALL, nextSmall)
		release(large)
		release(small)
		large, small = nextLarge, nextSmall
		return nil
	}
}
