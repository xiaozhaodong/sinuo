// app_claude_code_entry.go - Claude Code 专用入口装配与 Wails API
// 创建时间: 2026-09-24
//
// 入口复用主端口的代理处理器（带日志中间件、不带 AuthMiddleware），只多一层边界校验与入口标记：
// 订阅直通模式直连 Anthropic 官方，端点模式与主端口一样走端点调度。
// 启动时按持久化配置决定是否监听；绑定失败只记录错误，不影响主端口与其他入口。
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"sinuo/internal/endpoint"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
)

// claudeCodeEntryStopTimeout 停用或改端口时等待在途请求的上限，超时后强制关闭
const claudeCodeEntryStopTimeout = 10 * time.Second

// EventClaudeCodeEntryUpdate 入口配置或运行态变化后推送给前端（设置卡片与请求页切换栏共用）
const EventClaudeCodeEntryUpdate = "claude-code-entry:update"

// ClaudeCodeEntryInfo 前端展示用的入口状态
type ClaudeCodeEntryInfo struct {
	Enabled    bool   `json:"enabled"`     // 持久化的启用意图
	ListenPort int    `json:"listen_port"` // 持久化的端口
	Mode       string `json:"mode"`        // 接入模式：subscription / endpoint
	BaseURL    string `json:"base_url"`    // Claude Code 的 ANTHROPIC_BASE_URL
	Running    bool   `json:"running"`     // 当前是否在监听
	Error      string `json:"error"`       // 最近一次启动失败或监听异常

	ClientPath      string `json:"client_path"`
	ClientURL       string `json:"client_url"`
	ClientRoute     string `json:"client_route"` // 当前地址指向的运行中入口：main / dedicated / 空
	ClientManaged   bool   `json:"client_managed"`
	ClientChanged   bool   `json:"client_changed"`
	ClientNeedsSync bool   `json:"client_needs_sync"`
	ClientPending   bool   `json:"client_pending"`
	ClientError     string `json:"client_error"`
	ClientRestart   bool   `json:"client_restart"`
}

// ClaudeCodeEntryInput 保存入口配置的输入
type ClaudeCodeEntryInput struct {
	Enabled      bool   `json:"enabled"`
	ListenPort   int    `json:"listen_port"`
	Mode         string `json:"mode"`
	AccessAction string `json:"access_action,omitempty"`
	PreviewToken string `json:"preview_token,omitempty"`
}

func (input ClaudeCodeEntryInput) settings() service.ClaudeCodeEntryInput {
	return service.ClaudeCodeEntryInput{Enabled: input.Enabled, ListenPort: input.ListenPort, Mode: input.Mode}
}

// setupClaudeCodeEntry 装配入口；必须在 setupProxyHandler 之后调用。
// startup 已持有 a.mu（shutdown 也在 a.mu 下读取运行态）；Wails API 走 claudeCodeEntryMu，这里一并持有。
func (a *App) setupClaudeCodeEntry(ctx context.Context) {
	if a.settingsStore == nil || a.proxyHandler == nil || a.loggingMiddleware == nil {
		a.logger.Warn("⚠️ Claude Code 入口未装配：设置存储或代理处理器不可用")
		return
	}
	a.claudeCodeEntryMu.Lock()
	defer a.claudeCodeEntryMu.Unlock()
	a.claudeCodeEntrySettings = service.NewClaudeCodeEntrySettingsService(a.settingsStore)
	a.claudeCodeEntryRuntime = proxy.NewClaudeCodeEntryRuntime(a.loggingMiddleware.Wrap(a.proxyHandler), a.logger)
	a.claudeCodeEntryProxy = a.proxyHandler

	cfg, err := a.claudeCodeEntrySettings.Load(ctx)
	if err != nil {
		a.logger.Error("❌ Claude Code 入口配置读取失败，未启动", "error", err)
		return
	}
	reconciled, reconcileErr := a.reconcileClaudeAccessOnStartupLocked(ctx, cfg, a.claudeMainEntryLocked())
	if reconcileErr != nil {
		a.logger.Warn("⚠️ Claude Code 有待完成的接入操作", "error", reconcileErr)
	}
	if reconciled && reconcileErr == nil {
		return
	}
	if err := a.applyClaudeCodeEntryLocked(ctx, cfg); err != nil {
		a.logger.Error("❌ Claude Code 入口启动失败", "error", err)
	}
}

