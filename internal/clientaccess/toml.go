package clientaccess

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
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

type tableSpacing struct {
	Before int `json:"before,omitempty"`
	After  int `json:"after,omitempty"`
}

type configTables struct {
	Provider *tableSpacing `json:"provider,omitempty"`
	Features *tableSpacing `json:"features,omitempty"`
	// ProviderName 是 Provider 对应的表名，旧批次由 removableTables 从字段记录确定。
	ProviderName string `json:"providerName,omitempty"`
}

type configDoc struct {
	created          configTables
	raw              []byte
	values           map[string]any
	fields           map[string]configLocation
	tables           map[string]configTable
	topEnd           int
	lastRoot         int
	providerEnd      int
	selectionComment int
	newline          string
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
	if err := d.indexPositions(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *configDoc) indexPositions() error {
	raw := d.raw
	var parser unstable.Parser
	parser.KeepComments = true
	parser.Reset(raw)
	var table []string
	var tableName string
	firstTable := true
	for parser.NextExpression() {
		node := parser.Expression()
		if node.Kind == unstable.Comment {
			if firstTable && commentedSelection.Match(parser.Raw(node.Raw)) {
				d.selectionComment = d.lineEnd(int(node.Raw.Offset))
			}
			continue
		}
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
			if len(keys) >= 2 && keys[0] == "model_providers" {
				d.providerEnd = d.lineEnd(start)
			}
			if node.Kind == unstable.Table {
				tableName = configKey(keys)
				d.tables[tableName] = configTable{header: configSpan{start, d.lineEnd(start)}, end: len(raw)}
			}
		case unstable.KeyValue:
			end := d.lineEnd(int(node.Raw.Offset+node.Raw.Length) - 1)
			if len(table) == 0 {
				d.lastRoot = end
			}
			if len(table) >= 2 && table[0] == "model_providers" {
				d.providerEnd = end
			}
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
		return errors.New("TOML 字段位置无法识别，请手动处理")
	}
	return nil
}

var commentedSelection = regexp.MustCompile(`^#[ \t]*model_provider[ \t]*=`)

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

// 保存顶层订阅地址的完整赋值及前一行指纹，不把相邻配置或其他凭据写入基线。
type urlAssignment struct {
	Line     string
	Previous string
	AtStart  bool
}

func (d *configDoc) subscriptionLine() *urlAssignment {
	loc, ok := d.fields[configKey(subscriptionAddress)]
	if !ok {
		return nil
	}
	start := d.lineStart(loc.assignment.start)
	end := d.lineEnd(loc.assignment.end)
	saved := &urlAssignment{Line: string(d.raw[start:end]), AtStart: start == 0}
	if start > 0 {
		saved.Previous = configHash(d.raw[d.lineStart(start-1):start])
	}
	return saved
}
func (d *configDoc) insertURL(saved *urlAssignment, after configValue) (int, string, error) {
	check, err := parseConfigDoc([]byte(saved.Line))
	if err != nil {
		return 0, "", err
	}
	v, err := check.stringField(subscriptionAddress)
	if err != nil || len(check.values) != 1 || !v.present || v.literal != after.literal {
		return 0, "", errors.New("私有订阅地址原文与恢复值不符")
	}
	at := d.lastRoot
	if saved.AtStart {
		at = 0
	} else {
		for pos := 0; pos < d.topEnd; {
			end := d.lineEnd(pos)
			if configHash(d.raw[pos:end]) == saved.Previous {
				at = end
				break
			}
			pos = end
		}
	}
	line := saved.Line
	if at < len(d.raw) && !strings.HasSuffix(line, "\n") {
		line += d.newline
	}
	return at, line, nil
}

type configEdit struct {
	url   *urlAssignment
	path  []string
	after configValue
}

func (d *configDoc) patch(edits []configEdit, createTable bool, remove configTables) (*configDoc, error) {
	plan, err := d.planConfigEdits(edits, createTable)
	if err != nil {
		return nil, err
	}
	patches, insertions := plan.patches, plan.insertions
	var created configTables
	appendTable := func(name string, at int, lines []string) *tableSpacing {
		if len(lines) == 0 {
			return nil
		}
		prefix, space := d.tableGap(at, len(insertions[at]) != 0)
		if created.Provider == nil && len(insertions[at]) > 0 && at > 0 && d.raw[at-1] != '\n' {
			space.Before++ // 同一位置新增的顶层键也借用了原文件末尾的换行。
		}
		insertions[at] = append(insertions[at], prefix+"["+name+"]"+d.newline)
		insertions[at] = append(insertions[at], lines...)
		if space.After != 0 {
			insertions[at] = append(insertions[at], d.newline)
		}
		return space
	}
	created.Provider = appendTable("model_providers."+ManagedProvider, d.providerInsertAt(), plan.tableLines)
	if created.Provider != nil {
		created.ProviderName = ManagedProvider
	}
	created.Features = appendTable("features", len(d.raw), plan.featureLines)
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
	next, err = next.cleanTable([]string{"features"}, remove.Features)
	if err == nil && remove.Provider != nil && IsManagedProvider(remove.ProviderName) {
		next, err = next.cleanTable([]string{"model_providers", remove.ProviderName}, remove.Provider)
	}
	if err != nil {
		return nil, err
	}
	next.created = created
	for _, edit := range edits {
		value, exists, err := next.lookup(edit.path)
		if err != nil || exists != edit.after.present || exists && !reflect.DeepEqual(value, edit.after.value) {
			return nil, errors.New("配置补丁回读的字段值与预期不一致")
		}
	}
	return next, nil
}

type configEditPlan struct {
	patches                  []configPatch
	tableLines, featureLines []string
	insertions               map[int][]string
}

func (d *configDoc) planConfigEdits(edits []configEdit, createTable bool) (configEditPlan, error) {
	var patches []configPatch
	var tableLines, featureLines []string
	insertions := make(map[int][]string)
	for _, edit := range edits {
		location, exists := d.fields[configKey(edit.path)]
		if exists {
			if edit.after.present {
				patches = append(patches, configPatch{location.value, edit.after.literal})
			} else {
				span := d.deleteAssignment(location)
				if configKey(edit.path) == configKey(subscriptionAddress) {
					span = configSpan{d.lineStart(location.assignment.start), d.lineEnd(location.assignment.end)}
				}
				patches = append(patches, configPatch{span, ""})
			}
			continue
		}
		if !edit.after.present {
			continue
		}
		key := edit.path[len(edit.path)-1]
		line := key + " = " + edit.after.literal + d.newline
		if len(edit.path) == 1 {
			at := d.lastRoot
			if key == "model_provider" && d.selectionComment > 0 {
				at = d.selectionComment
			}
			if key == "openai_base_url" && edit.url != nil {
				var err error
				at, line, err = d.insertURL(edit.url, edit.after)
				if err != nil {
					return configEditPlan{}, err
				}
			}
			insertions[at] = append(insertions[at], line)
			continue
		}
		parent := edit.path[:len(edit.path)-1]
		if createTable && configKey(parent) == configKey(managedProviderTable) {
			tableLines = append(tableLines, line)
			continue
		}
		if slices.Equal(edit.path, discoveryFlag) && d.tables["features"].header.end == 0 {
			featureLines = append(featureLines, line)
			continue
		}
		table, canInsert := d.tables[configKey(parent)]
		if !canInsert {
			return configEditPlan{}, errConfigLayout
		}
		insertions[table.header.end] = append(insertions[table.header.end], line)
	}
	return configEditPlan{patches: patches, tableLines: tableLines, featureLines: featureLines, insertions: insertions}, nil
}

func (d *configDoc) deleteAssignment(location configLocation) configSpan {
	end := d.lineEnd(location.assignment.end)
	if bytes.Contains(d.raw[location.assignment.end:end], []byte("#")) {
		return location.assignment
	}
	return configSpan{d.lineStart(location.assignment.start), end}
}

// 只回收本次插表时记录的分隔符。用户已有的空行、注释和新增的表字段保留。
func (d *configDoc) cleanTable(path []string, space *tableSpacing) (*configDoc, error) {
	if space == nil {
		return d, nil
	}
	value, found, err := d.lookup(path)
	if err != nil || !found {
		return d, err
	}
	table, ok := d.tables[configKey(path)]
	values, isTable := value.(map[string]any)
	if !ok || !isTable || len(values) > 0 || strings.TrimSpace(string(d.raw[table.header.start:table.header.end])) != "["+strings.Join(path, ".")+"]" {
		return d, nil
	}
	span := table.header
	for range min(space.Before, 2) {
		prefix := d.raw[:span.start]
		if !bytes.HasSuffix(prefix, []byte(d.newline)) {
			break
		}
		before := span.start - len(d.newline)
		if before > 0 && d.raw[before-1] != '\n' && (space.Before < 2 || span.end < len(d.raw)) {
			break // 用户移除了空行时保留相邻配置之间的换行。
		}
		span.start = before
	}
	for range min(space.After, 1) {
		if bytes.HasPrefix(d.raw[span.end:], []byte(d.newline)) {
			span.end += len(d.newline)
		}
	}
	raw, err := applyConfigPatches(d.raw, []configPatch{{span, ""}})
	if err != nil {
		return nil, err
	}
	return parseConfigDoc(raw)
}

func (d *configDoc) providerInsertAt() int {
	if d.providerEnd > 0 {
		return d.providerEnd
	}
	return len(d.raw)
}

func (d *configDoc) tableGap(at int, followsInsertion bool) (string, *tableSpacing) {
	prefix := configTableGap(d.raw[:at], d.newline)
	if followsInsertion {
		prefix = d.newline
	}
	space := &tableSpacing{Before: len(prefix) / len(d.newline)}
	if !followsInsertion && at > 0 && d.raw[at-1] != '\n' {
		space.Before++
	}
	if at < len(d.raw) && d.raw[at] != '\n' && d.raw[at] != '\r' {
		space.After = 1
	}
	return prefix, space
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
