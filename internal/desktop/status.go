package desktop

import (
	"fmt"
	"net"
	"sync"
	"time"

	timezonepolicy "sinuo/internal/timezone"
)

// 端口检测缓存（避免频繁 TCP 连接）
// 使用 map 绑定到具体的 host:port，避免配置更改后返回旧端口状态
type portCheckCacheEntry struct {
	result    bool
	timestamp time.Time
}

var (
	portCheckCacheMap = make(map[string]portCheckCacheEntry) // key: "host:port"
	portCheckCacheMu  sync.RWMutex
	portCheckCacheTTL = 500 * time.Millisecond // 缓存有效期
)

// ============================================================
// 系统状态 API
// ============================================================

// SystemStatus 系统状态结构
type SystemStatus struct {
	Version       string `json:"version"`
	Uptime        string `json:"uptime"`
	UptimeSeconds int64  `json:"uptime_seconds"`
	StartTime     string `json:"start_time"` // ISO8601 格式的启动时间
	ProxyPort     int    `json:"proxy_port"`
	ProxyHost     string `json:"proxy_host"`
	ProxyRunning  bool   `json:"proxy_running"`
	ConfigPath    string `json:"config_path"`
	AuthEnabled   bool   `json:"auth_enabled"`
}

// GetSystemStatus 获取系统状态
func (a *Runtime) GetSystemStatus() SystemStatus {
	// 仅在 ServiceStartup 尚未完成时允许锁竞争降级为启动快照；运行期间
	// 配置热重载持有写锁时必须等待，避免短暂返回 proxy_running=false。
	startupPending := true
	if a.startupDone != nil {
		select {
		case <-a.startupDone:
			startupPending = false
		default:
		}
	}
	if startupPending && !a.mu.TryRLock() {
		// 首次解析的路径可能尚未发布，不能在无锁快照中读取正在变化的字符串。
		a.migrationMu.RLock()
		defer a.migrationMu.RUnlock()
		uptime := time.Since(a.startTime)
		return SystemStatus{
			Version:       a.build.Version,
			Uptime:        formatDuration(uptime),
			UptimeSeconds: int64(uptime.Seconds()),
			StartTime:     timezonepolicy.FormatAPI(a.startTime),
			ConfigPath:    a.configPath,
		}
	}
	if !startupPending {
		a.mu.RLock()
	}
	defer a.mu.RUnlock()

	uptime := time.Since(a.startTime)

	status := SystemStatus{
		Version:       a.build.Version,
		Uptime:        formatDuration(uptime),
		UptimeSeconds: int64(uptime.Seconds()),
		StartTime:     timezonepolicy.FormatAPI(a.startTime),
		ProxyRunning:  a.isRunning && a.proxyServer != nil,
		ConfigPath:    a.configPath,
	}

	if cfg := a.config.Load(); cfg != nil {
		status.ProxyPort = cfg.Server.Port
		status.ProxyHost = cfg.Server.Host
		status.AuthEnabled = cfg.Auth.Enabled

		// 真正检测端口是否在监听
		if status.ProxyRunning {
			status.ProxyRunning = a.checkPortListening(status.ProxyHost, status.ProxyPort)
		}
	}

	return status
}

// checkPortListening 检测端口是否在监听（带缓存，避免频繁 TCP 连接）
func (a *Runtime) checkPortListening(host string, port int) bool {
	// 使用 net.JoinHostPort 正确处理 IPv6 地址
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))

	// 先检查缓存（绑定到具体的 host:port）
	portCheckCacheMu.RLock()
	if entry, ok := portCheckCacheMap[addr]; ok {
		if time.Since(entry.timestamp) < portCheckCacheTTL {
			portCheckCacheMu.RUnlock()
			return entry.result
		}
	}
	portCheckCacheMu.RUnlock()

	// 缓存过期或不存在，执行真实检测
	conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)

	result := err == nil
	if conn != nil {
		conn.Close()
	}

	// 更新缓存
	portCheckCacheMu.Lock()
	portCheckCacheMap[addr] = portCheckCacheEntry{
		result:    result,
		timestamp: time.Now(),
	}
	portCheckCacheMu.Unlock()

	return result
}

// ============================================================
// 配置 API
// ============================================================

// ConfigInfo 配置信息（脱敏）
type ConfigInfo struct {
	Timezone        string `json:"timezone"`
	ServerHost      string `json:"server_host"`
	ServerPort      int    `json:"server_port"`
	AuthEnabled     bool   `json:"auth_enabled"`
	ProxyEnabled    bool   `json:"proxy_enabled"`
	TrackingEnabled bool   `json:"tracking_enabled"`
	FailoverEnabled bool   `json:"failover_enabled"`
}

// GetConfig 获取当前配置（脱敏）
func (a *Runtime) GetConfig() ConfigInfo {
	a.mu.RLock()
	defer a.mu.RUnlock()

	cfg := a.config.Load()
	if cfg == nil {
		return ConfigInfo{}
	}

	return ConfigInfo{
		Timezone:        cfg.Timezone,
		ServerHost:      cfg.Server.Host,
		ServerPort:      cfg.Server.Port,
		AuthEnabled:     cfg.Auth.Enabled,
		ProxyEnabled:    cfg.Proxy.Enabled,
		TrackingEnabled: cfg.UsageTracking.Enabled,
		FailoverEnabled: cfg.Failover.Enabled,
	}
}

// ============================================================
// 系统功能 API
// ============================================================

// GetProxyURL 获取代理 URL
func (a *Runtime) GetProxyURL() string {
	a.mu.RLock()
	defer a.mu.RUnlock()

	cfg := a.config.Load()
	if cfg == nil {
		return ""
	}

	return fmt.Sprintf("http://%s:%d", cfg.Server.Host, cfg.Server.Port)
}

// IsProxyRunning 检查代理是否运行中
func (a *Runtime) IsProxyRunning() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.isRunning
}

// ============================================================
// 辅助函数
// ============================================================

// formatDuration 格式化时长
func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h := d / time.Hour
	d -= h * time.Hour
	m := d / time.Minute
	d -= m * time.Minute
	s := d / time.Second

	if h > 0 {
		return fmt.Sprintf("%dh%dm%ds", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%dm%ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func (a *Runtime) activeTimezonePolicy() (*timezonepolicy.Policy, error) {
	if a != nil && a.timezonePolicy != nil {
		return a.timezonePolicy.Snapshot(), nil
	}
	if a != nil && a.usageTracker != nil && a.usageTracker.TimezonePolicy() != nil {
		return a.usageTracker.TimezonePolicy().Snapshot(), nil
	}
	if a != nil {
		if cfg := a.config.Load(); cfg != nil && cfg.Timezone != "" {
			return timezonepolicy.New(cfg.Timezone)
		}
	}
	return nil, fmt.Errorf("active timezone policy is not initialized")
}
