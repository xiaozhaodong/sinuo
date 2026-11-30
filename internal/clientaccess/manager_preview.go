// Package clientaccess 编排 Codex 客户端配置、会话同步与订阅入口的用户操作。
package clientaccess

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"sinuo/internal/codexhistory"
	"sinuo/internal/service"

	"github.com/google/uuid"
)

func (m *Manager) previewAction(ctx context.Context, s *state, in Input) (Result, error) {
	m.draft = nil
	resume, err := resumeAccessPreview(s, &in)
	if err != nil {
		return Result{}, err
	}
	l, err := m.previewListener(ctx, in, resume)
	if err != nil {
		return Result{}, err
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
	req := accessPreviewRequest{input: in, resume: resume, listener: l, discovery: d}
	p, err := newAccessPreview(s, req)
	if err != nil {
		return Result{}, err
	}
	if !listenerOnly {
		if err := m.planPreviewFiles(ctx, s, p, in.Standard); err != nil {
			return Result{}, err
		}
		if err := m.previewAccessHistory(ctx, p, req); err != nil {
			return Result{}, err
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

type accessPreviewRequest struct {
	input     Input
	resume    *transaction
	listener  Listener
	discovery codexhistory.Discovery
}

func resumeAccessPreview(s *state, in *Input) (*transaction, error) {
	if s.restoreIncomplete() {
		return nil, errors.New("上一次还原或撤回未完成，请先完成撤回")
	}
	var resume *transaction
	if t := s.Active; t != nil {
		if !waiting(t) || in.Token != t.ID {
			return nil, errors.New("请先继续、撤回或保留当前待办")
		}
		resume = t
		in.Operation = t.Operation
		in.Profile = t.Intent.RequestedProfile
		if in.Stores == nil {
			in.Stores = t.Intent.Stores
		}
		in.Settings = &t.Intent.Desired
	}
	return resume, nil
}

func (m *Manager) previewListener(ctx context.Context, in Input, resume *transaction) (Listener, error) {
	l, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return Listener{}, err
	}
	if in.Revision != nil && l.Revision != *in.Revision {
		return Listener{}, errors.New("入口版本已变化，请刷新")
	}
	if resume != nil && !sameApplied(l, resume) {
		return Listener{}, errors.New("待办的入口意图或实际监听已变化")
	}
	return l, nil
}

func newAccessPreview(s *state, req accessPreviewRequest) (*preview, error) {
	in, resume, l, d := req.input, req.resume, req.listener, req.discovery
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
		return nil, errors.New("未知的客户端切换目标")
	}
	if in.Settings != nil && (in.Operation == "detach" || in.Operation == "maintain") {
		return nil, errors.New("此操作不修改入口")
	}
	normalized, err := service.NormalizeCodexSubscriptionProxyInput(service.CodexSubscriptionProxyConfigInput(p.intent.Desired))
	if err != nil {
		return nil, err
	}
	p.intent.Desired = Settings(normalized)
	if !l.Initialized && p.writesListener() {
		p.initialSecret, _, err = service.GenerateCodexSubscriptionProxyAccessSecret()
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (m *Manager) planPreviewFiles(ctx context.Context, s *state, p *preview, standard bool) error {
	if err := m.planFiles(ctx, s, p); err != nil {
		return err
	}
	// 仅在标准首次订阅接入、本机尚未接管且配置里没有冲突的外部地址、
	// 且 NeedsSecret 是唯一阻塞项时，自动签发新密钥并直接写入，避免波及高级 enable 或误覆外部地址。
	if standard && p.intent.Operation == "attach-subscription" &&
		!p.report.Managed && p.report.Target == "openai" && p.report.NeedsSecret &&
		len(p.report.StandardConflicts) == 0 && !p.report.CanCorrectURL &&
		p.cfg != nil && len(p.cfg.Blockers) == 1 &&
		p.accessSecret == "" && p.initialSecret == "" && p.before.Initialized {
		secret, _, err := service.GenerateCodexSubscriptionProxyAccessSecret()
		if err != nil {
			return err
		}
		p.initialSecret = secret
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
			return err
		}
		if len(p.report.Issues) > 0 || len(p.report.StandardConflicts) > 0 {
			p.initialSecret = ""
			p.report.AutoRotatedSecret = false
		}
	}
	return nil
}

func (m *Manager) previewAccessHistory(ctx context.Context, p *preview, req accessPreviewRequest) error {
	in, resume, d := req.input, req.resume, req.discovery
	if in.Operation == "detach" || in.Operation == "maintain" {
		h, err := m.history.Status(ctx, d.Profile)
		if err != nil {
			return err
		}
		p.report.History = &h
	} else {
		var h codexhistory.LinkedPreview
		var err error
		if resume != nil && resume.History != nil && slices.Equal(in.Stores, resume.History.StoreIDs) {
			h, err = m.history.RecheckLinked(ctx, *resume.History)
			if errors.Is(err, codexhistory.ErrLinkedPreviewChanged) {
				h, err = m.history.PreviewLinked(ctx, in.Profile, p.report.Target, in.Stores)
			}
		} else {
			h, err = m.history.PreviewLinked(ctx, in.Profile, p.report.Target, in.Stores)
		}
		if err != nil {
			return err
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
	return nil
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
	return m.describeConfigPreview(ctx, p, cfg)
}

func (m *Manager) describeConfigPreview(ctx context.Context, p *preview, cfg *ConfigPlan) error {
	var err error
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
