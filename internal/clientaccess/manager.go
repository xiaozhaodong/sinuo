// Package clientaccess 编排 Codex 客户端配置、会话同步与订阅入口的用户操作。
package clientaccess

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sinuo/internal/codexhistory"
	"sinuo/internal/service"

	"github.com/google/uuid"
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
	stop        context.CancelFunc
	persist     func(string, string, any) error
	readRecord  func(string, string, any) error
	executing   atomic.Pointer[activeCall]
	lastToken   string
	receipt     Result
	mu          sync.Mutex
	root        string
	endpoint    Endpoint
	history     history
	draft       *preview
	last        *Result
	credentials *preview
	awake       string // 此进程中用户明确授权自动完成的待办。
	ctx         context.Context
	notify      func()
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
func baselineKey(home, profile string) string { return home + "\x00" + profile }

func (s *state) requestedAccessProfile(profile string) string {
	if profile == "" && s.Active != nil {
		return s.Active.Intent.RequestedProfile
	}
	return profile
}

func (m *Manager) resolveAccessBaseline(s *state, profile string) (codexhistory.Discovery, *ConfigBaseline, error) {
	d, err := m.history.ResolveLinkedConfig(profile)
	if err != nil {
		return d, nil, err
	}
	return d, s.Baselines[baselineKey(d.Home, d.Profile)], nil
}

func (b *ConfigBaseline) isAttached() bool { return b != nil && b.Attached }

func (m *Manager) status(ctx context.Context, s *state, profile string) (Result, error) {
	l, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return Result{}, err
	}
	r := Result{State: "status", Linked: s.linked(), Listener: l, LastResult: m.last}
	if s.LastSwitch != nil {
		r.LastSwitch = s.LastSwitch.ID
		r.LastSwitchSummary = s.LastSwitch.summary()
		r.CanUndoRestore = s.RestoreStarted
		r.RestoreIncomplete = s.restoreIncomplete()
	}
	if s.Finalize != "" {
		r.Message = "上一批已完成，下次操作时将重试清理历史备份的保留标记。"
	}
	if s.Active != nil {
		p := s.Active.Pending
		p.CanKeepCurrent = canKeepLegacyListener(s.Active, l)
		r.Pending = &p
		if !waiting(s.Active) {
			_, snapshotErr := os.Stat(filepath.Join(m.snapshotDir(s.Active), "before.json"))
			if snapshotErr == nil {
				p.Message += " 恢复会将本批写入的配置整体还原到切换前。"
			} else if !errors.Is(snapshotErr, os.ErrNotExist) {
				p.Message += " " + snapshotErr.Error()
			} else if f, err := InspectConfigRecovery(s.Active.Files); err != nil {
				p.Message += " " + err.Error()
			} else if len(f.Conflicts) > 0 {
				p.Message += " 配置存在用户改动，恢复时需核对。"
				for _, conflict := range f.Conflicts {
					r.Diff = append(r.Diff, Diff{conflict.Path, conflict.Field, conflict.Before, conflict.After})
				}
			}
			if s.Active.HistoryAttempt {
				h, err := m.history.InspectLinked(ctx, p.ID)
				if err == nil {
					r.History = &h
				} else if !errors.Is(err, os.ErrNotExist) {
					p.Message += " " + err.Error()
				}
			}
		}
	}
	profile = s.requestedAccessProfile(profile)
	d, b, err := m.resolveAccessBaseline(s, profile)
	if err != nil {
		r.Issues = []string{err.Error()}
		return r, nil
	}
	r.CurrentProvider, r.Profile = d.Target, d.Profile
	r.ConfigHome = d.Home
	r.ConfigPaths = d.ConfigPaths
	r.ConfigExists = len(d.ConfigPaths) > 0
	if d.Profile != "" && len(d.ConfigPaths) == 1 && filepath.Base(d.ConfigPaths[0]) == "config.toml" {
		r.ProfileLegacy = true
	}
	if baselineKey(d.Home, d.Profile) == s.SinceKey {
		r.Since = s.Since
	}
	r.Managed = b.isAttached()
	if !r.Managed && d.Home != "" {
		inspectOpts := ConfigOptions{Home: d.Home, Profile: profile, Baseline: b, SharedBaselines: collectSharedBaselines(s, d.Home, b)}
		if epOpts, optErr := m.endpoint.Options(ctx, l.Settings, "", "", ""); optErr == nil {
			inspectOpts.MainPort = epOpts.MainPort
			inspectOpts.VerifySubscriptionURL = epOpts.VerifySubscriptionURL
		}
		if exists, legacy, conflicts, inspectErr := InspectStandardConfigDetail(inspectOpts); inspectErr == nil {
			r.ConfigExists = exists
			r.ProfileLegacy = legacy
			for _, conflict := range conflicts {
				r.StandardConflicts = append(r.StandardConflicts, Diff{conflict.Path, conflict.Field, conflict.Before, conflict.After})
			}
		}
	}
	return r, nil
}

