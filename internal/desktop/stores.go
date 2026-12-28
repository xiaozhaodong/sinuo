package desktop

import (
	"context"
	"database/sql"
	"path/filepath"
	"time"

	"sinuo/config"
	"sinuo/internal/events"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
	"sinuo/internal/utils"
)

// setupPrivacyService 设置隐私保护服务 (v6.1+ SQLite)
// 启动时加载规则并编译快照；编译降级不阻塞启动，通过日志与前端状态可见。
func (a *Runtime) setupPrivacyService() {
	db := a.coreDB()
	if db == nil {
		a.logger.Load().Error("❌ 无法获取数据库连接 (隐私保护)")
		return
	}

	a.privacyStore = store.NewSQLitePrivacyStore(db)
	a.privacyService = service.NewPrivacyService(a.privacyStore)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := a.privacyService.Initialize(ctx); err != nil {
		a.logger.Load().Error("❌ 隐私保护服务初始化失败", "error", err)
		a.privacyService = nil
		a.privacyStore = nil
		return
	}
	if a.privacyService.Status() == service.PrivacyStatusDegraded {
		a.logger.Load().Warn("⚠️ 隐私保护部分规则未激活（编译失败），请在前端检查规则状态")
	}
	if err := a.privacyService.StartConfigSourceSync(ctx); err != nil {
		a.logger.Load().Error("配置来源自动同步未启动", "error", err)
	}
	a.logger.Load().Info("✅ 隐私保护服务已启用 (SQLite)")
}

// setupModelPricingStore 设置模型定价存储 (v5.0+ SQLite)
func (a *Runtime) setupModelPricingStore() {
	db := a.coreDB()
	if db == nil {
		a.logger.Load().Error("❌ 无法获取数据库连接 (模型定价)")
		return
	}

	// 创建 ModelPricingStore
	a.modelPricingStore = store.NewSQLiteModelPricingStore(db)

	// 创建 ModelPricingService
	a.modelPricingService = service.NewModelPricingService(a.modelPricingStore)

	// 检查是否需要初始化默认数据
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	count, err := a.modelPricingService.GetPricingCount(ctx)
	if err != nil {
		a.logger.Load().Warn("⚠️ 检查模型定价数据失败", "error", err)
		return
	}

	deps := a.pricingDependencies()
	// 如果表为空，初始化默认数据
	if count == 0 {
		deps.InitDefaultModelPricing(ctx)
	}

	if err := deps.SeedModelRateSheets(ctx); err != nil {
		a.logger.Load().Error("加载内置分档价表失败", "error", err)
	}
	inserted, err := deps.EnsureGPT56ModelPricing(ctx)
	if err != nil {
		a.logger.Load().Warn("⚠️ 补齐 GPT-5.6 模型定价失败", "error", err)
	} else if inserted > 0 {
		a.logger.Load().Info("✅ 已补齐 GPT-5.6 模型定价", "count", inserted)
	}

	// 加载缓存
	if err := a.modelPricingService.LoadCache(ctx); err != nil {
		a.logger.Load().Warn("⚠️ 加载模型定价缓存失败", "error", err)
	}

	// 同步定价到 UsageTracker（用于成本计算）
	if err := deps.SyncPricingToTracker(ctx); err != nil {
		a.logger.Load().Error("加载模型基础费率版本失败", "error", err)
		return
	}
	if latestCount, countErr := a.modelPricingService.GetPricingCount(ctx); countErr == nil {
		count = latestCount
	}

	a.logger.Load().Info("✅ 模型定价存储已启用 (SQLite)", "count", count)
}

// setupUsageTracker 设置使用追踪
func (a *Runtime) setupUsageTracker() {
	cfg := a.config.Load()
	if !cfg.UsageTracking.Enabled {
		a.logger.Load().Info("📊 使用追踪已禁用")
		return
	}

	// 确保数据库路径不为空（防止 sqlite_adapter 使用默认相对路径）
	databasePath := cfg.UsageTracking.DatabasePath
	if databasePath == "" {
		databasePath = filepath.Join(utils.GetDataDir(), "usage.db")
		a.logger.Load().Warn("⚠️ DatabasePath 为空，已设置为用户目录",
			"path", databasePath)
	}

	a.logger.Load().Info("📊 初始化使用追踪器", "db_path", databasePath)

	// v5.0+ 重构：定价配置完全从 SQLite 加载，不再依赖 config.yaml
	// 初始化时使用空定价，后续由 syncPricingToTracker() 从数据库加载
	trackingConfig := &tracking.Config{
		Enabled:         cfg.UsageTracking.Enabled,
		DatabasePath:    databasePath,
		Database:        cfg.UsageTracking.Database,
		BufferSize:      cfg.UsageTracking.BufferSize,
		BatchSize:       cfg.UsageTracking.BatchSize,
		FlushInterval:   cfg.UsageTracking.FlushInterval,
		MaxRetry:        cfg.UsageTracking.MaxRetry,
		RetentionDays:   cfg.UsageTracking.RetentionDays,
		CleanupInterval: cfg.UsageTracking.CleanupInterval,
		ModelPricing:    nil,                     // v5.0+: 定价从 SQLite model_pricing 表加载
		DefaultPricing:  tracking.ModelPricing{}, // v5.0+: 默认定价从 SQLite 加载
	}

	var err error
	a.usageTracker, err = tracking.NewUsageTrackerWithPolicy(trackingConfig, a.timezonePolicy)
	if err != nil {
		a.logger.Load().Error("使用追踪器初始化失败", "error", err)
		return
	}

	a.logger.Load().Info("📊 使用追踪已启用", "database", databasePath)
}

