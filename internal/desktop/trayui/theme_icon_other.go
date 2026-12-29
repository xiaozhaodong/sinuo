//go:build !windows

package trayui

// macOS 通过 Wails 更新程序坞。Linux GTK4 的启动器图标来自桌面文件，只更新彩色托盘。
func (t *Controller) newApplicationIconSetter() func([]byte) error {
	return func(png []byte) error {
		if t.icon.mac {
			t.host.Wails.SetIcon(png)
		}
		return nil
	}
}
