// Package privacy 提供桌面端隐私设置、规则、来源和回填字典的管理接口。
package privacy

import (
	"context"
	"errors"
	"sync"

	"sinuo/internal/service"
	"sinuo/internal/store"
)

// AccountReader 只读取导入候选，提交时按 ID 重新确认当前账号。
type AccountReader interface {
	ListAccounts(ctx context.Context, includeDisabled bool) ([]*store.UpstreamAccountRecord, error)
	GetAccount(ctx context.Context, id int64) (*store.UpstreamAccountRecord, error)
}

// EndpointReader 仅用于从当前端点清单中读取导入候选。
type EndpointReader interface {
	ListEndpoints(ctx context.Context) ([]*store.EndpointRecord, error)
}

// Dependencies 在当前操作的读锁内有效。账号或端点未启用时对应接口为 nil。
type Dependencies struct {
	Privacy   *service.PrivacyService
	Accounts  AccountReader
	Endpoints EndpointReader
}

func (d Dependencies) service() (*service.PrivacyService, error) {
	if d.Privacy == nil {
		return nil, errors.New("隐私保护服务未启用（需要开启 usage_tracking）")
	}
	return d.Privacy, nil
}

// API 与代理、托盘复用同一隐私服务。
type API struct {
	guard   sync.Locker
	current func() Dependencies
	notify  func(any)
}

// New 使用宿主的读锁按需获取依赖。设置和字典变更在解锁后同步通知宿主。
func New(guard sync.Locker, current func() Dependencies, notify func(any)) API {
	return API{guard: guard, current: current, notify: notify}
}

func (api API) read() (Dependencies, func()) {
	api.guard.Lock()
	return api.current(), api.guard.Unlock
}
