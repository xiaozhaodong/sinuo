package clientaccess

import (
	"context"
	"errors"
	"fmt"
	"time"

	"sinuo/internal/service"

	"github.com/google/uuid"
)

func (m *Manager) confirm(ctx context.Context, s *state, p *preview, deferSwitch, confirmHeadGrowth bool) (Result, error) {
	if deferSwitch && !p.report.CanDefer {
		return Result{}, errors.New("该预览不能提前启停入口")
	}
	if hasHeadGrowth(p.report.History) && !confirmHeadGrowth {
		return Result{}, errors.New("请先确认首行增长可能带来的偏移风险")
	}
	if err := m.precheck(ctx, s, p, deferSwitch); err != nil {
		return Result{}, err
	}
	if p.cfg == nil {
		return m.confirmListenerOnly(ctx, p)
	}
	t, err := m.beginConfirmedSwitch(s, p, deferSwitch)
	if err != nil {
		return Result{}, err
	}
	work := confirmedSwitch{state: s, transaction: t, preview: p}
	r := p.report
	r.BatchID = t.ID
	r.Operation = t.Operation
	r.Token = ""
	r.CanDefer = false
	r.Running = ""
	if err := m.applyConfirmedListener(ctx, work, &r); err != nil {
		return m.failed(ctx, s, t, r, err)
	}
	if deferSwitch {
		return m.deferConfirmedSwitch(ctx, s, t, r)
	}
	if err := m.syncConfirmedHistory(ctx, work, &r); err != nil {
		return m.failed(ctx, s, t, r, err)
	}
	if err := m.applyConfirmedConfig(ctx, work, &r); err != nil {
		return m.failed(ctx, s, t, r, err)
	}
	if err := m.verifyConfirmedSwitch(ctx, work, &r); err != nil {
		return m.failed(ctx, s, t, r, err)
	}
	return m.finishConfirmedSwitch(ctx, work, r)
}

type confirmedSwitch struct {
	state       *state
	transaction *transaction
	preview     *preview
}

func (m *Manager) confirmListenerOnly(ctx context.Context, p *preview) (Result, error) {
	m.draft = nil
	r := p.report
	r.State = "complete"
	r.Token = ""
	r.Operation = p.intent.Operation
	if p.writesListener() {
		expectedHash := p.before.AccessHash
		if p.initialSecret != "" {
			expectedHash = hexHashAccessSecret(p.initialSecret)
		}
		l, err := m.changeEndpoint(ctx, p.intent.Desired, p.before.Revision, p.before.AccessHash, p.initialSecret)
		if err == nil && (!settled(l) || l.Settings != p.intent.Desired || l.Revision != p.before.Revision+1 || (expectedHash != "" && l.AccessHash != "" && l.AccessHash != expectedHash)) {
			err = errors.New("入口实际状态与预览不一致")
		}
		if err != nil {
			if !errors.Is(err, service.ErrCodexSubscriptionProxyRevisionConflict) {
				current, readErr := m.endpoint.Snapshot(context.WithoutCancel(ctx))
				if readErr == nil && current.Revision == p.before.Revision+1 && current.Settings == p.intent.Desired &&
					(expectedHash == "" || current.AccessHash == "" || current.AccessHash == expectedHash) {
					restoreExpected := expectedHash
					if restoreExpected == "" {
						restoreExpected = current.AccessHash
					}
					readErr = m.restoreEndpoint(context.WithoutCancel(ctx), p.before, current.Revision, restoreExpected)
				}
				err = errors.Join(err, readErr)
			}
			return Result{}, err
		}
		r.Listener = l
		if p.initialSecret != "" {
			r.AccessURL = accessURL(p.intent.Desired, p.initialSecret)
		}
	}
	return r, nil
}

func (m *Manager) beginConfirmedSwitch(s *state, p *preview, deferSwitch bool) (*transaction, error) {
	t := s.Active
	if t != nil && (p.pendingID != t.ID || !waiting(t)) {
		return nil, errors.New("已有待完成或待恢复的批次")
	}
	if t == nil {
		t = &transaction{
			Pending:            Pending{ID: uuid.NewString(), Operation: p.intent.Operation, Target: p.report.Target, State: "recovery", OriginalEnabled: p.before.Enabled},
			FromProvider:       p.report.CurrentProvider,
			Original:           p.before,
			OriginalAccessHash: p.before.AccessHash,
			ExpectedRevision:   p.before.Revision,
			ExpectedAccessHash: p.before.AccessHash,
			BaselineKey:        baselineKey(p.intent.Home, p.intent.Profile),
		}
	}
	if t.FromProvider == "" {
		t.FromProvider = p.report.CurrentProvider
	}
	if hasHeadGrowth(p.report.History) && p.history != nil {
		t.HeadGrowthConfirmed = true
		t.ConfirmedHistoryFingerprint = p.history.Fingerprint
	} else {
		t.HeadGrowthConfirmed = false
		t.ConfirmedHistoryFingerprint = ""
	}
	if !deferSwitch {
		if err := m.beforeSwitch(p, t, s); err != nil {
			return nil, err
		}
	}
	t.Intent = p.intent
	t.History = p.history
	if p.history == nil && p.report.History != nil {
		t.ConfigStores = p.report.History.Discovery.Stores
	}
	t.Fingerprint = p.cfg.Fingerprint
	t.State = "recovery"
	t.Message = "批次已开始，请核对入口、配置与历史后再恢复。"
	s.Active = t
	if err := m.save(s); err != nil {
		return nil, err
	}
	m.credentials = p
	m.draft = nil
	m.awake = ""
	return t, nil
}

