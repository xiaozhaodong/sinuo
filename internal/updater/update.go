package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sinuo/internal/monitor"
	"sinuo/internal/service"
	"sinuo/internal/store"

	wailsupdater "github.com/wailsapp/wails/v3/pkg/updater"
)

const (
	appUpdateStateCategory      = "app_update_state"
	appUpdateSkippedVersionKey  = "skipped_version"
	appUpdateNotifiedVersionKey = "notified_version"
	appUpdateCheckDelay         = time.Minute
	appUpdateCheckInterval      = 6 * time.Hour
	appUpdateReleaseURLPrefix   = "https://github.com/xiaozhaodong/sinuo/releases/"
	appUpdateLatestReleaseURL   = appUpdateReleaseURLPrefix + "latest"
	appUpdateNotesMarker        = "<!-- sinuo:release-notes-end -->"
)

var appUpdateNoAssetVersionPattern = regexp.MustCompile(`release\s+(v?[0-9][^ ]*)\s+has no asset`)

// AppUpdateStatus 区分检查结果、已知版本和安装流程，完整状态按 revision 推送。
type AppUpdateStatus struct {
	CurrentVersion       string `json:"current_version"`
	Commit               string `json:"commit"`
	BuildTime            string `json:"build_time"`
	LocalBuild           bool   `json:"local_build"`
	State                string `json:"state"`
	UpdateAvailable      bool   `json:"update_available"`
	LatestVersion        string `json:"latest_version"`
	ReleaseName          string `json:"release_name"`
	Notes                string `json:"notes"`
	PublishedAt          string `json:"published_at"`
	CheckedAt            string `json:"checked_at"`
	ReleaseURL           string `json:"release_url"`
	Error                string `json:"error"`
	Skipped              bool   `json:"skipped"`
	AutoCheck            bool   `json:"auto_check"`
	Revision             int64  `json:"revision"`
	InstallSupported     bool   `json:"install_supported"`
	InstallBlockedReason string `json:"install_blocked_reason"`
	ProgressWritten      int64  `json:"progress_written"`
	ProgressTotal        int64  `json:"progress_total"`
	ReadyVersion         string `json:"ready_version"`
	ActiveRequests       int64  `json:"active_requests"`
	ErrorStage           string `json:"error_stage"`
}

// Manager 持有当前进程的版本检查、下载与重启状态。
type Manager struct {
	build      Build
	settings   *service.SettingsService
	store      store.SettingsStore
	activity   *monitor.RequestActivity
	closing    *atomic.Bool
	restarting *atomic.Bool
	emit       func(string, any)
	logger     *slog.Logger

	stateMu sync.RWMutex
	state   AppUpdateStatus
	checkMu sync.Mutex

	rootCtx context.Context
	cancel  context.CancelFunc

	scheduleMu     sync.Mutex
	scheduleCancel context.CancelFunc
	scheduleDone   chan struct{}
	firstDelay     time.Duration
	interval       time.Duration

	check  func(context.Context) (*wailsupdater.Release, error)
	notify func(string, string, string)
	// 操作字段由 checkMu 保护；下载任务不持锁执行外部 I/O。
	release              *wailsupdater.Release
	baseBlockedReason    string
	download             func(context.Context) error
	restart              func(context.Context) error
	downloadCancel       context.CancelFunc
	downloadDone         chan struct{}
	waitCancel           context.CancelFunc
	waitInterval         time.Duration
	progressAt           time.Time
	restartWatchdogAfter func(time.Duration) <-chan time.Time
	restartWatchdogDone  chan struct{}
}

