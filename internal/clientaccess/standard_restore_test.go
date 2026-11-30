package clientaccess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"sinuo/internal/codexhistory"
	"sinuo/internal/service"
)

func TestGroup1RestoreAndUndoRejectExternallyRotatedSecret(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	dbFile, _ := newStandardHistoryFixture(t, home, "model_provider = \"openai\"\n", []struct{ id, provider string }{{id: "t1", provider: "openai"}})

	ep := newStandardEndpoint(true, false)
	hashA := ep.l.AccessHash
	h := codexhistory.NewWithProcessChecks(home, historyRoot, nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	// 1) A -> 标准接入轮换 B -> 外部轮换 C -> restoreCompleted 必须报冲突且不覆盖 C、不改配置。
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || !p.AutoRotatedSecret {
		t.Fatalf("preview failed: err=%v p=%+v", err, p)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil || done.State != "complete" {
		t.Fatalf("execute failed: err=%v done=%+v", err, done)
	}
	hashB := ep.l.AccessHash
	cfgAfterEnroll, _ := os.ReadFile(filepath.Join(home, "config.toml"))

	// 用户单独轮换为 C
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.AccessHash = hashC
	ep.activeHash = hashC
	ep.l.Revision++

	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected previewRestore conflict after external secret rotation")
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil {
		t.Fatal("expected restoreCompleted conflict after external secret rotation")
	}
	if ep.l.AccessHash != hashC {
		t.Fatalf("external secret C must remain active, got %q (A=%q B=%q)", ep.l.AccessHash, hashA, hashB)
	}
	cfgNow, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	if string(cfgNow) != string(cfgAfterEnroll) {
		t.Fatalf("config.toml must stay unchanged on restore conflict")
	}
	assertThreadProviders(t, dbFile, map[string]string{"t1": "openai"})

	// 2) 未发生外部轮换时先正常还原为 A，再由用户外部轮换为 C，随后 undoRestore 必须报冲突且保留 C。
	home2 := t.TempDir()
	records2 := filepath.Join(t.TempDir(), "records2")
	dbFile2, _ := newStandardHistoryFixture(t, home2, "model_provider = \"openai\"\n", []struct{ id, provider string }{{id: "t2", provider: "openai"}})
	ep2 := newStandardEndpoint(true, false)
	hashA2 := ep2.l.AccessHash
	h2 := codexhistory.NewWithProcessChecks(home2, filepath.Join(t.TempDir(), "history2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), records2, ep2, h2, nil)
	t.Cleanup(m2.Close)

	p2, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done2, err := m2.Do(t.Context(), Input{Action: "execute", Token: p2.Token})
	if err != nil || done2.State != "complete" {
		t.Fatalf("execute2 failed: %v %+v", err, done2)
	}
	if _, err := m2.Do(t.Context(), Input{Action: "previewRestore", Token: done2.BatchID}); err != nil {
		t.Fatalf("previewRestore failed: %v", err)
	}
	rolled, err := m2.Do(t.Context(), Input{Action: "restoreCompleted", Token: done2.BatchID})
	if err != nil || rolled.State != "rolledBack" || ep2.l.AccessHash != hashA2 {
		t.Fatalf("restoreCompleted failed: err=%v rolled=%+v hash=%q", err, rolled, ep2.l.AccessHash)
	}
	cfgAfterRestore, _ := os.ReadFile(filepath.Join(home2, "config.toml"))

	_, hashC2, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	ep2.l.AccessHash = hashC2
	ep2.activeHash = hashC2
	ep2.l.Revision++

	if _, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: done2.BatchID}); err == nil {
		t.Fatal("expected undoRestore conflict after post-restore external secret rotation")
	}
	if ep2.l.AccessHash != hashC2 {
		t.Fatalf("expected C2 preserved on undoRestore conflict, got %q", ep2.l.AccessHash)
	}
	cfgAfterUndoAttempt, _ := os.ReadFile(filepath.Join(home2, "config.toml"))
	if string(cfgAfterUndoAttempt) != string(cfgAfterRestore) {
		t.Fatal("config.toml must remain untouched when undoRestore rejects external rotation")
	}
	assertThreadProviders(t, dbFile2, map[string]string{"t2": "openai"})
}

func TestRound2P0_UndoRestoreRejectsExternalRotationBeforeClosingSnapshot(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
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
	urlB := done.AccessURL
	if urlB == "" {
		t.Fatal("expected non-empty AccessURL after attach-subscription execute")
	}
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}

	// Restore 刚把库写回 B，紧接着尚未结束 undoRestore 读取最终 Snapshot 前，另一写者外部轮换到 C。
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.afterRestore = func() {
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC
	}
	if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected undoRestore to fail when listener rotated to C before closing snapshot")
	}
	if ep.l.AccessHash != hashC || ep.activeHash != hashC {
		t.Fatalf("expected external key C %q preserved, got %q", hashC, ep.l.AccessHash)
	}
	if cfgAfterUndoErr, rerr := os.ReadFile(filepath.Join(home, "config.toml")); rerr != nil {
		t.Fatal(rerr)
	} else if strings.Contains(string(cfgAfterUndoErr), urlB) || strings.Contains(string(cfgAfterUndoErr), "openai_base_url") {
		t.Fatalf("rollbackUndoConfigs must revoke urlB %q after undoRestore failure, got %q", urlB, string(cfgAfterUndoErr))
	}
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	if !s.UndoStarted || !s.RestoreStarted || s.LastSwitch.ExpectedAccessHash != hashB {
		t.Fatalf("expected recovery state preserved without adopting C, state=%+v expectedHash=%q", s, s.LastSwitch.ExpectedAccessHash)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil {
		t.Fatal("restoreCompleted must remain blocked and must NOT resurrect A")
	}
	if ep.l.AccessHash != hashC {
		t.Fatalf("key C %q must stay active, got %q", hashC, ep.l.AccessHash)
	}

	// P1-5: 重启后执行 keepRestoreCurrent，保留当前 C 与现场配置，解除恢复中门禁且不重新启用 B。
	mRestart := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(mRestart.Close)
	kept, err := mRestart.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: done.BatchID})
	if err != nil || kept.RestoreIncomplete || kept.CanUndoRestore || ep.l.AccessHash != hashC {
		t.Fatalf("keepRestoreCurrent failed: err=%v kept=%+v hash=%q", err, kept, ep.l.AccessHash)
	}
	if _, err := os.Stat(filepath.Join(records, done.BatchID, "before.json")); err != nil {
		t.Fatalf("keepRestoreCurrent must preserve backup dir, got %v", err)
	}
	if prevAfter, perr := mRestart.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true}); perr != nil {
		t.Fatalf("expected preview unblocked after keepRestoreCurrent, got %v", perr)
	} else {
		_, _ = mRestart.Do(t.Context(), Input{Action: "cancel", Token: prevAfter.Token})
	}
	if ep.l.AccessHash != hashC {
		t.Fatalf("old secret B must NOT be reactivated; expected C %q, got %q", hashC, ep.l.AccessHash)
	}
	if cfgAfterKeep, rerr := os.ReadFile(filepath.Join(home, "config.toml")); rerr != nil {
		t.Fatal(rerr)
	} else if strings.Contains(string(cfgAfterKeep), urlB) || strings.Contains(string(cfgAfterKeep), "openai_base_url") {
		t.Fatalf("keepRestoreCurrent must leave urlB %q absent from config.toml, got %q", urlB, string(cfgAfterKeep))
	}
}

