package claudeentry

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/endpoint"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
)

func TestToClaudeSubscriptionRateLimitInfo_FormatsUTCAndKeepsMissingEmpty(t *testing.T) {
	used := 29.0
	reset := time.Unix(1790500000, 0).UTC()
	captured := time.Date(2026, 9, 27, 11, 30, 0, 0, time.FixedZone("CST", 8*3600))

	info := toClaudeSubscriptionRateLimitInfo(proxy.ClaudeSubscriptionQuotaState{
		Revision: 3,
		Headers: &proxy.ClaudeSubscriptionRateLimit{
			Status:              "rejected",
			RepresentativeClaim: "five_hour",
			ResetAt:             &reset,
			OverageStatus:       "allowed",
			FiveHour:            proxy.ClaudeSubscriptionQuotaWindow{UsedPercent: &used, ResetAt: &reset},
			CapturedAt:          captured,
		},
		CredentialAvailable: true,
	})

	if info.Revision != 3 || !info.CredentialAvailable || info.Usage != nil || info.RefreshAvailableAt != "" || info.LastQueriedAt != "" {
		t.Fatalf("状态字段应原样带出，未查询过时查询相关字段为空: %+v", info)
	}
	headers := info.Headers
	if headers == nil || headers.Status != "rejected" || headers.RepresentativeClaim != "five_hour" || headers.OverageStatus != "allowed" {
		t.Fatalf("响应头状态字段应原样带出: %+v", headers)
	}
	if headers.ResetAt != "2026-09-27T09:06:40.000000Z" || headers.FiveHour.ResetAt != headers.ResetAt {
		t.Fatalf("重置时间应为固定微秒精度 UTC，got reset=%q 5h=%q", headers.ResetAt, headers.FiveHour.ResetAt)
	}
	if headers.CapturedAt != "2026-09-27T03:30:00.000000Z" {
		t.Fatalf("采集时间应转成 UTC，got %q", headers.CapturedAt)
	}
	if headers.FiveHour.UsedPercent == nil || *headers.FiveHour.UsedPercent != 29 {
		t.Fatalf("5h 已用应带出，got %v", headers.FiveHour.UsedPercent)
	}
	if headers.SevenDay.UsedPercent != nil || headers.SevenDay.ResetAt != "" {
		t.Fatalf("官方没带的窗口应保持 null / 空串，got %+v", headers.SevenDay)
	}
}

func TestToClaudeSubscriptionRateLimitInfo_UsageAndQueryState(t *testing.T) {
	used, sonnet, credits := 37.5, 12.0, 1234.0
	fetched := time.Date(2026, 9, 28, 9, 30, 0, 0, time.FixedZone("CST", 8*3600))
	available := fetched.Add(time.Minute)

	info := toClaudeSubscriptionRateLimitInfo(proxy.ClaudeSubscriptionQuotaState{
		Usage: &proxy.ClaudeSubscriptionUsage{
			FiveHour:    proxy.ClaudeSubscriptionQuotaWindow{UsedPercent: &used},
			ModelWeekly: []proxy.ClaudeSubscriptionModelQuota{{Label: "Sonnet", ClaudeSubscriptionQuotaWindow: proxy.ClaudeSubscriptionQuotaWindow{UsedPercent: &sonnet}}},
			ExtraUsage:  &proxy.ClaudeSubscriptionExtraUsage{Enabled: true, UsedCredits: &credits, Currency: "USD"},
			FetchedAt:   fetched,
		},
		RefreshAvailableAt: &available,
		LastQueriedAt:      &fetched,
		LastError:          "官方限流，已暂停查询",
	})

	if info.Headers != nil {
		t.Fatalf("没有响应头快照时应为 null: %+v", info.Headers)
	}
	usage := info.Usage
	if usage == nil || usage.FetchedAt != "2026-09-28T01:30:00.000000Z" || *usage.FiveHour.UsedPercent != 37.5 {
		t.Fatalf("主动查询结果应带出并转 UTC: %+v", usage)
	}
	if len(usage.ModelWeekly) != 1 || usage.ModelWeekly[0].Label != "Sonnet" || usage.ModelWeekly[0].ResetAt != "" {
		t.Fatalf("按模型周额度应带出，缺失的重置时间为空串: %+v", usage.ModelWeekly)
	}
	if usage.ExtraUsage == nil || !usage.ExtraUsage.Enabled || *usage.ExtraUsage.UsedCredits != 1234 || usage.ExtraUsage.Currency != "USD" {
		t.Fatalf("额外用量应带出: %+v", usage.ExtraUsage)
	}
	if info.RefreshAvailableAt != "2026-09-28T01:31:00.000000Z" || info.LastQueriedAt != "2026-09-28T01:30:00.000000Z" || info.LastError == "" {
		t.Fatalf("查询状态应带出: %+v", info)
	}
}