func newManager(parent context.Context, host Host, autoCheck bool) *Manager {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	manager := &Manager{
		build:                host.Build,
		settings:             host.Settings,
		store:                host.Store,
		activity:             host.Activity,
		closing:              host.Closing,
		restarting:           host.Restarting,
		emit:                 host.Emit,
		notify:               host.Notify,
		rootCtx:              ctx,
		cancel:               cancel,
		state:                host.Build.defaultStatus(autoCheck),
		firstDelay:           appUpdateCheckDelay,
		interval:             appUpdateCheckInterval,
		logger:               slog.Default(),
		waitInterval:         time.Second,
		restartWatchdogAfter: time.After,
		baseBlockedReason:    appUpdateInstallBlockedReason(runtimeAppUpdateEnvironment(host.Build)),
	}
	if host.Logger != nil {
		if logger := host.Logger(); logger != nil {
			manager.logger = logger
		}
	}
	manager.state.InstallBlockedReason = manager.baseBlockedReason
	return manager
}

func (m *Manager) startSchedule() {
	m.scheduleMu.Lock()
	if m.scheduleCancel != nil {
		m.scheduleCancel()
		m.scheduleCancel = nil
	}
	if m.rootCtx.Err() != nil || !m.status().AutoCheck || m.check == nil {
		m.scheduleMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(m.rootCtx)
	m.scheduleCancel = cancel
	done := make(chan struct{})
	m.scheduleDone = done
	m.scheduleMu.Unlock()

	go func() {
		defer close(done)
		timer := time.NewTimer(m.firstDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			m.runCheck(ctx, false)
		}
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.runCheck(ctx, false)
			}
		}
	}()
}

func (m *Manager) OnSettingsChanged() {
	if m == nil || m.settings == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	autoCheck := m.settings.GetBool(ctx, service.CategoryAppUpdate, "auto_check", true)
	if autoCheck == m.status().AutoCheck {
		return
	}
	m.update(func(status *AppUpdateStatus) {
		status.AutoCheck = autoCheck
	})
	m.startSchedule()
}

func (m *Manager) Stop() {
	if m == nil {
		return
	}
	m.scheduleMu.Lock()
	m.cancel()
	if m.scheduleCancel != nil {
		m.scheduleCancel()
		m.scheduleCancel = nil
	}
	done := m.scheduleDone
	m.scheduleMu.Unlock()
	if done != nil {
		<-done
	}
	// 取消后等待正在执行的检查结束，避免数据库关闭后仍读写通知标记。
	m.checkMu.Lock()
	if m.downloadCancel != nil {
		m.downloadCancel()
	}
	if m.waitCancel != nil {
		m.waitCancel()
	}
	if !m.closing.Load() && !m.restarting.Load() {
		m.cancelDrain()
	}
	downloadDone := m.downloadDone
	restartWatchdogDone := m.restartWatchdogDone
	m.checkMu.Unlock()
	if downloadDone != nil {
		<-downloadDone
	}
	if restartWatchdogDone != nil {
		<-restartWatchdogDone
	}
}

func (m *Manager) status() AppUpdateStatus {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.state
}

func (m *Manager) update(fn func(*AppUpdateStatus)) AppUpdateStatus {
	m.stateMu.Lock()
	fn(&m.state)
	m.state.Revision++
	status := m.state
	m.stateMu.Unlock()
	if m.emit != nil {
		m.emit(EventAppUpdateStatus, status)
	}
	return status
}

func (m *Manager) setError(message string) {
	m.update(func(status *AppUpdateStatus) {
		status.State = "error"
		status.Error = message
	})
}

