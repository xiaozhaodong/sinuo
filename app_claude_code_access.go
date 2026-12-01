package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"sinuo/config"
	"sinuo/internal/clientaccess"
	"sinuo/internal/endpoint"
	"sinuo/internal/service"
)

// ClaudeCodeAccessPreview 是可交给页面和托盘显示的预览，地址内的凭据已隐藏。
type ClaudeCodeAccessPreview struct {
	Token   string `json:"token"`
	Path    string `json:"path"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Message string `json:"message"`
	Blocker string `json:"blocker"`
	Changes bool   `json:"changes"`
}

type claudeMainEntry struct {
	addr    string
	auth    config.AuthConfig
	current func() (claudeMainEntry, error)
}

func (m claudeMainEntry) baseURL() string {
	if m.addr == "" {
		return ""
	}
	return "http://" + m.addr
}

func (a *App) claudeMainEntryLocked() claudeMainEntry {
	if a.proxyServer == nil || a.portManager == nil || a.config == nil || a.shutdownDone != nil || a.closing.Load() {
		return claudeMainEntry{}
	}
	port := a.portManager.GetActualPort()
	if port < 1 {
		return claudeMainEntry{}
	}
	return claudeMainEntry{
		addr: net.JoinHostPort(service.ClaudeCodeEntryListenHost, strconv.Itoa(port)),
		auth: a.config.Auth,
	}
}

// 主端口取快照后再拿入口锁，和启动持有 App 锁的顺序相容。
func (a *App) claudeMainEntry() claudeMainEntry {
	a.mu.RLock()
	defer a.mu.RUnlock()
	main := a.claudeMainEntryLocked()
	main.current = func() (claudeMainEntry, error) {
		// 入口操作已经拿了入口锁。若 App 设置正在变更，让用户重试而不是倒序阻塞锁。
		if !a.mu.TryRLock() {
			return claudeMainEntry{}, errors.New("Sinuo 正在更新主端口状态，请重新预览")
		}
		defer a.mu.RUnlock()
		return a.claudeMainEntryLocked(), nil
	}
	return main
}

func (m claudeMainEntry) check(ctx context.Context, settings clientaccess.ClaudeSettings) error {
	if m.current != nil {
		live, err := m.current()
		if err != nil {
			return err
		}
		if live.addr != m.addr {
			return errors.New("Sinuo 主端口状态已变化，请重新预览")
		}
		m.auth = live.auth
	}
	if err := checkClaudeMainListener(ctx, m.addr); err != nil {
		return err
	}
	if m.auth.Enabled && !settings.MatchesMainToken(m.auth.Token) {
		return errors.New("Sinuo 主端口已开启访问鉴权，未能确认 Claude Code 已配置匹配的令牌。请先在 Claude Code 配置访问令牌，或调整 Sinuo 的主端口鉴权设置")
	}
	return nil
}

func checkClaudeMainListener(ctx context.Context, addr string) error {
	if addr == "" {
		return errors.New("Sinuo 主端口尚未监听")
	}
	dialer := net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("Sinuo 主端口 %s 连接失败: %w", addr, err)
	}
	_ = conn.Close()
	return nil
}

func readClaudeClientSettings() (string, clientaccess.ClaudeSettings, error) {
	path, err := clientaccess.ClaudeSettingsPath()
	if err != nil {
		return "", clientaccess.ClaudeSettings{}, err
	}
	settings, err := clientaccess.ReadClaudeSettings(path)
	return path, settings, err
}

type claudeAccessPlan struct {
	preview  ClaudeCodeAccessPreview
	settings clientaccess.ClaudeSettings
	next     service.ClaudeCodeEntryConfig
	target   service.ClaudeBaseURL
	route    string
	confirm  bool
}

const (
	claudeAccessConnect  = "connect"
	claudeAccessDetach   = "detach"
	claudeAccessResume   = "resume"
	claudeAccessUndo     = "undo"
	claudeRouteMain      = "main"
	claudeRouteDedicated = "dedicated"
)

func claudeLocalAddress(value string) service.ClaudeBaseURL {
	return service.ClaudeBaseURL{Present: true, Value: value}
}

func claudeAddressIs(address service.ClaudeBaseURL, baseURL string) bool {
	return baseURL != "" && address.Present && (address.Value == baseURL || address.Value == baseURL+"/" ||
		address.Value == strings.Replace(baseURL, "127.0.0.1", "localhost", 1) ||
		address.Value == strings.Replace(baseURL, "127.0.0.1", "localhost", 1)+"/")
}

// matchingListener 接受主端口可用的两个回环地址，仍按本次实际端口匹配。
func (m claudeMainEntry) matchingListener(address service.ClaudeBaseURL) string {
	if claudeAddressIs(address, m.baseURL()) {
		return m.addr
	}
	_, port, err := net.SplitHostPort(m.addr)
	if err != nil {
		return ""
	}
	ipv6 := net.JoinHostPort("::1", port)
	if claudeAddressIs(address, "http://"+ipv6) {
		return ipv6
	}
	return ""
}

// planClaudeAccessLocked 供预览和应用共用。模式热切换由独立 API 处理。
func (a *App) planClaudeAccessLocked(ctx context.Context, current, next service.ClaudeCodeEntryConfig, action string, main claudeMainEntry) (claudeAccessPlan, error) {
	p := claudeAccessPlan{next: next}
	if !a.readyClaudeCodeEntryLocked() {
		return p, errors.New("Claude Code 入口未初始化")
	}
	if a.closing.Load() {
		return p, errors.New("Sinuo 正在关闭，请下次启动后再试")
	}
	runtime := a.claudeCodeEntryRuntime.Status()
	if current.Pending == nil && action == "" && current.Enabled == next.Enabled &&
		(!next.Enabled || current.ListenPort == next.ListenPort) &&
		(!next.Enabled || runtime.Running) {
		return p, nil
	}
	if current.Pending != nil && action != claudeAccessResume && action != claudeAccessUndo {
		return p, errors.New("有一次接入操作尚未完成，请先在 Claude 管理的客户端接入页处理")
	}

	path, settings, err := readClaudeClientSettings()
	if err != nil {
		return p, err
	}
	p.settings, p.target, p.confirm = settings, settings.BaseURL, true
	switch action {
	case claudeAccessDetach:
		if current.Access == nil {
			return p, errors.New("Claude Code 用户设置尚未由 Sinuo 接管")
		}
		p.next, p.next.Access = current, nil
		if current.Access.Path == settings.ResolvedPath() && current.Access.Applied == settings.BaseURL {
			p.target = current.Access.Original
			p.preview.Message = "恢复首次接入前的地址，并解除 Sinuo 对这个字段的管理。"
		} else {
			p.preview.Message = "配置位置或地址已变化。确认后结束 Sinuo 的管理，保留当前文件内容。"
		}
	case claudeAccessResume, claudeAccessUndo:
		if err := p.recovery(current, action); err != nil {
			return p, err
		}
	case "", claudeAccessConnect:
		if err := p.connect(current, action, main); err != nil {
			return p, err
		}
	default:
		return p, errors.New("未知的 Claude Code 接入操作")
	}
	p.preview.Path = path
	p.preview.Before = clientaccess.DisplayClaudeBaseURL(settings.BaseURL)
	p.preview.After = clientaccess.DisplayClaudeBaseURL(p.target)
	p.preview.Changes = settings.BaseURL != p.target
	if err := p.check(ctx, main); err != nil {
		p.preview.Blocker = err.Error()
	}
	// 携带真实但不公开的地址，其他 JSON 字段改变后仍可按最新内容更新。
	guard := struct {
		Current, Next  service.ClaudeCodeEntryConfig
		Path, Resolved string
		Action, Main   string
		RuntimeAddress string
		Before, After  service.ClaudeBaseURL
		Blocker        string
	}{current, p.next, path, settings.ResolvedPath(), action, main.addr, runtime.ListenAddr, settings.BaseURL, p.target, p.preview.Blocker}
	raw, err := json.Marshal(guard)
	if err != nil {
		return p, err
	}
	p.preview.Token = fmt.Sprintf("%x", sha256.Sum256(raw))
	return p, nil
}

func (p *claudeAccessPlan) connect(current service.ClaudeCodeEntryConfig, action string, main claudeMainEntry) error {
	access := current.Access
	if action == claudeAccessConnect {
		p.next = current
		if !current.Enabled && access == nil {
			return errors.New("请先启用 Claude Code 专用入口")
		}
	}
	if access == nil && !p.next.Enabled && !claudeAddressIs(p.settings.BaseURL, current.BaseURL()) {
		p.preview.Message = "停用专用入口，保留当前 Claude Code 用户设置。"
		return nil
	}
	if access != nil && (access.Path != p.settings.ResolvedPath() || access.Applied != p.settings.BaseURL) {
		return errors.New("Claude Code 用户设置的地址或文件位置已手动更改。请先解除接入以保留当前设置")
	}
	original := p.settings.BaseURL
	if access != nil {
		original = access.Original
	}
	if p.next.Enabled {
		p.route, p.target = claudeRouteDedicated, claudeLocalAddress(p.next.BaseURL())
		p.preview.Message = "让 Claude Code 使用 Sinuo 专用入口。"
	} else {
		p.route, p.target = claudeRouteMain, claudeLocalAddress(main.baseURL())
		p.preview.Message = "让 Claude Code 使用 Sinuo 主端口，并停用专用入口。"
		if !current.Enabled {
			p.preview.Message = "让 Claude Code 使用 Sinuo 当前的主端口。"
		}
	}
	p.next.Access = &service.ClaudeCodeAccess{Path: p.settings.ResolvedPath(), Original: original, Applied: p.target}
	return nil
}

func (p *claudeAccessPlan) recovery(current service.ClaudeCodeEntryConfig, action string) error {
	pending := current.Pending
	if pending == nil {
		return errors.New("没有待完成的接入操作")
	}
	p.next = current
	p.next.Pending = nil
	if action == claudeAccessUndo {
		p.preview.Message = "保留操作前的入口设置，并撤回未完成的接入改动。"
		if pending.Path == p.settings.ResolvedPath() && p.settings.BaseURL == pending.After {
			p.target = pending.Before
		} else if pending.Path != p.settings.ResolvedPath() || p.settings.BaseURL != pending.Before {
			p.preview.Message = "结束这次未完成的操作，并保留手动更改后的 Claude Code 地址。"
		}
	} else {
		if pending.Path != p.settings.ResolvedPath() || (p.settings.BaseURL != pending.Before && p.settings.BaseURL != pending.After) {
			return errors.New("Claude Code 用户设置已另行修改，请撤回未完成的接入改动")
		}
		next, err := p.next.WithInput(pending.Next)
		if err != nil {
			return err
		}
		p.next, p.target = next, pending.After
		p.next.Access = pending.Access
		p.preview.Message = "继续完成上次接入操作。"
	}
	if access := p.next.Access; access != nil && access.Applied == p.target {
		p.route = claudeRouteMain
		if p.next.Enabled {
			p.route = claudeRouteDedicated
		}
	}
	return nil
}

func (p claudeAccessPlan) check(ctx context.Context, main claudeMainEntry) error {
	if p.route == "" {
		return nil
	}
	if p.route == claudeRouteMain {
		if p.target.Value != main.baseURL() {
			return errors.New("Sinuo 实际主端口已变化，请撤回待完成操作后重新预览")
		}
		return main.check(ctx, p.settings)
	}
	if p.next.Mode == endpoint.ClaudeCodeEntryModeSubscription {
		return checkClaudeSubscriptionCredentials(p.settings)
	}
	return nil
}

func checkClaudeSubscriptionCredentials(settings clientaccess.ClaudeSettings) error {
	if conflicts := settings.SubscriptionConflicts(); len(conflicts) > 0 {
		return fmt.Errorf("%s 已配置，可能覆盖 claude.ai 订阅登录。请先自行处理这些配置，或选择端点模式", strings.Join(conflicts, "、"))
	}
	return nil
}

func (a *App) commitClaudeAccessLocked(ctx context.Context, current service.ClaudeCodeEntryConfig, p claudeAccessPlan, main claudeMainEntry) error {
	applyCtx, cancel := context.WithTimeout(ctx, claudeCodeEntryStopTimeout)
	defer cancel()
	return a.claudeCodeEntryRuntime.ApplyWith(applyCtx, p.next.Enabled, p.next.ListenAddr(), claudeCodeEntryPolicy(p.next), func() error {
		previous := current
		if p.preview.Changes {
			var err error
			previous, err = a.writeClaudeAccessLocked(applyCtx, current, p, main)
			if err != nil {
				return err
			}
		} else if p.confirm {
			if err := p.check(applyCtx, main); err != nil {
				return err
			}
			if err := p.settings.Verify(); err != nil {
				return err
			}
		}
		if _, err := a.claudeCodeEntrySettings.SaveState(applyCtx, previous, p.next); err != nil {
			if p.preview.Changes {
				return a.abortClaudeAccessLocked(current, previous, p, err)
			}
			return err
		}
		a.setClaudeCodeQuotaActive(p.next)
		return nil
	})
}

func (a *App) writeClaudeAccessLocked(ctx context.Context, current service.ClaudeCodeEntryConfig, p claudeAccessPlan, main claudeMainEntry) (service.ClaudeCodeEntryConfig, error) {
	journal := current
	// 无论来自正常操作或恢复，都可通过里程碑两侧的当前字段确定结果。
	journal.Pending = &service.ClaudeCodeAccessPending{
		Path: p.settings.ResolvedPath(), Before: p.settings.BaseURL, After: p.target,
		Next: p.next.Input(), Access: p.next.Access,
	}
	journal, err := a.claudeCodeEntrySettings.SaveState(ctx, current, journal)
	if err != nil {
		return current, err
	}
	written, err := p.settings.WriteBaseURL(ctx, p.target, func() error {
		if err := a.claudeCodeEntrySettings.VerifyState(ctx, journal); err != nil {
			return err
		}
		return p.check(ctx, main)
	})
	if err != nil && !written {
		// 写入未到达原子替换点，恢复之前的记录。用户的并发修改仍留在原文件里。
		clearCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, clearErr := a.claudeCodeEntrySettings.SaveState(clearCtx, journal, current)
		return current, errors.Join(err, clearErr)
	}
	if err != nil {
		return current, a.abortClaudeAccessLocked(current, journal, p, err)
	}
	return journal, nil
}

// abortClaudeAccessLocked 仅撤回本次写入的值，新出现的其他字段和手改地址由用户保留。
func (a *App) abortClaudeAccessLocked(current, journal service.ClaudeCodeEntryConfig, p claudeAccessPlan, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, live, err := readClaudeClientSettings()
	if err == nil && live.ResolvedPath() == p.settings.ResolvedPath() && live.BaseURL == p.target {
		// 先用条件写入取得补偿阶段；其他进程已经完成这次切换时，不再撤回客户端地址。
		reverse := current
		reverse.Pending = &service.ClaudeCodeAccessPending{
			Path: live.ResolvedPath(), Before: p.target, After: p.settings.BaseURL,
			Next: current.Input(), Access: current.Access,
		}
		reverse, err = a.claudeCodeEntrySettings.SaveState(ctx, journal, reverse)
		if err == nil {
			_, err = live.WriteBaseURL(ctx, p.settings.BaseURL, func() error {
				return a.claudeCodeEntrySettings.VerifyState(ctx, reverse)
			})
		}
		if err == nil {
			_, err = a.claudeCodeEntrySettings.SaveState(ctx, reverse, current)
			if err == nil {
				return fmt.Errorf("接入未完成，已恢复 Claude Code 原地址: %w", cause)
			}
		}
	}
	return errors.Join(fmt.Errorf("接入未完成，请到客户端接入页核对现场: %w", cause), err)
}

// reconcileClaudeAccessOnStartupLocked 启动只核对外部字段，必要时完成已确认的监听和落库。
func (a *App) reconcileClaudeAccessOnStartupLocked(ctx context.Context, cfg service.ClaudeCodeEntryConfig, main claudeMainEntry) (bool, error) {
	pending := cfg.Pending
	if pending == nil {
		return false, nil
	}
	_, settings, err := readClaudeClientSettings()
	if err != nil {
		return false, err
	}
	if settings.ResolvedPath() != pending.Path {
		return false, errors.New("Claude Code 用户设置的位置已改变，请在客户端接入页处理待完成操作")
	}
	if settings.BaseURL == pending.Before {
		// 尚未改客户端地址。保持旧设置，将是否继续交给用户。
		return false, nil
	}
	if settings.BaseURL != pending.After {
		return false, errors.New("Claude Code 用户设置已修改，请在客户端接入页处理待完成操作")
	}
	p := claudeAccessPlan{settings: settings, confirm: true}
	if err := p.recovery(cfg, claudeAccessResume); err != nil {
		return false, err
	}
	if err := p.check(ctx, main); err != nil {
		return false, err
	}
	return true, a.commitClaudeAccessLocked(ctx, cfg, p, main)
}

func describeClaudeClient(info *ClaudeCodeEntryInfo, cfg service.ClaudeCodeEntryConfig, main claudeMainEntry, dedicatedAddr string) {
	path, settings, err := readClaudeClientSettings()
	info.ClientPath, info.ClientManaged = path, cfg.Access != nil
	info.ClientPending = cfg.Pending != nil
	if err != nil {
		info.ClientError = err.Error()
		return
	}
	info.ClientURL = clientaccess.DisplayClaudeBaseURL(settings.BaseURL)
	if info.Running && dedicatedAddr != "" && claudeAddressIs(settings.BaseURL, "http://"+dedicatedAddr) {
		info.ClientRoute = claudeRouteDedicated
	} else if addr := main.matchingListener(settings.BaseURL); addr != "" && checkClaudeMainListener(context.Background(), addr) == nil {
		info.ClientRoute = claudeRouteMain
	}
	if cfg.Access == nil {
		return
	}
	info.ClientChanged = cfg.Access.Path != settings.ResolvedPath() || cfg.Access.Applied != settings.BaseURL
	if cfg.Enabled {
		info.ClientNeedsSync = !info.Running || !claudeAddressIs(cfg.Access.Applied, cfg.BaseURL())
	} else {
		info.ClientNeedsSync = main.addr != "" && main.matchingListener(cfg.Access.Applied) == ""
	}
}
