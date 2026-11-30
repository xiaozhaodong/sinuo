package clientaccess

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sinuo/internal/codexhistory"
	"sinuo/internal/service"
)

func TestResolveMissingConfigPathRejectsDanglingSymlink(t *testing.T) {
	parent := t.TempDir()
	linkDir := filepath.Join(parent, ".codex")
	if err := os.Symlink(filepath.Join(parent, "nonexistent-target"), linkDir); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := resolveMissingConfigPath(filepath.Join(linkDir, "config.toml")); err == nil {
		t.Fatalf("expected dangling symlink directory to be rejected")
	}
}

func TestGroup3ConcurrentConfigCreationAndInterruptedRestartRecovery(t *testing.T) {
	// 1a) 预览时无 config.toml，execute 前另一程序新建它：本批中止且外部文件逐字节保留。
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	externalContent := []byte("# created by external user\nmodel_provider = \"openai\"\n")
	cfgPath := filepath.Join(home, "config.toml")
	if err := os.WriteFile(cfgPath, externalContent, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token}); err == nil {
		t.Fatal("expected execute to abort when config.toml created concurrently before execute")
	}
	gotExternal, err := os.ReadFile(cfgPath)
	if err != nil || string(gotExternal) != string(externalContent) {
		t.Fatalf("external config must be preserved byte-for-byte, err=%v got=%q", err, string(gotExternal))
	}

	// 1b) BeforeWrite 落盘后、实际替换前外部新建 config.toml：writeConfigFile 提交前校验中止，自动补偿保留外部文件并报冲突。
	home1b := t.TempDir()
	records1b := filepath.Join(t.TempDir(), "records1b")
	ep1b := newStandardEndpoint(false, false)
	h1b := codexhistory.NewWithProcessChecks(home1b, filepath.Join(t.TempDir(), "history1b"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m1b := NewManager(t.Context(), records1b, ep1b, h1b, nil)
	t.Cleanup(m1b.Close)
	p1b, err := m1b.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	persist1b := m1b.persist
	injected1b := false
	m1b.persist = func(dir, name string, value any) error {
		err := persist1b(dir, name, value)
		if !injected1b {
			if st, ok := value.(*state); ok && st.Active != nil && len(st.Active.Files) > 0 && !st.Active.Verified {
				injected1b = true
				_ = os.WriteFile(filepath.Join(home1b, "config.toml"), externalContent, 0o600)
			}
		}
		return err
	}
	res1b, err := m1b.Do(t.Context(), Input{Action: "execute", Token: p1b.Token})
	if err != nil {
		t.Fatal(err)
	}
	if res1b.State != "interrupted" {
		t.Fatalf("expected interrupted state preserving external file on verify conflict, got %+v", res1b)
	}
	if got, _ := os.ReadFile(filepath.Join(home1b, "config.toml")); string(got) != string(externalContent) {
		t.Fatalf("external file must survive verify-window conflict, got %q", string(got))
	}

	// 2) 在「已记 BeforeWrite 意图、尚未安装（外部创建了文件）」处中断并重启恢复：必须保留外部文件。
	home2 := t.TempDir()
	records2 := filepath.Join(t.TempDir(), "records2")
	ep2 := newStandardEndpoint(false, false)
	h2 := codexhistory.NewWithProcessChecks(home2, filepath.Join(t.TempDir(), "history2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), records2, ep2, h2, nil)
	p2, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	persist2 := m2.persist
	m2.persist = func(dir, name string, value any) error {
		if st, ok := value.(*state); ok && st.Active != nil && len(st.Active.Files) > 0 && !st.Active.Verified {
			_ = persist2(dir, name, value)
			_ = os.WriteFile(filepath.Join(home2, "config.toml"), externalContent, 0o600)
			return errors.New("simulated crash right after BeforeWrite")
		}
		return persist2(dir, name, value)
	}
	interrupted, err := m2.Do(t.Context(), Input{Action: "execute", Token: p2.Token})
	if err != nil || interrupted.Pending == nil {
		t.Fatalf("expected interrupted pending state, got err=%v res=%+v", err, interrupted)
	}
	m2.Close()

	m2Restart := NewManager(t.Context(), records2, ep2, h2, nil)
	t.Cleanup(m2Restart.Close)
	if _, err := m2Restart.Do(t.Context(), Input{Action: "restore", Token: interrupted.Pending.ID}); err == nil {
		t.Fatal("expected restore conflict preserving externally created file after BeforeWrite-only crash")
	}
	if got, _ := os.ReadFile(filepath.Join(home2, "config.toml")); string(got) != string(externalContent) {
		t.Fatalf("external file must survive crash recovery, got %q", string(got))
	}

	// 3) 「已经安装、尚未记 Verified」处中断后重启恢复：撤回本批写入的文件。
	home3 := t.TempDir()
	records3 := filepath.Join(t.TempDir(), "records3")
	ep3 := newStandardEndpoint(false, false)
	h3 := codexhistory.NewWithProcessChecks(home3, filepath.Join(t.TempDir(), "history3"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m3 := NewManager(t.Context(), records3, ep3, h3, nil)
	p3, err := m3.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	persist3 := m3.persist
	m3.persist = func(dir, name string, value any) error {
		if st, ok := value.(*state); ok && st.Active != nil && st.Active.Verified {
			return errors.New("crash before Verified persisted")
		}
		return persist3(dir, name, value)
	}
	res3, err := m3.Do(t.Context(), Input{Action: "execute", Token: p3.Token})
	if err != nil || res3.Pending == nil {
		t.Fatalf("expected interrupted pending state on Verified save crash, got err=%v res=%+v", err, res3)
	}
	m3.Close()

	// 重启新 Manager 调 restore：必须识别本批已安装文件并撤回之。
	m3Restart := NewManager(t.Context(), records3, ep3, h3, nil)
	t.Cleanup(m3Restart.Close)
	restored3, err := m3Restart.Do(t.Context(), Input{Action: "restore", Token: res3.Pending.ID})
	if err != nil || restored3.Pending != nil {
		t.Fatalf("restore after Verified-save crash failed: err=%v res=%+v", err, restored3)
	}
	if _, statErr := os.Stat(filepath.Join(home3, "config.toml")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected installed config.toml removed on restart restore, got %v", statErr)
	}
}

func TestGroup3MissingMultiLevelDirAndSymlinkSafety(t *testing.T) {
	// 1) 缺失多级目录创建
	base := t.TempDir()
	multiHome := filepath.Join(base, "nested", "user", ".codex")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(multiHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatalf("preview on multi-level missing dir failed: %v", err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil || done.State != "complete" {
		t.Fatalf("execute on multi-level missing dir failed: err=%v res=%+v", err, done)
	}
	if _, err := os.Stat(filepath.Join(multiHome, "config.toml")); err != nil {
		t.Fatalf("expected multi-level config.toml created: %v", err)
	}

	// 2) 悬空软链：配置写入端与 codexhistory 发现端均报错（不吞错，覆盖 P2-5）。
	danglingParent := t.TempDir()
	danglingLink := filepath.Join(danglingParent, "broken")
	if err := os.Symlink(filepath.Join(danglingParent, "does-not-exist"), danglingLink); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := resolveMissingConfigPath(filepath.Join(danglingLink, ".codex", "config.toml")); err == nil {
		t.Fatal("expected resolveMissingConfigPath to reject dangling ancestor symlink")
	}
	hd := codexhistory.NewWithProcessChecks(filepath.Join(danglingLink, ".codex"), filepath.Join(t.TempDir(), "hd"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	if _, err := hd.ResolveLinkedConfig(""); err == nil {
		t.Fatal("expected codexhistory.ResolveLinkedConfig to propagate dangling ancestor symlink error (P2-5)")
	}

	// 3) 合法祖先软链 + 提交前祖先改指新目标：断言新目标下未建目录或配置。
	realA := filepath.Join(t.TempDir(), "real-a")
	realB := filepath.Join(t.TempDir(), "real-b")
	if err := os.MkdirAll(realA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realB, 0o700); err != nil {
		t.Fatal(err)
	}
	linkBase := t.TempDir()
	ancestorLink := filepath.Join(linkBase, "codex-root")
	if err := os.Symlink(realA, ancestorLink); err != nil {
		t.Fatal(err)
	}
	before := configFile{
		LogicalPath: filepath.Join(ancestorLink, ".codex", "config.toml"),
		Path:        filepath.Join(realA, ".codex", "config.toml"),
		Mode:        configDefaultMode,
		Digest:      configHash(nil),
	}
	_ = os.Remove(ancestorLink)
	if err := os.Symlink(realB, ancestorLink); err != nil {
		t.Fatal(err)
	}
	if _, _, err := writeConfigFile(t.Context(), ConfigApplyOptions{}, before, []byte("openai_base_url='http://127.0.0.1:28088'\n"), false, &ConfigFileRecord{}, func() error { return nil }); err == nil {
		t.Fatal("expected writeConfigFile to detect redirected ancestor symlink")
	}
	if _, err := os.Stat(filepath.Join(realB, ".codex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("redirected target must not have directory created, got %v", err)
	}
}

func TestRound2P1_2_CompensateAbortsBeforeFileOrHistoryRollbackOnExternalRotation(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	dbFile, _ := newStandardHistoryFixture(t, home, "model_provider = \"openai\"\n", []struct{ id, provider string }{
		{id: "t-comp", provider: "sinuoo"},
	})
	cfgPath := filepath.Join(home, "config.toml")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, historyRoot, nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}

	// 在配置写入完成、最终检查前（transaction.go:276 ep.Snapshot）触发外部轮换为 C，
	// 随后进入 compensate 时必须在动配置文件或回滚历史之前中止。
	_, hashC1, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	rotatedInFlight := false
	ep.onSnapshot = func() error {
		if rotatedInFlight {
			return nil
		}
		if raw, rerr := os.ReadFile(cfgPath); rerr == nil && strings.Contains(string(raw), "openai_base_url") {
			rotatedInFlight = true
			ep.l.Revision++
			ep.l.AccessHash = hashC1
			ep.activeHash = hashC1
		}
		return nil
	}
	res1, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	ep.onSnapshot = nil
	if err != nil || !rotatedInFlight || res1.State != "interrupted" {
		t.Fatalf("expected execute to enter interrupted preserving C, err=%v rotated=%v res=%+v", err, rotatedInFlight, res1)
	}
	cfgAfterAbort, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(cfgAfterAbort), "openai_base_url") {
		t.Fatalf("compensate must abort before rolling back config.toml, got %q", string(cfgAfterAbort))
	}
	assertThreadProviders(t, dbFile, map[string]string{"t-comp": "openai"})
	if ep.l.AccessHash != hashC1 {
		t.Fatalf("external key C1 must remain active, got %q", ep.l.AccessHash)
	}

	// 另测中断恢复入口：配置已写 & 历史已记录，外部先轮换到 C 后手动触发 restore，compensate 必须在回滚配置/历史前中止。
	home2 := t.TempDir()
	records2 := filepath.Join(t.TempDir(), "records2")
	historyRoot2 := filepath.Join(t.TempDir(), "history2")
	dbFile2, _ := newStandardHistoryFixture(t, home2, "model_provider = \"openai\"\n", []struct{ id, provider string }{
		{id: "t-comp-2", provider: "sinuoo"},
	})
	cfgPath2 := filepath.Join(home2, "config.toml")
	ep2 := newStandardEndpoint(false, false)
	h2 := codexhistory.NewWithProcessChecks(home2, historyRoot2, nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), records2, ep2, h2, nil)
	t.Cleanup(m2.Close)

	p2, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done2, err := m2.Do(t.Context(), Input{Action: "execute", Token: p2.Token})
	if err != nil {
		t.Fatal(err)
	}
	// 把已完成的交易构造为待补偿状态，并模拟外部轮换为 C。
	writtenCfg, err := os.ReadFile(cfgPath2)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := m2.read()
	if err != nil {
		t.Fatal(err)
	}
	activeCopy := *s2.LastSwitch
	activeCopy.State = "interrupted"
	s2.Active = &activeCopy
	s2.LastSwitch = nil
	if err := m2.save(&s2); err != nil {
		t.Fatal(err)
	}
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep2.l.Revision++
	ep2.l.AccessHash = hashC
	ep2.activeHash = hashC

	if _, err := m2.Do(t.Context(), Input{Action: "restore", Token: done2.BatchID}); err == nil {
		t.Fatal("expected compensate/restore to abort before touching config/history on external rotation C")
	}
	gotCfg, _ := os.ReadFile(cfgPath2)
	if string(gotCfg) != string(writtenCfg) {
		t.Fatalf("compensate must abort before modifying config.toml: got %q want %q", string(gotCfg), string(writtenCfg))
	}
	assertThreadProviders(t, dbFile2, map[string]string{"t-comp-2": "openai"})
	if ep2.l.AccessHash != hashC {
		t.Fatalf("external key C must remain intact, got %q", ep2.l.AccessHash)
	}
}

func TestRound2P1_3_PinnedDirRootBlocksSymlinkSwap(t *testing.T) {
	base := t.TempDir()
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(realBase, "parent")
	codexDir := filepath.Join(parent, ".codex")
	attackerDir := filepath.Join(realBase, "attacker")
	backupDir := filepath.Join(realBase, "backup-codex")
	_ = os.MkdirAll(codexDir, 0o700)
	_ = os.MkdirAll(attackerDir, 0o700)
	targetPath := filepath.Join(codexDir, "config.toml")
	attackerFile := filepath.Join(attackerDir, "config.toml")
	_ = os.WriteFile(attackerFile, []byte("attacker = true\n"), 0o600)

	// 1) 在 openVerifiedConfigDir 之后、verifyConfigDirIdentity 之前把 .codex 掉包为指向 attackerDir 的软链接。
	beforeCreate := configFile{LogicalPath: targetPath, Path: targetPath, Mode: 0o600, Digest: configHash(nil)}
	afterOpenDir := func(dir, _ string) {
		_ = os.Rename(dir, backupDir)
		_ = os.Symlink(attackerDir, dir)
	}

	_, _, err = writeConfigFile(t.Context(), ConfigApplyOptions{hooks: &configWriteHooks{afterOpenDir: afterOpenDir}}, beforeCreate, []byte("new = true\n"), false, &ConfigFileRecord{AfterHash: configHash([]byte("new = true\n"))}, func() error { return nil })
	if err == nil {
		t.Fatal("expected writeConfigFile to abort when directory swapped after open")
	}
	gotAttacker, _ := os.ReadFile(attackerFile)
	if string(gotAttacker) != "attacker = true\n" {
		t.Fatalf("attacker file must remain untouched, got %q", string(gotAttacker))
	}

	// 还原真实 .codex 目录并写入受管配置；测试在 verifyConfigDirIdentity 之后、真正提交删除前掉包为软链接。
	_ = os.Remove(codexDir)
	_ = os.Rename(backupDir, codexDir)
	_ = os.WriteFile(targetPath, []byte("managed = true\n"), 0o600)
	readBack, _, readErr := readConfigFile(targetPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	backupRemoveDir := filepath.Join(realBase, "backup-remove")
	beforeCommit := func(dir, _ string) {
		_ = os.Rename(dir, backupRemoveDir)
		_ = os.Symlink(attackerDir, dir)
	}
	_, _, removeErr := writeConfigFile(t.Context(), ConfigApplyOptions{hooks: &configWriteHooks{beforeCommit: beforeCommit}}, readBack, nil, true, &ConfigFileRecord{AfterHash: configHash(nil)}, func() error { return nil })
	if removeErr == nil {
		t.Fatal("expected writeConfigFile remove to report directory swap after commit")
	}
	gotAttackerAfterRemove, err := os.ReadFile(attackerFile)
	if err != nil || string(gotAttackerAfterRemove) != "attacker = true\n" {
		t.Fatalf("attacker file must NEVER be deleted via pinned dirRoot, err=%v got=%q", err, string(gotAttackerAfterRemove))
	}
}

func TestRound2P1_3_RestoreFailedConfigVerifiesIdentityAtCommit(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(home, "config.toml")
	triggered := false
	ep.onSnapshot = func() error {
		if triggered {
			return nil
		}
		if raw, rerr := os.ReadFile(cfgPath); rerr == nil && strings.Contains(string(raw), "openai_base_url") {
			triggered = true
			return errors.New("simulated post-write snapshot failure")
		}
		return nil
	}
	userSaved := "model_provider = \"mycustom\"\n"
	hookFired := false
	m.restoreHooks.beforeFailedPut = func(path string) {
		hookFired = true
		_ = os.WriteFile(path, []byte(userSaved), 0o600)
	}
	t.Cleanup(func() { m.restoreHooks.beforeFailedPut = nil })

	res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	ep.onSnapshot = nil
	if err != nil || !triggered || !hookFired || res.State != "interrupted" {
		t.Fatalf("expected execute compensation to abort keeping user file, err=%v triggered=%v hookFired=%v res=%+v", err, triggered, hookFired, res)
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil || string(got) != userSaved {
		t.Fatalf("user file created right before restoreFailedConfig commit must be preserved, err=%v got=%q", err, string(got))
	}
}

func TestRound3P1_1_NoStageFileLeakAcrossLifecycle(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	assertNoStageFiles(t, home)

	// detach
	pd, err := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pd.Token}); err != nil {
		t.Fatal(err)
	}
	assertNoStageFiles(t, home)

	// restoreCompleted
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	assertNoStageFiles(t, home)
}

func TestRound3P1_3_RestoreFailedConfigVerifiesIdentityEvenWhenVerifiedTrue(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	cfgPath := filepath.Join(home, "config.toml")
	_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	userEdited := "model_provider = \"useredited\"\n"
	injected := false
	origPersist := m.persist
	m.persist = func(dir, name string, val any) error {
		if st, ok := val.(*state); ok && !injected && st.Active != nil && st.Active.Verified {
			injected = true
			// 在 t.Verified=true 持久化失败、自动补偿运行前模拟用户写入新配置。
			_ = os.WriteFile(cfgPath, []byte(userEdited), 0o600)
			return errors.New("simulated persist failure after Verified=true")
		}
		return origPersist(dir, name, val)
	}

	res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil || !injected || res.State != "interrupted" {
		t.Fatalf("expected execute compensation to abort keeping user edit, err=%v injected=%v res=%+v", err, injected, res)
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != userEdited {
		t.Fatalf("user edit made when Verified persistence failed must be preserved, got %q", string(got))
	}
}

func TestRound3P1_4_ListenerAttemptFalseCompensateMidRestoreAndBeforeRestoreReadErr(t *testing.T) {
	// (a) ListenerAttempt=false 的 attach-main 失败补偿前外部轮换 C：不得写回已吊销的 URL A。
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(true, false) // Enabled=false -> attach-main ListenerAttempt=false
	secretA, hashA, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	ep.l.AccessHash = hashA
	ep.activeHash = hashA
	urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
	cfgPath := filepath.Join(home, "config.toml")
	_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\nopenai_base_url = \""+urlA+"\"\n"), 0o600)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	rotated := false
	ep.onSnapshot = func() error {
		if rotated {
			return nil
		}
		if raw, rerr := os.ReadFile(cfgPath); rerr == nil && !strings.Contains(string(raw), urlA) {
			rotated = true
			ep.l.Revision++
			ep.l.AccessHash = hashC
			ep.activeHash = hashC
		}
		return nil
	}
	res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	ep.onSnapshot = nil
	if err != nil || !rotated || res.State != "interrupted" {
		t.Fatalf("expected execute interrupted avoiding writing revoked urlA, err=%v rotated=%v res=%+v", err, rotated, res)
	}
	rawCfg, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(rawCfg), urlA) {
		t.Fatalf("compensate on ListenerAttempt=false must NOT write revoked urlA back, got %q", string(rawCfg))
	}

	// (b) 参数化验证 ListenerAttempt=false 时读 before-restore.json 失败同样阻断并保持 RestoreDone=false，且中途轮换 C 也会被收尾拦下。
	for _, tc := range []struct {
		name            string
		listenerAttempt bool
		failRead        bool
	}{
		{name: "ListenerAttempt=false读失败", listenerAttempt: false, failRead: true},
		{name: "ListenerAttempt=false还原中途轮换C", listenerAttempt: false, failRead: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hSub := t.TempDir()
			recSub := filepath.Join(t.TempDir(), "rec")
			epSub := newStandardEndpoint(true, false)
			sec1, h1, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
			epSub.l.AccessHash = h1
			epSub.activeHash = h1
			u1 := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, sec1)
			cPath := filepath.Join(hSub, "config.toml")
			_ = os.WriteFile(cPath, []byte("model_provider = \"openai\"\nopenai_base_url = \""+u1+"\"\n"), 0o600)
			histSub := codexhistory.NewWithProcessChecks(hSub, filepath.Join(t.TempDir(), "hist"), nil, func(context.Context, []codexhistory.Store) error { return nil })
			mgr := NewManager(t.Context(), recSub, epSub, histSub, nil)
			t.Cleanup(mgr.Close)

			pr, err := mgr.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
			if err != nil {
				t.Fatal(err)
			}
			dn, err := mgr.Do(t.Context(), Input{Action: "execute", Token: pr.Token})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mgr.Do(t.Context(), Input{Action: "previewRestore", Token: dn.BatchID}); err != nil {
				t.Fatal(err)
			}

			if tc.failRead {
				once := false
				mgr.readRecord = func(dir, name string, dst any) error {
					if name == "before-restore.json" && !once {
						once = true
						return errors.New("simulated before-restore read failure")
					}
					return codexhistory.ReadPrivateRecord(dir, name, dst)
				}
			} else {
				_, h2, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
				snapCalls := 0
				epSub.onSnapshot = func() error {
					snapCalls++
					if snapCalls == 2 {
						epSub.l.Revision++
						epSub.l.AccessHash = h2
						epSub.activeHash = h2
					}
					return nil
				}
			}
			if _, err := mgr.Do(t.Context(), Input{Action: "restoreCompleted", Token: dn.BatchID}); err == nil {
				t.Fatalf("expected restoreCompleted failure for %s", tc.name)
			}
			stSub, err := mgr.read()
			if err != nil || stSub.RestoreDone {
				t.Fatalf("RestoreDone must remain false on %s, err=%v st=%+v", tc.name, err, stSub)
			}
			if !tc.failRead {
				gotRaw, _ := os.ReadFile(cPath)
				if strings.Contains(string(gotRaw), u1) {
					t.Fatalf("mid-restore rotation cleanup must not leave revoked u1 in config.toml, got %q", string(gotRaw))
				}
			}
		})
	}
}

func TestRound4P1_2_CompensateMidWriteRotationAndRollbackConfigError(t *testing.T) {
	// (a) ListenerAttempt=false 失败补偿：外部轮换发生在补偿预检通过之后、写文件完成前，
	// 写后复核必须发现轮换并收回已写回的吊销 urlA，且事务保持 interrupted 不得结束。
	t.Run("compensate-rotation-after-precheck", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		ep := newStandardEndpoint(true, false) // Enabled=false -> attach-main ListenerAttempt=false
		secretA, hashA, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.AccessHash = hashA
		ep.activeHash = hashA
		urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
		cfgPath := filepath.Join(home, "config.toml")
		_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\nopenai_base_url = \""+urlA+"\"\n"), 0o600)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
		if err != nil {
			t.Fatal(err)
		}
		// 让 execute 在持久化 Verified 时失败以进入 compensate -> restoreFailedConfig。
		injectedPersist := false
		origPersist := m.persist
		m.persist = func(dir, name string, val any) error {
			if st, ok := val.(*state); ok && !injectedPersist && st.Active != nil && st.Active.Verified {
				injectedPersist = true
				return errors.New("simulated persist failure triggering compensate")
			}
			return origPersist(dir, name, val)
		}
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		rotatedInPut := false
		prevHook := m.restoreHooks.beforeFailedPut
		m.restoreHooks.beforeFailedPut = func(string) {
			if !rotatedInPut {
				rotatedInPut = true
				ep.l.Revision++
				ep.l.AccessHash = hashC
				ep.activeHash = hashC
			}
		}
		t.Cleanup(func() { m.restoreHooks.beforeFailedPut = prevHook })

		res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil || !rotatedInPut || res.State != "interrupted" {
			t.Fatalf("expected interrupted state when rotation happened after precheck, err=%v rotated=%v res=%+v", err, rotatedInPut, res)
		}
		gotCfg, _ := os.ReadFile(cfgPath)
		if strings.Contains(string(gotCfg), urlA) {
			t.Fatalf("post-write check must roll back revoked urlA %q, got %q", urlA, string(gotCfg))
		}
	})

	// (b) undoRestore 遇到外部轮换且 rollbackUndoConfigs 写盘失败时，错误不得被吞且 UndoStarted 保持锁定。
	t.Run("rollbackUndoConfigs-propagates-write-error", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		cfgPath := filepath.Join(home, "config.toml")
		_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\n"), 0o600)
		ep := newStandardEndpoint(true, false)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		p, _ := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
		done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID})
		_, _ = m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID})

		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		prevPutHook := m.restoreHooks.putImage
		t.Cleanup(func() { m.restoreHooks.putImage = prevPutHook })
		ep.afterRestore = func() {
			ep.l.Revision++
			ep.l.AccessHash = hashC
			ep.activeHash = hashC
			// 确定性注入权限写盘错误（跨 macOS / Linux root / Windows 可移植），触发 rollbackUndoConfigs 失败。
			m.restoreHooks.putImage = func(string) error { return fs.ErrPermission }
		}

		_, undoErr := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID})
		m.restoreHooks.putImage = prevPutHook
		if undoErr == nil || !errors.Is(undoErr, fs.ErrPermission) {
			t.Fatalf("expected rollbackUndoConfigs fs.ErrPermission to be surfaced in error, got %v", undoErr)
		}
		st, err := m.read()
		if err != nil || !st.UndoStarted || !st.RestoreStarted {
			t.Fatalf("UndoStarted/RestoreStarted must stay locked on rollback write error, err=%v st=%+v", err, st)
		}
	})
}

