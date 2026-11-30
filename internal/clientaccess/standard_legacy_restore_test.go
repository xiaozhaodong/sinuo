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

func TestGroup2DeferredBatchReloadFromDiskRestoreRoundTrip(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)

	running := true
	h := codexhistory.NewWithProcessChecks(home, historyRoot,
		nil,
		func(context.Context, []codexhistory.Store) error {
			if running {
				return errors.New("Codex 正在运行")
			}
			return nil
		})
	ep1 := newStandardEndpoint(true, false)
	hashOrigA := ep1.l.AccessHash
	m1 := NewManager(t.Context(), records, ep1, h, nil)

	secretB, hashB, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	p, err := m1.Do(t.Context(), Input{Action: "preview", Operation: "enable"})
	if err != nil {
		t.Fatal(err)
	}
	// 注入新密钥 B，模拟「已初始化密钥 A -> 轮换 B -> 延后」落盘。
	m1.mu.Lock()
	m1.draft.initialSecret = secretB
	m1.draft.report.NeedsSecret = false
	m1.draft.report.Issues = nil
	if err := m1.planFiles(t.Context(), &state{Baselines: map[string]*ConfigBaseline{}}, m1.draft); err != nil {
		m1.mu.Unlock()
		t.Fatal(err)
	}
	m1.draft.report.CanDefer = true
	m1.mu.Unlock()

	deferred, err := m1.Do(t.Context(), Input{Action: "defer", Token: p.Token})
	if err != nil || deferred.State != "pending" {
		t.Fatalf("defer failed: err=%v res=%+v", err, deferred)
	}
	if ep1.l.AccessHash != hashB {
		t.Fatalf("expected deferred listener rotated to hashB, got %q", ep1.l.AccessHash)
	}
	m1.Close()

	// 模拟重启：新建 Manager，磁盘读回后 Original.AccessHash 因 json:"-" 为空，旧哈希仅在 OriginalAccessHash。
	// 用户切回客户端接入页输入密钥 B（或重新预览确认）完成待办继续。
	running = false
	ep1.failExec = false
	m2 := NewManager(t.Context(), records, ep1, h, nil)
	t.Cleanup(m2.Close)

	st, err := m2.Do(t.Context(), Input{Action: "status"})
	if err != nil || st.Pending == nil {
		t.Fatalf("expected pending transaction after reload: err=%v st=%+v", err, st)
	}
	revPrev, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "enable", Token: st.Pending.ID, AccessSecret: secretB})
	if err != nil || len(revPrev.Issues) != 0 {
		t.Fatalf("review preview after reload failed: err=%v prev=%+v", err, revPrev)
	}
	cont, err := m2.Do(t.Context(), Input{Action: "execute", Token: revPrev.Token})
	if err != nil || cont.State != "complete" {
		t.Fatalf("execute after reload failed: err=%v res=%+v", err, cont)
	}

	if _, err := m2.Do(t.Context(), Input{Action: "previewRestore", Token: cont.BatchID}); err != nil {
		t.Fatalf("previewRestore failed: %v", err)
	}
	rolled, err := m2.Do(t.Context(), Input{Action: "restoreCompleted", Token: cont.BatchID})
	if err != nil || rolled.State != "rolledBack" {
		t.Fatalf("restoreCompleted failed: err=%v res=%+v", err, rolled)
	}
	if ep1.l.AccessHash != hashOrigA {
		t.Fatalf("expected original hashA %q restored after deferred batch rollback, got %q", hashOrigA, ep1.l.AccessHash)
	}

	undone, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: cont.BatchID})
	if err != nil || undone.Pending != nil {
		t.Fatalf("undoRestore failed: err=%v res=%+v", err, undone)
	}
	if ep1.l.AccessHash != hashB {
		t.Fatalf("expected hashB %q restored after undoRestore, got %q", hashB, ep1.l.AccessHash)
	}
}

