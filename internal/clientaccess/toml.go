package clientaccess

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

var errConfigLayout = errors.New("受管字段使用点号键、内联表或其他无法定位的结构，请手动处理")

type configSpan struct {
	start, end int
}

type configLocation struct {
	value, assignment configSpan
}

type configTable struct {
	header configSpan
	end    int
}

type configDoc struct {
	raw     []byte
	values  map[string]any
	fields  map[string]configLocation
	tables  map[string]configTable
	topEnd  int
	newline string
}

func parseConfigDoc(raw []byte) (*configDoc, error) {
	d := &configDoc{raw: raw, fields: make(map[string]configLocation), tables: make(map[string]configTable), topEnd: len(raw), newline: "\n"}
	if err := toml.Unmarshal(raw, &d.values); err != nil {
		var invalid *toml.DecodeError
		if errors.As(err, &invalid) {
			line, column := invalid.Position()
			return nil, fmt.Errorf("TOML 第 %d 行第 %d 列无法解析，请手动处理", line, column)
		}
		return nil, errors.New("TOML 无法解析，请手动处理")
	}
	if end := bytes.IndexByte(raw, '\n'); end > 0 && raw[end-1] == '\r' {
		d.newline = "\r\n"
	}
	var parser unstable.Parser
	parser.Reset(raw)
	var table []string
	var tableName string
	firstTable := true
	for parser.NextExpression() {
		node := parser.Expression()
		keys := configNodeKeys(node)
		switch node.Kind {
		case unstable.Table, unstable.ArrayTable:
			firstKey := node.Key()
			firstKey.Next()
			start := d.lineStart(int(firstKey.Node().Raw.Offset))
			if firstTable {
				d.topEnd, firstTable = start, false
			}
			if prior, ok := d.tables[tableName]; ok && prior.end == len(raw) {
				prior.end = start
				d.tables[tableName] = prior
			}
			table, tableName = keys, ""
			if node.Kind == unstable.Table {
				tableName = configKey(keys)
				d.tables[tableName] = configTable{header: configSpan{start, d.lineEnd(start)}, end: len(raw)}
			}
		case unstable.KeyValue:
			// 仅索引可按作用域编辑的简单字段。语义存在而没有位置时，上层拒绝编辑。
			if len(keys) != 1 || len(table) != 0 && tableName == "" {
				continue
			}
			value := node.Value().Raw
			if value.Length == 0 {
				continue
			}
			at := append(append([]string(nil), table...), keys[0])
			d.fields[configKey(at)] = configLocation{
				value:      configSpan{int(value.Offset), int(value.Offset + value.Length)},
				assignment: configSpan{int(node.Raw.Offset), int(node.Raw.Offset + node.Raw.Length)},
			}
		}
	}
	if parser.Error() != nil {
		return nil, errors.New("TOML 字段位置无法识别，请手动处理")
	}
	return d, nil
}

func configNodeKeys(node *unstable.Node) []string {
	var keys []string
	for it := node.Key(); it.Next(); {
		keys = append(keys, string(it.Node().Data))
	}
	return keys
}

func configKey(path []string) string { return strings.Join(path, "\x00") }

func (d *configDoc) lineStart(at int) int {
	return bytes.LastIndexByte(d.raw[:at], '\n') + 1
}

func (d *configDoc) lineEnd(at int) int {
	if i := bytes.IndexByte(d.raw[at:], '\n'); i >= 0 {
		return at + i + 1
	}
	return len(d.raw)
}

func (d *configDoc) lookup(path []string) (any, bool, error) {
	var value any = d.values
	for _, key := range path {
		table, ok := value.(map[string]any)
		if !ok {
			return nil, false, errConfigLayout
		}
		value, ok = table[key]
		if !ok {
			return nil, false, nil
		}
	}
	return value, true, nil
}

func (d *configDoc) table(path []string) (bool, error) {
	value, found, err := d.lookup(path)
	if err != nil || !found {
		return false, err
	}
	_, isTable := value.(map[string]any)
	_, hasHeader := d.tables[configKey(path)]
	if !isTable || !hasHeader {
		return true, errConfigLayout
	}
	return true, nil
}

type configPatch struct {
	span configSpan
	text string
}

type configEdit struct {
	path  []string
	after configValue
}