func TestRound2P0_RestoreCompletedFailsOnBeforeRestoreReadError(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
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
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}

	injectedOnce := false
	m.readRecord = func(dir, name string, dst any) error {
		if name == "before-restore.json" && !injectedOnce {
			if _, ok := dst.(*accessSnapshot); ok {
				injectedOnce = true
				return errors.New("simulated read error on before-restore.json")
			}
		}
		return codexhistory.ReadPrivateRecord(dir, name, dst)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "simulated read error on before-restore.json") {
		t.Fatalf("expected restoreCompleted to fail on before-restore.json read error, got %v", err)
	}
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	if s.RestoreDone {
		t.Fatalf("RestoreDone must remain false when before-restore.json could not be updated")
	}
}

func TestRound2P1_2_RestoreRefusesRevokedURLWhenListenerAttemptFalse(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	ep := newStandardEndpoint(true, false) // Initialized=true, Enabled=false
	secretA, hashA, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.AccessHash = hashA
	ep.activeHash = hashA
	urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
	cfgPath := filepath.Join(home, "config.toml")
	initialTOML := "model_provider = \"openai\"\nopenai_base_url = \"" + urlA + "\"\n"
	dbFile, _ := newStandardHistoryFixture(t, home, initialTOML, []struct{ id, provider string }{
		{id: "t-stopped-main", provider: "openai"},
	})

	h := codexhistory.NewWithProcessChecks(home, historyRoot, nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	// 从已停用入口切到主端口：只移除 openai_base_url，不修改监听（ListenerAttempt == false）。
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	mainTOML, _ := os.ReadFile(cfgPath)

	// 随后用户外部轮换了订阅密钥 A -> C，此时还原（previewRestore & restoreCompleted）绝不能把已吊销的 urlA 写回配置。
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.Revision++
	ep.l.AccessHash = hashC
	ep.activeHash = hashC

	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "已失效或密钥已轮换") {
		t.Fatalf("expected previewRestore to reject writing revoked subscription URL back, got %v", err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "已失效或密钥已轮换") {
		t.Fatalf("expected restoreCompleted to reject writing revoked subscription URL back, got %v", err)
	}
	afterCfg, _ := os.ReadFile(cfgPath)
	if string(afterCfg) != string(mainTOML) {
		t.Fatalf("config.toml must remain untouched, got %q", string(afterCfg))
	}
	assertThreadProviders(t, dbFile, map[string]string{"t-stopped-main": ManagedProvider})
	if ep.l.AccessHash != hashC {
		t.Fatalf("key C must stay intact, got %q", ep.l.AccessHash)
	}
}

func TestRound4P1_1_KeepRestoreCurrentWithRealHistoryBeforeAndAfterWrite(t *testing.T) {
	for _, tc := range []struct {
		name             string
		interruptAtState string // "restoring" 或 "rolledBack"
	}{
		{name: "历史还原中途restoring中断", interruptAtState: "restoring"},
		{name: "历史已写完rolledBack且配置残余吊销urlB", interruptAtState: "rolledBack"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			records := filepath.Join(t.TempDir(), "records")
			historyRoot := filepath.Join(t.TempDir(), "history")
			dbFile, _ := newStandardHistoryFixture(t, home, "model_provider = \"openai\"\n", []struct{ id, provider string }{
				{id: "t-keep-1", provider: "sinuoo"},
			})
			cfgPath := filepath.Join(home, "config.toml")
			ep := newStandardEndpoint(true, false)
			h := codexhistory.NewWithProcessChecks(home, historyRoot, nil, func(context.Context, []codexhistory.Store) error { return nil })
			m := NewManager(t.Context(), records, ep, h, nil)

			p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
			if err != nil {
				t.Fatal(err)
			}
			done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
			if err != nil || done.AccessURL == "" {
				t.Fatalf("execute failed: err=%v done=%+v", err, done)
			}
			urlB := done.AccessURL
			assertThreadProviders(t, dbFile, map[string]string{"t-keep-1": "openai"})

			if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
				t.Fatal(err)
			}

			// 构造历史批次中断状态与配置/监听状态。
			progressPath := filepath.Join(historyRoot, done.BatchID, "progress.json")
			rawProg, err := os.ReadFile(progressPath)
			if err != nil {
				t.Fatal(err)
			}
			if tc.interruptAtState == "restoring" {
				// 模拟进程在历史日志刚进入 restoring 时退出，同时客户端侧 RestoreStarted=true, RestoreDone=false。
				updated := strings.Replace(string(rawProg), `"state":"rolledBack"`, `"state":"restoring"`, 1)
				if updated == string(rawProg) {
					t.Fatalf("failed to rewrite progress state to restoring: %s", string(rawProg))
				}
				if err := os.WriteFile(progressPath, []byte(updated), 0o600); err != nil {
					t.Fatal(err)
				}
				st, _ := m.read()
				st.RestoreStarted = true
				st.RestoreDone = false
				st.RestoreHistory = true
				if err := m.save(&st); err != nil {
					t.Fatal(err)
				}
			} else {
				// 历史已完成 rolledBack，但 undoRestore 写回含 urlB 的配置后崩溃、未及收回且外部已轮换为 C。
				if err := os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\nopenai_base_url = \""+urlB+"\"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				st, _ := m.read()
				st.RestoreStarted = true
				st.RestoreDone = true
				st.UndoStarted = true
				if err := m.save(&st); err != nil {
					t.Fatal(err)
				}
			}
			m.Close()

			// 外部轮换到 C。
			_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
			ep.l.Revision++
			ep.l.AccessHash = hashC
			ep.activeHash = hashC

			// 重启后调用 keepRestoreCurrent：必须自动收尾 restoring 历史并清理残留吊销 urlB，
			// 且之后真实发起的新切换（attach-main）必须能实际执行成功！
			mRestart := NewManager(t.Context(), records, ep, h, nil)
			t.Cleanup(mRestart.Close)
			kept, err := mRestart.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: done.BatchID})
			if err != nil || kept.RestoreIncomplete || kept.CanUndoRestore {
				t.Fatalf("keepRestoreCurrent failed: err=%v kept=%+v", err, kept)
			}
			if tc.interruptAtState == "rolledBack" {
				gotCfg, _ := os.ReadFile(cfgPath)
				if strings.Contains(string(gotCfg), urlB) {
					t.Fatalf("keepRestoreCurrent must clean revoked urlB %q from config.toml, got %q", urlB, string(gotCfg))
				}
			}
			// 验证历史层已收尾：发起真实 attach-main 切换能够实际完成。
			pNext, err := mRestart.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
			if err != nil || len(pNext.Issues) != 0 {
				t.Fatalf("next preview after keepRestoreCurrent failed: err=%v p=%+v", err, pNext)
			}
			dNext, err := mRestart.Do(t.Context(), Input{Action: "execute", Token: pNext.Token})
			if err != nil || dNext.State != "complete" {
				t.Fatalf("next execute after keepRestoreCurrent must succeed, err=%v res=%+v", err, dNext)
			}
			assertThreadProviders(t, dbFile, map[string]string{"t-keep-1": ManagedProvider})
			if ep.l.AccessHash != hashC {
				t.Fatalf("external key C must remain active, got %q", ep.l.AccessHash)
			}
		})
	}
}

