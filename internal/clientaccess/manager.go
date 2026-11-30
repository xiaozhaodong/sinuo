// Package clientaccess 编排 Codex 客户端配置、会话同步与订阅入口的用户操作。
package clientaccess

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sinuo/internal/codexhistory"
	"sinuo/internal/service"
)

type Settings struct {
	Enabled       bool   `json:"enabled"`
	Mode          string `json:"mode"`
	ListenHost    string `json:"listen_host"`
	ListenPort    int    `json:"listen_port"`
	WSCompression string `json:"ws_compression"`
}

type Listener struct {
	Settings
	Initialized      bool     `json:"initialized"`
	Revision         int64    `json:"revision"`
	State            string   `json:"state"`
	ListenAddr       string   `json:"listenAddr"`
	ActiveRequests   int64    `json:"activeRequests"`
	ActiveWebSockets int      `json:"activeWebSockets"`
	Clients          []string `json:"clients,omitempty"`
	AccessHash       string   `json:"-"` // 仅进程内和私有快照用于恢复原访问密钥哈希，不暴露给前端。
}

// Endpoint 的修改方法返回持久意图和实际监听均核对过的结果。
type Endpoint interface {
	Snapshot(context.Context) (Listener, error)
	Change(context.Context, Settings, int64, string) (Listener, error)
	Restore(context.Context, Listener, int64) error
	Options(context.Context, Settings, string, string, string) (ConfigOptions, error)
	MainReady(context.Context) error
}

type history interface {
	ResolveLinkedConfig(string) (codexhistory.Discovery, error)
	Status(context.Context, string) (codexhistory.Report, error)
	Guard(context.Context, []codexhistory.Store) error
	PreviewLinked(context.Context, string, string, []string) (codexhistory.LinkedPreview, error)
	RecheckLinked(context.Context, codexhistory.LinkedPreview) (codexhistory.LinkedPreview, error)
	ExecuteLinked(context.Context, string, codexhistory.LinkedPreview) (codexhistory.Report, error)
	RollbackLinked(context.Context, string) (codexhistory.Report, error)
	FinalizeLinked(context.Context, string) error
	InspectLinked(context.Context, string) (codexhistory.Report, error)
}

type Input struct {
	Action            string    `json:"action"`
	Operation         string    `json:"operation,omitempty"`
	Token             string    `json:"token,omitempty"`
	Profile           string    `json:"profile,omitempty"`
	Stores            []string  `json:"stores,omitempty"`
	Linked            bool      `json:"linked,omitempty"`
	Standard          bool      `json:"standard,omitempty"`
	ConfirmHeadGrowth bool      `json:"confirmHeadGrowth,omitempty"`
	Adopt             bool      `json:"adopt,omitempty"`
	CorrectURL        bool      `json:"correctURL,omitempty"`
	AccessSecret      string    `json:"accessSecret,omitempty"`
	MainToken         string    `json:"mainToken,omitempty"`
	Settings          *Settings `json:"settings,omitempty"`
	Revision          *int64    `json:"revision,omitempty"`
}