func collectSharedBaselines(s *state, home string, current *ConfigBaseline) []*ConfigBaseline {
	if s == nil || home == "" {
		return nil
	}
	var out []*ConfigBaseline
	for _, b := range s.Baselines {
		if b != nil && b != current && b.Home == home {
			out = append(out, b)
		}
	}
	return out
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
	if s.Finalize != "" && in.Action != "status" && in.Action != "preview" && in.Action != "cancel" {
		if err := m.history.FinalizeLinked(ctx, s.Finalize); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Result{}, err
		}
		s.Finalize = ""
		if err := m.save(&s); err != nil {
			return Result{}, err
		}
	}
	if s.RetireSnapshot != "" && in.Action != "status" && in.Action != "progress" {
		if err := m.retireSnapshot(ctx, &s); err != nil {
			return Result{}, err
		}
	}
	switch in.Action {
	case "status":
		return m.status(ctx, &s, in.Profile)
	case "preference":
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
		if err := m.save(&s); err != nil {
			return Result{}, err
		}
		return m.status(ctx, &s, in.Profile)
	case "discardBackup":
		if s.LastSwitch == nil || s.LastSwitch.ID != in.Token || s.Active != nil || s.restoreIncomplete() {
			return Result{}, errors.New("快照已变化或恢复尚未完成")
		}
		s.RetireSnapshot = in.Token
		s.LastSwitch = nil
		s.RestoreDone, s.RestoreStarted, s.RestoreHistory, s.UndoStarted = false, false, false, false
		if err := m.save(&s); err != nil {
			return Result{}, err
		}
		if err := m.retireSnapshot(ctx, &s); err != nil {
			return Result{}, err
		}
		m.last = nil
		m.lastToken = ""
		return m.status(ctx, &s, in.Profile)
	case "previewRestore", "restoreCompleted", "undoRestore":
		m.resetProgress()
		defer m.resetProgress()
		return m.restoreSwitch(ctx, &s, in, nil)
	case "keepRestoreCurrent":
		return m.keepRestoreCurrent(ctx, &s, in)
	case "preview":
		m.resetProgress()
		run, cancel := context.WithCancel(ctx)
		m.executing.Store(&activeCall{in.Token, cancel})
		defer func() { cancel(); m.executing.Store(nil); m.resetProgress() }()
		return m.previewAction(run, &s, in)
	case "cancel":
		if m.draft != nil && m.draft.report.Token == in.Token {
			m.draft = nil
		}
		return m.status(ctx, &s, in.Profile)
	case "startManualEntry":
		return m.startManualEntry(ctx, &s, in)
	case "execute", "defer":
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
		r, err := m.confirm(run, &s, p, in.Action == "defer", in.ConfirmHeadGrowth)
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
	case "continue", "reverse", "restore", "keep":
		m.resetProgress()
		defer m.resetProgress()
		return m.pendingAction(ctx, &s, in)
	}
	return Result{}, fmt.Errorf("未知的客户端接入操作 %q", in.Action)
}
func waiting(t *transaction) bool {
	return t != nil && (t.State == "waiting" || t.State == "review") && !t.HistoryAttempt && len(t.Files) == 0
}