func TestRound5P1_2_KeepRestoreCurrentEvidenceAndFieldPreservation(t *testing.T) {
	setupIncomplete := func(t *testing.T) (string, string, *standardEndpoint, *Manager, string, string) {
		t.Helper()
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		cfgPath := filepath.Join(home, "config.toml")
		_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\n"), 0o600)
		ep := newStandardEndpoint(true, false)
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
		urlB := done.AccessURL
		// 模拟用户在接入后、创建还原快照前新增了自定义字段。
		raw, _ := os.ReadFile(cfgPath)
		withUserField := string(raw) + "model = \"gpt-5-user-custom\"\n"
		_ = os.WriteFile(cfgPath, []byte(withUserField), 0o600)

		if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
			t.Fatal(err)
		}
		// 模拟撤回写盘后现场留着含 urlB + 用户新增字段的文件，同时处于 UndoStarted。
		_ = os.WriteFile(cfgPath, []byte(withUserField), 0o600)
		st, _ := m.read()
		st.RestoreStarted = true
		st.RestoreDone = true
		st.UndoStarted = true
		_ = m.save(&st)
		return cfgPath, records, ep, m, done.BatchID, urlB
	}

	// (a) 快照读失败时不得解除恢复门禁。
	t.Run("snapshot-read-error-keeps-lock", func(t *testing.T) {
		_, records, ep, m, batchID, _ := setupIncomplete(t)
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC
		_ = os.Remove(filepath.Join(records, batchID, "before-restore.json"))

		if _, err := m.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: batchID}); err == nil {
			t.Fatal("expected keepRestoreCurrent to fail when before-restore.json cannot be read")
		}
		st, _ := m.read()
		if !st.restoreIncomplete() {
			t.Fatal("restoreIncomplete must remain true on snapshot read error")
		}
	})

	// (b) 校验服务临时失败时不得把有效地址当吊销，且保持门禁。
	t.Run("verify-service-error-keeps-valid-url-and-lock", func(t *testing.T) {
		cfgPath, _, ep, m, batchID, urlB := setupIncomplete(t)
		ep.optionsErr = errors.New("temporary subscription options outage")
		if _, err := m.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: batchID}); err == nil {
			t.Fatal("expected keepRestoreCurrent to fail when verification service errors")
		}
		ep.optionsErr = nil
		got, _ := os.ReadFile(cfgPath)
		if !strings.Contains(string(got), urlB) {
			t.Fatalf("valid urlB %q must remain untouched when options service errors, got %q", urlB, string(got))
		}
		st, _ := m.read()
		if !st.restoreIncomplete() {
			t.Fatal("restoreIncomplete must remain true when verification service errors")
		}
	})

	// (c) 确认 urlB 已吊销时，仅精确清理 openai_base_url 字段，保留用户新增字段 model = "gpt-5-user-custom" 并解除门禁。
	t.Run("confirmed-revoked-cleans-url-only-preserving-user-fields", func(t *testing.T) {
		cfgPath, _, ep, m, batchID, urlB := setupIncomplete(t)
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC

		kept, err := m.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: batchID})
		if err != nil || kept.RestoreIncomplete {
			t.Fatalf("keepRestoreCurrent failed: err=%v kept=%+v", err, kept)
		}
		got, _ := os.ReadFile(cfgPath)
		if strings.Contains(string(got), urlB) || strings.Contains(string(got), "openai_base_url") {
			t.Fatalf("revoked urlB must be removed, got %q", string(got))
		}
		if !strings.Contains(string(got), `model = "gpt-5-user-custom"`) {
			t.Fatalf("unrelated user field must be preserved, got %q", string(got))
		}
	})

	t.Run("matching-enrolled-config-stays-managed", func(t *testing.T) {
		cfgPath, records, ep, m, batchID, urlB := setupIncomplete(t)
		var beforeRestore accessSnapshot
		if err := codexhistory.ReadPrivateRecord(filepath.Join(records, batchID), "before-restore.json", &beforeRestore); err != nil {
			t.Fatal(err)
		}
		// 此处模拟撤回已经恢复配置和 B，只差最后的状态提交。
		ep.l = beforeRestore.Listener
		ep.l.AccessHash = beforeRestore.ListenerAccessHash
		ep.activeHash = beforeRestore.ListenerAccessHash
		kept, err := m.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: batchID})
		if err != nil || kept.RestoreIncomplete || !kept.Managed {
			t.Fatalf("kept enrolled config must stay managed, managed=%v locked=%v err=%v", kept.Managed, kept.RestoreIncomplete, err)
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil || !strings.Contains(string(raw), urlB) {
			t.Fatalf("keep must preserve the still-valid enrolled address, err=%v", err)
		}
	})
}