// setupSettingsStore 设置系统设置存储 (v5.1+ SQLite)
func (a *Runtime) setupSettingsStore() {
	db := a.coreDB()
	if db == nil {
		a.logger.Load().Error("❌ 无法获取数据库连接 (设置存储)")
		return
	}

	// 创建 SettingsStore
	a.settingsStore = store.NewSQLiteSettingsStore(db)

	// 创建 SettingsService
	a.settingsService = service.NewSettingsService(a.settingsStore)
	if a.accountPoolService != nil {
		a.accountPoolService.SetSettingsService(a.settingsService)
	}

	// 设置配置变更回调 - 热更新
	a.settingsService.SetOnChangeCallback(func() {
		a.applySettingsToConfig()
		a.tray.Notify(events.EventConfigReloaded)
	})

	// 初始化默认设置（如果表为空）
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := a.settingsService.InitDefaults(ctx); err != nil {
		a.logger.Load().Error("❌ 初始化默认设置失败", "error", err)
		return
	}

	// 从数据库加载设置并应用到配置
	a.applySettingsToConfig()

	// 初始化端口管理器
	preferredPort := a.settingsService.GetInt(ctx, service.CategoryServer, "preferred_port", a.config.Load().Server.Port)
	a.portManager = utils.NewPortManager(preferredPort)

	a.logger.Load().Info("✅ 系统设置存储已启用 (SQLite)")
}

// setupAccountPoolStore 设置账号池存储 (v6.0+ SQLite)
func (a *Runtime) setupAccountPoolStore() {
	cfg := a.config.Load()
	db := a.coreDB()
	if db == nil {
		a.logger.Load().Error("❌ 无法获取数据库连接 (账号池存储)")
		if cfg != nil && cfg.AccountPool.Enabled {
			a.logger.Load().Warn("⚠️ 账号池路由已启用，但数据库未就绪；Codex /v1/responses 与 /v1/responses/compact 将返回账号池未就绪错误")
		}
		return
	}

	a.accountPoolStore = store.NewSQLiteAccountPoolStore(db)
	a.accountPoolService = service.NewAccountPoolService(a.accountPoolStore, cfg)
	if a.settingsService != nil {
		a.accountPoolService.SetSettingsService(a.settingsService)
	}
	a.logger.Load().Info("✅ 账号池存储已启用 (SQLite)")
}

func (a *Runtime) coreDB() *sql.DB {
	if a == nil || a.coreDatabase == nil {
		return nil
	}
	return a.coreDatabase.DB()
}

// applySettingsToConfig 只修改下一份配置的值字段，已交给其他读取者的配置保持不变。
// 账号池持有路由锁时也可能同步调用此函数，不能反向获取运行时写锁。
func (a *Runtime) applySettingsToConfig() {
	a.configMu.Lock()
	if a.settingsService == nil || a.closing.Load() {
		a.configMu.Unlock()
		return
	}
	a.applySettingsSnapshotLocked()

	// 更新器还要读库并可能推送窗口事件。在释放配置锁前登记，锁外执行回调。
	update := a.appUpdate
	if update == nil || a.closing.Load() {
		a.configMu.Unlock()
		return
	}
	a.background.Add(1)
	a.configMu.Unlock()
	defer a.background.Done()
	update.OnSettingsChanged()
}

func (a *Runtime) applySettingsSnapshotLocked() {
	deps := a.settingsDependencies()
	next := *deps.Config
	deps.Config = &next
	enabled, err := deps.ApplySnapshot()
	if err != nil {
		deps.Logger.Error("读取设置失败，保留当前配置", "error", err)
		return
	}
	a.publishConfig(&next)
	deps.SetLANAccessGate(enabled)
}

// publishConfig 按设置回调和文件重载共用的顺序更新组件，调用方持有 configMu。
func (a *Runtime) publishConfig(cfg *config.Config) {
	if a.endpointManager != nil {
		a.endpointManager.UpdateConfig(cfg)
	}
	if a.proxyHandler != nil {
		a.proxyHandler.UpdateConfig(cfg)
	}
	if a.authMiddleware != nil {
		a.authMiddleware.UpdateConfig(cfg.Auth)
	}
	a.config.Store(cfg)
}