func TestGroup2PartialFailureRetryAndLegacySnapshotWithoutHash(t *testing.T) {
	// 1) 在文件已恢复、监听尚未恢复时注入失败，验证重试恢复成功。
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
	hashA := ep.l.AccessHash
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
	hashB := ep.l.AccessHash

	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	// 注入一次监听恢复失败：首次 restoreCompleted 自动 undo 回 B 且重置 RestoreStarted，随后重试成功回到 A。
	ep.failRestoreOnce = true
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil {
		t.Fatal("expected restoreCompleted failure when listener restore fails")
	}
	if ep.l.AccessHash != hashB {
		t.Fatalf("expected auto-undo to keep hashB %q, got %q", hashB, ep.l.AccessHash)
	}
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	rolled, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID})
	if err != nil || rolled.State != "rolledBack" || ep.l.AccessHash != hashA {
		t.Fatalf("retry restoreCompleted failed: err=%v rolled=%+v hash=%q", err, rolled, ep.l.AccessHash)
	}

	// 再测 undoRestore 中途写库成功但监听启动失败后的重试：UndoStarted 状态应允许安全重试并完整恢复 B。
	ep.failRestoreOnce = true
	if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected undoRestore to fail on simulated listener restore error")
	}
	if ep.l.AccessHash != hashB || ep.l.State != "failed" {
		t.Fatalf("expected DB hashB persisted with failed listener state, got hash=%q state=%q", ep.l.AccessHash, ep.l.State)
	}
	undoneRetry, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID})
	if err != nil || undoneRetry.CanUndoRestore || ep.l.AccessHash != hashB || ep.l.State != "running" {
		t.Fatalf("undoRestore retry failed: err=%v res=%+v listener=%+v", err, undoneRetry, ep.l)
	}

	// 再次还原回 A，接着测读取不含 ListenerAccessHash 的旧版快照。
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}

	// 2a) 先撤回上次还原，再模拟外部未初始化，restoreCompleted 应按外改拒绝（精确断言错误文案）。
	if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err != nil {
		t.Fatalf("undoRestore failed: %v", err)
	}
	ep.l.Initialized = false
	ep.l.AccessHash = ""
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	if s.LastSwitch != nil {
		s.LastSwitch.ListenerAttempt = true
		s.LastSwitch.ExpectedRevision = ep.l.Revision
		s.LastSwitch.ExpectedAccessHash = ""
		s.LastSwitch.Intent.Desired = ep.l.Settings
		_ = m.save(&s)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "订阅监听已另行修改") {
		t.Fatalf("expected modified listener rejection, got %v", err)
	}

	// 2b) 真正可达的「旧版快照缺少原密钥摘要」：从未初始化恢复完成，before-restore.json 缺 ListenerAccessHash，undoRestore 必须精确拦截。
	home2 := t.TempDir()
	records2 := filepath.Join(t.TempDir(), "records2")
	_ = os.WriteFile(filepath.Join(home2, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep2 := newStandardEndpoint(false, false)
	h2 := codexhistory.NewWithProcessChecks(home2, filepath.Join(t.TempDir(), "history2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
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
	if _, err := m2.Do(t.Context(), Input{Action: "previewRestore", Token: done2.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Do(t.Context(), Input{Action: "restoreCompleted", Token: done2.BatchID}); err != nil {
		t.Fatal(err)
	}
	var beforeRestore accessSnapshot
	snapDir2 := filepath.Join(records2, done2.BatchID)
	if err := codexhistory.ReadPrivateRecord(snapDir2, "before-restore.json", &beforeRestore); err != nil {
		t.Fatal(err)
	}
	beforeRestore.ListenerAccessHash = ""
	if err := codexhistory.WritePrivateRecord(snapDir2, "before-restore.json", &beforeRestore); err != nil {
		t.Fatal(err)
	}
	beforeTOML, _ := os.ReadFile(filepath.Join(home2, "config.toml"))
	if _, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: done2.BatchID}); err == nil || !strings.Contains(err.Error(), "快照缺少原密钥摘要") {
		t.Fatalf("expected legacy missing-hash error on undoRestore, got %v", err)
	}
	afterTOML, _ := os.ReadFile(filepath.Join(home2, "config.toml"))
	if ep2.l.Initialized || string(afterTOML) != string(beforeTOML) {
		t.Fatalf("legacy missing-hash rejection must keep listener uninitialized and config untouched")
	}
}

func TestRound2P1_1_UndoStartedProtectsBackupAcrossRestart(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	hashB := ep.l.AccessHash
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}

	ep.failRestoreOnce = true
	if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected undoRestore to fail on listener start")
	}
	m.Close()

	// 模拟应用重启：新建 Manager 实例，RestoreIncomplete=true 期间绝不允许清理备份、重开预览/执行或手动启动入口。
	m2 := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m2.Close)

	st, err := m2.Do(t.Context(), Input{Action: "status"})
	if err != nil || !st.RestoreIncomplete || !st.CanUndoRestore {
		t.Fatalf("expected RestoreIncomplete=true and CanUndoRestore=true after restart, got err=%v st=%+v", err, st)
	}
	if _, err := m2.Do(t.Context(), Input{Action: "discardBackup", Token: done.BatchID}); err == nil {
		t.Fatal("discardBackup must be rejected while UndoStarted is true")
	}
	if _, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true}); err == nil {
		t.Fatal("preview must be rejected while UndoStarted is true")
	}
	if _, err := m2.Do(t.Context(), Input{Action: "startManualEntry"}); err == nil {
		t.Fatal("startManualEntry must be rejected while UndoStarted is true")
	}

	// 重试 undoRestore 必须成功恢复 B 且清理恢复态。
	retried, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID})
	if err != nil || retried.RestoreIncomplete || retried.CanUndoRestore || ep.l.AccessHash != hashB || ep.l.State != "running" {
		t.Fatalf("undoRestore retry failed: err=%v retried=%+v listener=%+v", err, retried, ep.l)
	}
}