func (m *Manager) runCheck(parent context.Context, manual bool) (AppUpdateStatus, error) {
	if m.check == nil {
		status := m.status()
		if status.Error != "" {
			return status, errors.New(status.Error)
		}
		return status, errors.New("软件更新检查暂不可用")
	}
	m.checkMu.Lock()
	defer m.checkMu.Unlock()

	if m.rootCtx.Err() != nil || parent.Err() != nil {
		return m.status(), context.Canceled
	}
	previous := m.status()
	if appUpdateBusy(previous.State) || m.downloadDone != nil {
		if manual {
			return previous, errors.New("更新正在下载、安装或等待重启，请先完成或取消当前操作")
		}
		return previous, nil
	}
	m.update(func(status *AppUpdateStatus) {
		status.State = "checking"
		status.Error = ""
		status.ErrorStage = ""
	})
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	release, err := m.check(ctx)
	if err != nil {
		if m.rootCtx.Err() != nil || parent.Err() != nil {
			m.update(func(status *AppUpdateStatus) { status.State = previous.State; status.Error = previous.Error })
			return m.status(), ctx.Err()
		}
		message := appUpdateErrorMessage(err)
		m.update(func(status *AppUpdateStatus) {
			status.State = "error"
			status.Error = message
			status.CheckedAt = time.Now().UTC().Format(time.RFC3339)
			// 检查失败保留已知版本；缺少当前平台安装包仍展示该版本和下载入口。
			if match := appUpdateNoAssetVersionPattern.FindStringSubmatch(err.Error()); len(match) == 2 {
				status.UpdateAvailable = false
				status.LatestVersion = strings.TrimPrefix(match[1], "v")
				status.ReleaseName = ""
				status.Notes = ""
				status.PublishedAt = ""
				status.Skipped = false
				status.ReleaseURL = appUpdateLatestReleaseURL
				m.release = nil
				m.applyInstallSupport(status)
			}
		})
		m.logger.Warn("检查软件更新失败", "manual", manual, "error", err)
		return m.status(), errors.New(message)
	}

	if release == nil {
		m.release = nil
		status := m.update(func(status *AppUpdateStatus) {
			status.State = "up_to_date"
			status.ReadyVersion, status.ProgressWritten, status.ProgressTotal = "", 0, 0
			status.UpdateAvailable = false
			status.LatestVersion = ""
			status.ReleaseName = ""
			status.Notes = ""
			status.PublishedAt = ""
			status.ReleaseURL = ""
			status.Skipped = false
			status.Error = ""
			status.CheckedAt = time.Now().UTC().Format(time.RFC3339)
			m.applyInstallSupport(status)
		})
		return status, nil
	}

	// Wails.Check 已更新内部 pending；即使之后读取设置失败，也要记住该目标，
	// 下载入口再核对它与保留的展示版本，防止下载到另一个版本。
	m.release = release
	skippedVersion, err := m.readSetting(appUpdateSkippedVersionKey)
	if err != nil {
		m.setError(err.Error())
		return m.status(), err
	}
	notifiedVersion, err := m.readSetting(appUpdateNotifiedVersionKey)
	if err != nil {
		m.setError(err.Error())
		return m.status(), err
	}
	status := m.update(func(status *AppUpdateStatus) {
		status.State = "available"
		status.ReadyVersion, status.ProgressWritten, status.ProgressTotal = "", 0, 0
		status.UpdateAvailable = true
		status.LatestVersion = strings.TrimPrefix(release.Version, "v")
		status.ReleaseName = release.Name
		status.Notes = appUpdateNotes(release.Notes)
		status.PublishedAt = formatAppUpdateTime(release.PublishedAt)
		status.ReleaseURL = appUpdateReleaseURL(release)
		status.Skipped = skippedVersion == strings.TrimPrefix(release.Version, "v")
		status.Error = ""
		status.CheckedAt = time.Now().UTC().Format(time.RFC3339)
		m.applyInstallSupport(status)
	})
	if !status.Skipped && status.LatestVersion != "" && notifiedVersion != status.LatestVersion {
		if m.notify != nil {
			m.notify("info", "发现新版本 "+status.LatestVersion, "可在「设置 → 软件更新」查看更新内容")
		}
		if err := m.writeSetting(appUpdateNotifiedVersionKey, status.LatestVersion); err != nil {
			return status, err
		}
	}
	return status, nil
}

