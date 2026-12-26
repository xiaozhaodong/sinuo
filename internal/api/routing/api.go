// Package routing 提供两套模型路由和 Claude 手动覆盖的桌面接口。
package routing

import (
	"sinuo/internal/endpoint"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/upstream"
)

// Dependencies 只在短暂持有应用读锁时读取。启动恢复直接使用已装配的依赖。
type Dependencies struct {
	Coordinator     *upstream.Coordinator
	Claude          *service.ModelRoutingService
	Codex           *service.CodexModelRoutingService
	Manager         *endpoint.Manager
	Settings        *service.SettingsService
	SettingsStore   store.SettingsStore
	Notify          func(string, any)
	EndpointChanged func()
}

// API 在申请路由锁或等待数据库之前释放应用读锁。
type API struct {
	snapshot func() Dependencies
}

func New(snapshot func() Dependencies) API { return API{snapshot: snapshot} }
