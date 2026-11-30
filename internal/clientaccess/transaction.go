package clientaccess

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"sinuo/internal/codexhistory"
	"sinuo/internal/service"

	"github.com/google/uuid"
)

func hexHashAccessSecret(secret string) string {
	if secret == "" {
		return ""
	}
	return hex.EncodeToString(service.HashCodexSubscriptionProxyAccessSecret(secret))
}

func hasHeadGrowth(r *codexhistory.Report) bool {
	return r != nil && r.Logs.GrownFiles > 0
}

// SameAvailability 比较入口是否实际服务。恢复到已停止即可还原原先启动失败的入口。
func (l Listener) SameAvailability(other Listener) bool {
	return l.State == other.State || l.State == "stopped" && other.State == "failed"
}

func sameIntent(l Listener, t *transaction) bool {
	if !l.Initialized || l.Settings != t.Intent.Desired || l.Revision != t.ExpectedRevision {
		return false
	}
	if l.AccessHash != "" && (t.ExpectedAccessHash == "" || l.AccessHash != t.ExpectedAccessHash) {
		return false
	}
	if t.ExpectedAccessHash != "" && l.AccessHash != t.ExpectedAccessHash {
		return false
	}
	return true
}
func settled(l Listener) bool {
	return l.Enabled && l.State == "running" || !l.Enabled && l.State == "stopped"
}
func sameApplied(l Listener, t *transaction) bool {
	return sameIntent(l, t) && settled(l)
}

// 配置与入口可能分别发生变化。按当前主端口、认证和订阅密钥重算同一份预览。
func (m *Manager) validateFiles(ctx context.Context, s *state, p *preview) error {
	fresh := *p
	fresh.report.Issues = nil
	fresh.report.Diff = nil
	fresh.report.StandardConflicts = nil
	if fresh.accessSecret == "" {
		fresh.accessSecret = fresh.initialSecret
	}
	if err := m.planFiles(ctx, s, &fresh); err != nil {
		return err
	}
	if len(fresh.report.Issues) > 0 {
		return errors.New(strings.Join(fresh.report.Issues, "；"))
	}
	if fresh.cfg.Fingerprint != p.cfg.Fingerprint {
		return errors.New("配置身份、受管字段或入口参数已变化，请重新预览")
	}
	return nil
}

func (m *Manager) precheck(ctx context.Context, s *state, p *preview, deferSwitch bool) error {
	l, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return err
	}
	if l.Settings != p.before.Settings || l.Revision != p.before.Revision || l.State != p.before.State ||
		(p.before.AccessHash != "" && l.AccessHash != p.before.AccessHash) {
		return errors.New("入口配置或运行状态已变化，请重新预览")
	}
	if p.cfg == nil {
		return nil
	}
	if err := m.validateFiles(ctx, s, p); err != nil {
		return err
	}
	if !deferSwitch {
		if err := m.guard(ctx, p); err != nil {
			return err
		}
	}
	if h := p.history; h != nil {
		var current codexhistory.LinkedPreview
		var err error
		if deferSwitch {
			current, err = m.history.PreviewLinked(ctx, h.Profile, h.Target, h.StoreIDs)
		} else {
			current, err = m.history.RecheckLinked(ctx, *h)
		}
		if err != nil {
			return err
		}
		if current.Fingerprint != h.Fingerprint {
			return errors.New("会话同步范围或内容已变化，请重新预览")
		}
	}
	return nil
}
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
	t := s.Active
	if t != nil && (p.pendingID != t.ID || !waiting(t)) {
		return Result{}, errors.New("已有待完成或待恢复的批次")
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
			return Result{}, err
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
		return Result{}, err
	}
	m.credentials = p
	m.draft = nil
	m.awake = ""
	r := p.report
	r.BatchID = t.ID
	r.Operation = t.Operation
	r.Token = ""
	r.CanDefer = false
	r.Running = ""
	if p.writesListener() {
		if IsManagedProvider(p.report.Target) {
			if err := m.endpoint.MainReady(ctx); err != nil {
				return m.failed(ctx, s, t, r, err)
			}
		}
		if err := m.change(ctx, s, t, p); err != nil {
			return m.failed(ctx, s, t, r, err)
		}
		if p.initialSecret != "" {
			r.AccessURL = accessURL(p.intent.Desired, p.initialSecret)
		}
	}
	if deferSwitch {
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
	if p.history != nil {
		t.HistoryAttempt = len(p.history.StoreIDs) > 0
		if err := m.save(s); err != nil {
			return m.failed(ctx, s, t, r, err)
		}
		h, err := m.history.ExecuteLinked(ctx, t.ID, *p.history)
		r.History = &h
		if err != nil {
			return m.failed(ctx, s, t, r, err)
		}
		if h.State != "complete" {
			return m.failed(ctx, s, t, r, fmt.Errorf("会话同步未通过核验（%s）：%s", h.State, h.Message))
		}
		t.Threads = h.Unique
		t.BackupBytes = h.BackupBytes
	}
	if err := m.validateFiles(ctx, s, p); err != nil {
		return m.failed(ctx, s, t, r, err)
	}
	// 第一次改动前保存初始字段基线；每个文件在 rename 前补入本次身份和字段前态。
	t.Next = p.cfg.NextBaseline(nil)
	if err := m.save(s); err != nil {
		return m.failed(ctx, s, t, r, err)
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
		return m.failed(ctx, s, t, r, err)
	}
	recordAccessStage(r.History, "写配置", configStart)
	t.Next = result.Baseline
	l, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return m.failed(ctx, s, t, r, err)
	}
	if t.ListenerAttempt && !sameApplied(l, t) || !t.ListenerAttempt && (l.Settings != t.Original.Settings || l.Revision != t.Original.Revision || l.State != t.Original.State) {
		return m.failed(ctx, s, t, r, errors.New("提交期间入口状态或版本已变化"))
	}
	r.Listener = l
	checkStart := time.Now()
	m.configProgress("检查", 0, 1)
	if err := m.verifyApplied(ctx, t); err != nil {
		return m.failed(ctx, s, t, r, err)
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
		return m.failed(ctx, s, t, r, err)
	}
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