func TestClaudeSubscriptionRateLimitAPI_BeforeProxyReady(t *testing.T) {
	app := New(Host{Guard: &sync.RWMutex{}, Current: func() State { return State{} }})
	if info := app.GetClaudeSubscriptionRateLimit(); info != nil {
		t.Fatalf("代理处理器未就绪时应返回 null，got %+v", info)
	}
	if _, err := app.RefreshClaudeSubscriptionRateLimit(); err == nil {
		t.Fatal("代理处理器未就绪时手动刷新应返回错误")
	}
}

func TestClaudeSubscriptionRateLimitAPI_IndependentOfEntryLock(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	app.setup()
	app.host.Current = func() State {
		if app.mu.TryLock() {
			app.mu.Unlock()
			t.Error("读取代理处理器时必须持有应用读锁")
		}
		return app.current()
	}
	emitted := make(chan bool, 1)
	app.host.Emit = func(name string, payload any) {
		state, ok := payload.(ClaudeSubscriptionRateLimitInfo)
		emitted <- name == EventClaudeSubscriptionRateLimit && ok && state.Revision == 42
	}
	// 模拟入口正在排空请求，查询和在途请求产生的额度通知均不能等待入口锁。
	app.API.mu.Lock()
	defer app.API.mu.Unlock()
	queried := make(chan bool, 1)
	go func() {
		info := app.GetClaudeSubscriptionRateLimit()
		_, err := app.RefreshClaudeSubscriptionRateLimit()
		queried <- info != nil && err != nil && strings.Contains(err.Error(), "未启用")
	}()
	select {
	case ok := <-queried:
		if !ok {
			t.Fatal("额度查询未取得已装配的代理")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("额度查询不应等待专用入口锁")
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	go app.EmitClaudeSubscriptionRateLimit(proxy.ClaudeSubscriptionQuotaState{Revision: 42})
	select {
	case ok := <-emitted:
		if !ok {
			t.Fatal("额度通知名称或负载不符")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("请求路径上的额度推送不应获取应用锁或入口锁")
	}
}

// assertClaudeQuotaActive 开启时没有凭据会被拒为「没有凭据」，关闭时被拒为「未启用」
func assertClaudeQuotaActive(t *testing.T, app *claudeTestHost, want bool, label string) {
	t.Helper()
	_, err := app.RefreshClaudeSubscriptionRateLimit()
	if err == nil {
		t.Fatalf("%s：没有凭据时手动刷新不应成功", label)
	}
	if inactive := strings.Contains(err.Error(), "未启用"); inactive == want {
		t.Fatalf("%s：额度开关应为 %v，got err=%v", label, want, err)
	}
}

func TestClaudeCodeEntry_SubscriptionQuotaFollowsEnabledSubscriptionMode(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	startClaudeAccessTestMain(t, app, config.AuthConfig{})
	app.setup()
	assertClaudeQuotaActive(t, app, false, "默认未启用入口")

	port := freeLoopbackPort(t)
	info, err := applyClaudeAccessTest(t, app, ClaudeCodeEntryInput{Enabled: true, ListenPort: port, Mode: endpoint.ClaudeCodeEntryModeSubscription})
	if err != nil || !info.Enabled || info.Mode != endpoint.ClaudeCodeEntryModeSubscription {
		t.Fatalf("启用订阅直通失败: err=%v %+v", err, info)
	}
	assertClaudeQuotaActive(t, app, true, "启用且订阅直通")

	if _, err := app.SetClaudeCodeEntryMode(endpoint.ClaudeCodeEntryModeEndpoint); err != nil {
		t.Fatalf("切到端点模式失败: %v", err)
	}
	assertClaudeQuotaActive(t, app, false, "切到端点模式")

	if _, err := app.SetClaudeCodeEntryMode(endpoint.ClaudeCodeEntryModeSubscription); err != nil {
		t.Fatalf("切回订阅直通失败: %v", err)
	}
	assertClaudeQuotaActive(t, app, true, "切回订阅直通")

	if _, err := applyClaudeAccessTest(t, app, ClaudeCodeEntryInput{Enabled: false, ListenPort: port, Mode: endpoint.ClaudeCodeEntryModeSubscription}); err != nil {
		t.Fatalf("停用入口失败: %v", err)
	}
	assertClaudeQuotaActive(t, app, false, "停用入口")
}

func TestClaudeCodeEntry_SubscriptionQuotaRestoredOnStartup(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	settings := service.NewClaudeCodeEntrySettingsService(app.startup.Settings)
	if _, err := settings.Save(context.Background(), service.ClaudeCodeEntryInput{Enabled: true, ListenPort: freeLoopbackPort(t), Mode: "auto"}); err != nil {
		t.Fatalf("预置入口配置失败: %v", err)
	}
	app.setup()
	assertClaudeQuotaActive(t, app, true, "启动时按持久化配置开启（旧值 auto 按订阅直通）")
}
