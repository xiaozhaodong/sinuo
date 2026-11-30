package clientaccess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sinuo/internal/codexhistory"
	"sinuo/internal/service"
)

func TestStandardAccessAutoRotatesSecretAndRestoresOldHashOnFailure(t *testing.T) {
	home := t.TempDir()
	ep := newStandardEndpoint(true, false)
	oldHash := ep.l.AccessHash
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	preview, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatalf("preview failed: %v", err)
	}
	if !preview.AutoRotatedSecret || preview.NeedsSecret || len(preview.Issues) != 0 {
		t.Fatalf("expected AutoRotatedSecret=true without NeedsSecret/Issues, got auto=%v needs=%v issues=%v",
			preview.AutoRotatedSecret, preview.NeedsSecret, preview.Issues)
	}

	// 确定性故障注入：监听轮换完成后，仅首次 BeforeWrite 落盘记录注入失败，后续自动补偿落盘放行，验证立即回滚并恢复旧 AccessHash。
	persist := m.persist
	fault := errors.New("deterministic config BeforeWrite failure")
	faulted := false
	m.persist = func(dir, name string, value any) error {
		if !faulted {
			if st, ok := value.(*state); ok && st.Active != nil && len(st.Active.Files) > 0 && st.Active.ListenerAttempt {
				faulted = true
				return fault
			}
		}
		return persist(dir, name, value)
	}

	failed, err := m.Do(t.Context(), Input{Action: "execute", Token: preview.Token})
	if err != nil {
		t.Fatalf("execute returned unexpected error: %v", err)
	}
	if failed.State != "failed" || failed.Pending != nil {
		t.Fatalf("expected clean failed rollback without pending, got %+v", failed)
	}
	if ep.l.AccessHash != oldHash {
		t.Fatalf("expected old AccessHash %q to be restored after failure, got %q", oldHash, ep.l.AccessHash)
	}
	if _, statErr := os.Stat(filepath.Join(home, "config.toml")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no config.toml left behind after failed blank enroll, got %v", statErr)
	}

	// 取消故障注入后正常执行应轮换为新哈希。
	m.persist = persist
	preview2, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || !preview2.AutoRotatedSecret || len(preview2.Issues) != 0 {
		t.Fatalf("second preview failed: err=%v auto=%v issues=%v", err, preview2.AutoRotatedSecret, preview2.Issues)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: preview2.Token})
	if err != nil || done.State != "complete" || !done.Managed || done.AccessURL == "" {
		t.Fatalf("second execute failed: err=%v res=%+v", err, done)
	}
	if ep.l.AccessHash == oldHash {
		t.Fatalf("expected AccessHash to rotate to new secret hash")
	}
}