func (m *Manager) readSetting(key string) (string, error) {
	if m == nil || m.store == nil {
		return "", errors.New("软件更新设置存储不可用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	record, err := m.store.Get(ctx, appUpdateStateCategory, key)
	if err != nil {
		m.logger.Warn("软件更新状态读取失败", "key", key, "error", err)
		return "", errors.New("读取软件更新设置失败")
	}
	if record == nil {
		return "", nil
	}
	return record.Value, nil
}

func (m *Manager) writeSetting(key, value string) error {
	if m == nil || m.store == nil {
		return errors.New("软件更新设置存储不可用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.store.Set(ctx, appUpdateStateCategory, key, value); err != nil {
		m.logger.Warn("软件更新状态写入失败", "key", key, "error", err)
		return errors.New("保存软件更新设置失败")
	}
	return nil
}

func (m *Manager) skipVersion(version string) error {
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	if m.rootCtx.Err() != nil {
		return context.Canceled
	}
	status := m.status()
	if appUpdateBusy(status.State) {
		return errors.New("更新进行中，不能更改跳过状态")
	}
	if version != "" && version != status.LatestVersion {
		return fmt.Errorf("只能跳过当前可用版本 %s", status.LatestVersion)
	}
	if err := m.writeSetting(appUpdateSkippedVersionKey, version); err != nil {
		return err
	}
	m.update(func(status *AppUpdateStatus) {
		status.Skipped = version != "" && version == status.LatestVersion
	})
	return nil
}

func formatAppUpdateTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func appUpdateNotes(notes string) string {
	if index := strings.Index(notes, appUpdateNotesMarker); index >= 0 {
		notes = notes[:index]
	}
	notes = strings.TrimSpace(notes)
	runes := []rune(notes)
	if len(runes) > 8000 {
		notes = string(runes[:8000])
	}
	return notes
}

func appUpdateReleaseURL(release *wailsupdater.Release) string {
	if release != nil && release.Metadata != nil {
		if value, ok := release.Metadata["github.release.htmlURL"].(string); ok && strings.HasPrefix(value, appUpdateReleaseURLPrefix) {
			return value
		}
	}
	return appUpdateLatestReleaseURL
}

func appUpdateErrorMessage(err error) string {
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "api 403") || strings.Contains(text, "api 429") || strings.Contains(text, "http 403") || strings.Contains(text, "http 429") {
		return "GitHub 访问频率受限，请稍后再试"
	}
	if match := appUpdateNoAssetVersionPattern.FindStringSubmatch(err.Error()); len(match) == 2 {
		return "新版本 " + strings.TrimPrefix(match[1], "v") + " 暂未提供当前平台的安装包"
	}
	if strings.Contains(text, "no asset for") {
		return "新版本暂未提供当前平台的安装包"
	}
	return "无法连接 GitHub，请检查网络或代理设置"
}

// GetAppUpdateStatus 获取软件更新状态。
func (api API) GetAppUpdateStatus() AppUpdateStatus {
	manager := api.manager()
	if manager == nil {
		return api.build.defaultStatus(false)
	}
	status := manager.status()
	if status.State == "ready" {
		status.ActiveRequests = manager.requestCount()
	}
	return status
}

// CheckAppUpdate 手动检查更新，返回完整状态。
func (api API) CheckAppUpdate() (AppUpdateStatus, error) {
	manager := api.manager()
	if manager == nil {
		return api.build.defaultStatus(false), errors.New("软件更新检查暂不可用")
	}
	return manager.runCheck(manager.rootCtx, true)
}

// SkipAppUpdateVersion 跳过当前版本；传空字符串取消跳过。
func (api API) SkipAppUpdateVersion(version string) error {
	manager := api.manager()
	if manager == nil {
		return errors.New("软件更新检查暂不可用")
	}
	return manager.skipVersion(version)
}

// GitHub provider 会把失败响应正文拼入 error；日志只保留 HTTP 状态，不带正文。
type appUpdateTransport struct{ base http.RoundTripper }

func (t appUpdateTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err == nil && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(strings.NewReader(""))
	}
	return resp, err
}