// 核对整个选定库的后态，包括批次明确排除的行。
func (m *Manager) verifyHistory(ctx context.Context, t *transaction) error {
	if !t.HistoryAttempt {
		return nil
	}
	h, err := m.history.InspectLinked(ctx, t.ID)
	if err != nil {
		return err
	}
	switch h.State {
	case "complete", "partial", "blocked":
		return nil
	default:
		return fmt.Errorf("会话后态未通过复核（%s）：%s", h.State, h.Message)
	}
}

func (m *Manager) verifyApplied(ctx context.Context, t *transaction) error {
	if err := m.verifyHistory(ctx, t); err != nil {
		return err
	}
	d, err := m.history.ResolveLinkedConfig(t.Intent.RequestedProfile)
	if err != nil {
		return err
	}
	if d.Home != t.Intent.Home || d.Profile != t.Intent.Profile || d.Target != t.Target {
		return errors.New("配置回读后生效的 provider 或 profile 与预览不符")
	}
	if t.History != nil && d.SQLitePath != t.History.Scope.SQLitePath {
		return errors.New("客户端当前会话库与批次不符")
	}
	if t.Verified && (d.SQLitePath != t.VerifiedScope.SQLitePath || d.ProviderSource != t.VerifiedScope.ProviderSource || !slices.Equal(d.ConfigPaths, t.VerifiedScope.ConfigPaths)) {
		return errors.New("生效配置层或会话库已变化，请核对本批次")
	}
	// 正常提交已在原子写入后回读。中断后继续完成时才需重新确认落盘结果。
	if t.Verified {
		if err := VerifyConfigWritten(t.Files); err != nil {
			return err
		}
	}
	t.VerifiedScope = codexhistory.Discovery{ProviderSource: d.ProviderSource, SQLitePath: d.SQLitePath, ConfigPaths: d.ConfigPaths}
	return nil
}

func (m *Manager) configProgress(phase string, done, total int) {
	if h, ok := m.history.(interface{ ConfigProgress(string, int, int) }); ok {
		h.ConfigProgress(phase, done, total)
	}
}

func (m *Manager) resetProgress() {
	if h, ok := m.history.(interface{ ResetProgress() }); ok {
		h.ResetProgress()
	}
}

func recordAccessStage(r *codexhistory.Report, phase string, start time.Time) {
	elapsed := time.Since(start)
	log.Printf("Codex 会话同步 %s 耗时 %s", phase, elapsed)
	if r != nil {
		if r.Timings == nil {
			r.Timings = map[string]int64{}
		}
		r.Timings[phase] += elapsed.Milliseconds()
	}
}