type Diff struct {
	File   string `json:"file"`
	Key    string `json:"key"`
	Before string `json:"before"`
	After  string `json:"after"`
}
type Pending struct {
	ID              string `json:"id"`
	Operation       string `json:"operation"`
	Target          string `json:"target"`
	State           string `json:"state"`
	OriginalEnabled bool   `json:"originalEnabled"`
	CanKeepCurrent  bool   `json:"canKeepCurrent,omitempty"`
	Message         string `json:"message,omitempty"`
}
type SwitchSummary struct {
	ID           string    `json:"id"`
	Operation    string    `json:"operation,omitempty"`
	FromProvider string    `json:"fromProvider,omitempty"`
	Target       string    `json:"target,omitempty"`
	Threads      int       `json:"threads,omitempty"`
	BackupBytes  int64     `json:"backupBytes,omitempty"`
	CompletedAt  time.Time `json:"completedAt,omitzero"`
}
type Result struct {
	ConfigTOML          map[string]string           `json:"configTOML,omitempty"`
	ConfigPaths         []string                    `json:"configPaths,omitempty"`
	LastSwitch          string                      `json:"lastSwitch,omitempty"`
	LastSwitchSummary   *SwitchSummary              `json:"lastSwitchSummary,omitempty"`
	RestoreConfigPaths  []string                    `json:"restoreConfigPaths,omitempty"`
	CanUndoRestore      bool                        `json:"canUndoRestore,omitempty"`
	RestoreIncomplete   bool                        `json:"restoreIncomplete,omitempty"`
	Progress            *codexhistory.StageProgress `json:"progress,omitempty"`
	Since               time.Time                   `json:"-"`
	BatchID             string                      `json:"batchId,omitempty"`
	Operation           string                      `json:"operation,omitempty"`
	LastResult          *Result                     `json:"lastResult,omitempty"`
	CanCorrectURL       bool                        `json:"canCorrectURL,omitempty"`
	State               string                      `json:"state"`
	Linked              bool                        `json:"linked"`
	Managed             bool                        `json:"managed"`
	CurrentProvider     string                      `json:"currentProvider"`
	Profile             string                      `json:"profile"`
	Listener            Listener                    `json:"listener"`
	Pending             *Pending                    `json:"pending,omitempty"`
	History             *codexhistory.Report        `json:"history,omitempty"`
	Token               string                      `json:"token,omitempty"`
	Target              string                      `json:"target,omitempty"`
	Diff                []Diff                      `json:"diff,omitempty"`
	Issues              []string                    `json:"issues,omitempty"`
	Running             string                      `json:"running,omitempty"`
	Message             string                      `json:"message,omitempty"`
	CanDefer            bool                        `json:"canDefer,omitempty"`
	NeedsSecret         bool                        `json:"needsSecret,omitempty"`
	NeedsMainToken      bool                        `json:"needsMainToken,omitempty"`
	CanAdopt            bool                        `json:"canAdopt,omitempty"`
	AccessURL           string                      `json:"accessURL,omitempty"`
	Notice              string                      `json:"notice,omitempty"`
	RequestID           string                      `json:"requestID,omitempty"`
	GenerationRequestID string                      `json:"generationRequestID,omitempty"`
	SuggestMain         bool                        `json:"suggestMain,omitempty"`
	MainPort            int                         `json:"mainPort,omitempty"`
	RequireMainAuth     bool                        `json:"requireMainAuth,omitempty"`
	PoolEnabled         bool                        `json:"poolEnabled"`
	PoolAvailableCount  int                         `json:"poolAvailableCount"`
	PoolStatusError     string                      `json:"poolStatusError,omitempty"`
	ConfigHome          string                      `json:"configHome,omitempty"`
	ProfileLegacy       bool                        `json:"profileLegacy"`
	ConfigExists        bool                        `json:"configExists"`
	AutoRotatedSecret   bool                        `json:"autoRotatedSecret,omitempty"`
	StandardConflicts   []Diff                      `json:"standardConflicts,omitempty"`
}

type intent struct {
	Operation, Home, Profile, RequestedProfile string
	Stores                                     []string
	Desired                                    Settings
	Adopt, CorrectURL, Standard                bool
}
type transaction struct {
	Pending
	FromProvider                string    `json:",omitempty"`
	CompletedAt                 time.Time `json:",omitzero"`
	Threads                     int       `json:",omitempty"`
	BackupBytes                 int64     `json:",omitempty"`
	Intent                      intent
	Original                    Listener
	OriginalAccessHash          string `json:",omitempty"`
	ExpectedRevision            int64
	ExpectedAccessHash          string `json:",omitempty"`
	HeadGrowthConfirmed         bool   `json:",omitempty"`
	ConfirmedHistoryFingerprint string `json:",omitempty"`
	ListenerAttempt             bool
	ListenerRestoring           bool
	HistoryAttempt              bool
	ConfigStores                []codexhistory.Store // 仅改配置时也按实际库检查占用。
	History                     *codexhistory.LinkedPreview
	Fingerprint                 string
	Files                       []ConfigFileRecord
	BaselineKey                 string
	VerifiedScope               codexhistory.Discovery
	Verified                    bool
	Next                        *ConfigBaseline
}

func (t *transaction) summary() *SwitchSummary {
	if t == nil {
		return nil
	}
	return &SwitchSummary{
		ID:           t.ID,
		Operation:    t.Operation,
		FromProvider: t.FromProvider,
		Target:       t.Target,
		Threads:      t.Threads,
		BackupBytes:  t.BackupBytes,
		CompletedAt:  t.CompletedAt,
	}
}

