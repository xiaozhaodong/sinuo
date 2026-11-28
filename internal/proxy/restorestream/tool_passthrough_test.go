package restorestream

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"sinuo/internal/privacy"
)

func sseData(data string) string { return "data: " + data + "\n\n" }

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

const (
	claudeToolStart = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}}`
	claudeToolStop  = `{"type":"content_block_stop","index":0}`
)

func claudeArgument(piece string) string {
	return sseData(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":` + jsonString(piece) + `}}`)
}

func claudeEnd(reason string) string {
	return sseData(`{"type":"message_delta","delta":{"stop_reason":"`+reason+`"},"usage":{"output_tokens":5}}`) + sseData(`{"type":"message_stop"}`)
}

// deliveredArguments 拼出客户端实际收到的工具参数。
func deliveredArguments(body, path string) string {
	var out strings.Builder
	for line := range strings.SplitSeq(body, "\n") {
		if raw, ok := strings.CutPrefix(line, "data: "); ok {
			out.WriteString(gjson.Get(raw, path).Str)
		}
	}
	return out.String()
}

// 一次工具调用的参数里没有占位符时原样交付；出现过占位符（已还原或半截）的调用仍须通过完整性校验。
func TestToolIntegrityOnlyForPlaceholders(t *testing.T) {
	known := privacy.RestorePrefix + strings.Repeat("a", 32) + "}}"
	half := privacy.RestorePrefix + "ab"
	stop := sseData(claudeToolStop)
	for _, tc := range []struct {
		name   string
		pieces func(value string) []string // value 位于参数的字符串值内。
		tail   string
	}{
		{"参数被截断后块结束", func(v string) []string { return []string{`{"command":"ls` + v, ` -la`} }, stop + claudeEnd("tool_use")},
		{"达到输出上限且块正常结束", func(v string) []string { return []string{`{"command":"ls` + v, ` -la`} }, stop + claudeEnd("max_tokens")},
		{"重复键", func(v string) []string { return []string{`{"a":"` + v + `",`, `"a":2}`} }, stop + claudeEnd("tool_use")},
		{"多出右花括号", func(v string) []string { return []string{`{"a":"` + v + `"}`, `}`} }, stop + claudeEnd("tool_use")},
		{"非法转义", func(v string) []string { return []string{`{"a":"` + v + `x\q`, `y"}`} }, stop + claudeEnd("tool_use")},
		{"工具块没有结束事件", func(v string) []string { return []string{`{"a":"` + v + `"`, `}`} }, claudeEnd("tool_use")},
	} {
		for _, value := range []string{"", known, half} {
			t.Run(fmt.Sprintf("%s/占位符=%t/完整=%t", tc.name, value != "", value == known), func(t *testing.T) {
				dst := httptest.NewRecorder()
				w := New(dst, "/v1/messages", &recordingDictionary{token: known, original: "restored"})
				defer w.Release()
				wire := sseData(claudeToolStart)
				for _, piece := range tc.pieces(value) {
					wire += claudeArgument(piece)
				}
				wire += tc.tail
				_, err := io.WriteString(w, wire)
				if err == nil {
					err = w.Finish()
				}
				if value == "" {
					if err != nil || dst.Body.String() != wire || w.Delivered() != (DeliveryCounts{}) {
						t.Fatalf("没有占位符的工具调用应原样交付: %v\n%s", err, dst.Body.String())
					}
					return
				}
				if !errors.Is(err, ErrDelivery) || strings.Contains(dst.Body.String(), "message_stop") {
					t.Fatalf("出现过占位符的残缺工具调用被当成了成功: %v\n%s", err, dst.Body.String())
				}
			})
		}
	}
}

// 放行时不能丢掉此前为识别占位符而暂扣的字节。
func TestUntouchedToolKeepsHeldBytes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pieces []string
		closed bool
	}{
		{"块结束时暂扣着疑似前缀", []string{`{"a":"x{`}, true},
		{"块结束时暂扣着半个转义", []string{`{"a":"x\u00`}, true},
		{"结构出错时暂扣着疑似前缀", []string{`{"a":"x{`, `y"}}`}, true},
		{"结构出错时暂扣着半个转义", []string{`{"a":"x\u00`, `zz"}`}, true},
		{"消息终态时工具块仍未结束", []string{`{"a":"x{`}, false},
		{"残缺参数里的转义保持上游写法", []string{`{"a":"x\u0061`}, true},
		{"结构出错前的转义保持上游写法", []string{`{"a":"\u0061\ud83d\ude00`, `"}}`}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := httptest.NewRecorder()
			w := New(dst, "/v1/messages", nil)
			defer w.Release()
			wire := sseData(claudeToolStart)
			for _, piece := range tc.pieces {
				wire += claudeArgument(piece)
			}
			if tc.closed {
				wire += sseData(claudeToolStop)
			}
			wire += claudeEnd("tool_use")
			if _, err := io.WriteString(w, wire); err != nil {
				t.Fatal(err)
			}
			got := deliveredArguments(dst.Body.String(), "delta.partial_json")
			if err := w.Finish(); err != nil || got != strings.Join(tc.pieces, "") || !strings.HasSuffix(dst.Body.String(), sseData(`{"type":"message_stop"}`)) {
				t.Fatalf("客户端收到的参数 %q，%v", got, err)
			}
		})
	}
}

