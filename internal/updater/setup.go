package updater

import (
	"context"
	"net/http"
	"time"

	"sinuo/internal/service"
	"sinuo/internal/transport"

	wailsupdater "github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

func (build Build) defaultStatus(autoCheck bool) AppUpdateStatus {
	return AppUpdateStatus{CurrentVersion: build.Version, Commit: build.Commit, BuildTime: build.BuildTime,
		LocalBuild: build.Commit == "unknown", State: "idle", AutoCheck: autoCheck}
}

// Setup 启动时先消费上次更新回执。网络或更新器初始化失败时保留可查询的错误状态。
func Setup(ctx context.Context, host Host) *Manager {
	manager := newManager(ctx, host, host.Settings.GetBool(ctx, service.CategoryAppUpdate, "auto_check", true))
	// 回执不依赖网络，代理或 provider 初始化失败时仍必须处理。
	manager.consumePendingUpdate()
	manager.scheduleUpdateCleanup()
	httpTransport, err := transport.CreateTransport(host.Config)
	if err != nil {
		manager.logger.Warn("软件更新代理配置无效", "error", err)
		manager.setError("无法连接 GitHub，请检查网络或代理设置")
		return manager
	}
	if host.Config == nil || !host.Config.Proxy.Enabled {
		httpTransport.Proxy = http.ProxyFromEnvironment
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: appUpdateTransport{httpTransport}}
	inner, err := github.New(github.Config{Repository: "xiaozhaodong/sinuo", BaseURL: host.Build.APIBase, ChecksumAsset: "checksums.txt", HTTPClient: client})
	if err != nil {
		manager.logger.Warn("软件更新 GitHub provider 初始化失败", "error", err)
		manager.setError("软件更新检查暂不可用")
		return manager
	}
	provider := &signedGitHubProvider{inner: inner, client: client, logger: manager.logger,
		onProgress: manager.downloadProgress, onComplete: manager.downloadComplete}
	public, keyErr := decodeAppUpdatePublicKey(host.Build.PublicKey)
	if keyErr != nil {
		manager.logger.Warn("软件更新公钥无效，一键更新不可用", "error", keyErr)
	}
	if err := host.Init(wailsupdater.Config{CurrentVersion: host.Build.Version, Providers: []wailsupdater.Provider{provider}, PublicKey: public, Window: wailsupdater.WindowNone}); err != nil {
		manager.logger.Warn("软件更新器初始化失败", "error", err)
		manager.setError("软件更新检查暂不可用")
		return manager
	}
	manager.check = host.Check
	manager.download = host.Download
	manager.restart = host.Restart
	manager.startSchedule()
	return manager
}
