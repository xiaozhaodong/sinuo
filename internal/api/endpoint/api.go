// Package endpoint 提供桌面端的端点管理、检测、调度及存储接口。
package endpoint

import (
	"sync"

	"sinuo/config"
	"sinuo/internal/store"
	"sinuo/internal/upstream"
)

// Dependencies 为当前运行实例的端点服务和状态，冷却标记由同一实例的删除流程共用。
type Dependencies struct {
	Upstream        upstream.Endpoints
	Config          *config.Config
	Store           store.EndpointStore
	RuntimeStore    store.EndpointRuntimeStateStore
	Cooldowns       *Cooldowns
	EndpointChanged func()
}

// API 按各入口既有的持锁范围访问宿主。
type API struct {
	guard   sync.Locker
	current func() Dependencies
}

// New 接收应用读锁与动态依赖，避免在初始化前捕获空服务。
func New(guard sync.Locker, current func() Dependencies) API {
	return API{guard: guard, current: current}
}

func (api API) read() (Dependencies, func()) {
	api.guard.Lock()
	return api.current(), api.guard.Unlock
}

// snapshot 取出依赖后立即释放应用读锁，避免持锁等待路由写入或连通性检测。
func (api API) snapshot() Dependencies {
	d, release := api.read()
	release()
	return d
}