// GetClaudeCodeEntryStatus 返回入口配置与运行态
func (a *App) GetClaudeCodeEntryStatus() (ClaudeCodeEntryInfo, error) {
	main := a.claudeMainEntry()
	a.claudeCodeEntryMu.Lock()
	defer a.claudeCodeEntryMu.Unlock()
	cfg, err := a.loadClaudeCodeEntryLocked(context.Background())
	if err != nil {
		return ClaudeCodeEntryInfo{}, err
	}
	return a.claudeCodeEntryInfoLocked(cfg, main), nil
}

// PreviewClaudeCodeAccess 预览此次启停、端口变更或单独接入操作，供页面和托盘共用。
func (a *App) PreviewClaudeCodeAccess(input ClaudeCodeEntryInput) (ClaudeCodeAccessPreview, error) {
	main := a.claudeMainEntry()
	a.claudeCodeEntryMu.Lock()
	defer a.claudeCodeEntryMu.Unlock()
	_, p, err := a.previewClaudeCodeAccessLocked(context.Background(), input, main)
	return p.preview, err
}

func (a *App) previewClaudeCodeAccessLocked(ctx context.Context, input ClaudeCodeEntryInput, main claudeMainEntry) (service.ClaudeCodeEntryConfig, claudeAccessPlan, error) {
	current, err := a.loadClaudeCodeEntryLocked(ctx)
	if err != nil {
		return current, claudeAccessPlan{}, err
	}
	next := current
	action := input.AccessAction
	switch action {
	case "":
		next, err = current.WithInput(input.settings())
	case "enable", "disable", "set_port":
		request := current.Input()
		if action == "set_port" {
			request.ListenPort = input.ListenPort
		} else {
			request.Enabled = action == "enable"
		}
		next, err = current.WithInput(request)
		action = ""
	}
	if err != nil {
		return current, claudeAccessPlan{}, err
	}
	p, err := a.planClaudeAccessLocked(ctx, current, next, action, main)
	return current, p, err
}

// SaveClaudeCodeEntrySettings 保存配置并立即应用，涉及客户端配置或切换监听时核验预览标识。
func (a *App) SaveClaudeCodeEntrySettings(input ClaudeCodeEntryInput) (ClaudeCodeEntryInfo, error) {
	ctx := context.Background()
	main := a.claudeMainEntry()
	a.claudeCodeEntryMu.Lock()
	defer a.claudeCodeEntryMu.Unlock()
	current, p, err := a.previewClaudeCodeAccessLocked(ctx, input, main)
	var info ClaudeCodeEntryInfo
	emittable := false
	if err == nil {
		info, err = a.applyClaudeCodeAccessPlanLocked(ctx, current, p, input.PreviewToken, main)
		emittable = err == nil
		if err != nil {
			// 请求出错时也显示最新待完成状态，便于就地重试或撤回。
			if saved, readErr := a.loadClaudeCodeEntryLocked(ctx); readErr == nil {
				info, emittable = a.claudeCodeEntryInfoLocked(saved, main), true
			}
		}
	}
	if emittable {
		a.emitClaudeCodeEntryUpdate(info)
	}
	return info, err
}

func (a *App) applyClaudeCodeAccessPlanLocked(ctx context.Context, current service.ClaudeCodeEntryConfig, p claudeAccessPlan, token string, main claudeMainEntry) (ClaudeCodeEntryInfo, error) {
	if (p.confirm || token != "") && (token == "" || token != p.preview.Token) {
		return ClaudeCodeEntryInfo{}, errors.New("Claude Code 接入状态或预览内容已变化，请重新预览并确认")
	}
	if p.preview.Blocker != "" {
		return ClaudeCodeEntryInfo{}, errors.New(p.preview.Blocker)
	}
	if !p.confirm && p.next.Access != nil && p.next.Enabled && current.Mode != p.next.Mode &&
		p.next.Mode == endpoint.ClaudeCodeEntryModeSubscription {
		_, settings, err := readClaudeClientSettings()
		if err != nil {
			return ClaudeCodeEntryInfo{}, err
		}
		if err := checkClaudeSubscriptionCredentials(settings); err != nil {
			return ClaudeCodeEntryInfo{}, err
		}
	}
	if err := a.commitClaudeAccessLocked(ctx, current, p, main); err != nil {
		return ClaudeCodeEntryInfo{}, err
	}
	info := a.claudeCodeEntryInfoLocked(p.next, main)
	info.ClientRestart = p.preview.Changes
	return info, nil
}