func TestRound3P0_LegacyBeforeSnapshotMixedWithNewRestoreAndExternalC(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	hashB := ep.l.AccessHash

	// 模拟旧批次 before.json：切换前后 Settings 完全一致但缺 ListenerAccessHash，
	// 接着新版本开始 restore（写入了含 B@N 的 before-restore.json，RestoreStarted=true, RestoreDone=false）时进程退出。
	snapDir := filepath.Join(records, done.BatchID)
	var before accessSnapshot
	if err := codexhistory.ReadPrivateRecord(snapDir, "before.json", &before); err != nil {
		t.Fatal(err)
	}
	before.Listener.Settings = ep.l.Settings
	before.ListenerAccessHash = ""
	if err := codexhistory.WritePrivateRecord(snapDir, "before.json", &before); err != nil {
		t.Fatal(err)
	}
	nowSnap := accessSnapshot{
		Files:              before.Files,
		Baselines:          before.Baselines,
		Listener:           ep.l,
		ListenerAccessHash: hashB,
	}
	if err := codexhistory.WritePrivateRecord(snapDir, "before-restore.json", &nowSnap); err != nil {
		t.Fatal(err)
	}
	st, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	st.RestoreStarted = true
	st.RestoreDone = false
	if err := m.save(&st); err != nil {
		t.Fatal(err)
	}
	m.Close()

	// 另一进程同端口轮换到 C（Revision = N+1）。
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.Revision++
	ep.l.AccessHash = hashC
	ep.activeHash = hashC

	// 重启后执行 undoRestore：必须识别外部密钥 C 并拒绝把 B 写回。
	m2 := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m2.Close)
	if _, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected undoRestore to reject external C even when legacy before.json lacked ListenerAccessHash")
	}
	if ep.l.AccessHash != hashC {
		t.Fatalf("external key C %q must remain active, got %q", hashC, ep.l.AccessHash)
	}
}