func (d *configDoc) patch(edits []configEdit, createTable, cleanTable bool) (*configDoc, error) {
	var patches []configPatch
	var tableLines []string
	insertions := make(map[int][]string)
	for _, edit := range edits {
		location, exists := d.fields[configKey(edit.path)]
		if exists {
			if edit.after.present {
				patches = append(patches, configPatch{location.value, edit.after.literal})
			} else {
				patches = append(patches, configPatch{d.deleteAssignment(location), ""})
			}
			continue
		}
		if !edit.after.present {
			continue
		}
		key := edit.path[len(edit.path)-1]
		line := key + " = " + edit.after.literal + d.newline
		if len(edit.path) == 1 {
			insertions[d.topEnd] = append(insertions[d.topEnd], line)
			continue
		}
		parent := edit.path[:len(edit.path)-1]
		if createTable && configKey(parent) == configKey(managedProviderTable) {
			tableLines = append(tableLines, line)
			continue
		}
		table, canInsert := d.tables[configKey(parent)]
		if !canInsert {
			return nil, errConfigLayout
		}
		insertions[table.header.end] = append(insertions[table.header.end], line)
	}
	if len(tableLines) != 0 {
		insertions[len(d.raw)] = append(insertions[len(d.raw)], configTableGap(d.raw, d.newline)+"[model_providers.sinuo1]"+d.newline)
		insertions[len(d.raw)] = append(insertions[len(d.raw)], tableLines...)
	}
	for offset, lines := range insertions {
		var prefix string
		if offset != 0 && d.raw[offset-1] != '\n' {
			prefix = d.newline
		}
		patches = append(patches, configPatch{configSpan{offset, offset}, prefix + strings.Join(lines, "")})
	}
	raw, err := applyConfigPatches(d.raw, patches)
	if err != nil {
		return nil, err
	}
	next, err := parseConfigDoc(raw)
	if err != nil {
		return nil, err
	}
	if cleanTable {
		next, err = next.cleanEmptyProviderTable()
		if err != nil {
			return nil, err
		}
	}
	for _, edit := range edits {
		value, exists, err := next.lookup(edit.path)
		if err != nil || exists != edit.after.present || exists && !reflect.DeepEqual(value, edit.after.value) {
			return nil, errors.New("配置补丁回读的字段值与预期不一致")
		}
	}
	return next, nil
}

func (d *configDoc) deleteAssignment(location configLocation) configSpan {
	end := d.lineEnd(location.assignment.end)
	if bytes.Contains(d.raw[location.assignment.end:end], []byte("#")) {
		return location.assignment
	}
	return configSpan{d.lineStart(location.assignment.start), end}
}

func (d *configDoc) cleanEmptyProviderTable() (*configDoc, error) {
	value, found, err := d.lookup(managedProviderTable)
	if err != nil || !found {
		return d, err
	}
	table, ok := d.tables[configKey(managedProviderTable)]
	values, isTable := value.(map[string]any)
	if !ok || !isTable || len(values) != 0 || bytes.Contains(d.raw[table.header.start:table.end], []byte("#")) {
		return d, nil
	}
	// 删除独占的空表头。表外的换行、注释和其他空白从不清理。
	raw, err := applyConfigPatches(d.raw, []configPatch{{table.header, ""}})
	if err != nil {
		return nil, err
	}
	return parseConfigDoc(raw)
}

func configTableGap(raw []byte, newline string) string {
	if len(raw) == 0 || bytes.HasSuffix(raw, []byte(newline+newline)) {
		return ""
	}
	return newline
}

func applyConfigPatches(raw []byte, patches []configPatch) ([]byte, error) {
	sort.SliceStable(patches, func(i, j int) bool {
		a, b := patches[i].span, patches[j].span
		return a.start < b.start || a.start == b.start && a.end < b.end
	})
	next := make([]byte, 0, len(raw))
	at := 0
	for _, edit := range patches {
		if edit.span.start < at || edit.span.end > len(raw) {
			return nil, errors.New("配置补丁的字段位置重叠")
		}
		next = append(next, raw[at:edit.span.start]...)
		next = append(next, edit.text...)
		at = edit.span.end
	}
	return append(next, raw[at:]...), nil
}
