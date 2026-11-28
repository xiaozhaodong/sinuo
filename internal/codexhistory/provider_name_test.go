package codexhistory

import (
	"errors"
	"testing"
)

// 升级前延后的旧名切换不能继续执行，否则会再写入不等长的 provider；调用方据此按现用名重新预览。
// 用真实预览只改目标，确保拦截来自旧名检查，而不是范围复核。
func TestRecheckLegacyTargetRequiresNewPreview(t *testing.T) {
	f := historySetup(t)
	p, err := f.PreviewLinked(t.Context(), "", ManagedProvider, nil)
	if err != nil || p.Fingerprint == "" {
		t.Fatal("现用名预览失败", err)
	}
	if _, err := f.RecheckLinked(t.Context(), p); err != nil {
		t.Fatal("未改动的预览复核应通过", err)
	}
	for _, target := range LegacyManagedProviders {
		legacy := p
		legacy.Target = target
		if _, err := f.RecheckLinked(t.Context(), legacy); !errors.Is(err, ErrLinkedPreviewChanged) {
			t.Fatal(target, err)
		}
	}
}
