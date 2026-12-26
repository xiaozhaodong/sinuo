// Package account 提供桌面端的账号池管理、选择与调度查询。
package account

import (
	"sync"

	"sinuo/internal/upstream"
)

// API 在调用时取得当前账号池服务及同一实例的上游协调器。
type API struct {
	guard   sync.Locker
	current func() upstream.Accounts
}

// New 使用宿主的读锁，普通操作在调用结束后才释放读锁。
func New(lock sync.Locker, current func() upstream.Accounts) API {
	return API{guard: lock, current: current}
}

func (api API) read() (upstream.Accounts, func()) {
	api.guard.Lock()
	return api.current(), api.guard.Unlock
}

// snapshot 仅在获取依赖时持有宿主读锁。执行路由写操作前必须先释放读锁。
func (api API) snapshot() upstream.Accounts {
	d, release := api.read()
	defer release()
	return d
}