func accessURL(want Settings, secret string) string {
	return service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: want.ListenHost, ListenPort: want.ListenPort}, secret)
}
func (m *Manager) change(ctx context.Context, s *state, t *transaction, p *preview) error {
	// 先记录将要提交的意图版本与预期哈希；保存成功而监听失败时，补偿可凭哈希与版本准确确认写入归属。
	t.ListenerAttempt = true
	t.ExpectedRevision = p.before.Revision + 1
	if p.initialSecret != "" {
		t.ExpectedAccessHash = hexHashAccessSecret(p.initialSecret)
	} else {
		t.ExpectedAccessHash = p.before.AccessHash
	}
	if err := m.save(s); err != nil {
		return err
	}
	l, err := m.changeEndpoint(ctx, p.intent.Desired, p.before.Revision, p.before.AccessHash, p.initialSecret)
	if err != nil {
		// 明确 CAS 版本冲突表示本批没有写库，绝不能去撤销另一写入者的提交。
		if errors.Is(err, service.ErrCodexSubscriptionProxyRevisionConflict) {
			t.ListenerAttempt = false
			t.ExpectedRevision = p.before.Revision
			t.ExpectedAccessHash = p.before.AccessHash
			_ = m.save(s)
		}
		return err
	}
	if t.ExpectedAccessHash == "" && l.AccessHash != "" {
		t.ExpectedAccessHash = l.AccessHash
		if err := m.save(s); err != nil {
			return err
		}
	}
	if !sameApplied(l, t) {
		return errors.New("入口未达到预期监听状态或意图版本")
	}
	return nil
}
func (m *Manager) finish(ctx context.Context, s *state, t *transaction) error {
	if t.Next != nil {
		s.Since = time.Now().UTC()
		s.SinceKey = t.BaselineKey
	}
	for k, b := range s.Baselines {
		s.Baselines[k] = b.WithFileRecords(t.Files)
	}
	if t.Next != nil {
		next := t.Next.clone()
		if t.Operation == "detach" && !next.Attached {
			s.transferSharedURL(next)
			s.transferDiscovery(next)
		}
		s.Baselines[t.BaselineKey] = next
	}
	if t.Operation != "maintain" && t.Operation != "detach" {
		if t.CompletedAt.IsZero() {
			t.CompletedAt = time.Now().UTC()
		}
		if s.LastSwitch != nil && s.LastSwitch.ID != t.ID {
			s.RetireSnapshot = s.LastSwitch.ID
		}
		s.LastSwitch = t
		s.RestoreStarted, s.RestoreDone, s.RestoreHistory, s.UndoStarted = false, false, false, false
	}
	return m.end(ctx, s, t, false)
}
func (m *Manager) end(ctx context.Context, s *state, t *transaction, preserveSnapshot bool) error {
	if !preserveSnapshot && s.RetireSnapshot == "" && (s.LastSwitch == nil || s.LastSwitch.ID != t.ID) {
		// 维护、解除接入或失败补偿完成后，其临时原文快照已无恢复用途。
		if _, err := os.Stat(filepath.Join(m.snapshotDir(t), "before.json")); err == nil {
			s.RetireSnapshot = t.ID
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	s.Active = nil
	if t.HistoryAttempt {
		s.Finalize = t.ID
	}
	if err := m.save(s); err != nil {
		s.Active = t
		return err
	}
	m.credentials = nil
	m.lastToken = ""
	m.awake = ""
	if s.Finalize != "" {
		if err := m.history.FinalizeLinked(ctx, s.Finalize); err == nil || errors.Is(err, os.ErrNotExist) {
			s.Finalize = ""
			if err := m.save(s); err != nil {
				s.Finalize = t.ID
			}
		}
		// 外层已持久提交，清理失败由下一次用户操作重试。
	}
	if s.RetireSnapshot != "" && s.Finalize == "" {
		if err := m.retireSnapshot(ctx, s); err != nil {
			log.Printf("Codex 会话旧快照待清理：%v", err)
		}
	}
	return nil
}
func (m *Manager) failed(ctx context.Context, s *state, t *transaction, r Result, cause error) (Result, error) {
	r.State = "failed"
	r.AccessURL = ""
	if err := m.compensate(context.WithoutCancel(ctx), s, t); err != nil {
		t.State = "recovery"
		t.Message = errors.Join(cause, err).Error()
		r.State = "interrupted"
		r.Pending = &t.Pending
		r.Message = errors.Join(cause, err, m.save(s)).Error()
	} else {
		r.Message = cause.Error() + "；本批已按前态撤回。"
		if r.History != nil && r.History.State != "backfill" {
			if t.HistoryAttempt {
				r.History = &codexhistory.Report{State: "rolledBack", BatchID: t.ID, Message: "本批会话写入已撤回。"}
			} else if t.History != nil {
				r.History = &codexhistory.Report{State: "status", Message: "本批没有写入历史。"}
			}
		}
	}
	readCtx := context.WithoutCancel(ctx)
	if r.Pending != nil && t.HistoryAttempt {
		if h, err := m.history.InspectLinked(readCtx, t.ID); err == nil {
			r.History = &h
		}
	}
	if d, err := m.history.ResolveLinkedConfig(t.Intent.RequestedProfile); err == nil {
		r.CurrentProvider = d.Target
	}
	if l, err := m.endpoint.Snapshot(readCtx); err == nil {
		r.Listener = l
	}
	return r, nil
}
func (m *Manager) verifyListenerForCompensate(ctx context.Context, t *transaction) error {
	if !t.ListenerAttempt {
		return nil
	}
	l, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return err
	}
	originalHashMatch := (!t.Original.Initialized && !l.Initialized) ||
		(t.Original.Initialized && ((l.AccessHash == "" && t.OriginalAccessHash == "") || (t.OriginalAccessHash != "" && l.AccessHash == t.OriginalAccessHash)))
	originalIntent := l.Settings == t.Original.Settings && l.Initialized == t.Original.Initialized && originalHashMatch
	originalRevision := l.Revision == t.Original.Revision
	restoring := originalIntent && t.ListenerRestoring && l.Revision == t.ExpectedRevision+1
	if originalIntent && (originalRevision || restoring) && l.SameAvailability(t.Original) {
		return nil
	}
	if !sameIntent(l, t) && !restoring {
		return errors.New("入口版本或设置已被他人更改，保留当前监听并等待核对")
	}
	return nil
}

func (m *Manager) undoListener(ctx context.Context, s *state, t *transaction) error {
	if !t.ListenerAttempt {
		return nil
	}
	l, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return err
	}
	originalHashMatch := (!t.Original.Initialized && !l.Initialized) ||
		(t.Original.Initialized && ((l.AccessHash == "" && t.OriginalAccessHash == "") || (t.OriginalAccessHash != "" && l.AccessHash == t.OriginalAccessHash)))
	originalIntent := l.Settings == t.Original.Settings && l.Initialized == t.Original.Initialized && originalHashMatch
	originalRevision := l.Revision == t.Original.Revision
	restoring := originalIntent && t.ListenerRestoring && l.Revision == t.ExpectedRevision+1
	if originalIntent && (originalRevision || restoring) && l.SameAvailability(t.Original) {
		t.ListenerAttempt = false
		return m.save(s)
	}
	if !sameIntent(l, t) && !restoring {
		return errors.New("入口版本或设置已被他人更改，保留当前监听并等待核对")
	}
	expectedCurrent := t.ExpectedAccessHash
	if restoring {
		expectedCurrent = t.OriginalAccessHash
	}
	if l.AccessHash != "" && expectedCurrent == "" {
		return errors.New("旧事务缺少本批密钥摘要，无法确认当前订阅入口归属，已保留现状")
	}
	if !t.ListenerRestoring {
		t.ListenerRestoring = true
		if err := m.save(s); err != nil {
			return err
		}
	}
	orig := t.Original
	orig.AccessHash = t.OriginalAccessHash
	if err := m.restoreEndpoint(ctx, orig, l.Revision, expectedCurrent); err != nil {
		return err
	}
	t.ListenerAttempt = false
	return m.save(s)
}
func (m *Manager) compensate(ctx context.Context, s *state, t *transaction) error {
	if t.Original.Enabled && !t.Intent.Desired.Enabled {
		if err := m.undoListener(ctx, s, t); err != nil {
			return err
		}
	}
	if err := m.verifyListenerForCompensate(ctx, t); err != nil {
		return err
	}
	restored := false
	if len(t.Files) > 0 {
		if err := m.history.Guard(ctx, scope(t)); err != nil {
			return err
		}
		var err error
		restored, err = m.restoreFailedConfig(ctx, t, s)
		if err != nil {
			return err
		}
	}
	if len(t.Files) > 0 && !restored {
		guard := func() error { return m.history.Guard(ctx, scope(t)) }
		if err := guard(); err != nil {
			return err
		}
		var plan *ConfigPlan
		if m.credentials != nil {
			plan = m.credentials.cfg
		}
		result, err := recoverConfig(ctx, t.Files, ConfigApplyOptions{Guard: guard, BeforeWrite: func(f ConfigFileRecord) error {
			t.Files = append(t.Files, f)
			return m.save(s)
		}}, plan.originalFields(), true)
		if len(result.Conflicts) > 0 {
			problems := []error{err}
			for _, field := range result.Conflicts {
				problems = append(problems, fmt.Errorf("%s · %s：%s", field.Path, field.Field, field.Before))
			}
			return errors.Join(problems...)
		}
		if err != nil {
			return err
		}
		for k, b := range s.Baselines {
			s.Baselines[k] = b.WithFileRecords(result.Files)
		}
		if err := m.save(s); err != nil {
			return err
		}
	}
	if t.HistoryAttempt {
		h, err := m.history.RollbackLinked(ctx, t.ID)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && h.State != "rolledBack" {
			return fmt.Errorf("会话仍待恢复：%s", h.Message)
		}
	}
	if err := m.undoListener(ctx, s, t); err != nil {
		return err
	}
	return m.end(ctx, s, t, false)
}
func scope(t *transaction) []codexhistory.Store {
	if t.History != nil {
		return t.History.Scope.Stores
	}
	return t.ConfigStores
}
func (m *Manager) pendingAction(ctx context.Context, s *state, in Input) (Result, error) {
	t := s.Active
	if t == nil || in.Token != t.ID {
		return Result{}, errors.New("待办或恢复记录已变化，请刷新")
	}
	m.awake = ""
	m.draft = nil
	switch in.Action {
	case "continue":
		if waiting(t) {
			return m.continuePending(ctx, s, t)
		}
		if !t.Verified {
			return Result{}, errors.New("中断批次尚未全部核验，请按本批记录撤回")
		}
		if err := m.history.Guard(ctx, scope(t)); err != nil {
			return Result{}, err
		}
		l, err := m.endpoint.Snapshot(ctx)
		if err != nil {
			return Result{}, err
		}
		if t.ListenerAttempt && !sameApplied(l, t) || !t.ListenerAttempt && (l.Revision != t.Original.Revision || l.State != t.Original.State) {
			return Result{}, errors.New("监听已变化，无法确认完成")
		}
		if err := m.verifyApplied(ctx, t); err != nil {
			return Result{}, err
		}
		if err := m.finish(ctx, s, t); err != nil {
			return Result{}, err
		}
	case "keep":
		if !waiting(t) {
			return m.keepLegacyListener(ctx, s, t)
		}
		if err := m.end(ctx, s, t, false); err != nil {
			return Result{}, err
		}
	case "reverse", "restore":
		if in.Action == "reverse" && !waiting(t) {
			return Result{}, errors.New("批次已开始写入，请选择恢复")
		}
		if err := m.compensate(ctx, s, t); err != nil {
			return Result{}, err
		}
	}
	return m.status(ctx, s, t.Intent.RequestedProfile)
}
func (m *Manager) continuePending(ctx context.Context, s *state, t *transaction) (Result, error) {
	if err := m.history.Guard(ctx, scope(t)); err != nil {
		return Result{}, err
	}
	in := Input{Token: t.ID, Operation: t.Operation, Profile: t.Intent.RequestedProfile, Stores: t.Intent.Stores, Adopt: t.Intent.Adopt, CorrectURL: t.Intent.CorrectURL}
	if keep := m.credentials; keep != nil {
		in.AccessSecret = keep.accessSecret
		if keep.initialSecret != "" {
			in.AccessSecret = keep.initialSecret
		}
		in.MainToken = keep.mainToken
	}
	r, err := m.previewAction(ctx, s, in)
	if err != nil {
		return Result{}, err
	}
	p := m.draft
	if len(r.Issues) > 0 || r.State != "preview" || p.cfg == nil || t.History == nil || p.cfg.Fingerprint != t.Fingerprint || p.history == nil || p.history.Fingerprint != t.History.Fingerprint {
		t.State = "review"
		t.Message = "等待期间配置、会话或入口发生变化，请重新确认预览。"
		r.Pending = &t.Pending
		r.Message = strings.TrimSpace(t.Message + " " + r.Message)
		if err := m.save(s); err != nil {
			return Result{}, err
		}
		return r, nil
	}
	if hasHeadGrowth(p.report.History) && (!t.HeadGrowthConfirmed || t.ConfirmedHistoryFingerprint == "" || t.ConfirmedHistoryFingerprint != p.history.Fingerprint) {
		t.State = "review"
		t.Message = "本批包含首行增长的历史会话，请重新查看预览并确认偏移风险。"
		r.Pending = &t.Pending
		r.Message = strings.TrimSpace(t.Message + " " + r.Message)
		if err := m.save(s); err != nil {
			return Result{}, err
		}
		return r, nil
	}
	return m.confirm(ctx, s, p, false, t.HeadGrowthConfirmed)
}
