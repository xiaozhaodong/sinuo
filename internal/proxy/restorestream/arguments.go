package restorestream

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"sinuo/internal/codexidentity"
)

// 工具参数是 SSE 字段中的第二层 JSON。键、数值和结构符保留原样，只有字符串值拥有恢复权限。
type arguments struct {
	containers  []byte
	previous    byte
	quoted, key bool
	escape      string
	token       matcher
	opaque      bool // 不是合法 JSON 且从未出现占位符：不再解释结构，见 tool_passthrough.go。
	// opaque 之后查找占位符前缀的跨分片状态：已解码的尾部与未写完的转义。
	scanTail, scanRest string
}

func (a *arguments) feed(s string, d *countedValues) (string, error) {
	if a.escape != "" {
		s = a.escape + s
		a.escape = ""
	}
	var out strings.Builder
	out.Grow(len(s))
	for len(s) > 0 {
		if out.Len() > d.limit {
			return "", ErrLocalCapacity
		}
		if !a.quoted {
			i := strings.IndexByte(s, '"')
			n := len(s)
			if i >= 0 {
				n = i
			}
			for j := 0; j < n; j++ {
				c := s[j]
				switch c {
				case '{', '[':
					if len(a.containers) >= 256 {
						return "", ErrLocalCapacity
					}
					a.containers = append(a.containers, c)
				case '}', ']':
					if len(a.containers) == 0 {
						return "", ErrDelivery
					}
					a.containers = a.containers[:len(a.containers)-1]
				case ' ', '\n', '\t', '\r':
					continue
				}
				a.previous = c
			}
			out.WriteString(s[:n])
			s = s[n:]
			if len(s) == 0 {
				break
			}
			a.quoted = true
			a.key = len(a.containers) > 0 && a.containers[len(a.containers)-1] == '{' && (a.previous == '{' || a.previous == ',')
			out.WriteByte('"')
			s = s[1:]
			continue
		}
		i := strings.IndexAny(s, "\\\"")
		if i < 0 {
			i = len(s)
		}
		if i > 0 {
			plain := s[:i]
			s = s[i:]
			if !a.key {
				part, e := a.token.feed(plain, d, false)
				if e != nil {
					return "", e
				}
				if part == plain {
					out.WriteString(plain)
				} else {
					out.WriteString(quoteBody(part))
				}
			} else {
				out.WriteString(plain)
			}
		}
		if len(s) == 0 {
			break
		}
		if s[0] == '"' {
			if !a.key {
				part, e := a.token.feed("", d, true)
				if e != nil {
					return "", e
				}
				if part != "" {
					out.WriteString(quoteBody(part))
				}
			}
			out.WriteByte('"')
			a.quoted = false
			a.previous = '"'
			s = s[1:]
			continue
		}
		n := 2
		if len(s) >= 2 && s[1] == 'u' {
			n = 6
			if len(s) >= 6 {
				r, e := strconv.ParseUint(s[2:6], 16, 16)
				if e != nil {
					return "", ErrDelivery
				}
				if utf16.IsSurrogate(rune(r)) {
					if r >= 0xdc00 {
						return "", ErrDelivery
					}
					n = 12
					if len(s) >= 12 {
						if s[6:8] != "\\u" {
							return "", ErrDelivery
						}
						low, e := strconv.ParseUint(s[8:12], 16, 16)
						if e != nil || low < 0xdc00 || low > 0xdfff {
							return "", ErrDelivery
						}
					}
				}
			}
		}
		if len(s) < n {
			a.escape = strings.Clone(s) // 跨帧只保留尚未闭合的转义。
			break
		}
		literal := s[:n]
		s = s[n:]
		if n == 2 && strings.ContainsRune(`"\/bfnrt`, rune(literal[1])) {
			if !a.key && a.token.tail != "" {
				// 常见转义都不能续接占位符，暂存的尾部只含可直接写出的标识字符。
				tail, err := a.token.feed("", d, true)
				if err != nil {
					return "", err
				}
				out.WriteString(tail)
				if literal[1] == '/' { // 旧路径重新编码尾部时将转义斜杠写作 /。
					out.WriteByte('/')
					continue
				}
			}
			out.WriteString(literal)
			continue
		}
		var decoded string
		if json.Unmarshal([]byte("\""+literal+"\""), &decoded) != nil || !utf8.ValidString(decoded) {
			return "", ErrDelivery
		}
		if a.key {
			out.WriteString(literal)
		} else {
			held := a.token.tail != ""
			part, e := a.token.feed(decoded, d, false)
			if e != nil {
				return "", e
			}
			if !held && part == decoded {
				// 与占位符无关的转义保留上游写法，残缺参数转入放行时才能与原文一致。
				out.WriteString(literal)
			} else {
				out.WriteString(quoteBody(part))
			}
		}
	}
	if out.Len() > d.limit {
		return "", ErrLocalCapacity
	}
	return out.String(), nil
}
func (a *arguments) finish(original string) error {
	if a.quoted || a.escape != "" || len(a.containers) > 0 || codexidentity.ValidateJSON([]byte(original)) != nil {
		return ErrDelivery
	}
	return nil
}
