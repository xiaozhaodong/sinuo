package desktop

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"sinuo/config"
	"sinuo/internal/api/claudeentry"
	"sinuo/internal/api/codexaccess"
	endpointapi "sinuo/internal/api/endpoint"
	"sinuo/internal/api/oauth"
	"sinuo/internal/desktop/trayui"
	"sinuo/internal/endpoint"
	"sinuo/internal/events"
	"sinuo/internal/logging"
	"sinuo/internal/middleware"
	"sinuo/internal/migration"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/tracking"
	"sinuo/internal/transport"
	"sinuo/internal/updater"
	"sinuo/internal/upstream"
	"sinuo/internal/utils"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Runtime 持有同一桌面实例的生命周期、业务组件和同步状态。
type Runtime struct {
	// Wails v3 应用与生命周期上下文
	ctx            context.Context
	wailsApp       *application.App
	frontendEvents frontendEventSender
	tray           *trayui.Controller

	// startupMu 串行化首次异步启动与前端重试，避免迁移/组件初始化重入。
	startupOnce    sync.Once
	stopBackground context.CancelFunc
	background     sync.WaitGroup
	startupMu      sync.Mutex
	startupDone    chan struct{}

	// 核心组件
	// 桌面设置和账号固定都能同步触发配置应用，不能在这些回调中升级应用锁。
	configMu             sync.Mutex
	config               atomic.Pointer[config.Config]
	configWatcher        *config.ConfigWatcher
	logger               atomic.Pointer[slog.Logger] // 热重载时替换，持有独立入口锁的回调无需重入应用锁。
	endpointManager      *endpoint.Manager
	eventBus             events.EventBus // 接口类型，不是指针
	usageTracker         *tracking.UsageTracker
	timezonePolicy       *timezonepolicy.Policy
	coreDatabase         *tracking.CoreDatabase
	migrationMu          sync.RWMutex
	migrationCoordinator *migration.Coordinator
	migrationStatus      migration.Status
	proxyHandler         *proxy.Handler
	loggingMiddleware    *middleware.LoggingMiddleware
	monitoringMiddleware *middleware.MonitoringMiddleware
	authMiddleware       *middleware.AuthMiddleware
	lanAccessGate        *middleware.LANAccessGate

	// v5.0+ 端点存储 (SQLite)
	endpointStore   store.EndpointStore      // 端点数据持久化
	endpointService *service.EndpointService // 端点业务服务
	upstreams       upstream.Coordinator     // 两套路由服务和跨服务写入共用。

	// v9: 按模型选择 Claude 上游组
	modelRoutingStore        store.ModelRoutingStore
	modelRoutingService      *service.ModelRoutingService
	codexModelRoutingService *service.CodexModelRoutingService

	// v8:端点运行态存储(冷却持久化 + 手动解除冷却 tombstone)
	endpointRuntimeStateStore store.EndpointRuntimeStateStore

	// 手动解除冷却的持久化 pending 标记(按 endpoint ID + revision 管理,§4.4)
	cooldowns endpointapi.Cooldowns

	// v5.0+ 模型定价存储 (SQLite)
	multiplierLoadMu    sync.Mutex                     // 串行读取并发布渠道倍率，保证保存返回后新请求可见。
	modelPricingStore   *store.SQLiteModelPricingStore // 模型定价数据持久化
	modelPricingService *service.ModelPricingService   // 模型定价业务服务

	// v5.1+ 系统设置存储 (SQLite)
	settingsStore    store.SettingsStore      // 设置数据持久化
	settingsService  *service.SettingsService // 设置业务服务
	portManager      *utils.PortManager       // 端口管理器
	build            updater.Build
	appUpdate        *updater.Manager // 检查更新与 macOS 一键更新
	updateRestarting atomic.Bool

	// v6.0+ 账号池存储 (SQLite)
	accountPoolStore   store.AccountPoolStore      // 账号池数据持久化
	accountPoolService *service.AccountPoolService // 账号池业务服务

	// v6.1+ 隐私保护存储 (SQLite)
	privacyStore   store.PrivacyStore      // 隐私规则数据持久化
	privacyService *service.PrivacyService // 隐私保护业务服务

	// 两个入口各自持有监听和操作状态，桌面层负责与主服务器协调启停。
	codexOnce   sync.Once
	codexAccess *codexaccess.API
	claudeOnce  sync.Once
	claudeEntry *claudeentry.API

	// HTTP 代理服务器 (保留，监听配置的端口)
	proxyServer   *http.Server
	proxyRequests *proxyRequestLifecycle
	shutdownDone  chan struct{}

	// 应用状态
	startTime          time.Time
	configPath         string
	configPathExplicit bool
	defaultConfig      []byte

	// 并发控制
	mu        sync.RWMutex
	isRunning bool
	closing   atomic.Bool

	// OpenAI OAuth 临时会话（用于授权链接 -> 回调URL换RT）
	oauthOnce    sync.Once
	oauthManager *oauth.API

	// 日志处理器（用于查询和广播）
	logMu      sync.RWMutex
	logHandler atomic.Pointer[logging.BroadcastHandler]

	// 启动连通性检查测试 seam（默认走真实实现）
	startupEndpointCheckRunner func()
	startupAccountCheckRunner  func()
}