// 结构不可信之后才出现占位符，或占位符位于字符串值之外，都无法可靠还原。
func TestMalformedToolWithLatePlaceholderFails(t *testing.T) {
	known := privacy.RestorePrefix + strings.Repeat("a", 32) + "}}"
	half := privacy.RestorePrefix + "ab"
	for _, pieces := range [][]string{
		{`{"a":1}}`, `{"b":"` + known + `"}`},
		{`{"a":1}} {{SN`, `U_ab`},
		{`{"` + half + `":"x`},
		// 花括号用 Unicode 转义写出，含大小写、与出错处同一分片和跨分片。
		{`{"a":1}}`, `{"b":"\u007b{SNU_` + strings.Repeat("a", 32) + `}}"}`},
		{`{"a":1}} "\u007B\u007bSNU_ab`},
		{`{"a":1}} \u00`, `7b\u007`, `bSN\u0055_ab`},
	} {
		dst := httptest.NewRecorder()
		w := New(dst, "/v1/messages", &recordingDictionary{token: known, original: "restored"})
		wire := sseData(claudeToolStart)
		for _, piece := range pieces {
			wire += claudeArgument(piece)
		}
		_, err := io.WriteString(w, wire+sseData(claudeToolStop)+claudeEnd("tool_use"))
		w.Release()
		if !errors.Is(err, ErrDelivery) || strings.Contains(dst.Body.String(), "message_stop") {
			t.Fatalf("%q: %v\n%s", pieces, err, dst.Body.String())
		}
	}
}

func TestCodexToolIntegrityOnlyForPlaceholders(t *testing.T) {
	half := privacy.RestorePrefix + "ab"
	item := func(arguments string) string {
		return `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"shell","arguments":` + jsonString(arguments) + `}`
	}
	delta := func(piece string, seq int) string {
		return fmt.Sprintf(`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":%s,"sequence_number":%d}`, jsonString(piece), seq)
	}
	opening := []string{
		`{"type":"response.created","response":{"id":"r","output":[]},"sequence_number":0}`,
		`{"type":"response.output_item.added","output_index":0,"item":` + item("") + `,"sequence_number":1}`,
	}
	for _, tc := range []struct {
		name   string
		events func(value string) []string
	}{
		{"参数被截断", func(v string) []string {
			full := `{"command":"ls` + v + ` -la`
			return []string{
				delta(`{"command":"ls`+v, 2), delta(` -la`, 3),
				`{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":0,"arguments":` + jsonString(full) + `,"sequence_number":4}`,
				`{"type":"response.output_item.done","output_index":0,"item":` + item(full) + `,"sequence_number":5}`,
				`{"type":"response.completed","response":{"id":"r","output":[` + item(full) + `]},"sequence_number":6}`,
			}
		}},
		{"缺少 done 就完成", func(v string) []string {
			return []string{delta(`{"a":"`+v+`"`, 2), `{"type":"response.completed","response":{"id":"r","output":[]},"sequence_number":3}`}
		}},
		{"只有完整快照且末尾暂扣着疑似前缀", func(v string) []string {
			full := `{"a":"` + v + `x{`
			return []string{
				`{"type":"response.output_item.done","output_index":0,"item":` + item(full) + `,"sequence_number":2}`,
				`{"type":"response.completed","response":{"id":"r","output":[` + item(full) + `]},"sequence_number":3}`,
			}
		}},
	} {
		for _, value := range []string{"", half} {
			t.Run(fmt.Sprintf("%s/占位符=%t", tc.name, value != ""), func(t *testing.T) {
				var wire strings.Builder
				for _, event := range append(append([]string{}, opening...), tc.events(value)...) {
					wire.WriteString(sseData(event))
				}
				dst := httptest.NewRecorder()
				w := New(dst, "/v1/responses", nil)
				defer w.Release()
				_, err := io.WriteString(w, wire.String())
				if err == nil {
					err = w.Finish()
				}
				if value == "" {
					if err != nil || dst.Body.String() != wire.String() {
						t.Fatalf("没有占位符的工具调用应原样交付: %v\n%s", err, dst.Body.String())
					}
					return
				}
				if !errors.Is(err, ErrDelivery) || strings.Contains(dst.Body.String(), "response.completed") {
					t.Fatalf("出现过占位符的残缺工具调用被当成了成功: %v\n%s", err, dst.Body.String())
				}
			})
		}
	}

	t.Run("原生消息帧", func(t *testing.T) {
		for _, value := range []string{"", half} {
			full := `{"command":"ls` + value
			w := New(nil, "/v1/responses", nil)
			var sent []string
			send := func(frame []byte) error { sent = append(sent, string(frame)); return nil }
			frames := []string{
				delta(full, 1),
				`{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":0,"arguments":` + jsonString(full) + `,"sequence_number":2}`,
			}
			var err error
			for _, frame := range frames {
				if err = w.WriteMessage([]byte(frame), send); err != nil {
					break
				}
			}
			w.Release()
			if value == "" {
				if err != nil || strings.Join(sent, "\n") != strings.Join(frames, "\n") {
					t.Fatalf("没有占位符的工具调用应原样交付: %v %q", err, sent)
				}
			} else if !errors.Is(err, ErrDelivery) {
				t.Fatal("出现过占位符的残缺工具调用被当成了成功", err)
			}
		}
	})
}

