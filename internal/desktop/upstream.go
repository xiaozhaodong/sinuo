package desktop

import (
	accountapi "sinuo/internal/api/account"
	endpointapi "sinuo/internal/api/endpoint"
	"sinuo/internal/api/routing"
	"sinuo/internal/upstream"
)

// routingDependencies 既供启动恢复直接使用，也供正常运行时在读锁内获取。
func (a *Runtime) routingDependencies() routing.Dependencies {
	d := routing.Dependencies{
		Coordinator: &a.upstreams, Claude: a.modelRoutingService, Codex: a.codexModelRoutingService,
		Manager: a.endpointManager, Settings: a.settingsService, SettingsStore: a.settingsStore,
		EndpointChanged: a.emitEndpointUpdate,
	}
	if a.ctx != nil {
		d.Notify = a.emit
	}
	return d
}

func (a *Runtime) Routing() routing.API {
	return routing.New(func() routing.Dependencies {
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.routingDependencies()
	})
}

func (a *Runtime) accountDependencies() upstream.Accounts {
	return upstream.Accounts{
		Coordinator: &a.upstreams, Service: a.accountPoolService, Routing: a.codexModelRoutingService,
		SyncMultipliers: a.pricingDependencies().SyncAccountMultipliersToTracker,
		RoutingChanged:  a.Routing().EmitModelRoutingUpdate,
	}
}

func (a *Runtime) Accounts() accountapi.API {
	return accountapi.New(a.mu.RLocker(), a.accountDependencies)
}

func (a *Runtime) endpointDependencies() endpointapi.Dependencies {
	routes := a.routingDependencies()
	return endpointapi.Dependencies{
		Config: a.config.Load(), Store: a.endpointStore, RuntimeStore: a.endpointRuntimeStateStore,
		Cooldowns: &a.cooldowns, EndpointChanged: a.emitEndpointUpdate,
		Upstream: upstream.Endpoints{
			Coordinator: &a.upstreams, Service: a.endpointService, Manager: a.endpointManager, Routing: a.modelRoutingService, Logger: a.logger.Load(),
			ClearOverrideLocked:   func() error { _, err := routes.ClearClaudeRoutingOverrideLocked(); return err },
			RestoreOverrideLocked: routes.RestoreClaudeRoutingOverrideLocked,
			SyncMultipliers:       a.pricingDependencies().SyncEndpointMultipliersToTracker,
			RoutingChanged:        a.Routing().EmitModelRoutingUpdate,
			RemoveCooldown:        a.cooldowns.Remove,
		},
	}
}

func (a *Runtime) Endpoints() endpointapi.API {
	return endpointapi.New(a.mu.RLocker(), a.endpointDependencies)
}
