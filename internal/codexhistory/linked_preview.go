package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// LinkedPreview 保留待办复核所需的作用域，展示数据每次都从同一历史内核重新计算。
type LinkedPreview struct {
	Profile     string    `json:"profile"`
	Target      string    `json:"target"`
	StoreIDs    []string  `json:"storeIds"`
	Fingerprint string    `json:"fingerprint"`
	Scope       Discovery `json:"scope"`
	Report      Report    `json:"-"`
}

var ErrLinkedPreviewChanged = errors.New("Codex 会话范围、清单或目标已变化，请重新预览")

// NewWithProcessChecks 为隔离环境注入进程探针，继续使用同一套配置、会话和批次处理。
func NewWithProcessChecks(home, root string, inspect func(context.Context, string, []Store) ([]StoreUse, error), idle func(context.Context, []Store) error) *Manager {
	m := newManager(home, root)
	if inspect != nil {
		m.find = func(ctx context.Context, home, profile string) (Discovery, error) {
			return discoverWithProcesses(ctx, home, profile, func(ctx context.Context, home string, stores []Store) ([]processStore, error) {
				uses, err := inspect(ctx, home, stores)
				var opened []processStore
				for _, use := range uses {
					opened = append(opened, processStore{path: use.Path, evidence: use})
				}
				return opened, err
			})
		}
	}
	if idle != nil {
		m.idle = idle
	}
	return m
}

// ResolveLinkedConfig 只解析客户端配置，供启动时显示实际生效的目标。
func (m *Manager) ResolveLinkedConfig(profile string) (Discovery, error) {
	home, err := m.codexHome()
	if err != nil {
		return Discovery{}, err
	}
	return discoverConfig(home, profile)
}

func ValidProfileName(name string) bool { return validCodexProfile(name) }

// Guard 复用历史同步的退出检查。没有会话库时仍检查 CLI、App 和后台进程。
func (m *Manager) Guard(ctx context.Context, stores []Store) error {
	if len(stores) == 0 {
		home, err := m.codexHome()
		if err != nil {
			return err
		}
		stores = []Store{{Home: home}}
	}
	return m.idle(ctx, stores)
}

func (m *Manager) PreviewLinked(ctx context.Context, profile, target string, storeIDs []string) (LinkedPreview, error) {
	ctx, done, err := m.start(ctx, "")
	if err != nil {
		return LinkedPreview{}, err
	}
	defer done()
	d, err := m.findScope(ctx, profile)
	if err != nil {
		return LinkedPreview{}, err
	}
	if profile == m.linkedProfile && linkedConfigKey(d) == linkedConfigKey(m.linkedScope) {
		d, err = retainObserved(d, m.linkedScope)
		if err != nil {
			m.linkedScope = Discovery{}
			return LinkedPreview{}, err
		}
	}
	m.linkedScope, m.linkedProfile = linkedEvidence(d), profile
	if len(storeIDs) == 0 {
		var observed []string
		for _, store := range d.Stores {
			if !store.Candidate {
				observed = append(observed, store.Identity)
			}
		}
		if len(observed) == 1 {
			storeIDs = observed
		}
	}
	preview, _, err := buildLinkedPreview(m.scanContext(ctx), d, profile, target, storeIDs)
	preview.Report.BackupDir = m.root
	return preview, err
}

func (m *Manager) RecheckLinked(ctx context.Context, previous LinkedPreview) (LinkedPreview, error) {
	ctx, done, err := m.start(ctx, "")
	if err != nil {
		return LinkedPreview{}, err
	}
	defer done()
	preview, _, err := m.prepareLinked(ctx, previous)
	return preview, err
}

