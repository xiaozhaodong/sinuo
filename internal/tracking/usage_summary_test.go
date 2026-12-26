package tracking

import (
	"context"
	"errors"
	"testing"
	"time"

	timezonepolicy "sinuo/internal/timezone"
)

func TestRequestLogTotalsAndDailyStats_UseSameHalfOpenBusinessDay(t *testing.T) {
	db := openIDTestCore(t, ":memory:").DB()
	policy, err := timezonepolicy.New("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// 夏令时结束日共 25 小时，最后一个小时仍属于 11 月 1 日。
	start := time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC)
	end := start.Add(25 * time.Hour)
	for _, row := range []struct {
		id, status string
		at         time.Time
	}{
		{"previous", "failed", start.Add(-time.Microsecond)},
		{"first", "failed", start},
		{"cancelled", "cancelled", start.Add(time.Hour)},
		{"last", "error", end.Add(-time.Microsecond)},
		{"next", "failed", end},
	} {
		if _, err := db.Exec(`INSERT INTO request_logs
			(request_id, status, start_time, input_tokens, output_tokens, total_cost_usd)
			VALUES (?, ?, ?, 2, 1, 0.25)`, row.id, row.status, timezonepolicy.FormatStorage(row.at)); err != nil {
			t.Fatal(err)
		}
	}
	cost, tokens, count, err := QueryRequestLogTotals(t.Context(), db, start, end)
	if err != nil || cost != 0.75 || tokens != 9 || count != 3 {
		t.Fatalf("业务日汇总错误：费用 %v、令牌 %d、请求 %d、错误 %v", cost, tokens, count, err)
	}
	requests, failed, dayCost, err := QueryDailyRequestStats(t.Context(), db, policy, end.Add(-time.Minute))
	if err != nil || requests != count || failed != 1 || dayCost != cost {
		t.Fatalf("托盘应只计 failed：请求 %d、失败 %d、费用 %v、错误 %v", requests, failed, dayCost, err)
	}
	cost, tokens, count, err = QueryRequestLogTotals(t.Context(), db, time.Time{}, time.Time{})
	if err != nil || cost != 1.25 || tokens != 15 || count != 5 {
		t.Fatalf("历史汇总错误：费用 %v、令牌 %d、请求 %d、错误 %v", cost, tokens, count, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, _, err := QueryDailyRequestStats(ctx, db, policy, start); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消查询应返回 context.Canceled，得到 %v", err)
	}
}

func TestAggregateUsageSummaryAcrossTimezonesPreservesExplicitZeroAndUnknown(t *testing.T) {
	tracker, err := NewUsageTracker(&Config{
		Enabled: true, DatabasePath: ":memory:", BufferSize: 10, BatchSize: 10,
		FlushInterval: time.Hour, MaxRetry: 1, CleanupInterval: time.Hour, RetentionDays: 30,
		HotPool: &HotPoolSettings{Enabled: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tracker.Close()
	now := time.Now().UTC().Truncate(time.Second)
	stored := timezonepolicy.FormatStorage(now)
	if _, err := tracker.GetWriteDB().Exec(`INSERT INTO request_logs (
		request_id, start_time, model_name, request_family, request_source, request_kind,
		upstream_type, upstream_name, status, input_tokens, output_tokens,
		cache_creation_tokens, cache_read_tokens, total_cost_usd
	) VALUES
		('explicit-zero', ?, 'zero-model', 'codex', 'codex_subscription_proxy', 'generation',
		 'subscription', 'chatgpt-subscription', 'completed', 0, 0, 0, 0, 0),
		('unknown', ?, 'unknown-model', 'codex', 'codex_subscription_proxy', 'generation',
		 'subscription', 'chatgpt-subscription', 'failed', NULL, NULL, NULL, NULL, NULL)`, stored, stored); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"UTC", "Asia/Shanghai"} {
		policy, err := timezonepolicy.New(name)
		if err != nil {
			t.Fatal(err)
		}
		summaries, err := AggregateUsageSummaryWithQuerier(
			context.Background(), tracker.GetReadDB(), now.Add(-time.Hour), now.Add(time.Hour),
			&QueryOptions{UpstreamType: "subscription", RequestKinds: []string{RequestKindGeneration}}, policy,
		)
		if err != nil {
			t.Fatalf("%s aggregate: %v", name, err)
		}
		if len(summaries) != 2 {
			t.Fatalf("%s summaries = %+v", name, summaries)
		}
		byModel := make(map[string]UsageSummary, len(summaries))
		for _, summary := range summaries {
			byModel[summary.ModelName] = summary
		}
		if zero := byModel["zero-model"]; !zero.UsageKnown || !zero.CostKnown || zero.TotalInputTokens != 0 || zero.TotalCostUSD != 0 {
			t.Fatalf("%s explicit zero = %+v", name, zero)
		}
		if unknown := byModel["unknown-model"]; unknown.UsageKnown || unknown.CostKnown {
			t.Fatalf("%s unknown = %+v", name, unknown)
		}
	}
}
