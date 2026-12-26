// Package pricing 管理桌面端的模型定价、渠道规则及追踪器同步。
package pricing

import (
	"log/slog"
	"sync"

	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
)

// Dependencies 由同一个运行实例提供。启动阶段直接用当前依赖初始化价表，避免重复申请宿主锁。
type Dependencies struct {
	Service   *service.ModelPricingService
	Store     *store.SQLiteModelPricingStore
	Tracker   *tracking.UsageTracker
	Logger    *slog.Logger
	Endpoints store.EndpointStore
	Accounts  store.AccountPoolStore
	// 两类倍率共用同一把锁，从读取存储到发布给追踪器保持串行。
	MultiplierLock sync.Locker
}

// API 在宿主读锁内完成定价查询、写入和发布。
type API struct {
	guard   sync.Locker
	current func() Dependencies
}

// New 在每次调用时取得当前依赖，避免持有热重载前的追踪器。
func New(lock sync.Locker, current func() Dependencies) API {
	return API{guard: lock, current: current}
}

func (api API) read() (Dependencies, func()) {
	api.guard.Lock()
	return api.current(), api.guard.Unlock
}