func (m *Manager) deferConfirmedSwitch(ctx context.Context, s *state, t *transaction, r Result) (Result, error) {
	t.State = "waiting"
	t.Message = "入口已提前切换；Codex 退出后将重新盘点配置和会话。"
	if err := m.save(s); err != nil {
		return m.failed(ctx, s, t, r, err)
	}
	m.awake = t.ID
	m.watch(t.ID)
	r.State = "pending"
	r.Pending = &t.Pending
	r.Message = t.Message
	listener, err := m.endpoint.Snapshot(ctx)
	r.Listener = listener
	if err != nil {
		return m.failed(ctx, s, t, r, err)
	}
	return r, nil
}

func (m *Manager) applyConfirmedListener(ctx context.Context, work confirmedSwitch, r *Result) error {
	s, t, p := work.state, work.transaction, work.preview
	if p.writesListener() {
		if IsManagedProvider(p.report.Target) {
			if err := m.endpoint.MainReady(ctx); err != nil {
				return err
			}
		}
		if err := m.change(ctx, s, t, p); err != nil {
			return err
		}
		if p.initialSecret != "" {
			r.AccessURL = accessURL(p.intent.Desired, p.initialSecret)
		}
	}
	return nil
}

func (m *Manager) syncConfirmedHistory(ctx context.Context, work confirmedSwitch, r *Result) error {
	s, t, p := work.state, work.transaction, work.preview
	if p.history != nil {
		t.HistoryAttempt = len(p.history.StoreIDs) > 0
		if err := m.save(s); err != nil {
			return err
		}
		h, err := m.history.ExecuteLinked(ctx, t.ID, *p.history)
		r.History = &h
		if err != nil {
			return err
		}
		if h.State != "complete" {
			return fmt.Errorf("会话同步未通过核验（%s）：%s", h.State, h.Message)
		}
		t.Threads = h.Unique
		t.BackupBytes = h.BackupBytes
	}
	return nil
}

func (m *Manager) applyConfirmedConfig(ctx context.Context, work confirmedSwitch, r *Result) error {
	s, t, p := work.state, work.transaction, work.preview
	if err := m.validateFiles(ctx, s, p); err != nil {
		return err
	}
	// 第一次改动前保存初始字段基线；每个文件在 rename 前补入本次身份和字段前态。
	t.Next = p.cfg.NextBaseline(nil)
	if err := m.save(s); err != nil {
		return err
	}
	m.configProgress("写配置", 0, len(p.cfg.inputs))
	configStart := time.Now()
	result, err := p.cfg.Apply(ctx, ConfigApplyOptions{
		snapshotBacked: true,
		Guard:          func() error { return m.guard(ctx, p) },
		BeforeWrite: func(f ConfigFileRecord) error {
			t.Files = append(t.Files, f)
			m.configProgress("写配置", len(t.Files), len(p.cfg.inputs))
			t.Next = p.cfg.NextBaseline(t.Files)
			return m.save(s)
		},
	})
	if err != nil {
		return err
	}
	recordAccessStage(r.History, "写配置", configStart)
	t.Next = result.Baseline
	return nil
}

func (m *Manager) verifyConfirmedSwitch(ctx context.Context, work confirmedSwitch, r *Result) error {
	s, t := work.state, work.transaction
	l, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return err
	}
	if t.ListenerAttempt && !sameApplied(l, t) || !t.ListenerAttempt && (l.Settings != t.Original.Settings || l.Revision != t.Original.Revision || l.State != t.Original.State) {
		return errors.New("提交期间入口状态或版本已变化")
	}
	r.Listener = l
	checkStart := time.Now()
	m.configProgress("检查", 0, 1)
	if err := m.verifyApplied(ctx, t); err != nil {
		return err
	}
	m.configProgress("检查", 1, 1)
	recordAccessStage(r.History, "检查", checkStart)
	if t.Operation != "maintain" && t.Operation != "detach" {
		r.LastSwitch = t.ID
	}
	r.CurrentProvider = t.Target
	t.Verified = true
	t.Message = "各项已核验，可确认完成或从备份撤回。"
	if err := m.save(s); err != nil {
		return err
	}
	return nil
}

func (m *Manager) finishConfirmedSwitch(ctx context.Context, work confirmedSwitch, r Result) (Result, error) {
	s, t, p := work.state, work.transaction, work.preview
	if err := m.finish(ctx, s, t); err != nil {
		r.State = "interrupted"
		r.Pending = &t.Pending
		r.Message = err.Error()
		return r, nil
	}
	if t.Operation != "maintain" && t.Operation != "detach" {
		r.LastSwitch = t.ID
		r.LastSwitchSummary = t.summary()
	}
	r.Since = s.Since
	r.Managed = t.Next != nil && t.Next.Attached
	r.State = "complete"
	r.Message = "已核验本次入口、客户端配置及会话结果。"
	if len(p.cfg.Conflicts) > 0 {
		r.State = "partial"
		r.Message = "已恢复可撤回的字段；手工改动已保留，详见配置差异。"
	}
	if p.history != nil {
		r.State = r.History.State
	}
	if s.Finalize != "" {
		r.Message += " 历史备份的保留标记将在下次操作时清理。"
	}
	return r, nil
}
