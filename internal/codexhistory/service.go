// Package codexhistory 实现用户确认后的 Codex 会话同步。
package codexhistory

import (
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/google/uuid"
)

//go:embed THIRD_PARTY_NOTICES.txt
var thirdPartyNotice string

type StoreReport struct {
	Store
	StoreStatus
	Backfilling       bool           `json:"backfilling"`
	Expected          int            `json:"expected"`
	Excluded          int            `json:"excluded"`
	Updated           int            `json:"updated"`
	ChangesByProvider map[string]int `json:"changesByProvider,omitempty"`
	Message           string         `json:"message,omitempty"`
}

type ExcludedRow struct {
	Reason   string `json:"reason"`
	ID       string `json:"id"`
	Path     string `json:"path"`
	Provider string `json:"provider"`
	Archived bool   `json:"archived"`
}

type LogSummary struct {
	GrownFiles   int            `json:"grownFiles"`
	GrowthBytes  int64          `json:"growthBytes"`
	TailUpdates  int            `json:"tailUpdates"`
	RiskyRecords int            `json:"riskyRecords"`
	Extra        int            `json:"extra"`
	ExtraSkipped int            `json:"extraSkipped"`
	ByProvider   map[string]int `json:"byProvider,omitempty"`
	Update       int            `json:"update"`
	Aligned      int            `json:"aligned"`
	Skipped      map[string]int `json:"skipped"`
	Blocked      int            `json:"blocked"`
}

type ExclusionCounts struct {
	IDs   int `json:"ids"`
	Rows  int `json:"rows"`
	Files int `json:"files"`
}

type Report struct {
	RestoreScope       []string         `json:"restoreScope,omitempty"`
	Completed          []BatchInfo      `json:"completed,omitempty"`
	Progress           *StageProgress   `json:"progress,omitempty"`
	BackupDir          string           `json:"backupDir,omitempty"`
	BackupBytes        int64            `json:"backupBytes,omitempty"`
	Timings            map[string]int64 `json:"timings,omitempty"`
	RestoreCase        string           `json:"restoreCase,omitempty"`
	NewThreads         int              `json:"newThreads,omitempty"`
	Conflicts          []string         `json:"conflicts,omitempty"`
	Files              int              `json:"files,omitempty"`
	Token              string           `json:"token,omitempty"`
	State              string           `json:"state"`
	Discovery          Discovery        `json:"discovery"`
	Stores             []StoreReport    `json:"stores"`
	CandidateStores    []StoreReport    `json:"candidateStores,omitempty"`
	Unique             int              `json:"unique"`
	Logs               LogSummary       `json:"logs"`
	Excluded           []ExcludedRow    `json:"excluded,omitempty"`
	ExcludedIDs        int              `json:"excludedIds"`
	ActiveExclusions   ExclusionCounts  `json:"activeExclusions"`
	ArchivedExclusions ExclusionCounts  `json:"archivedExclusions"`
	BatchID            string           `json:"batchId,omitempty"`
	CanFinish          bool             `json:"canFinish,omitempty"`
	CanResume          bool             `json:"canResume,omitempty"`
	Unfinished         []BatchInfo      `json:"unfinished,omitempty"`
	Message            string           `json:"message,omitempty"`
	Notice             string           `json:"notice,omitempty"`
}

type storePlan struct {
	Store    Store
	Rows     []Thread
	Stamp    string
	Selected bool
}

type plan struct {
	Version          int      `json:",omitempty"`
	OriginalProvider string   `json:",omitempty"`
	ConfigPaths      []string `json:",omitempty"`
	Profile          string
	Target           string
	ConfigHash       string
	Stores           []storePlan
	Logs             []Rollout
	Refs             []logReference
	Blocked          map[string]bool
}
type logReference struct {
	Home, Path, ID, Resolved, Reason string
	Index                            int
}

type Manager struct {
	scans      scanSession
	progressMu sync.Mutex
	progress   StageProgress
	mu         sync.Mutex
	cancelMu   sync.Mutex
	cancel     context.CancelFunc
	running    string

	home, root string
	find       func(context.Context, string, string) (Discovery, error)
	idle       func(context.Context, []Store) error
	wait       func(context.Context, []string) (map[string]bool, error)
	// 在事务及文件的持久化边界注入故障。
	checkpoint                         func(string) error
	scope                              Discovery
	profile, statusToken, previewToken string
	preview                            *plan
	linkedScope                        Discovery
	linkedProfile                      string
}

