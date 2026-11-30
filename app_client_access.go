package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"sinuo/internal/clientaccess"
	"sinuo/internal/codexhistory"
	"sinuo/internal/service"
)

func (a *App) historyManager() *codexhistory.Manager {
	a.historyOnce.Do(func() { a.historySync = codexhistory.New() })
	return a.historySync
}
func (a *App) accessManager() *clientaccess.Manager {
	a.accessOnce.Do(func() {
		ctx := a.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		a.accessManagerInstance = clientaccess.NewManager(ctx, codexhistory.PrivateRecordDir("client-access"), accessEndpoint{a}, a.historyManager(), func() {
			if a.ctx != nil {
				a.emit("codex:client-access-changed", nil)
			}
		})
	})
	return a.accessManagerInstance
}

// CodexClientAccess 接受操作及后端预览标识，实际补丁和历史清单由后端重新核验。
func (a *App) CodexClientAccess(ctx context.Context, in clientaccess.Input) (clientaccess.Result, error) {
	r, err := a.accessManager().Do(ctx, in)
	if err == nil && in.Action != "progress" {
		a.describeAccessResult(ctx, &r)
	}
	return r, err
}

type accessEndpoint struct{ a *App }

func (e accessEndpoint) Snapshot(ctx context.Context) (clientaccess.Listener, error) {
	svc, rt := e.a.subscriptionProxyDeps()
	if svc == nil || rt == nil {
		return clientaccess.Listener{}, errors.New("订阅入口尚未就绪")
	}
	obs, err := e.a.observeSubscriptionProxy(ctx)
	if err != nil {
		return clientaccess.Listener{}, err
	}
	v, c := obs.runtime, obs.config.Config
	accessHash := ""
	if c.LocalAccessHash != nil {
		accessHash = strings.TrimSpace(*c.LocalAccessHash)
	}
	l := clientaccess.Listener{Settings: clientaccess.Settings{Enabled: c.Enabled, Mode: c.Mode, ListenHost: c.ListenHost, ListenPort: c.ListenPort, WSCompression: c.WSCompression}, Initialized: obs.config.Initialized, Revision: c.Revision, State: v.State, ListenAddr: v.ListenAddr, ActiveRequests: v.ActiveRequests, ActiveWebSockets: v.ActiveWebSockets, AccessHash: accessHash}
	if obs.reconciled {
		l.State = "inconsistent"
	}
	return l, nil
}
func (e accessEndpoint) Change(ctx context.Context, w clientaccess.Settings, rev int64, secret string) (clientaccess.Listener, error) {
	return e.ChangeChecked(ctx, w, rev, "", secret)
}

func (e accessEndpoint) ChangeChecked(ctx context.Context, w clientaccess.Settings, rev int64, expectedCurrentHash, secret string) (clientaccess.Listener, error) {
	s, rt := e.a.subscriptionProxyDeps()
	if s == nil || rt == nil {
		return clientaccess.Listener{}, errors.New("订阅入口尚未就绪")
	}
	input := service.CodexSubscriptionProxyConfigInput(w)
	if err := e.a.validateSubscriptionProxyListenChange(input); err != nil {
		return clientaccess.Listener{}, err
	}
	saved, err := s.SavePreparedWithExpectedHash(ctx, input, rev, expectedCurrentHash, secret)
	if err != nil {
		return clientaccess.Listener{}, err
	}
	// 监听排空、启动失败均回到联动批次的补偿分支。
	op, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err = e.a.applyCodexSubscriptionProxySnapshot(op, saved.Config)
	e.a.emitCodexSubscriptionProxyStatus()
	if err != nil {
		return clientaccess.Listener{}, err
	}
	return e.Snapshot(ctx)
}
func (e accessEndpoint) Restore(ctx context.Context, original clientaccess.Listener, rev int64) error {
	return e.RestoreChecked(ctx, original, rev, "")
}

