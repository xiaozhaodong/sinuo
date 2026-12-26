package endpoint

import "sync"

// Cooldowns 记录手动解除冷却后尚未持久化的状态。零值可直接使用。
type Cooldowns struct {
	mu      sync.Mutex
	entries map[string]cooldownEntry
}

type cooldownEntry struct {
	endpointID int64
	revision   int64
	pending    bool
}

// 成功时仍保留最新版本号，防止更早的调用在失败返回后重新标记为待重试。
func (c *Cooldowns) setPending(name string, endpointID, revision int64, pending bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.entries[name]; ok && existing.revision > revision {
		return
	}
	if c.entries == nil {
		c.entries = make(map[string]cooldownEntry)
	}
	c.entries[name] = cooldownEntry{endpointID: endpointID, revision: revision, pending: pending}
}

func (c *Cooldowns) isPending(name string, endpointID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[name]
	return entry.pending && entry.endpointID == endpointID
}

// Remove 在端点删除成功或确认已不存在时清理待重试标记。
func (c *Cooldowns) Remove(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, name)
}
