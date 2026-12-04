package main

import (
	"errors"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"sinuo/internal/monitor"
	"sinuo/internal/tray"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type appTray struct {
	app                                              *App
	window                                           *application.WebviewWindow
	native                                           *application.SystemTray
	menu                                             *application.Menu
	model                                            []tray.Item     // 非 macOS 面板模式由刷新循环读写
	panel                                            tray.PanelModel // macOS B1 面板模式由刷新循环读写
	panelRefresh                                     chan struct{}
	panelRefreshMu                                   sync.Mutex
	panelRefreshDone                                 chan struct{} // 已请求或正在读快照的同一次刷新
	refresh, immediate, open, done                   chan struct{}
	closed, windowReady, autoQuit, fullscreenClosing atomic.Bool
	metrics                                          atomic.Pointer[monitor.Metrics]
	quit                                             tray.QuitState
	actionMu                                         sync.Mutex
	windowMu                                         sync.Mutex
	navigationMu                                     sync.Mutex
	navigationReady                                  bool
	pendingNavigation                                string
	stats                                            trayTodayStats // stats / statsAt / statsErr 只由刷新循环读写
	statsAt                                          time.Time
	statsErr                                         error
	statsStale                                       atomic.Bool // 一段请求结束、费用落库后置位，下次读快照时重查
	icon                                             trayIcon
	tooltip, label                                   string // 只由刷新循环读写
	notify                                           *trayNotify
	failoverMu                                       sync.Mutex
	failovers                                        []tray.FailoverEntry // 「最近切换」，新的在前
}

type trayIconSetter struct{ native *application.SystemTray }

func (s trayIconSetter) SetFrame(png []byte, template bool) {
	if template {
		s.native.SetTemplateIcon(png)
	} else {
		s.native.SetIcon(png)
	}
}

func (a *App) setupTray(window *application.WebviewWindow) {
	native := a.wailsApp.SystemTray.New()
	t := &appTray{app: a, window: window, native: native, menu: application.NewMenu(),
		refresh: make(chan struct{}, 1), immediate: make(chan struct{}, 1), open: make(chan struct{}, 1), done: make(chan struct{}),
		icon: newTrayIcon(trayIconSetter{native})}
	t.notify = newTrayNotify(t)
	a.tray = t
	t.applyIcon(tray.IconStopped, -1)
	t.native.SetTooltip("Sinuo · 正在启动")
	if trayUseDarwinPanel {
		t.panelRefresh = make(chan struct{}, 1)
		bindDarwinTrayActionHandler(t.handleDarwinPanelAction)
		bindDarwinTrayCopyHandler(t.copyText)
		bindDarwinTrayRevealHandler(t.revealPrivacyValue)
		bindDarwinTrayCopyPrivacyHandler(t.copyValidatedPrivacyValue)
		bindDarwinTrayRefreshHandler(t.refreshBeforeOpen)
		installDarwinTrayMenuHooks()
		registerDarwinTrayIcons()
		initial := tray.BuildPanel(tray.Snapshot{StartupState: "正在启动"})
		t.panel = initial
		syncDarwinTrayPanel(initial)
		// Wails 需要至少一项占位来初始化底层 NSMenu 宿主，首次展开前由原生钩子替换为 B1 视图。
		t.menu.Add("正在启动")
	} else {
		t.appendMenu(t.menu, tray.Build(tray.Snapshot{StartupState: "正在启动"}))
	}
	t.native.SetMenu(t.menu)
	if trayUseDarwinPanel {
		// 常驻菜单由 AppKit 弹出；Wails 兜底弹出时也由原生钩子限时等快照。
		openFallback := func() {
			if !t.closed.Load() && !darwinTrayHasPermanentMenu() {
				t.native.OpenMenu()
			}
		}
		t.native.OnClick(openFallback)
		t.native.OnRightClick(openFallback)
	} else if runtime.GOOS != "linux" {
		t.native.OnClick(func() {
			if runtime.GOOS == "windows" {
				t.showWindow("")
				return
			}
			t.signal(t.open)
		})
		t.native.OnRightClick(func() { t.signal(t.open) })
	} else {
		// beta.27 的 Linux OpenMenu 是空实现；保留默认 SecondaryActivate，
		// 让桌面环境的右键 D-Bus 菜单仍能弹出，左键由桌面环境自行处理。
		t.native.OnClick(func() { t.signal(t.open) })
	}
	t.setupWindowEvents()
	a.wailsApp.Event.On("desktop:navigation-ready", func(*application.CustomEvent) { t.navigationBecameReady() })
	a.wailsApp.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		application.InvokeSync(installTrayPlatformHooks)
		t.notify.start()
		go t.refreshLoop()
		go t.iconLoop()
		t.signal(t.immediate)
	})
}