func TestGroup1CASConflictDoesNotUndoOtherWriterAndStartFailureRestoresOldSecret(t *testing.T) {
	// 1) 同版本同设置不同密钥：CAS 冲突方不能撤销另一成功写入者的密钥。
	home := t.TempDir()
	ep := newStandardEndpoint(true, false)
	oldHash := ep.l.AccessHash
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟另一个写入者从同一版本开始、先用完全相同的 Settings 和新密钥完成提交（Revision = 3）。
	_, otherHash, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	ep.l.Settings.Enabled = true
	ep.l.Settings.Mode = service.CodexSubscriptionProxyModeSubscription
	ep.l.State = "running"
	ep.l.ListenAddr = "127.0.0.1:28088"
	ep.l.Revision++
	ep.l.AccessHash = otherHash
	ep.activeHash = otherHash

	// 本批绕过 precheck 模拟同时提交时在 Change 阶段撞到 CAS 冲突。
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	tTx := &transaction{
		Pending:            Pending{ID: "cas-tx", Operation: "attach-subscription", Target: "openai", State: "recovery"},
		Original:           p.Listener,
		OriginalAccessHash: oldHash,
		ExpectedRevision:   p.Listener.Revision,
		ExpectedAccessHash: oldHash,
		Intent:             m.draft.intent,
		BaselineKey:        baselineKey(m.draft.intent.Home, m.draft.intent.Profile),
	}
	s.Active = tTx
	if changeErr := m.change(t.Context(), &s, tTx, m.draft); !errors.Is(changeErr, service.ErrCodexSubscriptionProxyRevisionConflict) {
		t.Fatalf("expected CAS revision conflict, got %v", changeErr)
	}
	if err := m.compensate(t.Context(), &s, tTx); err != nil {
		t.Fatalf("compensate after CAS rejection failed: %v", err)
	}
	if ep.l.AccessHash != otherHash {
		t.Fatalf("CAS loser must NOT overwrite winner's secret hash %q, got %q", otherHash, ep.l.AccessHash)
	}

	// 2) 本批 CAS 成功落盘但监听启动失败：应能凭预期新哈希归属恢复原密钥 A。
	home2 := t.TempDir()
	ep2 := newStandardEndpoint(true, false)
	hashA := ep2.l.AccessHash
	h2 := codexhistory.NewWithProcessChecks(home2, filepath.Join(t.TempDir(), "history2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), filepath.Join(t.TempDir(), "records2"), ep2, h2, nil)
	t.Cleanup(m2.Close)

	p2, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || !p2.AutoRotatedSecret {
		t.Fatalf("preview2 failed: %v %+v", err, p2)
	}
	ep2.failExec = true
	res, err := m2.Do(t.Context(), Input{Action: "execute", Token: p2.Token})
	if err != nil || res.State != "interrupted" || res.Pending == nil {
		t.Fatalf("expected interrupted state when both Change and Restore fail, got err=%v res=%+v", err, res)
	}
	// 恢复监听故障后按待恢复事务重试补偿，必须能凭预期新哈希归属恢复原密钥 A。
	ep2.failExec = false
	recovered2, err := m2.Do(t.Context(), Input{Action: "restore", Token: res.Pending.ID})
	if err != nil || recovered2.Pending != nil {
		t.Fatalf("restore after start failure failed: err=%v res=%+v", err, recovered2)
	}
	if ep2.l.AccessHash != hashA || ep2.l.Enabled {
		t.Fatalf("expected original secret hash %q and Enabled=false restored, got hash=%q enabled=%v", hashA, ep2.l.AccessHash, ep2.l.Enabled)
	}

	// 另测“CAS 成功但监听启动失败，随后即时自动恢复成功”场景（仅首次 Change 失败，Restore 成功）。
	home3 := t.TempDir()
	ep3 := newStandardEndpoint(true, false)
	hashA3 := ep3.l.AccessHash
	h3 := codexhistory.NewWithProcessChecks(home3, filepath.Join(t.TempDir(), "history3"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m3 := NewManager(t.Context(), filepath.Join(t.TempDir(), "records3"), ep3, h3, nil)
	t.Cleanup(m3.Close)
	p3, err := m3.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	ep3.failChangeOnly = true
	res3, err := m3.Do(t.Context(), Input{Action: "execute", Token: p3.Token})
	if err != nil || res3.State != "failed" || res3.Pending != nil {
		t.Fatalf("expected clean failed rollback when Change fails and Restore succeeds, got err=%v res=%+v", err, res3)
	}
	if ep3.l.AccessHash != hashA3 || ep3.l.Enabled {
		t.Fatalf("expected immediate rollback to hashA3 %q, got hash=%q enabled=%v", hashA3, ep3.l.AccessHash, ep3.l.Enabled)
	}
}

func TestGroup5AutoRotateScopedToStandardOnly(t *testing.T) {
	home := t.TempDir()
	ep := newStandardEndpoint(true, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	stdPrev, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || !stdPrev.AutoRotatedSecret || stdPrev.NeedsSecret || len(stdPrev.Issues) != 0 {
		t.Fatalf("standard preview must auto-rotate: err=%v prev=%+v", err, stdPrev)
	}
	_, _ = m.Do(t.Context(), Input{Action: "cancel", Token: stdPrev.Token})

	advPrev, err := m.Do(t.Context(), Input{Action: "preview", Operation: "enable"})
	if err != nil || advPrev.AutoRotatedSecret || !advPrev.NeedsSecret {
		t.Fatalf("advanced enable must NOT auto-rotate secret: err=%v prev=%+v", err, advPrev)
	}
	_, _ = m.Do(t.Context(), Input{Action: "cancel", Token: advPrev.Token})

	secret, hashHex, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	ep.l.AccessHash = hashHex
	ep.activeHash = hashHex
	validURL := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secret)
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("openai_base_url = \""+validURL+"\"\n"), 0o600)

	reusePrev, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || reusePrev.AutoRotatedSecret || reusePrev.NeedsSecret || len(reusePrev.Issues) != 0 {
		t.Fatalf("existing verifiable URL must be reused without rotation: err=%v prev=%+v", err, reusePrev)
	}
}

func TestRound3P1_7_StandardSubscriptionIgnoresExternalPausedURL(t *testing.T) {
	home := t.TempDir()
	realHome, _ := filepath.EvalSymlinks(home)
	cfgPath := filepath.Join(realHome, "config.toml")
	externalURL := "https://external-relay.example.com/v1"
	_ = os.WriteFile(cfgPath, []byte("openai_base_url = \""+externalURL+"\"\n"), 0o600)
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	// 高级模式暂停外部 openai_base_url -> detach -> 用户手动清掉 TOML 中的 openai_base_url。
	pAdv, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", CorrectURL: false})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pAdv.Token}); err != nil {
		t.Fatal(err)
	}
	pd, _ := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	_, _ = m.Do(t.Context(), Input{Action: "execute", Token: pd.Token})
	// 删除 config.toml 中的 externalURL（保留空白配置）。
	_ = os.WriteFile(cfgPath, []byte(""), 0o600)

	// 标准订阅直通接入必须写入本机订阅代理地址，绝不可把遗留的外部 PausedURL 写回。
	pStd, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || len(pStd.StandardConflicts) != 0 || len(pStd.Issues) != 0 {
		t.Fatalf("expected clean standard subscription preview ignoring external PausedURL, got err=%v p=%+v", err, pStd)
	}
	dStd, err := m.Do(t.Context(), Input{Action: "execute", Token: pStd.Token})
	if err != nil || dStd.AccessURL == "" {
		t.Fatalf("standard subscription execute failed: err=%v d=%+v", err, dStd)
	}
	gotCfg, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(gotCfg), dStd.AccessURL) || strings.Contains(string(gotCfg), externalURL) {
		t.Fatalf("config.toml must contain local subscription URL %q and NEVER external PausedURL %q, got %q", dStd.AccessURL, externalURL, string(gotCfg))
	}
}

func TestStartManualEntryRejectsManagedOrUnresolvedProfileBeforeReadingListener(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	configFixture(t, filepath.Join(home, "config.toml"), "profile = 'work'\n")
	configFixture(t, filepath.Join(home, "work.config.toml"), "model_provider = 'sinuoo'\n")
	ep := newStandardEndpoint(true, true)
	ep.l.Mode = service.CodexSubscriptionProxyModePool
	h := codexhistory.NewWithProcessChecks(home, t.TempDir(), nil, nil)
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	s.Baselines[baselineKey(home, "work")] = &ConfigBaseline{Home: home, Profile: "work", Attached: true}
	if err := m.save(&s); err != nil {
		t.Fatal(err)
	}
	status, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil || !status.Managed || status.Profile != "work" {
		t.Fatalf("status must resolve the managed default profile: %v", err)
	}
	before, activeHash := ep.l, ep.activeHash
	snapshotCalls, changeCalls := 0, 0
	ep.onSnapshot = func() error {
		snapshotCalls++
		return nil
	}
	ep.afterChange = func() { changeCalls++ }
	for _, tc := range []struct{ name, profile, want string }{
		{"default", "", "请在接入管理中切换或解除接入"},
		{"explicit", "work", "请在接入管理中切换或解除接入"},
		{"unresolved", "missing", "无法确认本机 Codex 接入状态"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.Do(t.Context(), Input{Action: "startManualEntry", Profile: tc.profile})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
			if snapshotCalls != 0 || changeCalls != 0 {
				t.Fatalf("manual entry touched the listener: snapshotCalls=%d changeCalls=%d", snapshotCalls, changeCalls)
			}
			if ep.l.Settings != before.Settings || ep.l.Revision != before.Revision || ep.l.AccessHash != before.AccessHash || ep.activeHash != activeHash {
				t.Fatal("manual entry changed listener settings, revision, or key")
			}
		})
	}
}