func (m *Manager) previewAction(ctx context.Context, s *state, in Input) (Result, error) {
	m.draft = nil
	if s.restoreIncomplete() {
		return Result{}, errors.New("上一次还原或撤回未完成，请先完成撤回")
	}
	var resume *transaction
	if t := s.Active; t != nil {
		if !waiting(t) || in.Token != t.ID {
			return Result{}, errors.New("请先继续、撤回或保留当前待办")
		}
		resume = t
		in.Operation = t.Operation
		in.Profile = t.Intent.RequestedProfile
		if in.Stores == nil {
			in.Stores = t.Intent.Stores
		}
		in.Settings = &t.Intent.Desired
	}
	l, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return Result{}, err
	}
	if in.Revision != nil && l.Revision != *in.Revision {
		return Result{}, errors.New("入口版本已变化，请刷新")
	}
	if resume != nil && !sameApplied(l, resume) {
		return Result{}, errors.New("待办的入口意图或实际监听已变化")
	}
	listenerOnly := !s.linked() && (in.Operation == "enable" || in.Operation == "disable")
	var d codexhistory.Discovery
	if !listenerOnly {
		d, err = m.history.ResolveLinkedConfig(in.Profile)
		if err != nil {
			return Result{}, err
		}
		if resume != nil && (resume.Intent.Home != d.Home || resume.Intent.Profile != d.Profile) {
			return Result{}, errors.New("待办的配置根或生效 profile 已变化，请撤回或保留现状后重新预览")
		}
	}
	p := &preview{intent: intent{Operation: in.Operation, Home: d.Home, Profile: d.Profile, RequestedProfile: in.Profile, Stores: in.Stores, Desired: l.Settings, Adopt: in.Adopt, CorrectURL: in.CorrectURL, Standard: in.Standard}, before: l, accessSecret: in.AccessSecret, mainToken: in.MainToken}
	if resume != nil {
		p.pendingID = resume.ID
		p.intent.Adopt = p.intent.Adopt || resume.Intent.Adopt
		p.intent.CorrectURL = p.intent.CorrectURL || resume.Intent.CorrectURL
		p.intent.Standard = p.intent.Standard || resume.Intent.Standard
	}
	if in.Settings != nil {
		p.intent.Desired = *in.Settings
	}
	b := s.Baselines[baselineKey(d.Home, d.Profile)]
	p.report = Result{State: "preview", Token: uuid.NewString(), Linked: s.linked(), Managed: b != nil && b.Attached, Profile: d.Profile, CurrentProvider: d.Target, ConfigHome: d.Home, ConfigPaths: d.ConfigPaths, ConfigExists: len(d.ConfigPaths) > 0, Listener: l}
	switch in.Operation {
	case "enable", "attach-subscription":
		p.report.Target = "openai"
		p.intent.Desired.Enabled = true
		if in.Standard && in.Operation == "attach-subscription" {
			p.intent.Desired.Mode = service.CodexSubscriptionProxyModeSubscription
		}
	case "attach-main", "disable":
		p.report.Target = ManagedProvider
		p.intent.Desired.Enabled = false
	case "detach", "maintain":
		p.intent.Desired = l.Settings
	default:
		return Result{}, errors.New("未知的客户端切换目标")
	}
	if in.Settings != nil && (in.Operation == "detach" || in.Operation == "maintain") {
		return Result{}, errors.New("此操作不修改入口")
	}
	normalized, err := service.NormalizeCodexSubscriptionProxyInput(service.CodexSubscriptionProxyConfigInput(p.intent.Desired))
	if err != nil {
		return Result{}, err
	}
	p.intent.Desired = Settings(normalized)
	if !l.Initialized && p.writesListener() {
		p.initialSecret, _, err = service.GenerateCodexSubscriptionProxyAccessSecret()
		if err != nil {
			return Result{}, err
		}
	}
	if !listenerOnly {
		if err := m.planFiles(ctx, s, p); err != nil {
			return Result{}, err
		}
		// 仅在标准首次订阅接入、本机尚未接管且配置里没有冲突的外部地址、
		// 且 NeedsSecret 是唯一阻塞项时，自动签发新密钥并直接写入，避免波及高级 enable 或误覆外部地址。
		if in.Standard && in.Operation == "attach-subscription" &&
			!p.report.Managed && p.report.Target == "openai" && p.report.NeedsSecret &&
			len(p.report.StandardConflicts) == 0 && !p.report.CanCorrectURL &&
			p.cfg != nil && len(p.cfg.Blockers) == 1 &&
			p.accessSecret == "" && p.initialSecret == "" && l.Initialized {
			p.initialSecret, _, err = service.GenerateCodexSubscriptionProxyAccessSecret()
			if err != nil {
				return Result{}, err
			}
			p.report.AutoRotatedSecret = true
			p.report.Issues = nil
			p.report.Diff = nil
			p.report.StandardConflicts = nil
			p.report.NeedsSecret = false
			p.report.NeedsMainToken = false
			p.report.CanAdopt = false
			p.report.CanCorrectURL = false
			p.report.Message = ""
			if err := m.planFiles(ctx, s, p); err != nil {
				p.initialSecret = ""
				p.report.AutoRotatedSecret = false
				return Result{}, err
			}
			if len(p.report.Issues) > 0 || len(p.report.StandardConflicts) > 0 {
				p.initialSecret = ""
				p.report.AutoRotatedSecret = false
			}
		}
		if in.Operation == "detach" || in.Operation == "maintain" {
			h, err := m.history.Status(ctx, d.Profile)
			if err != nil {
				return Result{}, err
			}
			p.report.History = &h
		} else {
			var h codexhistory.LinkedPreview
			if resume != nil && resume.History != nil && slices.Equal(in.Stores, resume.History.StoreIDs) {
				h, err = m.history.RecheckLinked(ctx, *resume.History)
				if errors.Is(err, codexhistory.ErrLinkedPreviewChanged) {
					h, err = m.history.PreviewLinked(ctx, in.Profile, p.report.Target, in.Stores)
				}
			} else {
				h, err = m.history.PreviewLinked(ctx, in.Profile, p.report.Target, in.Stores)
			}
			if err != nil {
				return Result{}, err
			}
			p.history = &h
			p.report.History = &h.Report
			if h.Report.ExcludedIDs > 0 {
				p.report.Issues = append(p.report.Issues, fmt.Sprintf("%d 个会话不能同步，整批已阻止", h.Report.ExcludedIDs))
			}
			if h.Report.State == "needsSelection" {
				p.report.State = "needsSelection"
			} else {
				p.intent.Stores = h.StoreIDs
			}
		}
		if err := m.guard(ctx, p); err != nil {
			p.report.Running = err.Error()
		}
		p.report.CanDefer = p.pendingID == "" && p.report.Running != "" && p.writesListener() && (in.Operation == "enable" || in.Operation == "disable") && len(p.report.Issues) == 0
	} else {
		p.report.Target = ""
		p.report.Message = "联动已关闭，本次仅改变订阅入口。"
	}
	m.draft = p
	return p.report, nil
}
func (p *preview) writesListener() bool {
	if p.intent.Operation == "detach" || p.intent.Operation == "maintain" {
		return false
	}
	if p.initialSecret != "" {
		return true
	}
	return p.before.Settings != p.intent.Desired || p.intent.Desired.Enabled && (!p.before.Initialized || p.before.State != "running") || !p.intent.Desired.Enabled && p.before.State != "stopped"
}
func (m *Manager) guard(ctx context.Context, p *preview) error {
	if p.history != nil {
		return m.history.Guard(ctx, p.history.Scope.Stores)
	}
	if p.report.History != nil {
		return m.history.Guard(ctx, p.report.History.Discovery.Stores)
	}
	return m.history.Guard(ctx, nil)
}
func (m *Manager) planFiles(ctx context.Context, s *state, p *preview) error {
	opts, err := m.endpoint.Options(ctx, p.intent.Desired, p.initialSecret, p.accessSecret, p.mainToken)
	if err != nil {
		return err
	}
	opts.ExpectedProvider = p.report.CurrentProvider
	opts.Home, opts.Profile, opts.EnrollTarget = p.intent.Home, p.intent.RequestedProfile, p.report.Target
	opts.Baseline = s.Baselines[baselineKey(opts.Home, p.intent.Profile)]
	opts.SharedBaselines = collectSharedBaselines(s, opts.Home, opts.Baseline)
	for _, b := range opts.SharedBaselines {
		if slices.ContainsFunc(b.Files, func(f ConfigBaselineFile) bool { return f.ProviderRegistered }) {
			opts.SharedBaseline = b
			break
		}
	}
	opts.AdoptExisting = p.intent.Adopt
	opts.AllowURLReplacement = p.intent.CorrectURL
	opts.Standard = p.intent.Standard
	switch p.intent.Operation {
	case "enable":
		opts.Action = ConfigResume
		opts.discoveryPeer = s.discoveryPeer(opts.Baseline)
	case "disable":
		opts.Action = ConfigPause
	case "attach-main", "attach-subscription":
		opts.Action = ConfigEnroll
	case "detach":
		opts.Action = ConfigDetach
		opts.sharedURLPeer = s.sharedURLPeer(opts.Baseline)
		opts.discoveryPeer = s.discoveryPeer(opts.Baseline)
	case "maintain":
		opts.Action = ConfigMaintain
	}
	if (opts.Action == ConfigResume || opts.Action == ConfigPause) && (opts.Baseline == nil || !opts.Baseline.Attached) {
		opts.Action = ConfigEnroll
	}
	cfg, err := PlanConfig(opts)
	if err != nil {
		return err
	}
	p.cfg = cfg
	p.report.ConfigHome = cfg.Home
	p.report.ProfileLegacy = cfg.isLegacyProfile()
	p.report.ConfigExists = false
	for _, in := range cfg.inputs {
		if in.file.Identity != "" {
			p.report.ConfigExists = true
			break
		}
	}
	p.report.ConfigTOML, err = cfg.publicTOML()
	if err != nil {
		return err
	}
	p.report.Target = cfg.TargetProvider
	p.report.Issues = append(p.report.Issues, cfg.Blockers...)
	for _, conflict := range cfg.StandardConflicts {
		p.report.StandardConflicts = append(p.report.StandardConflicts, Diff{conflict.Path, conflict.Field, conflict.Before, conflict.After})
	}
	if IsManagedProvider(p.report.Target) && p.intent.Operation != "detach" && len(cfg.StandardConflicts) == 0 {
		if err := m.endpoint.MainReady(ctx); err != nil {
			p.report.Issues = append(p.report.Issues, err.Error())
		}
	}
	if len(cfg.StandardConflicts) > 0 {
		p.report.NeedsSecret, p.report.NeedsMainToken, p.report.CanAdopt, p.report.CanCorrectURL = false, false, false, false
	} else {
		p.report.NeedsSecret, p.report.NeedsMainToken, p.report.CanAdopt = cfg.NeedsSecret, cfg.NeedsMainToken, cfg.CanAdopt
		p.report.CanCorrectURL = cfg.CanCorrectURL
	}
	for _, change := range append(append([]ConfigChange{}, cfg.Changes...), cfg.Conflicts...) {
		p.report.Diff = append(p.report.Diff, Diff{change.Path, change.Field, change.Before, change.After})
	}
	p.report.Message = strings.Join(cfg.Notes, "\n")
	return nil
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
