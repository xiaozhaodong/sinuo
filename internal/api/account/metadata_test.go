package account

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"sinuo/internal/store"
	timezonepolicy "sinuo/internal/timezone"
)

func TestGetUpstreamAccounts_OnlyExplicitReadReturnsCredential(t *testing.T) {
	for _, tc := range []struct{ provider, raw, secret string }{
		{"api_key", "fixture-credential", "fixture-credential"},
		{"chatgpt_refresh_token", `{"refresh_token":"fixture-refresh-token"}`, "fixture-refresh-token"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			app, _ := newAccountPoolAPITestApp(t)
			if err := app.CreateUpstreamAccount(CreateUpstreamAccountInput{
				ProviderType: tc.provider, AccountName: "masked", CredentialRaw: tc.raw, BaseURL: "http://127.0.0.1:1", Enabled: true,
			}); err != nil {
				t.Fatal(err)
			}
			accounts, err := app.GetUpstreamAccounts()
			if err != nil || len(accounts) != 1 {
				t.Fatalf("读取测试账号列表失败，条数 %d，错误 %v", len(accounts), err)
			}
			account := accounts[0]
			if account.CredentialRaw != "" || !account.HasCredential || account.CredentialRawMasked == "" || strings.Contains(account.CredentialRawMasked, tc.secret) {
				t.Fatal("普通账号列表应保留掩码并隐藏完整凭据")
			}
			explicit, err := app.GetUpstreamAccountCredential(account.ID)
			if err != nil || explicit.CredentialRaw != tc.raw || explicit.CredentialRawMasked != account.CredentialRawMasked {
				t.Fatal("显式读取应返回原始凭据及一致的掩码")
			}
		})
	}
}

func TestAccountMetadataCompatibility_APIOptionalSetting(t *testing.T) {
	for _, provider := range []string{"api_key", "chatgpt_refresh_token"} {
		for _, initial := range []struct {
			name  string
			value any
			omit  bool
			want  bool
		}{
			{name: "省略默认关闭", omit: true},
			{name: "null默认关闭"},
			{name: "显式关闭", value: false},
			{name: "显式开启", value: true, want: true},
		} {
			t.Run(provider+"/"+initial.name, func(t *testing.T) {
				app, _ := newAccountPoolAPITestApp(t)
				inputFor := func(value any, omit bool) CreateUpstreamAccountInput {
					t.Helper()
					credential := "fixture-credential"
					if provider == "chatgpt_refresh_token" {
						credential = `{"refresh_token":"fixture-refresh-token"}`
					}
					payload := map[string]any{
						"provider_type": provider, "account_name": "metadata-api", "credential_raw": credential,
						"base_url": "http://127.0.0.1:1", "priority": 10, "enabled": true,
					}
					if !omit {
						payload["strip_codex_internal_metadata"] = value
					}
					raw, err := json.Marshal(payload)
					if err != nil {
						t.Fatal(err)
					}
					var input CreateUpstreamAccountInput
					if err := json.Unmarshal(raw, &input); err != nil {
						t.Fatal(err)
					}
					return input
				}
				assertSetting := func(want bool) int64 {
					t.Helper()
					accounts, err := app.GetUpstreamAccounts()
					if err != nil || len(accounts) != 1 {
						t.Fatalf("get accounts: count=%d err=%v", len(accounts), err)
					}
					if accounts[0].StripCodexInternalMetadata != want {
						t.Fatalf("API setting = %v, want %v", accounts[0].StripCodexInternalMetadata, want)
					}
					persisted, err := app.accountPoolStore.GetAccount(context.Background(), accounts[0].ID)
					if err != nil || persisted.StripCodexInternalMetadata != want {
						t.Fatalf("persisted setting mismatch: %v", err)
					}
					return accounts[0].ID
				}
				if err := app.CreateUpstreamAccount(inputFor(initial.value, initial.omit)); err != nil {
					t.Fatal(err)
				}
				id := assertSetting(initial.want)
				for _, edit := range []struct {
					value any
					omit  bool
					want  bool
				}{
					{omit: true, want: initial.want},
					{want: initial.want},
					{value: true, want: true},
					{omit: true, want: true},
					{want: true},
					{value: false},
				} {
					if err := app.UpdateUpstreamAccount(id, inputFor(edit.value, edit.omit)); err != nil {
						t.Fatal(err)
					}
					assertSetting(edit.want)
				}
			})
		}
	}
}

func float64Ptr(value float64) *float64 {
	return &value
}

