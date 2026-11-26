package codexhistory

// 首行会话判定和分页保护移植自 Wangnov 的 codex-threadripper v0.3.6。
// 来源 https://github.com/Wangnov/codex-threadripper/blob/v0.3.6/src/rollout.rs
// 许可见本目录的 THIRD_PARTY_NOTICES.txt。

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

var (
	errRolloutMetadata = errors.New("首行缺少有效的 session_meta")
	errRolloutThreadID = errors.New("首行会话 ID 与索引不符")
)

const maxRolloutHead = 2 << 20

type rolloutLine struct {
	original  []byte
	updated   []byte
	provider  string
	paginated bool
	canGrow   bool
}

type jsonSpan struct {
	start, end int
}

// rolloutHead 读取一整行，保留换行字节与之后的流位置。
func rolloutHead(reader *bufio.Reader) ([]byte, error) {
	var head []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(head)+len(chunk) > maxRolloutHead {
			return nil, errRolloutMetadata
		}
		head = append(head, chunk...)
		if err == nil || errors.Is(err, io.EOF) && len(head) > 0 {
			return head, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

func parseRolloutLine(head []byte, id, target string) (rolloutLine, error) {
	line := rolloutLine{original: head}
	data := bytes.TrimSuffix(head, []byte{'\n'})
	if len(data) < len(head) {
		data = bytes.TrimSuffix(data, []byte{'\r'})
	}
	if !utf8.Valid(data) {
		return line, errRolloutMetadata
	}
	root, err := jsonObjectSpans(data)
	if err != nil || jsonString(data, root["type"]) != "session_meta" {
		return line, errRolloutMetadata
	}
	payloadSpan, ok := root["payload"]
	if !ok {
		return line, errRolloutMetadata
	}
	payload := data[payloadSpan.start:payloadSpan.end]
	fields, err := jsonObjectSpans(payload)
	if err != nil {
		return line, errRolloutMetadata
	}
	if id == "" || jsonString(payload, fields["id"]) != id {
		return line, errRolloutThreadID
	}
	historyMode, explicitMode := fields["history_mode"]
	line.paginated = jsonString(payload, historyMode) == "paginated"
	line.canGrow = !explicitMode || bytes.Equal(payload[historyMode.start:historyMode.end], []byte("null"))
	span, providerExists := fields["model_provider"]
	if providerExists {
		raw := payload[span.start:span.end]
		if raw[0] != '"' && !bytes.Equal(raw, []byte("null")) {
			return line, errRolloutMetadata
		}
		line.provider = jsonString(payload, span)
		if line.provider == target {
			return line, nil
		}
	} else {
		// 历史 session_meta 允许缺省 model_provider。已确认存在 id，添加新成员时需要逗号。
		span = jsonSpan{len(payload) - 1, len(payload) - 1}
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(target); err != nil {
		return line, err
	}
	replacement := bytes.TrimSuffix(encoded.Bytes(), []byte{'\n'})
	if !providerExists {
		replacement = append([]byte(`,"model_provider":`), replacement...)
	}
	span.start += payloadSpan.start
	span.end += payloadSpan.start
	line.updated = replaceJSONSpan(data, span, replacement)
	line.updated = append(line.updated, head[len(data):]...)
	return line, nil
}

// jsonObjectSpans 验证对象并记录成员值的确切字节边界。重复字段无法定位唯一来源。
func jsonObjectSpans(data []byte) (map[string]jsonSpan, error) {
	if !json.Valid(data) {
		return nil, errRolloutMetadata
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	delim, err := decoder.Token()
	if err != nil || delim != json.Delim('{') {
		return nil, errRolloutMetadata
	}
	fields := make(map[string]jsonSpan)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, errRolloutMetadata
		}
		name := key.(string) // 合法 JSON 对象的成员名只能是字符串
		if _, exists := fields[name]; exists {
			return nil, errRolloutMetadata
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, errRolloutMetadata
		}
		end := int(decoder.InputOffset())
		fields[name] = jsonSpan{start: end - len(value), end: end}
	}
	return fields, nil
}

func jsonString(data []byte, span jsonSpan) string {
	if span.start == span.end || data[span.start] != '"' {
		return ""
	}
	var value string
	if err := json.Unmarshal(data[span.start:span.end], &value); err != nil {
		return ""
	}
	return value
}

func replaceJSONSpan(data []byte, span jsonSpan, replacement []byte) []byte {
	delta := len(replacement) - (span.end - span.start)
	var whitespace []int
	if delta > 0 {
		whitespace = jsonWhitespace(data)
		if len(whitespace) < delta {
			// 空白不足时保留首行其他字节，使传统日志只增长完整的长度差。
			whitespace = nil
		} else {
			whitespace = whitespace[len(whitespace)-delta:]
		}
	}
	updated := make([]byte, 0, len(data)+max(0, delta)-len(whitespace))
	for idx := 0; idx < len(data); {
		if idx == span.start {
			updated = append(updated, replacement...)
			for range -delta {
				updated = append(updated, ' ')
			}
			if span.start < span.end {
				idx = span.end
				continue
			}
		}
		if len(whitespace) > 0 && idx == whitespace[0] {
			whitespace = whitespace[1:]
		} else {
			updated = append(updated, data[idx])
		}
		idx++
	}
	return updated
}

func jsonWhitespace(data []byte) []int {
	var positions []int
	inString := false
	for idx := 0; idx < len(data); idx++ {
		b := data[idx]
		if inString && b == '\\' {
			idx++
			continue
		}
		if b == '"' {
			inString = !inString
		}
		if !inString && (b == ' ' || b == '\t' || b == '\r' || b == '\n') {
			positions = append(positions, idx)
		}
	}
	return positions
}
