package desktop

import (
	"log/slog"

	"sinuo/config"
	"sinuo/internal/api/oauth"
	"sinuo/internal/api/pricing"
	privacyapi "sinuo/internal/api/privacy"
	"sinuo/internal/api/settings"
	"sinuo/internal/api/usage"
	"sinuo/internal/events"
)

// 定价和倍率加载可由已持启动写锁的装配流程直接调用。
func (a *Runtime) pricingDependencies() pricing.Dependencies {
	return pricing.Dependencies{
		Service: a.modelPricingService, Store: a.modelPricingStore, Tracker: a.usageTracker, Logger: a.logger.Load(),
		Endpoints: a.endpointStore, Accounts: a.accountPoolStore, MultiplierLock: &a.multiplierLoadMu,
	}
}

func (a *Runtime) Pricing() pricing.API {
	return pricing.New(a.mu.RLocker(), a.pricingDependencies)
}

func (a *Runtime) settingsDependencies() settings.Dependencies {
	return settings.Dependencies{
		Service: a.settingsService, Config: a.config.Load(), ConfigLock: &a.configMu, Tracker: a.usageTracker,
		PortManager: a.portManager, Logger: a.logger.Load(), LANGate: a.lanAccessGate,
	}
}

func (a *Runtime) Settings() settings.API {
	return settings.New(a.mu.RLocker(), a.settingsDependencies)
}

// Privacy 在原读锁范围内装配服务，保留尚未启动时的空接口。
func (a *Runtime) Privacy() privacyapi.API {
	return privacyapi.New(a.mu.RLocker(), func() privacyapi.Dependencies {
		deps := privacyapi.Dependencies{Privacy: a.privacyService}
		if a.accountPoolService != nil {
			deps.Accounts = a.accountPoolService
		}
		if a.endpointService != nil {
			deps.Endpoints = a.endpointService
		}
		return deps
	}, func(payload any) { a.emit(events.EventPrivacySettingsUpdate, payload) })
}

// OAuth 同一实例的授权入口共享会话，实际发起请求时读取当前配置。
func (a *Runtime) OAuth() *oauth.API {
	a.oauthOnce.Do(func() {
		a.oauthManager = oauth.New(func() (*config.Config, *slog.Logger) {
			a.mu.RLock()
			defer a.mu.RUnlock()
			return a.config.Load(), a.logger.Load()
		})
	})
	return a.oauthManager
}

// Usage 让业务入口在读锁内按需取得当前依赖，托盘统计只在取快照时持锁。
func (a *Runtime) Usage() usage.API {
	return usage.New(a.mu.RLocker(), func() usage.Dependencies {
		return usage.Dependencies{
			Tracker: a.usageTracker, Policy: a.activeTimezonePolicy, CoreDB: a.coreDB(),
			Monitoring: a.monitoringMiddleware, Endpoints: a.endpointManager, Logger: a.logger.Load(),
		}
	})
}
