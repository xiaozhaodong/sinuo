// Package clientaccess 编排 Codex 客户端配置、会话同步与订阅入口的用户操作。
package clientaccess

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"sinuo/internal/codexhistory"
)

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
		m.describePendingAccess(ctx, s.Active, &r)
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
		m.inspectStandardAccess(ctx, &r, ConfigOptions{Home: d.Home, Profile: profile, Baseline: b, SharedBaselines: collectSharedBaselines(s, d.Home, b)})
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

func (m *Manager) describePendingAccess(ctx context.Context, t *transaction, r *Result) {
	p := t.Pending
	p.CanKeepCurrent = canKeepLegacyListener(t, r.Listener)
	r.Pending = &p
	if !waiting(t) {
		_, snapshotErr := os.Stat(filepath.Join(m.snapshotDir(t), "before.json"))
		if snapshotErr == nil {
			p.Message += " 恢复会将本批写入的配置整体还原到切换前。"
		} else if !errors.Is(snapshotErr, os.ErrNotExist) {
			p.Message += " " + snapshotErr.Error()
		} else if f, err := InspectConfigRecovery(t.Files); err != nil {
			p.Message += " " + err.Error()
		} else if len(f.Conflicts) > 0 {
			p.Message += " 配置存在用户改动，恢复时需核对。"
			for _, conflict := range f.Conflicts {
				r.Diff = append(r.Diff, Diff{conflict.Path, conflict.Field, conflict.Before, conflict.After})
			}
		}
		if t.HistoryAttempt {
			h, err := m.history.InspectLinked(ctx, p.ID)
			if err == nil {
				r.History = &h
			} else if !errors.Is(err, os.ErrNotExist) {
				p.Message += " " + err.Error()
			}
		}
	}
}

func (m *Manager) inspectStandardAccess(ctx context.Context, r *Result, inspectOpts ConfigOptions) {
	if epOpts, optErr := m.endpoint.Options(ctx, r.Listener.Settings, "", "", ""); optErr == nil {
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