type state struct {
	RetireSnapshot                                           string       `json:",omitempty"`
	LastSwitch                                               *transaction `json:",omitempty"`
	RestoreStarted, RestoreDone, RestoreHistory, UndoStarted bool
	Linked                                                   *bool
	Baselines                                                map[string]*ConfigBaseline
	Active                                                   *transaction
	Since                                                    time.Time
	SinceKey                                                 string
	Finalize                                                 string // 外层结果已提交，第一期的历史备份可以解除保留。
}

func (s state) linked() bool            { return s.Linked == nil || *s.Linked }
func (s state) restoreIncomplete() bool { return (s.RestoreStarted && !s.RestoreDone) || s.UndoStarted }

type preview struct {
	intent                                 intent
	before                                 Listener
	report                                 Result
	cfg                                    *ConfigPlan
	history                                *codexhistory.LinkedPreview
	initialSecret, accessSecret, mainToken string // 仅在确认通道内存中使用。
	pendingID                              string
}
type activeCall struct {
	token  string
	cancel context.CancelFunc
}
type Manager struct {
	restoreHooks restoreHooks
	stop         context.CancelFunc
	persist      func(string, string, any) error
	readRecord   func(string, string, any) error
	executing    atomic.Pointer[activeCall]
	lastToken    string
	receipt      Result
	mu           sync.Mutex
	root         string
	endpoint     Endpoint
	history      history
	draft        *preview
	last         *Result
	credentials  *preview
	awake        string // 此进程中用户明确授权自动完成的待办。
	ctx          context.Context
	notify       func()
}

func NewManager(ctx context.Context, dir string, endpoint Endpoint, h history, notify func()) *Manager {
	ctx, stop := context.WithCancel(ctx)
	return &Manager{persist: codexhistory.WritePrivateRecord, stop: stop, ctx: ctx, root: dir, endpoint: endpoint, history: h, notify: notify}
}
func (m *Manager) Close() {
	m.stop()
	if c := m.executing.Load(); c != nil {
		c.cancel()
	}
	m.mu.Lock()
	m.awake = ""
	m.credentials = nil
	m.draft = nil
	m.mu.Unlock()
}

func (m *Manager) read() (state, error) {
	s := state{Baselines: map[string]*ConfigBaseline{}}
	err := codexhistory.ReadPrivateRecord(m.root, "access.json", &s)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	return s, err
}

// EditListener 与联动操作共用同一用户操作队列，策略保存和轮换不盘点客户端。
func (m *Manager) EditListener(fn func() error) error { m.mu.Lock(); defer m.mu.Unlock(); return fn() }

func (m *Manager) save(s *state) error {
	return m.persist(m.root, "access.json", s)
}