func TestRound4P1_3_CorruptedTOMLSameInodeVsReplacedInode(t *testing.T) {
	// (a) 本批已安装 inode 原地写坏为无效 TOML -> 维持既有整份恢复契约（TestFailedSwitchRestoresWholeConfig）。
	t.Run("same-inode-corrupted-restores", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		cfgPath := filepath.Join(home, "config.toml")
		orig := "model_provider = \"openai\"\n"
		_ = os.WriteFile(cfgPath, []byte(orig), 0o600)
		ep := newStandardEndpoint(false, false)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		p, _ := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
		injected := false
		origPersist := m.persist
		m.persist = func(dir, name string, val any) error {
			if st, ok := val.(*state); ok && !injected && st.Active != nil && st.Active.Verified {
				injected = true
				_ = os.WriteFile(cfgPath, []byte("unfinished = [\n"), 0o600) // 原地覆盖，保持同 inode
				return errors.New("simulated persist fail")
			}
			return origPersist(dir, name, val)
		}
		res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil || res.State != "failed" {
			t.Fatalf("expected same-inode corrupted file to recover cleanly, err=%v res=%+v", err, res)
		}
		got, _ := os.ReadFile(cfgPath)
		if string(got) != orig {
			t.Fatalf("expected original content %q, got %q", orig, string(got))
		}
	})

	// (b) 编辑器原子替换成不同 inode 的文件（即便有语法错误）-> 绝不可覆盖，必须保留用户新文件。
	t.Run("different-inode-corrupted-preserved", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		cfgPath := filepath.Join(home, "config.toml")
		_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\n"), 0o600)
		ep := newStandardEndpoint(false, false)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		p, _ := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
		brokenUserDraft := "unfinished = [\n# editor atomic save\n"
		injected := false
		origPersist := m.persist
		m.persist = func(dir, name string, val any) error {
			if st, ok := val.(*state); ok && !injected && st.Active != nil && st.Active.Verified {
				injected = true
				tmp := filepath.Join(home, ".editor-swap.tmp")
				_ = os.WriteFile(tmp, []byte(brokenUserDraft), 0o600)
				_ = os.Rename(tmp, cfgPath) // 原子替换为全新 inode
				return errors.New("simulated persist fail")
			}
			return origPersist(dir, name, val)
		}
		res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil || res.State != "interrupted" {
			t.Fatalf("expected different-inode file to abort compensation, err=%v res=%+v", err, res)
		}
		got, _ := os.ReadFile(cfgPath)
		if string(got) != brokenUserDraft {
			t.Fatalf("editor-replaced file must be preserved byte-for-byte, got %q", string(got))
		}
	})
}