// Options 由入口注入，桌面运行时不直接读取命令行或依赖 main 的嵌入资源。
type Options struct {
	Build              updater.Build
	ConfigPath         string
	ConfigPathExplicit bool
	DefaultConfig      []byte
}

// New 创建独立的桌面运行时，业务组件由 ServiceStartup 异步启动。
func New(options Options) *Runtime {
	app := &Runtime{
		startTime:          time.Now(),
		build:              options.Build,
		configPath:         options.ConfigPath,
		configPathExplicit: options.ConfigPathExplicit,
		defaultConfig:      options.DefaultConfig,
		startupDone:        make(chan struct{}),
	}
	app.logger.Store(slog.Default())
	return app
}

// ServiceStartup 只保存 v3 生命周期上下文，并异步执行数据库迁移与业务组件初始化。
// 迁移期间前端仍可通过 GetMigrationStatus 显示恢复/进度页面。
func (a *Runtime) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	a.startupOnce.Do(func() {
		a.ctx, a.stopBackground = context.WithCancel(ctx)
		go a.startup(a.ctx)
	})
	return nil
}

// startup 在后台初始化所有组件并启动代理服务器。
func (a *Runtime) startup(ctx context.Context) {
	a.startupMu.Lock()
	defer a.startupMu.Unlock()
	defer close(a.startupDone)
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.closing.Load() {
		return
	}
	// 1. 准备核心数据库，并在任何运行时写入组件启动前完成一次性迁移。
	if err := a.prepareCoreDatabaseAndMigration(ctx); err != nil {
		migrationStatus := a.failStartup(err)
		a.logger.Load().Error("❌ 启动迁移失败，应用进入只读恢复模式", "error", err,
			"backup_dir", migrationStatus.BackupDir, "phase", migrationStatus.Phase)
		return
	}

	if a.closing.Load() {
		return
	}
	// 2. 初始化日志
	a.setupLogger()
	a.startOperationalComponentsLocked(ctx)
}