func (t *appTray) signal(ch chan struct{}) {
	if t.closed.Load() {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (a *App) notifyTray(name string) {
	if a.tray == nil {
		return
	}
	if trayRebuildEvent(name) {
		a.tray.signal(a.tray.refresh)
	}
}

func trayRebuildEvent(name string) bool {
	switch name {
	case EventClaudeRoutingUpdate, EventModelRoutingUpdate, EventClaudeCodeEntryUpdate,
		EventClaudeSubscriptionRateLimit, EventEndpointUpdate, EventCodexSubscriptionProxyStatus,
		EventConfigReloaded, EventAppUpdateStatus, EventPrivacySettingsUpdate:
		return true
	default:
		return false
	}
}

// refreshLoop 串行读快照和更新菜单；事件在 300ms 内合并，点击不等防抖。
func (t *appTray) refreshLoop() {
	var timer *time.Timer
	var changes <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-t.done:
			return
		case <-t.panelRefresh:
			t.refreshDarwinPanel(t.snapshot, true)
		case <-t.open:
			t.rebuild(true, true)
		case <-t.immediate:
			t.rebuild(false, true)
		case <-t.refresh:
			if changes == nil {
				timer = time.NewTimer(300 * time.Millisecond)
				changes = timer.C
			}
		case <-changes:
			changes = nil
			t.rebuild(false, false)
		}
	}
}

func (t *appTray) rebuild(open, force bool) {
	if trayUseDarwinPanel {
		t.refreshDarwinPanel(t.snapshot, false)
		return
	}
	snapshot := t.snapshot()
	model := tray.Build(snapshot)
	tooltip := trayTooltip(model[0].Label, t.setIconStatus(snapshot))
	label := tray.MenuBarText(snapshot)
	if problemsComparable(snapshot) {
		t.notify.problems(tray.Diagnose(snapshot))
	}
	changed := force || !reflect.DeepEqual(t.model, model)
	tooltipChanged, labelChanged := tooltip != t.tooltip, label != t.label
	if t.closed.Load() || (!changed && !open && !tooltipChanged && !labelChanged) {
		return
	}
	application.InvokeSync(func() {
		if t.closed.Load() {
			return
		}
		if changed {
			if sameTrayMenuShape(t.model, model) {
				updateTrayMenu(t.menu, model)
			} else {
				// 拓扑或图标变化才替换菜单项；统计、勾选与标签变化保留正在展开的子菜单。
				t.menu.Destroy()
				t.appendMenu(t.menu, model)
				t.native.SetMenu(t.menu)
			}
		}
		if tooltipChanged {
			t.native.SetTooltip(tooltip)
		}
		if labelChanged {
			t.native.SetLabel(label)
		}
		if open && runtime.GOOS != "linux" {
			t.native.OpenMenu()
		}
	})
	t.model, t.tooltip, t.label = model, tooltip, label
}

func (t *appTray) refreshDarwinPanel(readSnapshot func() tray.Snapshot, onlyIfRequested bool) {
	t.panelRefreshMu.Lock()
	if t.panelRefreshDone == nil && !onlyIfRequested {
		t.panelRefreshDone = make(chan struct{})
	}
	done := t.panelRefreshDone
	t.panelRefreshMu.Unlock()
	if done == nil {
		return // 待处理的打开请求已经由其他刷新信号完成。
	}
	defer func() {
		t.panelRefreshMu.Lock()
		t.panelRefreshDone = nil
		close(done)
		t.panelRefreshMu.Unlock()
	}()
	if t.closed.Load() {
		return
	}
	snapshot := readSnapshot()
	panel := tray.BuildPanel(snapshot)
	if t.closed.Load() {
		return
	}
	if !reflect.DeepEqual(t.panel, panel) {
		syncDarwinTrayPanel(panel)
		t.panel = panel
	}

	statusLine := panel.StatusText
	if panel.Running && snapshot.Address != "" && !panel.Waiting {
		statusLine = "代理运行中 · " + snapshot.Address
	}
	tooltip := trayTooltip(statusLine, t.setIconStatus(snapshot))
	label := tray.MenuBarText(snapshot)
	checkProblems := t.notify != nil && problemsComparable(snapshot)
	tooltipChanged, labelChanged := tooltip != t.tooltip, label != t.label
	if !checkProblems && !tooltipChanged && !labelChanged {
		return
	}
	var problems []tray.Problem
	if checkProblems {
		problems = tray.Diagnose(snapshot)
	}
	// AppKit 可能正在等待这次刷新。菜单模型已经可读，其他 UI 操作异步派发。
	application.InvokeAsync(func() {
		if t.closed.Load() {
			return
		}
		if tooltipChanged {
			t.native.SetTooltip(tooltip)
		}
		if labelChanged {
			t.native.SetLabel(label)
		}
		if checkProblems {
			t.notify.problems(problems)
		}
	})
	t.tooltip, t.label = tooltip, label
}

