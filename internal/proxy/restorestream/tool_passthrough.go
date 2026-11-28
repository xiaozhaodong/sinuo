package restorestream

import (
	"errors"
	"strconv"
	"strings"

	"sinuo/internal/privacy"
)

// 回填器只对出现过占位符的工具调用负责。一次工具调用的参数里从头到尾没有占位符时，
// 回填器没有改动过它的任何内容：参数是否完整、合法由上游负责，交给客户端判断，
// 与未开启回填时一致。出现过占位符（已还原、未知或半截）的调用仍须通过完整性校验。
//
// 一处有意从简：Claude 起始事件自带的参数是完整对象，已整体还原并交付，不存在半截占位符；
// 之后缺少结束事件属于上游协议缺陷而不是回填出错，不计入未收尾的调用。

// untouched 表示这段参数从未出现占位符：字符串值里没有命中过前缀，
// 原文里按字面和 Unicode 转义两种写法都找不到前缀。
func (a *arguments) untouched(raw string) bool {
	return !a.token.seen && !containsRestorePrefix(raw)
}

func containsRestorePrefix(raw string) bool {
	if strings.Contains(raw, privacy.RestorePrefix) {
		return true
	}
	if !strings.Contains(raw, `\u`) {
		return false
	}
	decoded, _ := decodeASCIIEscapes(raw)
	return strings.Contains(decoded, privacy.RestorePrefix)
}

// decodeASCIIEscapes 把 \uXXXX 写出的 ASCII 字符还原成字面字符，其余转义保持原样。
// 末尾尚未写完的转义作为 rest 返回，留给下一段参数续接。
func decodeASCIIEscapes(raw string) (decoded, rest string) {
	if strings.IndexByte(raw, '\\') < 0 {
		return raw, ""
	}
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); {
		if raw[i] != '\\' {
			out.WriteByte(raw[i])
			i++
			continue
		}
		if i+1 == len(raw) || raw[i+1] == 'u' && i+unicodeEscapeSize > len(raw) {
			return out.String(), raw[i:]
		}
		if raw[i+1] == 'u' {
			if r, err := strconv.ParseUint(raw[i+2:i+unicodeEscapeSize], 16, 16); err == nil && r < 0x80 {
				out.WriteByte(byte(r))
				i += unicodeEscapeSize
				continue
			}
		}
		out.WriteString(raw[i : i+2])
		i += 2
	}
	return out.String(), ""
}

const unicodeEscapeSize = len(`\u0000`)

// scan 在结构不可信的参数里逐段查找占位符前缀，跨分片保留未写完的转义和已解码的尾部。
func (a *arguments) scan(s string) bool {
	decoded, rest := decodeASCIIEscapes(a.scanRest + s)
	text := a.scanTail + decoded
	a.scanRest = strings.Clone(rest)
	if keep := len(privacy.RestorePrefix) - 1; len(text) > keep {
		a.scanTail = strings.Clone(text[len(text)-keep:])
	} else {
		a.scanTail = strings.Clone(text)
	}
	return strings.Contains(text, privacy.RestorePrefix)
}

// restored 表示这个工具字段出现过占位符，其完整性仍由回填器负责。
func (f *field) restored() bool {
	if f.key.role == "arguments" {
		return !f.args.untouched(f.raw.String())
	}
	return f.match.seen
}

// feedArguments 解释一段工具参数增量。参数不是合法 JSON、且这次调用从未出现占位符时，
// 不再解释结构：连同此前暂扣的字节原样写出，之后只确认原文里没有占位符。
func (w *Writer) feedArguments(f *field, s string) (string, error) {
	a := &f.args
	if a.opaque {
		// 结构已不可信，无法判断占位符是否位于可还原的字符串值内。
		if a.scan(s) {
			return "", ErrDelivery
		}
		return s, nil
	}
	tail, escape := a.token.tail, a.escape
	out, err := a.feed(s, &w.toolValues)
	if err == nil || errors.Is(err, ErrLocalCapacity) {
		return out, err
	}
	opaque := arguments{opaque: true}
	if a.token.seen || opaque.scan(f.raw.String()+s) {
		return out, err
	}
	*a = opaque
	return quoteBody(tail) + escape + s, nil
}

// absorbHeldArguments 用于只有完整快照、没有发过增量的参数：暂扣的字节并入输出，不补发增量。
// 合法参数在字符串闭合时已经交付尾部，这里只会遇到残缺且没有占位符的参数。
func (w *Writer) absorbHeldArguments(f *field) error {
	a := &f.args
	if a.token.tail == "" && a.escape == "" || !a.untouched(f.raw.String()) {
		return nil
	}
	held := quoteBody(a.token.tail) + a.escape
	a.token.tail, a.escape = "", ""
	return w.keep(f, "", held)
}

// hasOpenRestoredTool 报告是否有出现过占位符、却缺少字段终态的工具调用。
// 这类调用不能靠消息终态声明成功。
func (w *Writer) hasOpenRestoredTool() bool {
	for _, f := range w.fields {
		if f.key.role != "text" && !f.done && f.restored() {
			return true
		}
	}
	return false
}