func (m *Manager) loadRecord(dir, name string, dst any) error {
	if m.readRecord != nil {
		return m.readRecord(dir, name, dst)
	}
	return codexhistory.ReadPrivateRecord(dir, name, dst)
}
func (m *Manager) Do(ctx context.Context, in Input) (Result, error) {
	if in.Action == "progress" {
		if h, ok := m.history.(interface {
			Progress() codexhistory.StageProgress
		}); ok {
			stage := h.Progress()
			return Result{Progress: &stage}, nil
		}
		return Result{}, nil
	}
	if in.Action == "cancel" {
		if ongoing := m.executing.Load(); ongoing != nil && ongoing.token == in.Token {
			ongoing.cancel()
			return Result{State: "cancelling", Message: "已请求取消，正在核对本批写入。"}, nil
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return Result{}, err
	}
	s, err := m.read()
	if err != nil {
		return Result{}, err
	}
	if err := m.prepareAccessAction(ctx, &s, in.Action); err != nil {
		return Result{}, err
	}
	return m.dispatchAccessAction(ctx, &s, in)
}

func (m *Manager) prepareAccessAction(ctx context.Context, s *state, action string) error {
	if s.Finalize != "" && action != "status" && action != "preview" && action != "cancel" {
		if err := m.history.FinalizeLinked(ctx, s.Finalize); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		s.Finalize = ""
		if err := m.save(s); err != nil {
			return err
		}
	}
	if s.RetireSnapshot != "" && action != "status" && action != "progress" {
		if err := m.retireSnapshot(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) dispatchAccessAction(ctx context.Context, s *state, in Input) (Result, error) {
	switch in.Action {
	case "status":
		return m.status(ctx, s, in.Profile)
	case "preference":
		return m.setAccessPreference(ctx, s, in)
	case "discardBackup":
		return m.discardAccessBackup(ctx, s, in)
	case "previewRestore", "restoreCompleted", "undoRestore":
		return m.runRestoreAction(ctx, s, in)
	case "keepRestoreCurrent":
		return m.keepRestoreCurrent(ctx, s, in)
	case "preview":
		return m.runPreviewAction(ctx, s, in)
	case "cancel":
		return m.cancelAccessPreview(ctx, s, in)
	case "startManualEntry":
		return m.startManualEntry(ctx, s, in)
	case "execute", "defer":
		return m.runConfirmAction(ctx, s, in)
	case "continue", "reverse", "restore", "keep":
		return m.runPendingAction(ctx, s, in)
	}
	return Result{}, fmt.Errorf("未知的客户端接入操作 %q", in.Action)
}

func (m *Manager) setAccessPreference(ctx context.Context, s *state, in Input) (Result, error) {
	if !in.Linked && s.Active != nil {
		if !waiting(s.Active) {
			return Result{}, errors.New("本批已开始写入，请先恢复")
		}
		s.Active = nil
		m.lastToken = ""
		m.awake = ""
		m.credentials = nil
	}
	s.Linked = &in.Linked
	m.draft = nil
	if err := m.save(s); err != nil {
		return Result{}, err
	}
	return m.status(ctx, s, in.Profile)
}

func (m *Manager) discardAccessBackup(ctx context.Context, s *state, in Input) (Result, error) {
	if s.LastSwitch == nil || s.LastSwitch.ID != in.Token || s.Active != nil || s.restoreIncomplete() {
		return Result{}, errors.New("快照已变化或恢复尚未完成")
	}
	s.RetireSnapshot = in.Token
	s.LastSwitch = nil
	s.RestoreDone, s.RestoreStarted, s.RestoreHistory, s.UndoStarted = false, false, false, false
	if err := m.save(s); err != nil {
		return Result{}, err
	}
	if err := m.retireSnapshot(ctx, s); err != nil {
		return Result{}, err
	}
	m.last = nil
	m.lastToken = ""
	return m.status(ctx, s, in.Profile)
}

func (m *Manager) runRestoreAction(ctx context.Context, s *state, in Input) (Result, error) {
	m.resetProgress()
	defer m.resetProgress()
	return m.restoreSwitch(ctx, s, in, nil)
}

func (m *Manager) runPreviewAction(ctx context.Context, s *state, in Input) (Result, error) {
	m.resetProgress()
	run, cancel := context.WithCancel(ctx)
	m.executing.Store(&activeCall{in.Token, cancel})
	defer func() { cancel(); m.executing.Store(nil); m.resetProgress() }()
	return m.previewAction(run, s, in)
}

func (m *Manager) cancelAccessPreview(ctx context.Context, s *state, in Input) (Result, error) {
	if m.draft != nil && m.draft.report.Token == in.Token {
		m.draft = nil
	}
	return m.status(ctx, s, in.Profile)
}

func (m *Manager) runConfirmAction(ctx context.Context, s *state, in Input) (Result, error) {
	if in.Token != "" && in.Token == m.lastToken {
		return m.receipt, nil
	}
	if s.restoreIncomplete() {
		return Result{}, errors.New("上一次还原或撤回未完成，请先完成撤回")
	}
	if m.draft == nil || in.Token == "" || m.draft.report.Token != in.Token {
		return Result{}, errors.New("预览已失效，请重新预览")
	}
	p := m.draft
	if len(p.report.Issues) > 0 || p.report.State != "preview" {
		return Result{}, errors.New("请先解决预览中的问题")
	}
	m.resetProgress()
	run, cancel := context.WithCancel(ctx)
	m.executing.Store(&activeCall{in.Token, cancel})
	defer func() { cancel(); m.executing.Store(nil); m.resetProgress() }()
	r, err := m.confirm(run, s, p, in.Action == "defer", in.ConfirmHeadGrowth)
	if err == nil {
		m.lastToken = in.Token
		m.receipt = r
		m.receipt.AccessURL = ""
		if r.State != "pending" && r.BatchID != "" {
			clean := m.receipt
			m.last = &clean
		}
	}
	return r, err
}

func (m *Manager) runPendingAction(ctx context.Context, s *state, in Input) (Result, error) {
	m.resetProgress()
	defer m.resetProgress()
	return m.pendingAction(ctx, s, in)
}

func waiting(t *transaction) bool {
	return t != nil && (t.State == "waiting" || t.State == "review") && !t.HistoryAttempt && len(t.Files) == 0
}

func (m *Manager) checkManualEntry(s *state, profile string) error {
	if s.Active != nil {
		return errors.New("当前有未完成的客户端切换待办，请先处理")
	}
	if s.restoreIncomplete() {
		return errors.New("上一次还原或撤回未完成，请先完成撤回")
	}
	_, b, err := m.resolveAccessBaseline(s, s.requestedAccessProfile(profile))
	if err != nil {
		return errors.New("无法确认本机 Codex 接入状态，请检查 Codex 配置后刷新")
	}
	if b.isAttached() {
		return errors.New("当前 Codex 配置已由 Sinuo 接管，请在接入管理中切换或解除接入")
	}
	return nil
}

// startManualEntry 仅供手动配置逃生舱使用：仅操作独立入口监听与新密钥签发，
// 强制以 subscription 模式启用并回读运行态，不触碰本机 Codex 配置、历史会话或全局联动偏好。
func (m *Manager) startManualEntry(ctx context.Context, s *state, in Input) (Result, error) {
	if err := m.checkManualEntry(s, in.Profile); err != nil {
		return Result{}, err
	}
	l, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return Result{}, err
	}
	if in.Revision != nil && l.Revision != *in.Revision {
		return Result{}, errors.New("入口版本已变化，请刷新")
	}
	desired := l.Settings
	if in.Settings != nil {
		if strings.TrimSpace(in.Settings.ListenHost) != "" {
			desired.ListenHost = in.Settings.ListenHost
		}
		if in.Settings.ListenPort > 0 {
			desired.ListenPort = in.Settings.ListenPort
		}
		if strings.TrimSpace(in.Settings.WSCompression) != "" {
			desired.WSCompression = in.Settings.WSCompression
		}
	}
	desired.Enabled = true
	desired.Mode = service.CodexSubscriptionProxyModeSubscription
	normalized, err := service.NormalizeCodexSubscriptionProxyInput(service.CodexSubscriptionProxyConfigInput(desired))
	if err != nil {
		return Result{}, err
	}
	desired = Settings(normalized)

	secret, _, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		return Result{}, err
	}
	expectedHash := hexHashAccessSecret(secret)
	next, err := m.changeEndpoint(ctx, desired, l.Revision, l.AccessHash, secret)
	if err == nil && (!settled(next) || next.Settings != desired || next.Revision != l.Revision+1 || (next.AccessHash != "" && next.AccessHash != expectedHash)) {
		err = errors.New("入口实际状态与预期不一致")
	}
	if err != nil {
		if !errors.Is(err, service.ErrCodexSubscriptionProxyRevisionConflict) {
			current, readErr := m.endpoint.Snapshot(context.WithoutCancel(ctx))
			if readErr == nil && current.Revision == l.Revision+1 && current.Settings == desired &&
				(current.AccessHash == "" || current.AccessHash == expectedHash) {
				readErr = m.restoreEndpoint(context.WithoutCancel(ctx), l, current.Revision, expectedHash)
			}
			err = errors.Join(err, readErr)
		}
		return Result{}, err
	}
	m.draft = nil
	if m.notify != nil {
		m.notify()
	}
	return Result{
		State:     "complete",
		Linked:    s.linked(),
		Listener:  next,
		AccessURL: accessURL(desired, secret),
		Message:   "独立入口已按订阅直通模式启动并生成新接入地址（未修改本机 Codex 配置）。",
	}, nil
}

func (m *Manager) watch(id string) {
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-m.ctx.Done():
				return
			case <-tick.C:
			}
			m.mu.Lock()
			if m.awake != id {
				m.mu.Unlock()
				return
			}
			s, err := m.read()
			if err != nil || s.Active == nil || s.Active.ID != id {
				m.awake = ""
				m.mu.Unlock()
				return
			}
			if err := m.history.Guard(m.ctx, scope(s.Active)); err != nil {
				m.mu.Unlock()
				continue
			}
			m.resetProgress()
			result, err := m.continuePending(m.ctx, &s, s.Active)
			m.resetProgress()
			if err == nil {
				result.AccessURL = ""
				result.BatchID = id
				m.last = &result
			}
			if err != nil && s.Active != nil {
				s.Active.State = "review"
				s.Active.Message = err.Error()
				_ = m.save(&s)
			}
			m.awake = ""
			m.mu.Unlock()
			if m.notify != nil {
				m.notify()
			}
			return
		}
	}()
}