func (t *appTray) handleDarwinPanelAction(action tray.Action) {
	if t.closed.Load() || action.Kind == "" {
		return
	}
	go t.runAction(action)
}

func (t *appTray) requestPanelRefresh() <-chan struct{} {
	t.panelRefreshMu.Lock()
	defer t.panelRefreshMu.Unlock()
	if t.panelRefreshDone == nil {
		t.panelRefreshDone = make(chan struct{})
		t.signal(t.panelRefresh)
	}
	return t.panelRefreshDone
}

// AppKit 等待后台刷新至多 150ms。超时先使用已有模型，后台继续完成同一次刷新。
func (t *appTray) refreshBeforeOpen() {
	if t.closed.Load() {
		return
	}
	timer := time.NewTimer(150 * time.Millisecond)
	defer timer.Stop()
	done := t.requestPanelRefresh()
	select {
	case <-done:
	case <-t.done:
	case <-timer.C:
	}
}

func sameTrayMenuShape(previous, next []tray.Item) bool {
	if len(previous) != len(next) {
		return false
	}
	for i, item := range next {
		old := previous[i]
		// 图标只在创建菜单项时设置：展开中换图会换上未标模板的图片，因此图标变化也整体重建。
		if old.Separator != item.Separator || old.Checkable != item.Checkable || old.Action != item.Action ||
			old.Icon != item.Icon || !sameTrayMenuShape(old.Children, item.Children) {
			return false
		}
	}
	return true
}

func updateTrayMenu(menu *application.Menu, items []tray.Item) {
	for i, item := range items {
		if item.Separator {
			continue
		}
		native := menu.ItemAt(i)
		native.SetLabel(item.Label).SetEnabled(!item.Disabled)
		if item.Checkable {
			native.SetChecked(item.Checked)
		}
		if len(item.Children) > 0 {
			updateTrayMenu(native.GetSubmenu(), item.Children)
		}
	}
}

// appendMenu 只填充空菜单，菜单项下标与模型一致（updateTrayMenu 同样依赖这一点）。
func (t *appTray) appendMenu(menu *application.Menu, items []tray.Item) {
	for i, item := range items {
		if item.Separator {
			menu.AddSeparator()
			continue
		}
		if len(item.Children) > 0 {
			t.appendMenu(menu.AddSubmenu(item.Label), item.Children)
			setTrayMenuIcon(menu.ItemAt(i), item.Icon)
			continue
		}
		var native *application.MenuItem
		if item.Checkable {
			native = menu.AddCheckbox(item.Label, item.Checked)
		} else {
			native = menu.Add(item.Label)
		}
		setTrayMenuIcon(native, item.Icon)
		native.SetEnabled(!item.Disabled)
		if item.Shortcut != "" {
			native.SetAccelerator(item.Shortcut)
		}
		if item.Action.Kind != "" {
			action := item.Action
			native.OnClick(func(*application.Context) { go t.runAction(action) })
		}
	}
}

// setTrayMenuIcon 只在 macOS 生效：打开菜单前由平台钩子标成模板图，随深色、高亮与置灰着色；
// Windows / Linux 菜单的深浅色不受我们控制，黑色图标可能看不清，保持无图标。
func setTrayMenuIcon(native *application.MenuItem, name string) {
	if !trayMenuIcons || native == nil || name == "" {
		return
	}
	if icon := tray.MenuIcon(name); icon != nil {
		native.SetBitmap(icon)
	}
}

func (t *appTray) copyText(text string) bool {
	if t.closed.Load() || text == "" {
		return false
	}
	if !t.app.wailsApp.Clipboard.SetText(text) {
		go t.showError(errors.New("复制到剪贴板失败"))
		return false
	}
	return true
}

var errTrayCopyFailed = errors.New("复制到剪贴板失败")

func (t *appTray) revealPrivacyValue(token, entryID string) (string, error) {
	if t.closed.Load() {
		return "", errors.New("托盘已关闭")
	}
	return t.app.RevealPrivacyRestoreValue(token, entryID)
}

