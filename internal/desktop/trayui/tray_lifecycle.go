package trayui

import (
	"fmt"
	"runtime"
	"time"

	"sinuo/internal/api/settings"
	"sinuo/internal/tray"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func (t *Controller) setupWindowEvents() {
	t.window.RegisterKeyBinding("CmdOrCtrl+W", func(application.Window) { t.window.Close() })
	t.window.RegisterKeyBinding("CmdOrCtrl+O", func(application.Window) { t.showWindow("") })
	t.window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if t.closed.Load() {
			return
		}
		event.Cancel()
		if shouldLeaveTrayFullscreen(runtime.GOOS, t.window.IsFullscreen()) {
			t.leaveFullscreenThenClose()
			return
		}
		go t.closeWindow()
	})
	// 隐藏到托盘或最小化后才需要系统通知，第一次发生时申请权限
	t.window.OnWindowEvent(events.Common.WindowMinimise, func(*application.WindowEvent) { t.notify.authorize() })
	t.host.Wails.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(event *application.ApplicationEvent) {
		event.Cancel()
		t.showWindow("")
	})
	ready := events.Common.WindowRuntimeReady
	if runtime.GOOS == "windows" {
		ready = events.Windows.WebViewNavigationCompleted
	}
	t.window.OnWindowEvent(ready, func(*application.WindowEvent) {
		if t.windowReady.CompareAndSwap(false, true) && runtime.GOOS == "windows" {
			t.showWindow("")
		}
	})
	if runtime.GOOS == "darwin" {
		t.window.OnWindowEvent(events.Mac.WindowDidExitFullScreen, func(*application.WindowEvent) {
			if t.fullscreenClosing.CompareAndSwap(true, false) {
				go t.closeWindow()
			}
		})
	}
}

func shouldLeaveTrayFullscreen(goos string, fullscreen bool) bool {
	return goos == "darwin" && fullscreen
}

// ShouldQuit 不在原生退出回调中等待对话框，防止阻塞主线程。
func (t *Controller) ShouldQuit() bool {
	// 更新入口已完成同一套排空或立即重启决策，避免创建第二个托盘排空来源。
	if t == nil || t.closed.Load() || t.host.Restarting() {
		return true
	}
	allow, prompt, active := t.requestQuit(traySystemEnding())
	if prompt {
		go t.confirmQuit(active)
	}
	return allow
}

func (t *Controller) confirmQuit(active int) {
	t.activateForDialog()
	dialog := t.host.Wails.Dialog.Question().SetTitle("退出 Sinuo")
	dialog.SetMessage(fmt.Sprintf("仍有 %d 个请求进行中，请选择退出方式。", active))
	choose := func(choice tray.QuitChoice) func() {
		return func() {
			quit := t.chooseQuit(choice)
			t.signal(t.immediate)
			if quit {
				if choice == tray.QuitWait {
					t.autoQuit.Store(true)
				}
				go t.host.Wails.Quit()
			}
		}
	}
	dialog.AddButton("等完成后退出").OnClick(choose(tray.QuitWait))
	dialog.AddButton("立即退出").OnClick(choose(tray.QuitNow))
	dialog.AddButton("取消").SetAsDefault().SetAsCancel().OnClick(choose(tray.QuitCancel))
	dialog.Show()
}

func (t *Controller) closeWindow() {
	if !t.windowMu.TryLock() {
		return
	}
	defer t.windowMu.Unlock()
	// 迁移期间设置库尚不可读，按默认驻留行为隐藏；不抢启动锁，也不提前写提示标记。
	if t.host.Migration().State != "ready" {
		t.hideWindow()
		return
	}
	closeToTray, err := t.readTraySetting("close_to_tray", true)
	if err != nil {
		t.showError(err)
		return
	}
	if !closeToTray {
		t.host.Wails.Quit()
		return
	}
	hintShown, err := t.readTraySetting("tray_hint_shown", false)
	if err != nil {
		t.showError(err)
		return
	}
	if !hintShown {
		t.activateForDialog()
		dialog := t.host.Wails.Dialog.Info().SetTitle("Sinuo 仍在菜单栏运行")
		dialog.SetMessage("关闭窗口后代理会继续运行。点击系统托盘图标可重新打开窗口，或选择退出。")
		dialog.AddButton("知道了").SetAsDefault().OnClick(func() {
			go func() {
				if err := t.host.Settings.UpdateSetting(settings.UpdateSettingInput{Category: "desktop", Key: "tray_hint_shown", Value: "true"}); err != nil {
					t.showError(err)
				}
			}()
		})
		dialog.Show()
	}
	t.hideWindow()
}

func (t *Controller) hideWindow() {
	application.InvokeSync(func() {
		if t.closed.Load() {
			return
		}
		t.window.Hide()
		setTrayWindowVisible(t.window, false)
	})
	t.notify.authorize()
}

func (t *Controller) leaveFullscreenThenClose() {
	if !t.fullscreenClosing.CompareAndSwap(false, true) {
		return
	}
	application.InvokeSync(func() { t.window.UnFullscreen() })
	time.AfterFunc(3*time.Second, func() {
		if t.fullscreenClosing.CompareAndSwap(true, false) {
			go t.closeWindow()
		}
	})
}

func (t *Controller) activateForDialog() {
	application.InvokeSync(trayActivateForDialog)
}

func (t *Controller) showWindow(target string) {
	if t.closed.Load() {
		return
	}
	t.fullscreenClosing.Store(false)
	if target != "" {
		t.navigationMu.Lock()
		t.pendingNavigation = target
		t.navigationMu.Unlock()
	}
	// Windows 第一次导航完成前不调用 Show，避免 WebView2 控制器仍未创建。
	if runtime.GOOS == "windows" && !t.windowReady.Load() {
		return
	}
	application.InvokeSync(func() {
		if t.closed.Load() {
			return
		}
		setTrayWindowVisible(t.window, true)
		t.window.Show()
		if t.window.IsMinimised() {
			t.window.UnMinimise()
		}
		t.window.Focus()
	})
	t.deliverNavigation()
}

func (t *Controller) navigationBecameReady() {
	t.navigationMu.Lock()
	t.navigationReady = true
	t.navigationMu.Unlock()
	t.deliverNavigation()
}

func (t *Controller) deliverNavigation() {
	t.navigationMu.Lock()
	target := t.pendingNavigation
	if t.closed.Load() || !t.navigationReady || target == "" {
		t.navigationMu.Unlock()
		return
	}
	t.pendingNavigation = ""
	t.navigationMu.Unlock()
	t.host.Emit("desktop:navigate", target)
}