// 结构出错后用 Unicode 转义写出的占位符同样不能放行，Codex 流式与整包 JSON 一致。
func TestMalformedToolWithEscapedPlaceholderFails(t *testing.T) {
	known := privacy.RestorePrefix + strings.Repeat("a", 32) + "}}"
	arguments := `{"a":1}} {"b":"\u007b` + known[1:] + `"}`
	dict := &recordingDictionary{token: known, original: "restored"}
	item := `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"shell","arguments":` + jsonString(arguments) + `}`

	if _, err := RestoreJSON("/v1/responses", []byte(`{"id":"r","output":[`+item+`]}`), dict); !errors.Is(err, ErrDelivery) {
		t.Fatal("整包 JSON 放行了转义写法的占位符", err)
	}

	dst := httptest.NewRecorder()
	w := New(dst, "/v1/responses", dict)
	defer w.Release()
	_, err := io.WriteString(w, sseData(`{"type":"response.created","response":{"id":"r","output":[]},"sequence_number":0}`)+
		sseData(`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":`+jsonString(arguments)+`,"sequence_number":1}`)+
		sseData(`{"type":"response.completed","response":{"id":"r","output":[]},"sequence_number":2}`))
	if !errors.Is(err, ErrDelivery) || strings.Contains(dst.Body.String(), "response.completed") {
		t.Fatalf("Codex 流式放行了转义写法的占位符: %v\n%s", err, dst.Body.String())
	}
}

// 全程不带序号的 Codex 流，字段末尾暂扣着疑似前缀或半个转义时照样补发，不报回填失败。
func TestCodexHeldTailWithoutSequenceNumbers(t *testing.T) {
	for _, tc := range []struct{ name, typ, attr, value string }{
		{"工具参数以左花括号结尾", "function_call_arguments", "arguments", `{"a":"x{`},
		{"工具参数以反斜杠结尾", "function_call_arguments", "arguments", `{"a":"x\`},
		{"正文以左花括号结尾", "output_text", "text", "func main() {"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route := `"item_id":"it_1","output_index":0,"content_index":0`
			dst := httptest.NewRecorder()
			w := New(dst, "/v1/responses", nil)
			defer w.Release()
			_, err := io.WriteString(w, sseData(`{"type":"response.created","response":{"id":"r","output":[]}}`)+
				sseData(`{"type":"response.`+tc.typ+`.delta",`+route+`,"delta":`+jsonString(tc.value)+`}`)+
				sseData(`{"type":"response.`+tc.typ+`.done",`+route+`,"`+tc.attr+`":`+jsonString(tc.value)+`}`)+
				sseData(`{"type":"response.completed","response":{"id":"r","output":[]}}`))
			if err == nil {
				err = w.Finish()
			}
			got := deliveredArguments(dst.Body.String(), "delta")
			if err != nil || got != tc.value || strings.Contains(dst.Body.String(), "sequence_number") {
				t.Fatalf("客户端收到 %q，%v\n%s", got, err, dst.Body.String())
			}
		})
	}
}

// 序号中途缺失时无法给补发的增量编号，仍按协议错误处理。
func TestCodexHeldTailRequiresSequenceOnceSeen(t *testing.T) {
	dst := httptest.NewRecorder()
	w := New(dst, "/v1/responses", nil)
	defer w.Release()
	route := `"item_id":"it_1","output_index":0,"content_index":0`
	_, err := io.WriteString(w, sseData(`{"type":"response.output_text.delta",`+route+`,"delta":"x{","sequence_number":1}`)+
		sseData(`{"type":"response.output_text.done",`+route+`,"text":"x{"}`))
	if !errors.Is(err, ErrDelivery) {
		t.Fatal("序号中途缺失时不应补发", err)
	}
}
