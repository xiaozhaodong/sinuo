package clientaccess

import "sinuo/internal/codexhistory"

// ManagedProvider 是 Sinuo 在 Codex 配置里管理的主端口 provider 名，与会话同步共用同一定义。
const ManagedProvider = codexhistory.ManagedProvider

// IsManagedProvider 同时认现用名和旧版名，用于识别已有配置、私有记录和请求归属。
func IsManagedProvider(name string) bool {
	return codexhistory.IsManagedProvider(name)
}

// isManagedProviderPath 判断 path 是否为受管 provider 表（含旧名）里的直接字段。
func isManagedProviderPath(path []string) bool {
	return len(path) == 3 && path[0] == "model_providers" && IsManagedProvider(path[1])
}

// providerTable 是本次计划实际管理的 provider 表：切到主端口用现用名；
// 维护、切回订阅或解除接入时用当前选用、基线登记或现有的表，可能是旧名。
func (p *ConfigPlan) providerTable() []string {
	if p.provider != nil {
		return p.provider
	}
	return managedProviderTable
}

// existingManagedTable 返回主配置里现有的受管 provider 表名，优先现用名；都没有时返回空串。
func (p *ConfigPlan) existingManagedTable() string {
	for _, name := range append([]string{ManagedProvider}, codexhistory.LegacyManagedProviders...) {
		if _, exists, _ := p.main.doc.lookup([]string{"model_providers", name}); exists {
			return name
		}
	}
	return ""
}

// legacyTableName 从旧版保存的受管字段路径识别表名。多张表混在一起时无法确认归属。
func legacyTableName(fields []ConfigFieldRecord) string {
	var name string
	for _, field := range fields {
		if !isManagedProviderPath(field.Path) {
			continue
		}
		table := field.Path[1]
		if table == ManagedProvider || (name != "" && name != table) {
			return ""
		}
		name = table
	}
	return name
}
