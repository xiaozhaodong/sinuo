package codexhistory

import "slices"

// SubscriptionProvider 是 Codex 内置的订阅 provider。
const SubscriptionProvider = "openai"

// ManagedProvider 是 Sinuo 主端口在 Codex 里的 provider 名。
// 它与 SubscriptionProvider 同为 6 个 ASCII 字节，两者互换时首行和后续记录都原位等长改写，
// 不改变任何字节偏移，不依赖行尾预留空格，Codex 之后新写的记录切回去也不会变长。
const ManagedProvider = "sinuoo"

// 两个名字长度不一致时编译失败：常量下标越界。
var _ = [1]struct{}{}[len(ManagedProvider)-len(SubscriptionProvider)]

// LegacyManagedProviders 是旧版 Sinuo 用过的主端口 provider 名，只用于识别已有配置和私有记录。
// 会话历史里它们按普通来源 provider 迁移。
var LegacyManagedProviders = []string{"sinuo", "sinuo1"}

// IsManagedProvider 判断 name 是否为 Sinuo 现用或旧版的主端口 provider。
func IsManagedProvider(name string) bool {
	return name == ManagedProvider || slices.Contains(LegacyManagedProviders, name)
}