func TestKeepCurrentAfterInterruptedForwardRestoreRemovesRevokedURL(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(true, false)
	secretA, hashA, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.AccessHash, ep.activeHash = hashA, hashA
	urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
	cfgPath := filepath.Join(home, "config.toml")
	writeConfig := func(content string) {
		t.Helper()
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	readConfig := func() string {
		t.Helper()
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	original := "model_provider = \"openai\"\nopenai_base_url = \"" + urlA + "\"\n"
	writeConfig(original)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil || done.State != "complete" {
		t.Fatalf("attach-main failed: %v state=%s", err, done.State)
	}
	if strings.Contains(readConfig(), "openai_base_url") {
		t.Fatal("main-port image should not contain a subscription address")
	}

	postWrite := make(chan bool, 1)
	ep.onSnapshot = func() error {
		raw, err := os.ReadFile(cfgPath)
		if err == nil && string(raw) == original {
			postWrite <- true
			runtime.Goexit()
		}
		return err
	}
	finished := make(chan error, 1)
	go func() {
		defer close(finished)
		_, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID})
		finished <- err
	}()
	if err, returned := <-finished; returned {
		t.Fatalf("restore returned before the simulated exit: %v", err)
	}
	if len(postWrite) != 1 {
		t.Fatal("restore quit without reaching its post-write read")
	}
	ep.onSnapshot = nil
	st, err := m.read()
	if err != nil || !st.RestoreStarted || st.RestoreDone || st.UndoStarted {
		t.Fatalf("expected persisted forward restore in flight, err=%v", err)
	}
	var beforeRestore accessSnapshot
	if err := codexhistory.ReadPrivateRecord(filepath.Join(records, done.BatchID), "before-restore.json", &beforeRestore); err != nil {
		t.Fatal(err)
	}
	for _, image := range beforeRestore.Files {
		if image.Path == cfgPath && strings.Contains(string(image.Raw), "openai_base_url") {
			t.Fatal("before-restore image unexpectedly has a subscription address")
		}
	}
	m.Close()

	const model = "model = \"review-user-model\"\n"
	writeConfig(original + model)
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.Revision++
	ep.l.AccessHash, ep.activeHash = hashC, hashC
	mRestart := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(mRestart.Close)
	kept, err := mRestart.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: done.BatchID})
	if err != nil || kept.RestoreIncomplete {
		t.Fatalf("keepRestoreCurrent did not unlock: err=%v", err)
	}
	if kept.Managed || kept.CurrentProvider != "openai" {
		t.Errorf("kept pre-switch config must be unmanaged, managed=%v provider=%s", kept.Managed, kept.CurrentProvider)
	}
	after := readConfig()
	if !strings.Contains(after, model) {
		t.Error("keepRestoreCurrent removed unrelated model field")
	}
	if strings.Contains(after, urlA) {
		t.Error("keepRestoreCurrent unlocked but left the revoked URL written by forward restore")
	}

	mRestart.Close()
	afterRestart := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(afterRestart.Close)
	status, err := afterRestart.Do(t.Context(), Input{Action: "status"})
	if err != nil || status.Managed || status.RestoreIncomplete {
		t.Errorf("kept pre-switch config must remain unmanaged after restart, managed=%v locked=%v err=%v", status.Managed, status.RestoreIncomplete, err)
	}
	next, err := afterRestart.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || next.State != "preview" || len(next.Issues) != 0 || len(next.StandardConflicts) != 0 {
		t.Errorf("standard attach must be ready after restart, state=%s issues=%v conflicts=%d err=%v", next.State, next.Issues, len(next.StandardConflicts), err)
	}
}

