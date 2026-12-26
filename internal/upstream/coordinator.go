// Package upstream 协调需要账号、端点和模型路由服务共同完成的写入。
package upstream

import (
	"sync"

	"sinuo/internal/service"
)

// Coordinator 的零值即可使用。每个运行实例持有一个协调器，不得在使用后复制。
type Coordinator struct {
	writeMu sync.Mutex
}

// WriteMutex 将组切换、固定选择和 Claude 手动路由纳入相同的写入顺序。
// 取得应用依赖后先释放应用读锁，再申请此锁。
func (c *Coordinator) WriteMutex() *sync.Mutex { return &c.writeMu }

// Bind 在服务初始化前注入同一把锁。服务正常写入时自行加锁，联合事务使用已持锁入口。
func (c *Coordinator) Bind(claude *service.ModelRoutingService, codex *service.CodexModelRoutingService) {
	if claude != nil {
		claude.SetWriteMutex(&c.writeMu)
	}
	if codex != nil {
		codex.SetWriteMutex(&c.writeMu)
	}
}