// copyValidatedPrivacyValue 按当前内存字典重新校验条目有效性后写入剪贴板；
// 原值卡片「复制」与原生「复制原值」菜单项共用此路径。
func (t *appTray) copyValidatedPrivacyValue(token, entryID string) error {
	raw, err := t.revealPrivacyValue(token, entryID)
	if err != nil {
		t.signal(t.immediate)
		return err
	}
	if !t.copyText(raw) {
		return errTrayCopyFailed
	}
	return nil
}

func (t *appTray) copyPrivacyValue(token, entryID string) {
	if err := t.copyValidatedPrivacyValue(token, entryID); err != nil && !errors.Is(err, errTrayCopyFailed) {
		go t.showError(err)
	}
}

func (t *appTray) runAction(action tray.Action) {
	if t.closed.Load() {
		return
	}
	switch action.Kind {
	case "navigate":
		t.showWindow(action.Target)
		return
	case "copy":
		// 只写剪贴板，不改任何状态，不进写入锁
		t.copyText(action.Target)
		return
	case "privacy_copy_value":
		t.copyPrivacyValue(action.Target, action.Mode)
		return
	case "quit":
		t.app.wailsApp.Quit()
		return
	}
	t.actionMu.Lock()
	defer t.actionMu.Unlock()
	if err := executeTrayActionWithReceipt(t.app, action, t.confirm, t.sendSwitchReceipt); err != nil {
		t.showError(err)
	}
	// 包括失败或取消后的读回，清除原生 checkbox 在回调前自行切换的显示状态。
	t.signal(t.immediate)
	t.app.emit("desktop:settings-update", nil)
}

// confirm 弹出原生确认框并等待选择；在 runAction 的 actionMu 内调用，确认期间其他托盘写入排队。
func (t *appTray) confirm(c trayConfirm) bool {
	if t.closed.Load() {
		return false
	}
	t.activateForDialog()
	choice := make(chan bool, 1)
	dialog := t.app.wailsApp.Dialog.Question().SetTitle(c.Title).SetMessage(c.Message)
	ok := dialog.AddButton(c.Confirm).OnClick(func() { choice <- true })
	cancel := dialog.AddButton("取消").SetAsCancel().OnClick(func() { choice <- false })
	if c.Destructive {
		cancel.SetAsDefault()
	} else {
		ok.SetAsDefault()
	}
	dialog.Show()
	select {
	case confirmed := <-choice:
		return confirmed
	case <-t.done:
		return false
	}
}

func (t *appTray) showError(err error) {
	if t.closed.Load() {
		return
	}
	t.activateForDialog()
	var warning trayWarning
	if errors.As(err, &warning) {
		t.app.wailsApp.Dialog.Warning().SetTitle("Sinuo").SetMessage(warning.message).Show()
		return
	}
	t.app.wailsApp.Dialog.Error().SetTitle("Sinuo").SetMessage(err.Error()).Show()
}

func (a *App) attachTrayMetrics(metrics *monitor.Metrics) {
	if a.tray == nil {
		return
	}
	t := a.tray
	t.metrics.Store(metrics)
	changes, cancel := metrics.SubscribeActiveConnections()
	requests, cancelRequests := metrics.RequestActivity().Subscribe()
	go func() {
		defer cancel()
		defer cancelRequests()
		for {
			select {
			case <-t.done:
				return
			case _, ok := <-requests:
				if !ok || t.metrics.Load() != metrics {
					return
				}
				t.handleActiveConnectionChange()
			case _, ok := <-changes:
				if !ok || t.metrics.Load() != metrics {
					return
				}
				t.handleActiveConnectionChange()
			}
		}
	}()
}

func (t *appTray) handleActiveConnectionChange() {
	t.signal(t.icon.wake)
	active := t.activeCount()
	if t.quit.Waiting() {
		t.signal(t.refresh)
	}
	if t.quit.Drained(active) {
		t.autoQuit.Store(true)
		t.app.wailsApp.Quit()
	}
}

func (t *appTray) activeCount() int {
	if metrics := t.metrics.Load(); metrics != nil {
		return metrics.RequestActivity().Count()
	}
	return 0
}

func (a *App) stopTray() {
	if a.tray != nil && a.tray.closed.CompareAndSwap(false, true) {
		unbindDarwinTrayActionHandler()
		unbindDarwinTrayCopyHandler()
		unbindDarwinTrayRevealHandler()
		unbindDarwinTrayCopyPrivacyHandler()
		unbindDarwinTrayRefreshHandler()
		close(a.tray.done)
	}
}
