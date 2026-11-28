package clientaccess

import "testing"

// 旧版接入留下的 sinuo / sinuo1 私有记录仍可校验和还原，其他 provider 表不算受管。
func TestManagedProviderNamesIncludeLegacy(t *testing.T) {
	for _, name := range []string{"sinuoo", "sinuo", "sinuo1"} {
		if !IsManagedProvider(name) {
			t.Fatal("未识别受管 provider", name)
		}
		if err := checkRecordedField([]string{"model_providers", name, "base_url"}); err != nil {
			t.Fatal("受管表记录被拒绝", name, err)
		}
	}
	for _, name := range []string{"openai", "local", "sinuo2", ""} {
		if IsManagedProvider(name) {
			t.Fatal("误认为受管 provider", name)
		}
		if err := checkRecordedField([]string{"model_providers", name, "base_url"}); err == nil {
			t.Fatal("非受管表记录被接受", name)
		}
	}
	if err := checkRecordedField([]string{"model_providers", "sinuo", "env_key"}); err == nil {
		t.Fatal("受管表的未知字段被接受")
	}
}