func TestFailedForwardRestorePreservesConcurrentConfigSave(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit bool
	}{
		{name: "automatically-undo-own-write"},
		{name: "preserve-editor-save", edit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, records := t.TempDir(), filepath.Join(t.TempDir(), "records")
			path := filepath.Join(home, "config.toml")
			const before = "model_provider = \"openai\"\n"
			const edit = "model = \"user-saved-during-restore\"\n"
			if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
			ep := newStandardEndpoint(true, false)
			h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
			m := NewManager(t.Context(), records, ep, h, nil)
			t.Cleanup(m.Close)
			preview, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
			if err != nil || preview.State != "preview" || len(preview.Issues) != 0 {
				t.Fatalf("preview failed: state=%s err=%v issues=%v", preview.State, err, preview.Issues)
			}
			batch, err := m.Do(t.Context(), Input{Action: "execute", Token: preview.Token})
			if err != nil || batch.State != "complete" {
				t.Fatalf("attach failed: state=%s err=%v", batch.State, err)
			}
			installed, err := os.ReadFile(path)
			if err != nil || string(installed) == before {
				t.Fatalf("attach must write config before the test restore, err=%v", err)
			}

			snapshotErr := errors.New("forward restore post-write snapshot failed")
			ep.onSnapshot = func() error {
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(raw) != before {
					return nil
				}
				ep.onSnapshot = nil
				if tc.edit {
					if err := os.WriteFile(path, []byte(before+edit), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				return snapshotErr
			}
			if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: batch.BatchID}); !errors.Is(err, snapshotErr) {
				t.Fatalf("restore must surface the original snapshot error, got %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := string(installed)
			if tc.edit {
				want = before + edit
			}
			if string(got) != want {
				t.Errorf("config after automatic undo = %q, want %q", got, want)
			}
			m.Close()
			restarted := NewManager(t.Context(), records, ep, h, nil)
			t.Cleanup(restarted.Close)
			status, err := restarted.Do(t.Context(), Input{Action: "status"})
			if err != nil || status.RestoreIncomplete != tc.edit {
				t.Fatalf("recovery lock after restart = %v, want %v, err=%v", status.RestoreIncomplete, tc.edit, err)
			}
		})
	}
}
