package endpoint

import (
	"context"
	"fmt"
	"time"
)

// v8 端点调度状态 API（收敛方案 §7.5）。
// 用户路由选择统一走 SetClaudeRoutingOverride / ClearClaudeRoutingOverride；
// 本文件只承担配置资格（硬启用 / 参与自动调度）的写入。

// SetEndpointAvailability 设置端点硬启用状态；false 时任何路由模式都不可使用（D7）
func (api API) SetEndpointAvailability(name string, enabled bool) error {
	d := api.snapshot()
	service := d.Upstream.Service
	if service == nil {
		return fmt.Errorf("端点存储服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := service.SetEndpointAvailability(ctx, name, enabled); err != nil {
		return err
	}
	d.EndpointChanged()
	return nil
}

// SetEndpointAutoSchedule 设置端点是否参与自动调度（D6）；
// 关闭后 Auto 模式不自动选择，但仍可手动优选或固定使用
func (api API) SetEndpointAutoSchedule(name string, enabled bool) error {
	d := api.snapshot()
	service := d.Upstream.Service
	if service == nil {
		return fmt.Errorf("端点存储服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := service.SetEndpointAutoSchedule(ctx, name, enabled); err != nil {
		return err
	}
	d.EndpointChanged()
	return nil
}

// ClearEndpointCooldown 手动解除端点冷却：推进故障 epoch、清内存冷却与软失败计数，
// 并同步事务化写入持久化 tombstone。仅当落库成功才报告成功；
// 落库失败置位 pending 标记并推送更新，前端保留稳定重试入口。
func (api API) ClearEndpointCooldown(name string) error {
	d := api.snapshot()
	manager, runtimeStore, endpointStore := d.Upstream.Manager, d.RuntimeStore, d.Store
	if manager == nil || runtimeStore == nil || endpointStore == nil {
		return fmt.Errorf("端点管理器或运行态存储未初始化")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 先取 ID：读取失败 / 不存在时不触碰内存，完全无副作用
	record, err := endpointStore.Get(ctx, name)
	if err != nil {
		return fmt.Errorf("读取端点 '%s' 失败: %w", name, err)
	}
	if record == nil {
		d.Cooldowns.Remove(name) // 端点已删除：清理孤儿 pending
		return fmt.Errorf("端点 '%s' 不存在", name)
	}

	revision, found := manager.ResetEndpointFailureState(name)
	if !found {
		return fmt.Errorf("端点 '%s' 不存在", name)
	}
	if err := runtimeStore.ClearCooldownTombstones(ctx, record.ID, revision); err != nil {
		d.Cooldowns.setPending(name, record.ID, revision, true)
		d.EndpointChanged() // 失败也推送：前端拿到 pending 态，保住重试入口
		return fmt.Errorf("冷却已在内存解除，但持久化清除失败（重启后可能恢复），请在端点行重试: %w", err)
	}
	d.Cooldowns.setPending(name, record.ID, revision, false)
	d.EndpointChanged()
	return nil
}