// SetClaudeCodeEntryMode 供入口页、请求页和托盘热切换，只改已有配置里的模式。
func (a *App) SetClaudeCodeEntryMode(mode string) (ClaudeCodeEntryInfo, error) {
	ctx := context.Background()
	main := a.claudeMainEntry()
	a.claudeCodeEntryMu.Lock()
	defer a.claudeCodeEntryMu.Unlock()
	current, err := a.loadClaudeCodeEntryLocked(ctx)
	var info ClaudeCodeEntryInfo
	if err == nil && (current.Pending != nil || a.closing.Load()) {
		err = errors.New("请先处理待完成的 Claude Code 接入操作，或在 Sinuo 下次启动后再切换模式")
	}
	if err == nil {
		input := current.Input()
		input.Mode = mode
		var next service.ClaudeCodeEntryConfig
		next, err = current.WithInput(input)
		if err == nil {
			info, err = a.applyClaudeCodeAccessPlanLocked(ctx, current, claudeAccessPlan{next: next}, "", main)
		}
	}
	if err == nil {
		a.emitClaudeCodeEntryUpdate(info)
	}
	return info, err
}

// applyClaudeCodeEntryLocked 应用入口配置；先切订阅额度开关再应用：切走时凭据立即丢弃、
// 旧模式下还没切完的请求不再记凭据，切回时也不会漏记新请求。调用方须持有 claudeCodeEntryMu
func (a *App) applyClaudeCodeEntryLocked(ctx context.Context, cfg service.ClaudeCodeEntryConfig) error {
	return a.claudeCodeEntryRuntime.ApplyWith(ctx, cfg.Enabled, cfg.ListenAddr(), claudeCodeEntryPolicy(cfg), func() error {
		a.setClaudeCodeQuotaActive(cfg)
		return nil
	})
}

func (a *App) setClaudeCodeQuotaActive(cfg service.ClaudeCodeEntryConfig) {
	if a.claudeCodeEntryProxy != nil {
		a.claudeCodeEntryProxy.SetClaudeSubscriptionQuotaActive(cfg.Enabled && cfg.Mode == endpoint.ClaudeCodeEntryModeSubscription)
	}
}

func (a *App) readyClaudeCodeEntryLocked() bool {
	return a.claudeCodeEntrySettings != nil && a.claudeCodeEntryRuntime != nil
}

func (a *App) loadClaudeCodeEntryLocked(ctx context.Context) (service.ClaudeCodeEntryConfig, error) {
	if !a.readyClaudeCodeEntryLocked() {
		return service.ClaudeCodeEntryConfig{}, fmt.Errorf("Claude Code 入口未初始化")
	}
	return a.claudeCodeEntrySettings.Load(ctx)
}

// claudeCodeEntryInfoLocked 组合持久化配置与运行态；调用方须持有 claudeCodeEntryMu。
func (a *App) claudeCodeEntryInfoLocked(cfg service.ClaudeCodeEntryConfig, main claudeMainEntry) ClaudeCodeEntryInfo {
	status := a.claudeCodeEntryRuntime.Status()
	info := ClaudeCodeEntryInfo{
		Enabled:    cfg.Enabled,
		ListenPort: cfg.ListenPort,
		Mode:       cfg.Mode,
		BaseURL:    cfg.BaseURL(),
		Running:    status.Running,
		Error:      status.Error,
	}
	describeClaudeClient(&info, cfg, main, status.ListenAddr)
	return info
}

func (a *App) emitClaudeCodeEntryUpdate(info ClaudeCodeEntryInfo) {
	if a.ctx == nil {
		return
	}
	a.emit(EventClaudeCodeEntryUpdate, info)
}

// claudeCodeEntryPolicy 把持久化配置转换为运行态策略
func claudeCodeEntryPolicy(cfg service.ClaudeCodeEntryConfig) proxy.ClaudeCodeEntryPolicy {
	return proxy.ClaudeCodeEntryPolicy{Mode: cfg.Mode}
}
