package codexhistory

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// 升级前延后的旧名切换不能继续执行，否则会再写入不等长的 provider；调用方据此按现用名重新预览。
// 用真实预览只改目标，确保拦截来自旧名检查，而不是范围复核。
func TestRecheckLegacyTargetRequiresNewPreview(t *testing.T) {
	f := historySetup(t)
	p, err := f.PreviewLinked(t.Context(), "", ManagedProvider, nil)
	if err != nil || p.Fingerprint == "" {
		t.Fatal("现用名预览失败", err)
	}
	if _, err := f.RecheckLinked(t.Context(), p); err != nil {
		t.Fatal("未改动的预览复核应通过", err)
	}
	for _, target := range LegacyManagedProviders {
		legacy := p
		legacy.Target = target
		if _, err := f.RecheckLinked(t.Context(), legacy); !errors.Is(err, ErrLinkedPreviewChanged) {
			t.Fatal(target, err)
		}
	}
}

// offsetLog 生成一份行尾不带预留空格的日志：首行、设置记录、分叉记录各带一个 provider，
// 正文里出现的 provider 字样不属于记录，不应改写。
func offsetLog(id, provider string, turns int) []byte {
	raw := fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q,\"model_provider\":%q,\"history_mode\":\"paginated\"}}\n", id, provider)
	return append([]byte(raw), offsetTurns(provider, turns)...)
}

func offsetTurns(provider string, turns int) []byte {
	turn := fmt.Sprintf("{\"type\":\"event_msg\",\"payload\":{\"type\":\"thread_settings_applied\",\"thread_settings\":{\"model_provider_id\":%q}}}\n"+
		"{\"type\":\"response_item\",\"payload\":{\"text\":\"正文提到 openai 和 sinuoo\"}}\r\n"+
		"{\"type\":\"session_meta\",\"payload\":{\"id\":\"fork\",\"model_provider\":%q}}\n", provider, provider)
	return bytes.Repeat([]byte(turn), turns)
}

func lineStarts(data []byte) []int {
	starts := []int{0}
	for i, b := range data {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// 偏移库按行首字节位置索引会话，行首一动旧会话就错位。
// openai 与现用名来回切换必须原位改写，包括 Codex 在现用名下新写的、行尾没有预留空格的记录。
func TestSwitchingManagedProviderKeepsLineOffsets(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		t.Run(fmt.Sprint(compressed), func(t *testing.T) {
			f := historySetup(t)
			ctx := t.Context()
			suffix := ".jsonl"
			encode := func(b []byte) []byte { return b }
			if compressed {
				suffix += ".zst"
				encode = func(b []byte) []byte { return compressTestRollout(t, b) }
			}
			config := filepath.Join(f.home, "cycle.config.toml")
			writeConfig := func(provider string) {
				t.Helper()
				if err := os.WriteFile(config, []byte("model_provider = '"+provider+"'\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			read := func(path string) []byte {
				t.Helper()
				var plain []byte
				err := withLogReader(ctx, path, compressed, func(r *bufio.Reader) (e error) {
					plain, e = io.ReadAll(r)
					return e
				})
				if err != nil {
					t.Fatal(err)
				}
				return plain
			}
			logs := map[string]int{} // 路径 -> 当前回合数
			add := func(id, provider string) {
				t.Helper()
				path := writeTestRollout(t, f.home, "sessions/"+id+suffix, encode(offsetLog(id, provider, 1)), time.Hour)
				execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES(?,?,?)", id, provider, path)
				logs[path] = 1
			}
			switchTo := func(target string) {
				t.Helper()
				before := map[string][]int{}
				for path := range logs {
					before[path] = lineStarts(read(path))
				}
				p, err := f.PreviewLinked(ctx, "cycle", target, nil)
				if err != nil || p.Report.ExcludedIDs != 0 || p.Report.Logs.Update != len(logs) ||
					p.Report.Logs.GrownFiles != 0 || p.Report.Logs.GrowthBytes != 0 || p.Report.Logs.RiskyRecords != 0 {
					t.Fatalf("切到 %s 的预览应全部等长改写: %+v，错误: %v", target, p.Report.Logs, err)
				}
				id := uuid.NewString()
				if r, err := f.ExecuteLinked(ctx, id, p); err != nil || r.State != "complete" {
					t.Fatalf("切到 %s: %s %s，错误: %v", target, r.State, r.Message, err)
				}
				writeConfig(target)
				if err := f.FinalizeLinked(ctx, id); err != nil {
					t.Fatal(err)
				}
				for path, turns := range logs {
					got := read(path)
					if !slices.Equal(lineStarts(got), before[path]) {
						t.Fatalf("切到 %s 后行首位置变化 %s", target, filepath.Base(path))
					}
					id := filepath.Base(path[:len(path)-len(suffix)])
					if !bytes.Equal(got, offsetLog(id, target, turns)) {
						t.Fatalf("切到 %s 后 provider 记录或正文不符 %s", target, filepath.Base(path))
					}
				}
			}

			writeConfig(SubscriptionProvider)
			add("old", SubscriptionProvider)
			switchTo(ManagedProvider)

			// Codex 在现用名下继续旧会话、新开会话，写入的记录都不带行尾空格。
			for path := range logs {
				fh, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = fh.Write(encode(offsetTurns(ManagedProvider, 2)))
				if err = errors.Join(err, fh.Close()); err != nil {
					t.Fatal(err)
				}
				logs[path] += 2
			}
			add("new", ManagedProvider)

			switchTo(SubscriptionProvider)
			switchTo(ManagedProvider)
		})
	}
}
