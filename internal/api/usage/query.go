package usage

import (
	"database/sql"
	"log/slog"
	"sync"

	"sinuo/internal/endpoint"
	"sinuo/internal/middleware"
	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/tracking"
)

// Dependencies 只在当前查询的读锁内使用。运行时图表不要求活动时区已就绪。
type Dependencies struct {
	Policy     func() (*timezonepolicy.Policy, error)
	Tracker    *tracking.UsageTracker
	CoreDB     *sql.DB
	Monitoring *middleware.MonitoringMiddleware
	Endpoints  *endpoint.Manager
	Logger     *slog.Logger
}

// API 读取同一个运行实例的历史与实时数据。
type API struct {
	guard   sync.Locker
	current func() Dependencies
}

// New 使用宿主的读锁，避免在构造时捕获启动前的空依赖。
func New(guard sync.Locker, current func() Dependencies) API {
	return API{guard: guard, current: current}
}

func (api API) read() (Dependencies, func()) {
	api.guard.Lock()
	return api.current(), api.guard.Unlock
}