// startOperationalComponentsLocked 启动正常运行态组件；调用方必须持有 a.mu。
// 迁移失败时不会调用本方法，因此代理、后台检查、历史收集和配置热重载均不会启动。
func (a *Runtime) startOperationalComponentsLocked(ctx context.Context) {

	// 3. 显示启动信息
	a.logger.Load().Info("🚀 Sinuo 桌面版启动中...",
		"version", a.build.Version,
		"config_file", a.configPath)

	// 4. 初始化事件总线
	a.setupEventBus()

	// 5. 初始化使用追踪（SQLite 存储需要依赖数据库）
	a.setupUsageTracker()

	// 5.5 初始化设置服务 (v5.1+ SQLite)
	a.setupSettingsStore()
	a.noteTimezoneChange(ctx)

	// 6. 创建端点管理器（但不启动健康检查）
	cfg := a.config.Load()
	a.endpointManager = endpoint.NewManager(cfg)
	a.endpointManager.SetEventBus(a.eventBus)
	// v5.0+ Wails 桌面应用：设置健康检查完成回调，推送事件到前端
	a.endpointManager.SetOnHealthCheckComplete(func() {
		a.emitEndpointUpdate()
	})

	// v7：故障转移回调仅用于前端事件；DB 写入统一走 endpoint runtime writer
	a.endpointManager.SetOnFailoverTriggered(func(failedEndpoint, newEndpoint string) {
		a.emitEndpointUpdate()
	})

	// v8 Phase 4：last_effective_endpoint 变化时推送路由事件，前端不再依赖 legacy active
	a.endpointManager.SetRouteDecisionNotifier(a.routingDependencies().NotifyClaudeDecision)

	// 7. 初始化端点存储 (v5.0+ SQLite, 需要在创建 Manager 之后)
	// 从数据库同步端点到 Manager
	if cfg.EndpointsStorage.Type == "sqlite" {
		a.setupEndpointStore()
	}

	// 7.5 初始化模型定价存储 (v5.0+ SQLite)
	a.setupModelPricingStore()

	// 7.7 初始化账号池存储 (v6.0+ SQLite)
	a.setupAccountPoolStore()

	// 7.75 初始化隐私保护服务 (v6.1+ SQLite)
	a.setupPrivacyService()

	// 7.8 初始化按模型选择 Claude 上游组（设置读取失败回到全局，绑定加载失败按开关状态 fail-closed）
	a.setupModelRoutingService(ctx)

	// 7.6 同步端点倍率到 UsageTracker（用于成本计算）
	if err := a.pricingDependencies().SyncEndpointMultipliersToTracker(ctx); err != nil {
		a.logger.Load().Error("发布端点倍率失败", "error", err)
	}
	if err := a.pricingDependencies().SyncAccountMultipliersToTracker(ctx); err != nil {
		a.logger.Load().Error("发布账号倍率失败", "error", err)
	}

	// 7.9 恢复 Claude 手动路由状态
	a.routingDependencies().LoadClaudeRoutingOverride(ctx)

	// 8. 启动端点管理器（此时端点已从数据库加载完成）
	a.endpointManager.Start()

	// 显示代理配置
	if cfg.Proxy.Enabled {
		proxyInfo := transport.GetProxyInfo(cfg)
		a.logger.Load().Info("🔗 " + proxyInfo)
	}

	// 9. 初始化代理处理器
	a.setupProxyHandler()

	// 10. 启动 HTTP 代理服务器
	a.startProxyServer()

	// 10.5 启动 Codex 订阅代理独立入口（未启用时不监听；失败不影响旧入口）
	a.setupCodexSubscriptionProxy(ctx)

	// 10.6 启动 Claude Code 专用入口（未启用时不监听；失败不影响主端口）
	a.ClaudeEntry().Setup(ctx, claudeentry.Startup{
		Settings: a.settingsStore, Proxy: a.proxyHandler, Logging: a.loggingMiddleware, Logger: a.logger.Load(),
	})

	// 11. 设置配置热重载
	a.setupConfigReload()

	// 12. 设置事件桥接
	a.setupEventBridges()

	// 13. 启动历史数据收集器
	a.startHistoryCollector()

	a.isRunning = true
	a.logger.Load().Info("✅ Sinuo 启动完成",
		"proxy_port", a.config.Load().Server.Port)
	a.scheduleStartupConnectivityChecks()
	a.completeStartup()
	a.setupAppUpdate(ctx)
}

// DomReady 在 v3 WindowRuntimeReady 事件触发时调用。
func (a *Runtime) DomReady() {
	// 发送初始状态给前端
	a.emitSystemStatus()
}