func New() *Manager {
	return newManager("", PrivateRecordDir("codex-history"))
}

func newManager(home, root string) *Manager {
	return &Manager{home: home, root: root, find: discover, idle: checkIdle, wait: waitBackfill}
}

func (m *Manager) findScope(ctx context.Context, profile string) (Discovery, error) {
	home, err := m.codexHome()
	if err != nil {
		return Discovery{}, err
	}
	return m.find(ctx, home, profile)
}

func (m *Manager) codexHome() (string, error) {
	home := m.home
	if home == "" {
		home = os.Getenv("CODEX_HOME")
	}
	if home == "" {
		base, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(base, ".codex")
	}
	return home, nil
}

func (m *Manager) start(ctx context.Context, id string) (context.Context, func(), error) {
	if !m.mu.TryLock() {
		return nil, nil, errors.New("另一项会话操作正在进行")
	}
	m.ResetProgress()
	ctx, cancel := context.WithCancel(ctx)
	m.cancelMu.Lock()
	m.running, m.cancel = id, cancel
	m.cancelMu.Unlock()
	return ctx, func() {
		cancel()
		m.ResetProgress()
		m.cancelMu.Lock()
		m.running, m.cancel = "", nil
		m.cancelMu.Unlock()
		m.mu.Unlock()
	}, nil
}

func (m *Manager) Cancel(id string) error {
	m.cancelMu.Lock()
	if id != "" && m.running == id && m.cancel != nil {
		m.cancel()
		m.cancelMu.Unlock()
		return nil
	}
	m.cancelMu.Unlock()
	if !m.mu.TryLock() {
		return errors.New("操作已变化，请刷新状态")
	}
	defer m.mu.Unlock()
	if id != "" && id == m.previewToken {
		m.previewToken = ""
		m.preview = nil
		return nil
	}
	return errors.New("预览已失效，请刷新状态")
}

func (m *Manager) Status(ctx context.Context, profile string) (Report, error) {
	ctx, done, err := m.start(ctx, "")
	if err != nil {
		return Report{}, err
	}
	defer done()
	m.preview, m.previewToken, m.statusToken = nil, "", ""
	d, err := m.findScope(ctx, profile)
	if err != nil {
		return Report{}, err
	}
	// 同一份配置下，退出客户端后仍保留此前观测的活动库证据。
	if profile == m.profile && m.scope.ConfigFingerprint == d.ConfigFingerprint {
		d, err = retainObserved(d, m.scope)
		if err != nil {
			m.scope = Discovery{}
			return Report{}, err
		}
	}
	m.scope, m.profile = d, profile
	r := Report{State: "status", Discovery: d, Notice: thirdPartyNotice}
	r.Unfinished, err = m.unfinished()
	if err != nil {
		return Report{}, err
	}
	if err := m.batchInfo(func(step progress) error {
		if step.linked() || step.SnapshotVersion != 2 {
			return nil
		}
		if step.State == "rolledBack" {
			if _, err := os.Stat(filepath.Join(m.root, step.ID, "before-restore", "restore.json")); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
		}
		if step.State == "complete" || step.State == "rolledBack" {
			r.Completed = append(r.Completed, step.BatchInfo)
		}
		return nil
	}); err != nil {
		return Report{}, err
	}
	slices.SortFunc(r.Completed, func(a, b BatchInfo) int {
		if d := b.Created.Compare(a.Created); d != 0 {
			return d
		}
		return cmp.Compare(a.ID, b.ID)
	})
	ids := map[string]bool{}
	for _, s := range d.Stores {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		if s.Candidate {
			if st, ready, ok := readCandidateStoreStatus(ctx, s.Path, storeTarget(d, s)); ok {
				r.CandidateStores = append(r.CandidateStores, StoreReport{Store: s, StoreStatus: st, Backfilling: !ready})
			}
			continue
		}
		if _, err := dbStamp(s); err != nil {
			return Report{}, err
		}
		threads, st, err := readStoreStatus(ctx, s.Path, storeTarget(d, s))
		if err != nil {
			return Report{}, err
		}
		ready, err := backfillReady(ctx, s.Path)
		if err != nil {
			return Report{}, err
		}
		r.Stores = append(r.Stores, StoreReport{Store: s, StoreStatus: st, Backfilling: !ready})
		for _, id := range threads {
			ids[id] = true
		}
	}
	r.Unique = len(ids)
	m.statusToken = uuid.NewString()
	r.Token = m.statusToken
	return r, nil
}