func (e accessEndpoint) RestoreChecked(ctx context.Context, original clientaccess.Listener, rev int64, expectedCurrentHash string) error {
	s, rt := e.a.subscriptionProxyDeps()
	if s == nil || rt == nil {
		return errors.New("恢复入口所需服务不可用")
	}
	if original.Initialized {
		live, err := e.Snapshot(ctx)
		if err != nil {
			return err
		}
		if live.Revision != rev || (expectedCurrentHash != "" && live.AccessHash != expectedCurrentHash) {
			return service.ErrCodexSubscriptionProxyRevisionConflict
		}
		state, err := s.Load(ctx)
		if err != nil {
			return err
		}
		var storedHash string
		if state.Config.LocalAccessHash != nil {
			storedHash = *state.Config.LocalAccessHash
		}
		if state.Config.Revision != rev || (expectedCurrentHash != "" && storedHash != expectedCurrentHash) {
			return service.ErrCodexSubscriptionProxyRevisionConflict
		}
		cfg := state.Config
		needHashRestore := original.AccessHash != "" && live.AccessHash != original.AccessHash
		if !live.Initialized || live.Settings != original.Settings || needHashRestore {
			saved, err := s.RestoreSettingsWithExpectedHash(ctx, service.CodexSubscriptionProxyConfigInput(original.Settings), rev, expectedCurrentHash, original.AccessHash)
			if err != nil {
				return err
			}
			cfg = saved.Config
		}
		op, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if original.State == "running" {
			err = e.a.applyCodexSubscriptionProxySnapshot(op, cfg)
		} else {
			_, err = e.a.updateSubscriptionProxyRuntime(op, subscriptionStop, &cfg)
		}
		e.a.emitCodexSubscriptionProxyStatus()
		if err != nil {
			return err
		}
		restored, err := e.Snapshot(ctx)
		if err == nil && (!restored.Initialized || restored.Settings != original.Settings || !restored.SameAvailability(original) || (original.AccessHash != "" && restored.AccessHash != original.AccessHash)) {
			err = errors.New("入口尚未恢复到操作前的监听状态")
		}
		return err
	}
	// 保留首次初始化的意图直到停止已核验，失败后仍可按同一版本重试，并同步核对预期当前密钥哈希防 ABA。
	current, err := s.Load(ctx)
	var currentHash string
	if err == nil && current.Config.LocalAccessHash != nil {
		currentHash = *current.Config.LocalAccessHash
	}
	if err == nil && (!current.Initialized || current.Config.Revision != rev || rev != 1 || (expectedCurrentHash != "" && currentHash != expectedCurrentHash)) {
		err = service.ErrCodexSubscriptionProxyRevisionConflict
	}
	if err != nil {
		return err
	}
	op, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err = e.a.updateSubscriptionProxyRuntime(op, subscriptionUndoInitialization, &current.Config)
	e.a.emitCodexSubscriptionProxyStatus()
	return err
}
func (e accessEndpoint) Options(ctx context.Context, w clientaccess.Settings, initial, supplied, mainToken string) (clientaccess.ConfigOptions, error) {
	var out clientaccess.ConfigOptions
	input, err := service.NormalizeCodexSubscriptionProxyInput(service.CodexSubscriptionProxyConfigInput(w))
	if err != nil {
		return out, err
	}
	s, rt := e.a.subscriptionProxyDeps()
	if s == nil || rt == nil {
		return out, errors.New("订阅入口尚未就绪")
	}
	state, err := s.Load(ctx)
	if err != nil {
		return out, err
	}
	cfg := state.Config
	cfg.ListenHost = input.ListenHost
	cfg.ListenPort = input.ListenPort
	hash := cfg.AccessHashBytes()
	if initial != "" {
		hash = service.HashCodexSubscriptionProxyAccessSecret(initial)
		supplied = initial
	}
	out.VerifySubscriptionURL = func(raw string) bool {
		u, err := url.Parse(raw)
		if err != nil {
			return false
		}
		secret, ok := strings.CutPrefix(u.Path, service.CodexSubscriptionProxyCapabilityPrefix)
		if !ok {
			return false
		}
		secret, ok = strings.CutSuffix(secret, service.CodexSubscriptionProxyCapabilitySuffix)
		return ok && service.VerifyCodexSubscriptionProxyAccessSecret(hash, secret) && raw == service.BuildCodexSubscriptionProxyAccessURL(cfg, secret)
	}
	if supplied != "" {
		if out.VerifySubscriptionURL(supplied) {
			out.SubscriptionURL = supplied
		} else if service.VerifyCodexSubscriptionProxyAccessSecret(hash, supplied) {
			out.SubscriptionURL = service.BuildCodexSubscriptionProxyAccessURL(cfg, supplied)
		} else {
			return out, errors.New("提供的订阅入口密钥与当前校验值不符")
		}
	}
	out.MainPort = e.a.GetPortInfo().ActualPort
	e.a.mu.RLock()
	if c := e.a.config; c != nil {
		out.RequireMainAuth = c.Auth.Enabled
		if c.Auth.Enabled {
			out.MainBearerToken = c.Auth.Token
		}
	}
	e.a.mu.RUnlock()
	if mainToken != "" && out.RequireMainAuth && subtle.ConstantTimeCompare([]byte(mainToken), []byte(out.MainBearerToken)) != 1 {
		return out, errors.New("提供的主端口令牌与入口鉴权不符")
	}
	return out, nil
}
func (a *App) codexAccountPoolStatus(ctx context.Context) (enabled bool, count int, err error) {
	a.mu.RLock()
	st := a.accountPoolStore
	enabled = a.config != nil && a.config.AccountPool.Enabled
	a.mu.RUnlock()
	if !enabled {
		return false, 0, nil
	}
	if st == nil {
		return true, 0, errors.New("Codex 账号池存储未就绪")
	}
	now := time.Now()
	if counter, ok := st.(interface {
		CountSchedulableAccountsWithCredential(context.Context, time.Time) (int, error)
	}); ok {
		count, err := counter.CountSchedulableAccountsWithCredential(ctx, now)
		return true, count, err
	}
	accounts, err := st.ListSchedulableAccounts(ctx, now)
	if err != nil {
		return true, 0, err
	}
	for _, acct := range accounts {
		if strings.TrimSpace(acct.CredentialRaw) != "" {
			count++
		}
	}
	return true, count, nil
}

func (e accessEndpoint) MainReady(ctx context.Context) error {
	a := e.a
	a.mu.RLock()
	ready := a.proxyServer != nil
	a.mu.RUnlock()
	if !ready {
		return errors.New("主端口或 Codex 账号池未就绪")
	}
	enabled, count, err := a.codexAccountPoolStatus(ctx)
	if !enabled {
		return errors.New("主端口或 Codex 账号池未就绪")
	}
	if err != nil {
		return err
	}
	d := net.Dialer{Timeout: time.Second}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(a.GetPortInfo().ActualPort))
	conn, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("主端口未在监听：%w", err)
	}
	conn.Close()
	if count > 0 {
		return nil
	}
	return errors.New("主端口账号池没有可调度且已配置凭据的账号")
}
