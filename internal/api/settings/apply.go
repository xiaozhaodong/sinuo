package settings

import (
	"context"
	"log/slog"
	"time"

	"sinuo/internal/service"
)

// Apply 是设置服务无返回值的变更回调。
func (d Dependencies) Apply() {
	if _, err := d.ApplySnapshot(); err != nil {
		slog.Error("读取设置失败，保留当前配置", "error", err)
	}
}

// ApplySnapshot 将同一批设置应用到配置副本和追踪器，返回本批的局域网开关供宿主在发布后同步。
func (d Dependencies) ApplySnapshot() (bool, error) {
	if d.Service == nil {
		return false, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ctx, err := d.Service.WithValueSnapshot(ctx)
	if err != nil {
		return false, err
	}

	// 健康检查配置
	d.Config.Health.Timeout = d.Service.GetDuration(ctx, service.CategoryHealth, "timeout", d.Config.Health.Timeout)

	// 请求控制配置
	d.Config.GlobalTimeout = d.Service.GetDuration(ctx, service.CategoryRequest, "global_timeout", d.Config.GlobalTimeout)
	// v7：eof_retry_hint 设置键不变，赋值目标迁移到 Streaming（挂起体系已删除）
	d.Config.Streaming.EOFRetryHint = d.Service.GetBool(ctx, service.CategoryRequest, "eof_retry_hint", d.Config.Streaming.EOFRetryHint)

	// 失败统计与请求内故障转移恒为开启。
	d.Config.FailureTracker.Enabled = true
	d.Config.Failover.Enabled = true

	// 流式传输配置
	d.Config.Streaming.HeartbeatInterval = d.Service.GetDuration(ctx, service.CategoryStreaming, "heartbeat_interval", d.Config.Streaming.HeartbeatInterval)
	d.Config.Streaming.ReadTimeout = d.Service.GetDuration(ctx, service.CategoryStreaming, "read_timeout", d.Config.Streaming.ReadTimeout)
	d.Config.Streaming.MaxIdleTime = d.Service.GetDuration(ctx, service.CategoryStreaming, "max_idle_time", d.Config.Streaming.MaxIdleTime)
	d.Config.Streaming.ResponseHeaderTimeout = d.Service.GetDuration(ctx, service.CategoryStreaming, "response_header_timeout", d.Config.Streaming.ResponseHeaderTimeout)

	// 访问控制配置
	d.Config.Auth.Enabled = d.Service.GetBool(ctx, service.CategoryAuth, "enabled", d.Config.Auth.Enabled)
	d.Config.Auth.Token = getSettingString(ctx, d.Service, service.CategoryAuth, "token", d.Config.Auth.Token)

	// Token 计数配置
	d.Config.TokenCounting.Enabled = d.Service.GetBool(ctx, service.CategoryTokenCounting, "enabled", d.Config.TokenCounting.Enabled)

	// 数据保留：追踪器先于设置服务创建，启动与每次保存时同步保留天数。
	d.applyRetentionSettings(ctx)
	d.applyInputWindows(ctx)

	d.Logger.Debug("已从数据库加载设置")
	return d.lanAccessEnabled(ctx), nil
}

// SyncLANAccessGate 同步数据库中的局域网开关和运行时令牌。单独重载 YAML 时不调用。
func (d Dependencies) SyncLANAccessGate() {
	if d.LANGate == nil || d.Service == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d.SetLANAccessGate(d.lanAccessEnabled(ctx))
}

// SetLANAccessGate 使用和局域网开关同一批次的配置同步访问状态。
func (d Dependencies) SetLANAccessGate(enabled bool) {
	if d.LANGate == nil {
		return
	}
	token := ""
	if d.Config != nil {
		token = d.Config.Auth.Token
	}
	d.LANGate.Update(enabled, token)
}

// LANAccessState 返回访问开关及令牌是否已配置。
func (d Dependencies) LANAccessState() (enabled, tokenConfigured bool) {
	if d.LANGate == nil {
		return false, false
	}
	return d.LANGate.State()
}

// getSettingString 获取字符串设置值（带默认值）
func getSettingString(ctx context.Context, settings *service.SettingsService, category, key, defaultVal string) string {
	val, err := settings.GetValue(ctx, category, key)
	if err != nil || val == "" {
		return defaultVal
	}
	return val
}