func TestGetUpstreamAccounts_ReturnsUTC(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)

	resetAtUTC := time.Date(2026, 3, 11, 13, 6, 0, 0, time.UTC)
	_, err := app.deps.Service.CreateAccount(context.Background(), &store.UpstreamAccountRecord{
		ProviderType:                  "chatgpt_refresh_token",
		AccountName:                   "lixunhuan",
		CredentialRaw:                 `{"refresh_token":"rt-test"}`,
		BaseURL:                       "https://api.openai.com",
		CostMultiplier:                1.0,
		InputCostMultiplier:           1.0,
		OutputCostMultiplier:          1.0,
		CacheCreationCostMultiplier:   1.0,
		CacheCreationCostMultiplier1h: 1.0,
		CacheReadCostMultiplier:       1.0,
		Priority:                      20,
		Enabled:                       true,
		State:                         "active",
		QuotaStatus:                   "ok",
		Quota5HUsedPercent:            float64Ptr(6),
		Quota5HResetAt:                &resetAtUTC,
	})
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	accounts, err := app.GetUpstreamAccounts()
	if err != nil {
		t.Fatalf("GetUpstreamAccounts failed: %v", err)
	}
	if len(accounts) != 1 {
		t.Fatalf("expected 1 account, got %d", len(accounts))
	}
	if got := accounts[0].Quota5HResetAt; got != "2026-03-11T13:06:00.000000Z" {
		t.Fatalf("expected quota reset in UTC, got %q", got)
	}
}

func TestGetUpstreamAccounts_RejectsUnmigratedNaiveTimestamps(t *testing.T) {
	app, db := newAccountPoolAPITestApp(t)

	created, err := app.accountPoolStore.CreateAccount(context.Background(), &store.UpstreamAccountRecord{
		ProviderType:                  "chatgpt_refresh_token",
		AccountName:                   "legacy-naive",
		CredentialRaw:                 `{"refresh_token":"rt-legacy"}`,
		BaseURL:                       "https://api.openai.com",
		CostMultiplier:                1.0,
		InputCostMultiplier:           1.0,
		OutputCostMultiplier:          1.0,
		CacheCreationCostMultiplier:   1.0,
		CacheCreationCostMultiplier1h: 1.0,
		CacheReadCostMultiplier:       1.0,
		Priority:                      30,
		Enabled:                       true,
		State:                         "active",
		QuotaStatus:                   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	if _, err := db.Exec(
		`UPDATE upstream_accounts
		 SET quota_5h_reset_at = ?, updated_at = ?
		 WHERE id = ?`,
		"2026-03-11 21:06:00", "2026-03-11 21:06:00", created.ID,
	); err != nil {
		t.Fatalf("seed legacy naive timestamps failed: %v", err)
	}

	if _, err := app.GetUpstreamAccounts(); err == nil {
		t.Fatal("expected unmigrated naive account time to fail closed")
	}
}

func TestGetLatestAccountScheduleSnapshot_UsesAccountDisplayTimeZoneForCandidateTimes(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)

	lastSuccessUTC := time.Date(2026, 3, 11, 13, 6, 0, 0, time.UTC)
	_, err := app.deps.Service.CreateAccount(context.Background(), &store.UpstreamAccountRecord{
		ProviderType:                  "chatgpt_refresh_token",
		AccountName:                   "snapshot-candidate",
		CredentialRaw:                 `{"refresh_token":"rt-snapshot"}`,
		BaseURL:                       "https://api.openai.com",
		CostMultiplier:                1.0,
		InputCostMultiplier:           1.0,
		OutputCostMultiplier:          1.0,
		CacheCreationCostMultiplier:   1.0,
		CacheCreationCostMultiplier1h: 1.0,
		CacheReadCostMultiplier:       1.0,
		Priority:                      20,
		Enabled:                       true,
		State:                         "active",
		LastSuccessAt:                 &lastSuccessUTC,
		QuotaStatus:                   "ok",
		Quota5HUsedPercent:            float64Ptr(12),
	})
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	if _, err := app.deps.Service.PrepareSchedulableAccounts(context.Background(), "req-1", "/v1/responses"); err != nil {
		t.Fatalf("PrepareSchedulableAccounts failed: %v", err)
	}

	snapshot, err := app.GetLatestAccountScheduleSnapshot()
	if err != nil {
		t.Fatalf("GetLatestAccountScheduleSnapshot failed: %v", err)
	}
	if len(snapshot.Candidates) == 0 {
		t.Fatal("expected snapshot candidates")
	}
	if got := snapshot.Candidates[0].LastSuccessAt; got != "2026-03-11T13:06:00.000000Z" {
		t.Fatalf("expected candidate last_success_at in UTC, got %q", got)
	}
}

func TestFormatTime_NormalizesUTC(t *testing.T) {
	loc := time.FixedZone("UTC-7", -7*60*60)
	timestamp := time.Date(2026, 3, 11, 6, 30, 0, 0, loc)

	if got := timezonepolicy.FormatAPI(timestamp); got != "2026-03-11T13:30:00.000000Z" {
		t.Fatalf("expected UTC API time, got %q", got)
	}
}