func (m *Manager) prepareLinked(ctx context.Context, previous LinkedPreview) (LinkedPreview, *plan, error) {
	if previous.Fingerprint == "" {
		return LinkedPreview{}, nil, errors.New("请先确认 Codex 会话同步范围")
	}
	if previous.Target != SubscriptionProvider && previous.Target != ManagedProvider {
		// 升级前延后的切换仍指向旧名，按现用名重新预览，避免再写入不等长的 provider。
		return LinkedPreview{}, nil, ErrLinkedPreviewChanged
	}
	if err := m.Guard(ctx, previous.Scope.Stores); err != nil {
		return LinkedPreview{}, nil, err
	}
	d, err := m.recheckLinkedScope(ctx, previous)
	if err != nil {
		return LinkedPreview{}, nil, err
	}
	current, p, err := buildLinkedPreview(m.scanContext(ctx), d, previous.Profile, previous.Target, previous.StoreIDs)
	if err != nil {
		return current, nil, err
	}
	if current.Fingerprint != previous.Fingerprint {
		return current, nil, ErrLinkedPreviewChanged
	}
	m.linkedScope, m.linkedProfile = current.Scope, previous.Profile
	return current, p, nil
}

func (m *Manager) recheckLinkedScope(ctx context.Context, previous LinkedPreview) (Discovery, error) {
	d, err := m.findScope(ctx, previous.Profile)
	if err != nil {
		return d, err
	}
	if linkedConfigKey(d) != linkedConfigKey(previous.Scope) {
		return d, ErrLinkedPreviewChanged
	}
	d, err = retainObserved(d, previous.Scope)
	if err != nil {
		return d, err
	}
	if linkedScopeKey(d) != linkedScopeKey(previous.Scope) {
		return d, ErrLinkedPreviewChanged
	}
	return d, nil
}

func buildLinkedPreview(ctx context.Context, d Discovery, profile, target string, storeIDs []string) (LinkedPreview, *plan, error) {
	if target != SubscriptionProvider && target != ManagedProvider {
		return LinkedPreview{}, nil, errors.New("客户端接入的目标 provider 只支持 " + SubscriptionProvider + " 或 " + ManagedProvider)
	}
	preview := LinkedPreview{Profile: profile, Target: target, StoreIDs: slices.Clone(storeIDs), Scope: linkedEvidence(d)}
	if len(storeIDs) == 0 && len(d.Stores) != 0 {
		preview.Report = Report{State: "needsSelection", Discovery: d, Message: "请确认本次切换涉及的 Codex 会话库"}
		return preview, nil, nil
	}
	for _, s := range d.Stores {
		if !slices.Contains(storeIDs, s.Identity) {
			continue
		}
		for _, use := range s.Uses {
			if use.Uncertain != "" || use.Target != d.Target || use.Profile != d.Profile ||
				strings.HasPrefix(use.ProviderSource, "进程 ") {
				return preview, nil, fmt.Errorf("库 %s 的客户端有不同的 profile 或额外启动配置，请核对后手动处理", s.Path)
			}
		}
	}
	p, r, err := buildPlanForTarget(ctx, d, profile, storeIDs, target)
	preview.Report = r
	if err != nil {
		return preview, nil, err
	}
	preview.StoreIDs = p.selected()
	// 无关的 TOML 更新不改变会话盘点。执行时仍重新检查完整的配置摘要。
	snapshot := *p
	snapshot.ConfigHash = ""
	preview.Fingerprint = digest([]string{linkedScopeKey(d), snapshot.snapshotKey()})
	return preview, p, nil
}

func linkedConfigKey(d Discovery) string {
	return digest([]any{d.Home, d.Profile, d.Target, d.ProviderSource, d.SQLiteSource, d.SQLitePath, d.ConfigPaths})
}

func linkedScopeKey(d Discovery) string {
	stores := slices.Clone(d.Stores)
	for i := range stores {
		stores[i].ModifiedAt = time.Time{}
		stores[i].ThreadCount = nil
		stores[i].Stale = false
	}
	slices.SortFunc(stores, func(a, b Store) int { return strings.Compare(a.Path, b.Path) })
	return digest([]any{linkedConfigKey(d), stores})
}

func linkedEvidence(d Discovery) Discovery {
	d.ConfigFingerprint = ""
	d.Stores = slices.Clone(d.Stores)
	for i := range d.Stores {
		d.Stores[i].Uses = slices.Clone(d.Stores[i].Uses)
		for j := range d.Stores[i].Uses {
			d.Stores[i].Uses[j].configFingerprint = ""
			d.Stores[i].Uses[j].profileOverride = ""
		}
	}
	return d
}