func TestVerifyListenerForRestoreRejectsLegacySnapshotWithoutAccessHash(t *testing.T) {
	ep := newStandardEndpoint(true, true)
	legacy := &transaction{ListenerAttempt: true, ExpectedRevision: ep.l.Revision, Intent: intent{Desired: ep.l.Settings}}
	if err := verifyListenerForRestore(ep.l, legacy); err == nil || !strings.Contains(err.Error(), "旧快照缺少本批密钥摘要") {
		t.Fatalf("expected legacy snapshot without its key hash to be rejected, got %v", err)
	}
}

func TestRound5P1_1_CompensateRestartAndUndoSnapshotErrStillVerifyURL(t *testing.T) {
	// (a) ListenerAttempt=false 失败补偿：urlA 已落盘但写后核对前进程退出，随后轮换 C，
	// 重启后重试 restore（此时 writtenCount == 0）仍必须基于持久化写入记录核验并拒绝吊销的 urlA。
	t.Run("compensate-restart-verifies-already-written-urlA", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		ep := newStandardEndpoint(true, false) // Enabled=false -> attach-main ListenerAttempt=false
		secretA, hashA, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.AccessHash = hashA
		ep.activeHash = hashA
		urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
		cfgPath := filepath.Join(home, "config.toml")
		origContent := "model_provider = \"openai\"\nopenai_base_url = \"" + urlA + "\"\n"
		_ = os.WriteFile(cfgPath, []byte(origContent), 0o600)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)

		p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
		if err != nil {
			t.Fatal(err)
		}
		done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil {
			t.Fatal(err)
		}
		// 构造“补偿已把 urlA 写回 config.toml，但进程在写后核对和结束批次前退出”的持久状态。
		st, err := m.read()
		if err != nil || st.LastSwitch == nil {
			t.Fatalf("expected LastSwitch, err=%v", err)
		}
		active := *st.LastSwitch
		active.State = "interrupted"
		st.Active = &active
		st.LastSwitch = nil
		if err := m.save(&st); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(cfgPath, []byte(origContent), 0o600) // 模拟补偿首次已写回 urlA
		m.Close()

		// 外部轮换到 C，使 urlA 吊销。
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC

		// 重启后再次恢复：磁盘虽已有 urlA（writtenCount=0），但必须拒绝结束批次！
		mRestart := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(mRestart.Close)
		if _, err := mRestart.Do(t.Context(), Input{Action: "restore", Token: done.BatchID}); err == nil {
			t.Fatal("expected restarted compensate to reject already-written revoked urlA")
		}
		stAfter, err := mRestart.read()
		if err != nil || stAfter.Active == nil {
			t.Fatalf("transaction must stay active/unfinished when revoked urlA is on disk, err=%v st=%+v", err, stAfter)
		}
	})

	// (b) ListenerAttempt=false 的 undoRestore：写后首次 Snapshot 报错时先收回配置并报错；
	// 若模拟崩溃后磁盘已遗留吊销地址且外部轮换 C，重启再次 undoRestore 仍必须拒绝。
	t.Run("undoRestore-snapshot-err-and-retry-verifies-url", func(t *testing.T) {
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

		// 切订阅（此处选已有停用入口且从主端口 attach-subscription 需要 ListenerAttempt=true；
		// 用反向场景：先 attach-main，再 restoreCompleted 回到含 urlA 的 before，再 undoRestore 回到主端口 —
		// 为了让 undoRestore 写回 urlA，构造“before.json 无 urlA、before-restore.json 含 urlA 且 ListenerAttempt=false”）。
		p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
		if err != nil {
			t.Fatal(err)
		}
		done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
			t.Fatal(err)
		}
		// 将 before-restore.json 的文件镜像设为含 urlA、before.json 设为不含 urlA，以测试 undoRestore 写回 urlA 时的 Snapshot 失败与重试。
		snapDir := filepath.Join(records, done.BatchID)
		var beforeSnap, nowSnap accessSnapshot
		if err := codexhistory.ReadPrivateRecord(snapDir, "before.json", &beforeSnap); err != nil {
			t.Fatal(err)
		}
		if err := codexhistory.ReadPrivateRecord(snapDir, "before-restore.json", &nowSnap); err != nil {
			t.Fatal(err)
		}
		beforeSnap.Files[0].Raw = []byte("model_provider = \"openai\"\n")
		nowSnap.Files[0].Raw = []byte("model_provider = \"openai\"\nopenai_base_url = \"" + urlA + "\"\n")
		_ = codexhistory.WritePrivateRecord(snapDir, "before.json", &beforeSnap)
		_ = codexhistory.WritePrivateRecord(snapDir, "before-restore.json", &nowSnap)
		_ = os.WriteFile(cfgPath, beforeSnap.Files[0].Raw, 0o600)

		// 撤回写后回读失败。无用户编辑时收回写入，有并发保存时保留用户现场。
		snapshotErr := errors.New("simulated post-write snapshot failure")
		const userModel = "model = \"user-edited-during-undo\"\n"
		for _, editorSave := range []bool{false, true} {
			snapCalls := 0
			ep.onSnapshot = func() error {
				snapCalls++
				if snapCalls != 2 {
					return nil
				}
				if editorSave {
					raw, err := os.ReadFile(cfgPath)
					if err != nil || !strings.Contains(string(raw), urlA) {
						t.Fatalf("editor must save after the undo write, err=%v", err)
					}
					if err := os.WriteFile(cfgPath, append(raw, userModel...), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				return snapshotErr
			}
			if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); !errors.Is(err, snapshotErr) {
				t.Fatalf("undoRestore must propagate the post-write snapshot error, got %v", err)
			}
			ep.onSnapshot = nil
			st, err := m.read()
			if err != nil || !st.UndoStarted {
				t.Fatalf("undoRestore must retain the recovery lock, err=%v", err)
			}
			raw, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if editorSave && !strings.Contains(string(raw), userModel) {
				t.Fatal("undoRestore rollback lost the concurrent editor save")
			}
			if !editorSave && strings.Contains(string(raw), urlA) {
				t.Fatal("undoRestore must roll back its unchanged write on snapshot failure")
			}
		}

		// 模拟进程崩溃前磁盘已遗留 urlA 且外部轮换为 C：再次调用 undoRestore 仍必须拒绝！
		_ = os.WriteFile(cfgPath, nowSnap.Files[0].Raw, 0o600)
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC
		if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
			t.Fatal("expected retry undoRestore to reject revoked urlA already on disk")
		}
	})
}