func TestRound4P0_ManualEntryAndListenerOnlyConfirmUseHashCheckedRestore(t *testing.T) {
	// (a) startManualEntry 首次初始化 B@1 启动失败后，在补偿调用 Restore 前另一写者删建 C@1：
	// 补偿通过 restoreEndpoint 携带 expectedHash=B，必须被拒绝并完整保留 C@1。
	t.Run("startManualEntry-preserves-recreated-C1", func(t *testing.T) {
		home := t.TempDir()
		ep := newStandardEndpoint(false, false)
		ep.failChangeOnly = true
		_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
		if err != nil {
			t.Fatal(err)
		}
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })

		// 在 RestoreChecked 内部校验前注入 C@1：通过自定义包装端点在 Snapshot 返回 B 后立刻切到 C@1。
		raceEp := &postSnapshotSwapEndpoint{
			standardEndpoint: ep,
			swapOnCall:       2, // 第 1 次为 startManualEntry 读前态，第 2 次为补偿读到 B@1 后立刻替换成 C@1
			swap: func() {
				ep.l.Initialized = true
				ep.l.Revision = 1
				ep.l.AccessHash = hashC
				ep.activeHash = hashC
				ep.l.State = "running"
			},
		}
		mRace := NewManager(t.Context(), filepath.Join(t.TempDir(), "records-race"), raceEp, h, nil)
		t.Cleanup(mRace.Close)

		if _, err := mRace.Do(t.Context(), Input{
			Action:   "startManualEntry",
			Settings: &Settings{Enabled: true, Mode: service.CodexSubscriptionProxyModeSubscription, ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: service.CodexSubscriptionProxyCompressionAuto},
		}); err == nil {
			t.Fatal("expected startManualEntry to fail")
		}
		if !ep.l.Initialized || ep.l.Revision != 1 || ep.l.AccessHash != hashC {
			t.Fatalf("startManualEntry compensation must preserve recreated C@1, got %+v", ep.l)
		}
	})

	// (b) 仅启停监听（s.Linked=false -> p.cfg == nil）首次初始化 B@1 失败补偿前另一写者删建 C@1：必须通过 restoreEndpoint 拒绝删掉 C@1。
	t.Run("listener-only-confirm-preserves-recreated-C1", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		ep := newStandardEndpoint(false, false) // 未初始化，首次 enable 初始化为 B@1
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		var swapCount int
		raceEp := &postSnapshotSwapEndpoint{
			standardEndpoint: ep,
			swap: func() {
				swapCount++
				ep.l.Initialized = true
				ep.l.Revision = 1
				ep.l.AccessHash = hashC
				ep.activeHash = hashC
				ep.l.State = "running"
			},
		}
		m := NewManager(t.Context(), records, raceEp, h, nil)
		t.Cleanup(m.Close)

		if _, err := m.Do(t.Context(), Input{Action: "preference", Linked: false}); err != nil {
			t.Fatal(err)
		}
		p, err := m.Do(t.Context(), Input{
			Action:    "preview",
			Operation: "enable",
			Settings:  &Settings{Enabled: true, Mode: service.CodexSubscriptionProxyModeSubscription, ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: service.CodexSubscriptionProxyCompressionAuto},
		})
		if err != nil || len(p.Issues) != 0 {
			t.Fatalf("preview failed: err=%v p=%+v", err, p)
		}
		ep.failChangeOnly = true
		// execute 内第 1 次 Snapshot 在 precheck，Change 写入 B@1 并失败，第 2 次 Snapshot 在补偿读到 B@1 后立刻删建为 C@1。
		raceEp.swapOnCall = raceEp.calls + 2
		if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token}); err == nil {
			t.Fatal("expected listener-only execute to fail")
		}
		if swapCount != 1 || !ep.l.Initialized || ep.l.Revision != 1 || ep.l.AccessHash != hashC {
			t.Fatalf("listener-only compensation must preserve recreated C@1 %q, swapCount=%d got=%+v", hashC, swapCount, ep.l)
		}
	})
}