func storeTarget(d Discovery, s Store) string {
	if s.Target != "" {
		return s.Target
	}
	return d.Target
}

// 范围外已知活动库也参与共享文件校验。退出后核对路径、身份及目标，禁止沿旧路径选中新文件。
func retainObserved(now, old Discovery) (Discovery, error) {
	for _, s := range old.Stores {
		if len(s.Uses) == 0 {
			continue
		}
		for _, use := range s.Uses {
			if err := verifyStoreUse(old.Home, use); err != nil {
				return now, err
			}
		}
		i := slices.IndexFunc(now.Stores, func(x Store) bool { return x.Identity == s.Identity })
		if i >= 0 && len(now.Stores[i].Uses) > 0 {
			continue
		}
		id, _, _, err := fileMetadata(s.Path)
		if err != nil || id != s.Identity {
			return now, fmt.Errorf("先前在用库已变化，请重新盘点 %s", s.Path)
		}
		if i < 0 {
			now.Stores = append(now.Stores, s)
		} else {
			now.Stores[i] = s
		}
	}
	for i, s := range now.Stores {
		if len(s.Uses) > 0 {
			continue
		}
		if prior := slices.IndexFunc(old.Stores, func(x Store) bool { return x.Identity == s.Identity }); prior >= 0 && old.Stores[prior].Candidate {
			now.Stores[i].Candidate = true
		}
	}
	return now, nil
}

func (m *Manager) Preview(ctx context.Context, statusID string, ids []string) (Report, error) {
	ctx, done, err := m.start(ctx, statusID)
	if err != nil {
		return Report{}, err
	}
	defer done()
	m.preview, m.previewToken = nil, ""
	if statusID == "" || statusID != m.statusToken {
		return Report{}, errors.New("状态已失效，请刷新")
	}
	d, err := m.recheckScope(ctx)
	if err != nil {
		return Report{}, err
	}
	p, r, err := buildPlan(m.scanContext(ctx), d, m.profile, ids)
	if err != nil {
		return Report{}, err
	}
	m.preview, m.previewToken = p, uuid.NewString()
	r.BackupDir = m.root
	r.Token = m.previewToken
	return r, nil
}

func (m *Manager) recheckScope(ctx context.Context) (Discovery, error) {
	d, err := m.findScope(ctx, m.profile)
	if err != nil {
		return d, err
	}
	if d.ConfigFingerprint != m.scope.ConfigFingerprint || d.Target != m.scope.Target {
		return d, errors.New("配置或目标已变化，请刷新状态并重新预览")
	}
	return retainObserved(d, m.scope)
}

func digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	} // 内部清单仅由标量、结构及切片组成。
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (p *plan) selected() []string {
	var ids []string
	for _, s := range p.Stores {
		if s.Selected {
			ids = append(ids, s.Store.Identity)
		}
	}
	return ids
}

func (p *plan) allStores() []Store {
	s := make([]Store, 0, len(p.Stores))
	for _, x := range p.Stores {
		s = append(s, x.Store)
	}
	return s
}

func (p *plan) snapshotKey() string {
	// atime 会因只读检查而变化；记录实际作用域、内容、身份、年龄决定与写入范围。
	type logKey struct {
		Path, Identity, ID, Before, After, Action, Reason string
		Size                                              int64
		Mode                                              os.FileMode
		MtimeSec                                          int64
		MtimeNsec                                         int
	}
	var logs []logKey
	for _, l := range p.Logs {
		logs = append(logs, logKey{l.Path, l.Identity, l.ID, l.BeforeHash, l.AfterHash, l.Action, l.Reason, l.Size, l.Mode, l.Mtime.Unix(), l.Mtime.Nanosecond()})
	}
	type dbKey struct {
		Path, Identity, Target, Stamp string
		Rows                          []Thread
		Selected                      bool
	}
	var dbs []dbKey
	for _, s := range p.Stores {
		dbs = append(dbs, dbKey{s.Store.Path, s.Store.Identity, s.Store.Target, s.Stamp, s.Rows, s.Selected})
	}
	return digest([]any{p.ConfigHash, p.Target, dbs, logs, p.Refs, p.Blocked})
}
