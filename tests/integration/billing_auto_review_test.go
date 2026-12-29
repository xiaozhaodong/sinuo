package integration

import (
	"path/filepath"
	"testing"
	"time"

	"sinuo/internal/proxy"
	"sinuo/internal/store"
	"sinuo/internal/tracking"

	"github.com/stretchr/testify/require"
)

// 同一订阅入口可以转发到 API Key。免费资格只看最终出站渠道和计费模型。
func TestBillingChannel_CodexAutoReview(t *testing.T) {
	const model = "codex-auto-review"
	direct := store.BillingChannel{Type: "subscription", Name: "chatgpt-subscription"}
	oauth := store.BillingChannel{Type: "account", ID: 7, SubscriptionAccount: true}
	key := store.BillingChannel{Type: "account", ID: 8, Name: "chatgpt-subscription"}
	usage := &tracking.TokenUsage{InputTokens: 12000, CacheReadTokens: 4000, OutputTokens: 100}
	for _, hot := range []bool{true, false} {
		t.Run(map[bool]string{true: "hot", false: "event"}[hot], func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "auto-review.db")
			tr := openBillingCatalog(t, path, hot)
			prices := store.NewSQLiteModelPricingStore(tr.GetWriteDB())
			require.NoError(t, tr.LoadBaseRates(ctx, prices))
			tr.UpdateAccountMultipliers(map[int64]tracking.EndpointMultiplier{key.ID: {CostMultiplier: .5}})
			check := func(id, billedModel string, channel store.BillingChannel, want float64) {
				t.Helper()
				r := proxy.NewRequestLifecycleManager(tr, nil, id, nil)
				r.SetRequestSource(tracking.RequestSourceCodexSubscriptionProxy)
				r.SetRequestKind(tracking.RequestKindGeneration)
				r.SetRequestFamily(tracking.RequestFamilyCodex)
				speed := ""
				if channel.SubscriptionAccount {
					speed = "speed:priority"
				}
				r.SetRequestProfile(model, speed)
				r.SetModel(billedModel)
				r.StartRequest("127.0.0.1", "billing-test", "POST", "/v1/responses", true)
				at, ms := time.Now(), int64(1)
				tr.RecordRequestUpdate(id, tracking.UpdateOptions{FirstTokenStartAt: &at, UpstreamWriteMs: &ms, BillingChannel: channel})
				if channel.Type == "subscription" {
					require.NoError(t, tr.RecordRequestSettlement(id, tracking.RequestSettlement{
						Status: "completed", ModelName: billedModel, Path: "/v1/responses", TokenUsage: usage,
					}))
				} else {
					r.CompleteRequest(usage)
				}
				row := waitBillingRecord(t, tr, r, func(d *tracking.RequestDetail) bool { return d.Status == "completed" })
				require.True(t, row.UsageKnown, id)
				require.True(t, row.CostKnown, id)
				require.Equal(t, usage.InputTokens, row.InputTokens)
				require.Equal(t, usage.CacheReadTokens, row.CacheReadTokens)
				require.Equal(t, usage.OutputTokens, row.OutputTokens)
				require.InDelta(t, want, row.TotalCostUSD, 1e-12, id)
				if want == 0 {
					require.Zero(t, row.InputCostUSD)
					require.Zero(t, row.CacheReadCostUSD)
					require.Zero(t, row.OutputCostUSD)
					require.NotNil(t, row.BillingDecision)
					require.Zero(t, row.BillingDecision.Factor)
					require.Equal(t, usage.InputTokens, row.BillingDecision.FullInput)
					require.Empty(t, row.BillingDecision.Missing)
				}
			}
			// 未配置专属价时，API Key 仍用默认单价和账号倍率，其他模型也照常收费。
			check("key-default", model, key, .01335)
			check("other-model", model+"-other", direct, .0267)
			check("other-subscription", model, store.BillingChannel{Type: "subscription", Name: "claude-subscription"}, .0267)
			check("direct", model, direct, 0)
			check("oauth", model, oauth, 0)

			_, err := prices.Create(ctx, &store.ModelPricingRecord{ModelName: model, InputPrice: 2, CacheReadPrice: .1, OutputPrice: 6})
			require.NoError(t, err)
			require.NoError(t, tr.LoadBaseRates(ctx, prices))
			check("key-priced", model, key, .0085)
			check("direct-priced", model, direct, 0)
			require.NoError(t, tr.Close())

			again := openBillingCatalog(t, path, false)
			stats, err := again.QueryAggregatedRequestStatsWithHotPool(ctx, &tracking.QueryOptions{ModelName: model})
			require.NoError(t, err)
			require.EqualValues(t, 6, stats.TotalRequests)
			require.EqualValues(t, 6*(usage.InputTokens+usage.OutputTokens), stats.TotalTokens)
			require.InDelta(t, .01335+.0085+.0267, stats.TotalCostUSD, 1e-12)
		})
	}
}

// 没有用量时保留未知状态。归档后补报按原请求保存的权益结算，旧记录继续用原默认价。
func TestBillingChannel_CodexAutoReviewRecovery(t *testing.T) {
	ctx := t.Context()
	const model = "codex-auto-review"
	tr := openBillingCatalog(t, filepath.Join(t.TempDir(), "recovery.db"), false)
	require.NoError(t, tr.LoadBaseRates(ctx, store.NewSQLiteModelPricingStore(tr.GetWriteDB())))
	for _, tc := range []struct {
		id   string
		want float64
	}{{"before", .03}, {"after", 0}} {
		r := proxy.NewRequestLifecycleManager(tr, nil, tc.id, nil)
		r.SetModel(model)
		r.StartRequest("127.0.0.1", "billing-test", "POST", "/v1/responses", true)
		at, ms := time.Now(), int64(1)
		tr.RecordRequestUpdate(tc.id, tracking.UpdateOptions{FirstTokenStartAt: &at, UpstreamWriteMs: &ms,
			BillingChannel: store.BillingChannel{Type: "subscription", Name: "chatgpt-subscription"}})
		require.NoError(t, tr.RecordRequestSettlement(tc.id, tracking.RequestSettlement{
			Status: "cancelled", ModelName: model, Path: "/v1/responses",
		}))
		row := waitBillingRecord(t, tr, r, func(d *tracking.RequestDetail) bool { return d.Status == "cancelled" })
		require.False(t, row.UsageKnown)
		require.False(t, row.CostKnown)
		if tc.id == "before" {
			// 模拟旧版本保存的计费依据。
			_, err := tr.GetWriteDB().Exec("UPDATE request_logs SET billing_basis=json_remove(billing_basis,'$.free_auto_review') WHERE request_id=?", tc.id)
			require.NoError(t, err)
		}
		tr.RecoverRequestTokens(tc.id, model, &tracking.TokenUsage{InputTokens: 10000})
		row = waitBillingRecord(t, tr, r, func(d *tracking.RequestDetail) bool { return d.UsageKnown })
		require.True(t, row.CostKnown)
		require.EqualValues(t, 10000, row.InputTokens)
		require.InDelta(t, tc.want, row.TotalCostUSD, 1e-12, tc.id)
	}
}
