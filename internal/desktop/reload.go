package desktop

import (
	"context"
	"fmt"

	"sinuo/config"
	"sinuo/internal/logging"
)

// setupConfigReload 设置配置热重载
func (a *Runtime) setupConfigReload() {
	configWatcher, err := config.NewConfigWatcher(a.configPath, a.logger.Load())
	if err != nil {
		a.logger.Load().Error("❌ 配置热重载初始化失败", "error", err)
		return
	}
	a.configWatcher = configWatcher
	a.configWatcher.AddReloadCallback(a.reloadConfig)
	a.logger.Load().Info("🔄 配置热重载已启用")
}

func (a *Runtime) reloadConfig(newCfg *config.Config) error {
	old, err := a.publishReloadedConfig(newCfg)
	if err != nil {
		return err
	}
	// 事件回调可能读取应用状态或写日志，不能持有应用锁、配置锁或日志锁等待。
	if old != nil {
		old.Close()
	}
	a.logger.Load().Info("🔄 配置已重新加载")
	a.emitConfigReloaded()
	return nil
}

func (a *Runtime) publishReloadedConfig(newCfg *config.Config) (*logging.EventEmitter, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.configMu.Lock()
	defer a.configMu.Unlock()
	if a.closing.Load() {
		return nil, context.Canceled
	}

	// 桌面版运行时强制使用用户目录下的日志与数据库路径
	a.applyDesktopRuntimePathOverrides(newCfg)
	// 热重载不会重新绑定监听，配置中的端口可能与启动探测到的实际端口不同。
	if a.proxyServer != nil {
		newCfg.Server.Host = a.config.Load().Server.Host
		newCfg.Server.Port = a.portManager.GetActualPort()
	}
	// 文件只提供基础配置，沿用启动时的数据库覆盖规则。重载文件不重置追踪器或局域网入口。
	deps := a.settingsDependencies()
	deps.Config = newCfg
	deps.Tracker = nil
	if _, err := deps.ApplySnapshot(); err != nil {
		return nil, err
	}
	// 单项保存的全局超时要求重启。重载 YAML 不得提前应用尚未发布的数据库值。
	if a.settingsService != nil {
		newCfg.GlobalTimeout = a.config.Load().GlobalTimeout
	}

	if a.timezonePolicy == nil {
		return nil, fmt.Errorf("活动时区策略未初始化")
	}
	if err := a.timezonePolicy.Update(newCfg.Timezone); err != nil {
		return nil, fmt.Errorf("更新活动时区失败: %w", err)
	}
	if a.usageTracker != nil {
		a.usageTracker.OnTimezoneChanged()
	}

	newLogger, old := a.swapLogger(newCfg.Logging)

	// 更新各组件
	a.configWatcher.UpdateLogger(newLogger)
	a.publishConfig(newCfg)

	return old, nil
}