func TestRound5P1_4_Head410fe00LegacyMaintainedBaselineUpgrade(t *testing.T) {
	// 固化一份 HEAD 410fe00 上执行 attach-main(8010) -> maintain(8011) -> detach 后实际落盘的 TOML 与基线：
	// 旧版 maintain 的 detach=true 删掉了 base_url 与 model_catalog_url 记录，仅保留其余 5 个受管字段。
	buildLegacyFixture := func(t *testing.T, tomlBody string) (string, *Manager) {
		t.Helper()
		home := t.TempDir()
		realHome, _ := filepath.EvalSymlinks(home)
		cfgPath := filepath.Join(realHome, "config.toml")
		if err := os.WriteFile(cfgPath, []byte(tomlBody), 0o600); err != nil {
			t.Fatal(err)
		}
		ep := newStandardEndpoint(false, false)
		ep.mainPort = 8011
		h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
		t.Cleanup(m.Close)

		tbl := []string{"model_providers", ManagedProvider}
		legacyFields := []ConfigFieldRecord{
			{Path: configFieldPath(tbl, "name"), Before: ConfigFieldValue{}, After: configScalar("OpenAI").saved(configFieldPath(tbl, "name"), false)},
			{Path: configFieldPath(tbl, "wire_api"), Before: ConfigFieldValue{}, After: configScalar("responses").saved(configFieldPath(tbl, "wire_api"), false)},
			{Path: configFieldPath(tbl, "requires_openai_auth"), Before: ConfigFieldValue{}, After: configScalar(true).saved(configFieldPath(tbl, "requires_openai_auth"), false)},
			{Path: configFieldPath(tbl, "supports_websockets"), Before: ConfigFieldValue{}, After: configScalar(false).saved(configFieldPath(tbl, "supports_websockets"), false)},
			{Path: configFieldPath(tbl, "stream_max_retries"), Before: ConfigFieldValue{}, After: configScalar(int64(20)).saved(configFieldPath(tbl, "stream_max_retries"), false)},
		}
		st := state{Baselines: map[string]*ConfigBaseline{
			baselineKey(realHome, ""): {
				Home:     realHome,
				Attached: false,
				Files: []ConfigBaselineFile{{
					LogicalPath:        cfgPath,
					Path:               cfgPath,
					ProviderRegistered: true,
					ProviderName:       ManagedProvider,
					Fields:             legacyFields,
				}},
			},
		}}
		if err := m.save(&st); err != nil {
			t.Fatal(err)
		}
		return cfgPath, m
	}

	validLegacyTOML := "[model_providers.sinuoo]\n" +
		"name = \"OpenAI\"\n" +
		"base_url = \"http://127.0.0.1:8011/v1\"\n" +
		"wire_api = \"responses\"\n" +
		"requires_openai_auth = true\n" +
		"supports_websockets = false\n" +
		"stream_max_retries = 20\n" +
		"model_catalog_url = \"http://127.0.0.1:8011/v1/models\"\n"

	// 正向：状态检查、标准主端口预览与标准订阅预览均应 0 冲突通过。
	_, mValid := buildLegacyFixture(t, validLegacyTOML)
	if st, err := mValid.Do(t.Context(), Input{Action: "status"}); err != nil || len(st.StandardConflicts) != 0 {
		t.Fatalf("legacy maintained baseline status must have 0 conflicts, err=%v conflicts=%+v", err, st.StandardConflicts)
	}
	for _, op := range []string{"attach-main", "attach-subscription"} {
		prev, err := mValid.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true})
		if err != nil || len(prev.StandardConflicts) != 0 || len(prev.Issues) != 0 {
			t.Fatalf("legacy maintained baseline preview %s must succeed without conflicts, err=%v prev=%+v", op, err, prev)
		}
		_, _ = mValid.Do(t.Context(), Input{Action: "cancel", Token: prev.Token})
	}

	// 反向：第三方 URL（含另一回环端口）、新增令牌、额外键仍必须全部拦住。
	for _, neg := range []struct {
		name string
		toml string
	}{
		{name: "外部base_url", toml: strings.Replace(validLegacyTOML, "http://127.0.0.1:8011/v1", "https://relay.example.com/v1", 2)},
		{name: "其他回环端口", toml: strings.ReplaceAll(validLegacyTOML, ":8011/", ":9123/")},
		{name: "同端口的另一回环地址", toml: strings.ReplaceAll(validLegacyTOML, "127.0.0.1:8011", "127.0.0.2:8011")},
		{name: "用户新增令牌", toml: validLegacyTOML + "experimental_bearer_token = \"user-secret\"\n"},
		{name: "额外未知键", toml: validLegacyTOML + "env_key = \"CUSTOM_KEY\"\n"},
	} {
		t.Run(neg.name, func(t *testing.T) {
			_, mNeg := buildLegacyFixture(t, neg.toml)
			if st, err := mNeg.Do(t.Context(), Input{Action: "status"}); err != nil || len(st.StandardConflicts) == 0 {
				t.Errorf("%s must still be blocked on status, err=%v conflicts=%d", neg.name, err, len(st.StandardConflicts))
			}
			for _, op := range []string{"attach-main", "attach-subscription"} {
				if prev, err := mNeg.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true}); err != nil || len(prev.StandardConflicts) == 0 {
					t.Errorf("%s must still be blocked on preview %s, err=%v conflicts=%d", neg.name, op, err, len(prev.StandardConflicts))
				}
			}
		})
	}
}
