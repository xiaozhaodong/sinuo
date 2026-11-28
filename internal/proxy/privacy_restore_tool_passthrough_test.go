package proxy

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"sinuo/internal/store"
)

const cleanClaudeStreamRequest = `{"model":"claude-test","messages":[{"role":"user","content":"hello"}],"stream":true}`

func claudeToolStream(reason string, closed bool, pieces ...string) string {
	event := func(name, data string) string { return "event: " + name + "\ndata: " + data + "\n\n" }
	var wire strings.Builder
	wire.WriteString(event("message_start", `{"type":"message_start","message":{"model":"claude-test","content":[],"usage":{"input_tokens":2}}}`))
	wire.WriteString(event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool-a","name":"Bash","input":{}}}`))
	for _, piece := range pieces {
		wire.WriteString(event("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":%q}}`, piece)))
	}
	if closed {
		wire.WriteString(event("content_block_stop", `{"type":"content_block_stop","index":0}`))
	}
	wire.WriteString(event("message_delta", fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":7}}`, reason)))
	wire.WriteString(event("message_stop", `{"type":"message_stop"}`))
	return wire.String()
}

// 没有占位符的工具调用不由回填器判断是否完整：开启回填后的交付和结算与关闭回填一致。
func TestToolWithoutPlaceholderMatchesRestoreDisabled(t *testing.T) {
	type outcome struct {
		code                 int
		body, status, reason string
	}
	for _, tc := range []struct{ name, wire, restore string }{
		{"参数被截断后块结束", claudeToolStream("tool_use", true, `{"command":"echo unfinished`), "completed"},
		{"达到输出上限且块正常结束", claudeToolStream("max_tokens", true, `{"command":"echo unfinished`), "completed"},
		{"只有空增量", claudeToolStream("tool_use", true, ""), "completed"},
		{"重复键", claudeToolStream("tool_use", true, `{"a":1,`, `"a":2}`), "completed"},
		{"多出右花括号", claudeToolStream("tool_use", true, `{"a":1}`, `}`), "completed"},
		{"非法转义", claudeToolStream("tool_use", true, `{"a":"x\q`, `y"}`), "completed"},
		// 流完整性判定认为这条流缺少块结束事件，回填摘要随之记为传输中断，不是回填失败。
		{"工具块没有结束事件", claudeToolStream("tool_use", false, `{"a":1`, `}`), "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(restore bool) (outcome, gjson.Result) {
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, tc.wire)
				}))
				t.Cleanup(up.Close)
				h, _ := newEndpointPipelineTestHandler(t, endpointPipelineConfig("synthetic", up.URL, 1))
				tracker := attachRetryTracker(t, h)
				filter := newRestoreTestFilter(t)
				filter.Settings.ResponseRestoreEnabled = restore
				h.SetPrivacyFilter(filter)
				const id = "tool-without-placeholder"
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, privacySummaryRequest("/v1/messages", cleanClaudeStreamRequest, id))
				result := timingLifecycleData(t, tracker, id)
				return outcome{rec.Code, rec.Body.String(), result.Detail.Status, result.Detail.FailureReason}, gjson.Parse(result.PrivacyScanJSON)
			}
			enabled, summary := run(true)
			disabled, _ := run(false)
			if enabled != disabled || enabled.body != tc.wire {
				t.Fatalf("开启回填改变了交付或结算:\n开启 %+v\n关闭 %+v", enabled, disabled)
			}
			if summary.Get("restore.status").Str != tc.restore || len(summary.Get("warnings").Array()) != 0 {
				t.Fatalf("零命中响应的回填摘要异常: %s", summary.Raw)
			}
		})
	}
}

// 出现过占位符的残缺工具调用仍记回填失败，不交付成功终态。
func TestMalformedToolWithPlaceholderStillFails(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		token := string(wireToken.Find(body))
		if token == "" {
			t.Error("出站请求缺少占位符")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, claudeToolStream("tool_use", true, `{"command":"echo `+token+` unfinished`))
	}))
	t.Cleanup(up.Close)
	h, _ := newEndpointPipelineTestHandler(t, endpointPipelineConfig("synthetic", up.URL, 1))
	tracker := attachRetryTracker(t, h)
	h.SetPrivacyFilter(newRestoreTestFilter(t))
	const id = "tool-with-placeholder"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, privacySummaryRequest("/v1/messages", routeBody(false), id))

	result := timingLifecycleData(t, tracker, id)
	summary := gjson.Parse(result.PrivacyScanJSON)
	if !strings.Contains(rec.Body.String(), "privacy_restore_failed") || strings.Contains(rec.Body.String(), "message_stop") ||
		result.Detail.Status != "failed" || !strings.HasPrefix(result.Detail.FailureReason, "privacy_restore_failed") ||
		summary.Get("restore.status").Str != "failed" || len(summary.Get("warnings").Array()) != 1 {
		t.Fatalf("应记回填失败: %s %q %s\n%s", result.Detail.Status, result.Detail.FailureReason, summary.Raw, rec.Body.String())
	}
}

func TestCodexToolWithoutPlaceholderMatchesRestoreDisabled(t *testing.T) {
	data := func(payload string) string { return "data: " + payload + "\n\n" }
	item := func(arguments string) string {
		return fmt.Sprintf(`{"type":"function_call","id":"fc_1","call_id":"call_1","name":"shell","arguments":%q}`, arguments)
	}
	delta := func(piece string, seq int) string {
		return data(fmt.Sprintf(`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":%q,"sequence_number":%d}`, piece, seq))
	}
	completed := func(output string, seq int) string {
		return data(fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_1","model":"gpt-test","status":"completed","output":[%s],"usage":{"input_tokens":10,"output_tokens":11}},"sequence_number":%d}`, output, seq))
	}
	opening := data(`{"type":"response.created","response":{"id":"resp_1","model":"gpt-test","output":[]},"sequence_number":0}`) +
		data(`{"type":"response.output_item.added","output_index":0,"item":`+item("")+`,"sequence_number":1}`)
	const truncated = `{"command":"ls -la`
	for _, tc := range []struct{ name, wire string }{
		{"参数被截断", opening + delta(`{"command":"ls`, 2) + delta(` -la`, 3) +
			data(fmt.Sprintf(`{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":0,"arguments":%q,"sequence_number":4}`, truncated)) +
			data(`{"type":"response.output_item.done","output_index":0,"item":`+item(truncated)+`,"sequence_number":5}`) + completed(item(truncated), 6)},
		{"缺少 done 就完成", opening + delta(`{"a":1}`, 2) + completed("", 3)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(restore bool) (int, string) {
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, tc.wire)
				}))
				t.Cleanup(up.Close)
				account := &store.UpstreamAccountRecord{ID: 1, AccountName: "test", ProviderType: "api_key", CredentialRaw: "test", BaseURL: up.URL, Enabled: true}
				h := newAccountPipelineTestHandler(t, up.URL, &mockAccountPoolService{accounts: []*store.UpstreamAccountRecord{account}})
				filter := newRestoreTestFilter(t)
				filter.Settings.ResponseRestoreEnabled = restore
				h.SetPrivacyFilter(filter)
				req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5","input":"hello","stream":true}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "text/event-stream")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				return rec.Code, rec.Body.String()
			}
			enabledCode, enabled := run(true)
			disabledCode, disabled := run(false)
			if enabledCode != disabledCode || enabled != disabled || enabled != tc.wire {
				t.Fatalf("开启回填改变了交付:\n开启 %d %s\n关闭 %d %s", enabledCode, enabled, disabledCode, disabled)
			}
		})
	}
}
