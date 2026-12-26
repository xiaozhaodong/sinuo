package account

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
	"sinuo/internal/upstream"
)

func TestGetUpstreamAccounts_DoesNotReportActiveSelectionAfterSameTierGroupMove(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)
	ctx := context.Background()

	first, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-a",
		CredentialRaw: "sk-primary-a",
		BaseURL:       "https://api.openai.com",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount first failed: %v", err)
	}

	second, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-b",
		CredentialRaw: "sk-primary-b",
		BaseURL:       "https://api.openai.com",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount second failed: %v", err)
	}

	result, err := app.MoveUpstreamAccountToTier(second.ID, "primary")
	if err != nil {
		t.Fatalf("MoveUpstreamAccountToTier failed: %v", err)
	}
	if result.Changed {
		t.Fatalf("expected same-tier group move to stay in auto mode without manual selection change, got %+v", result)
	}

	accounts, err := app.GetUpstreamAccounts()
	if err != nil {
		t.Fatalf("GetUpstreamAccounts failed: %v", err)
	}
	if len(accounts) != 2 {
		t.Fatalf("expected 2 accounts, got %d", len(accounts))
	}

	var firstInfo *UpstreamAccountInfo
	var secondInfo *UpstreamAccountInfo
	for idx := range accounts {
		account := accounts[idx]
		switch account.ID {
		case first.ID:
			firstInfo = &account
		case second.ID:
			secondInfo = &account
		}
	}
	if firstInfo == nil || secondInfo == nil {
		t.Fatalf("expected both accounts in response, got %+v", accounts)
	}
	if firstInfo.IsActiveSelection || secondInfo.IsActiveSelection {
		t.Fatalf("expected same-tier group move not to enter manual active selection, got first=%+v second=%+v", firstInfo, secondInfo)
	}
}

func TestSwapUpstreamAccountGroups_ExchangesWholeGroups(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)
	ctx := context.Background()

	if _, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-a",
		CredentialRaw: "sk-primary-a",
		BaseURL:       "https://api.openai.com",
		GroupKey:      "primary",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	}); err != nil {
		t.Fatalf("CreateAccount primary-a failed: %v", err)
	}
	backup, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "backup-a",
		CredentialRaw: "sk-backup-a",
		BaseURL:       "https://api.openai.com",
		GroupKey:      "backup",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount backup-a failed: %v", err)
	}

	result, err := app.SwapUpstreamAccountGroups("backup", "primary")
	if err != nil {
		t.Fatalf("SwapUpstreamAccountGroups failed: %v", err)
	}
	if !result.Changed {
		t.Fatalf("expected whole-group swap to report changed, got %+v", result)
	}

	accounts, err := app.GetUpstreamAccounts()
	if err != nil {
		t.Fatalf("GetUpstreamAccounts failed: %v", err)
	}

	var backupInfo *UpstreamAccountInfo
	for idx := range accounts {
		account := accounts[idx]
		if account.ID == backup.ID {
			backupInfo = &account
			break
		}
	}
	if backupInfo == nil {
		t.Fatalf("expected swapped backup account in response, got %+v", accounts)
	}
	if backupInfo.GroupKey != "primary" {
		t.Fatalf("expected backup-a to become primary after swap, got %+v", backupInfo)
	}
}

func TestSetGroupActiveAccount_PrefersChosenAccountWithinRequestedGroup(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)
	ctx := context.Background()

	_, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-a",
		CredentialRaw: "sk-primary-a",
		BaseURL:       "https://api.openai.com",
		GroupKey:      "primary",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount primary-a failed: %v", err)
	}
	primaryB, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-b",
		CredentialRaw: "sk-primary-b",
		BaseURL:       "https://api.openai.com",
		GroupKey:      "primary",
		Priority:      20,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount primary-b failed: %v", err)
	}

	result, err := app.SetGroupActiveAccount("primary", primaryB.ID)
	if err != nil {
		t.Fatalf("SetGroupActiveAccount failed: %v", err)
	}
	if !result.Changed {
		t.Fatalf("expected setting group preferred account to report changed, got %+v", result)
	}

	orderedSchedule, err := app.deps.Service.PrepareSchedulableAccounts(ctx, "req-app-group-preferred", "/v1/responses")
	if err != nil {
		t.Fatalf("PrepareSchedulableAccounts failed: %v", err)
	}
	ordered := orderedSchedule.Accounts
	if len(ordered) == 0 || ordered[0] == nil || ordered[0].ID != primaryB.ID {
		t.Fatalf("expected chosen group account to lead selected group, got %+v want first=%d", ordered, primaryB.ID)
	}

	accounts, err := app.GetUpstreamAccounts()
	if err != nil {
		t.Fatalf("GetUpstreamAccounts failed: %v", err)
	}
	var primaryAPreferred, primaryBPreferred *UpstreamAccountInfo
	for idx := range accounts {
		account := accounts[idx]
		switch account.AccountName {
		case "primary-a":
			primaryAPreferred = &account
		case "primary-b":
			primaryBPreferred = &account
		}
	}
	if primaryAPreferred == nil || primaryBPreferred == nil {
		t.Fatalf("expected both primary accounts in response, got %+v", accounts)
	}
	if primaryAPreferred.IsGroupPreferred {
		t.Fatalf("expected primary-a not to be the preferred account, got %+v", primaryAPreferred)
	}
	if !primaryBPreferred.IsGroupPreferred {
		t.Fatalf("expected primary-b to be marked as group preferred, got %+v", primaryBPreferred)
	}
}

func TestMoveUpstreamAccountToTier_ReturnsNoChangeWhenTargetAlreadyInRequestedGroupUnderAutoMode(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)
	ctx := context.Background()

	primary, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "chatgpt_refresh_token",
		AccountName:   "primary-auto",
		CredentialRaw: `{"refresh_token":"rt-primary-auto"}`,
		BaseURL:       "https://api.openai.com",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount primary failed: %v", err)
	}

	result, err := app.MoveUpstreamAccountToTier(primary.ID, "primary")
	if err != nil {
		t.Fatalf("MoveUpstreamAccountToTier failed: %v", err)
	}
	if result.Changed {
		t.Fatalf("expected no change when target is already in requested group under auto mode, got %+v", result)
	}
}

func TestMoveUpstreamAccountToTier_MessageReflectsSchedulableStatusWithoutLeavingAutoMode(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)
	ctx := context.Background()

	_, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-active",
		CredentialRaw: "sk-primary-active",
		BaseURL:       "https://api.openai.com",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount primary failed: %v", err)
	}
	backup, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "backup-promote",
		CredentialRaw: "sk-backup-promote",
		BaseURL:       "https://api.openai.com",
		Priority:      20,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount backup failed: %v", err)
	}

	result, err := app.MoveUpstreamAccountToTier(backup.ID, "primary")
	if err != nil {
		t.Fatalf("MoveUpstreamAccountToTier failed: %v", err)
	}
	if !result.Changed {
		t.Fatalf("expected group reassignment to report changed, got %+v", result)
	}
	if !strings.Contains(result.Message, "当前可调度状态优先使用") || strings.Contains(result.Message, "立即生效") {
		t.Fatalf("expected API message to describe auto-mode schedulable semantics, got %q", result.Message)
	}

	accounts, err := app.GetUpstreamAccounts()
	if err != nil {
		t.Fatalf("GetUpstreamAccounts failed: %v", err)
	}
	var promotedBackupInfo *UpstreamAccountInfo
	for idx := range accounts {
		account := accounts[idx]
		if account.ID == backup.ID {
			promotedBackupInfo = &account
		}
	}
	if promotedBackupInfo == nil {
		t.Fatalf("expected promoted backup account in response, got %+v", accounts)
	}
	if promotedBackupInfo.IsActiveSelection {
		t.Fatalf("expected group move not to enable manual active selection, got %+v", promotedBackupInfo)
	}
}

func TestPinUpstreamAccountSelection_ChangesActiveSelectionWithoutChangingTier(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)
	ctx := context.Background()

	primary, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-a",
		CredentialRaw: "sk-primary-a",
		BaseURL:       "https://api.openai.com",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount primary failed: %v", err)
	}
	backup, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "backup-a",
		CredentialRaw: "sk-backup-a",
		BaseURL:       "https://api.openai.com",
		Priority:      20,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount backup failed: %v", err)
	}

	result, err := app.PinUpstreamAccountSelection(backup.ID)
	if err != nil {
		t.Fatalf("PinUpstreamAccountSelection failed: %v", err)
	}
	if !result.Changed {
		t.Fatalf("expected pin selection to report changed, got %+v", result)
	}

	accounts, err := app.GetUpstreamAccounts()
	if err != nil {
		t.Fatalf("GetUpstreamAccounts failed: %v", err)
	}

	var primaryInfo *UpstreamAccountInfo
	var backupInfo *UpstreamAccountInfo
	for idx := range accounts {
		account := accounts[idx]
		switch account.ID {
		case primary.ID:
			primaryInfo = &account
		case backup.ID:
			backupInfo = &account
		}
	}
	if primaryInfo == nil || backupInfo == nil {
		t.Fatalf("expected both accounts in response, got %+v", accounts)
	}
	if primaryInfo.Priority != 10 || backupInfo.Priority != 20 {
		t.Fatalf("expected tier priorities unchanged, got primary=%+v backup=%+v", primaryInfo, backupInfo)
	}
	if primaryInfo.IsActiveSelection {
		t.Fatalf("expected primary not to stay active after pin, got %+v", primaryInfo)
	}
	if !backupInfo.IsActiveSelection {
		t.Fatalf("expected backup to become active selection after pin, got %+v", backupInfo)
	}
}

func TestPinUpstreamAccountSelection_RestoresPersistedSelectionAfterServiceRestart(t *testing.T) {
	app, db := newAccountPoolAPITestApp(t)
	ctx := context.Background()

	_, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-a",
		CredentialRaw: "sk-primary-a",
		BaseURL:       "https://api.openai.com",
		GroupKey:      "primary",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount primary failed: %v", err)
	}
	backup, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "backup-a",
		CredentialRaw: "sk-backup-a",
		BaseURL:       "https://api.openai.com",
		GroupKey:      "backup",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount backup failed: %v", err)
	}

	result, err := app.PinUpstreamAccountSelection(backup.ID)
	if err != nil {
		t.Fatalf("PinUpstreamAccountSelection failed: %v", err)
	}
	if !result.Changed {
		t.Fatalf("expected pin selection to report changed, got %+v", result)
	}

	restarted := newAccountTestAppWithDB(t, db)

	accounts, err := restarted.GetUpstreamAccounts()
	if err != nil {
		t.Fatalf("GetUpstreamAccounts after restart failed: %v", err)
	}

	var backupInfo *UpstreamAccountInfo
	for idx := range accounts {
		account := accounts[idx]
		if account.ID == backup.ID {
			backupInfo = &account
			break
		}
	}
	if backupInfo == nil {
		t.Fatalf("expected backup account in response, got %+v", accounts)
	}
	if !backupInfo.IsActiveSelection {
		t.Fatalf("expected backup to restore active selection after restart, got %+v", backupInfo)
	}
}

func TestEnableAutomaticAccountSelection_ClearsManualPinnedSelection(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)
	ctx := context.Background()

	_, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-a",
		CredentialRaw: "sk-primary-a",
		BaseURL:       "https://api.openai.com",
		GroupKey:      "primary",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount primary failed: %v", err)
	}
	backup, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "backup-a",
		CredentialRaw: "sk-backup-a",
		BaseURL:       "https://api.openai.com",
		GroupKey:      "backup",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount backup failed: %v", err)
	}

	if _, err := app.PinUpstreamAccountSelection(backup.ID); err != nil {
		t.Fatalf("PinUpstreamAccountSelection failed: %v", err)
	}

	result, err := app.EnableAutomaticAccountSelection()
	if err != nil {
		t.Fatalf("EnableAutomaticAccountSelection failed: %v", err)
	}
	if !result.Changed {
		t.Fatalf("expected enabling auto selection to report changed, got %+v", result)
	}

	accounts, err := app.GetUpstreamAccounts()
	if err != nil {
		t.Fatalf("GetUpstreamAccounts failed: %v", err)
	}
	for _, account := range accounts {
		if account.IsActiveSelection {
			t.Fatalf("expected all accounts to leave manual pinned state, got %+v", accounts)
		}
	}
}

func TestMoveUpstreamAccountToTier_SupportsColdTier(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)
	ctx := context.Background()

	_, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "primary-a",
		CredentialRaw: "sk-primary-a",
		BaseURL:       "https://api.openai.com",
		Priority:      10,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount primary failed: %v", err)
	}
	backup, err := app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "backup-a",
		CredentialRaw: "sk-backup-a",
		BaseURL:       "https://api.openai.com",
		Priority:      20,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount backup failed: %v", err)
	}
	_, err = app.deps.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "cold-a",
		CredentialRaw: "sk-cold-a",
		BaseURL:       "https://api.openai.com",
		Priority:      30,
		Enabled:       true,
		State:         "active",
		QuotaStatus:   "ok",
	})
	if err != nil {
		t.Fatalf("CreateAccount cold failed: %v", err)
	}

	result, err := app.MoveUpstreamAccountToTier(backup.ID, "cold")
	if err != nil {
		t.Fatalf("MoveUpstreamAccountToTier cold failed: %v", err)
	}
	if !result.Changed {
		t.Fatalf("expected moving backup account to cold tier to report changed, got %+v", result)
	}
}

func TestAccountAPI_SelectionAndDeletionLockOrder(t *testing.T) {
	app, _ := newAccountPoolAPITestApp(t)
	writeLock := app.deps.Coordinator.WriteMutex()
	settingsChanges := 0
	app.settingsService.SetOnChangeCallback(func() {
		settingsChanges++
		require.True(t, app.guard.TryLock(), "写入固定选择时不能占用应用读锁")
		app.guard.Unlock()
		require.False(t, writeLock.TryLock(), "固定、恢复自动调度和删除都应持有同一把路由写锁")
	})
	refreshes := 0
	app.deps.SyncMultipliers = func(context.Context) error {
		refreshes++
		if refreshes == 1 {
			require.False(t, app.guard.TryLock(), "创建账号时应持有应用读锁直至倍率同步结束")
		} else {
			require.True(t, app.guard.TryLock(), "删除后同步倍率时应已释放应用读锁")
			app.guard.Unlock()
		}
		require.True(t, writeLock.TryLock(), "同步倍率时不应持有路由写锁")
		writeLock.Unlock()
		return nil
	}
	require.NoError(t, app.CreateUpstreamAccount(CreateUpstreamAccountInput{
		ProviderType: "api_key", AccountName: "selection", CredentialRaw: "fixture-credential",
		BaseURL: "http://127.0.0.1:1", Enabled: true,
	}))
	accounts, err := app.GetUpstreamAccounts()
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	id := accounts[0].ID
	_, err = app.PinUpstreamAccountSelection(id)
	require.NoError(t, err)
	preview, err := app.PreviewUpstreamAccountDeleteImpact(id)
	require.NoError(t, err)
	require.Equal(t, "pinned", preview.GlobalOverrideMode)
	_, err = app.EnableAutomaticAccountSelection()
	require.NoError(t, err)
	stale, err := app.DeleteUpstreamAccountWithUnbind(id, preview.ImpactToken)
	require.NoError(t, err)
	require.True(t, stale.Stale)
	require.False(t, stale.Deleted)
	require.Equal(t, 1, refreshes)
	_, err = app.PinUpstreamAccountSelection(id)
	require.NoError(t, err)
	require.NoError(t, app.DeleteUpstreamAccount(id))
	require.Equal(t, 4, settingsChanges)
	require.Equal(t, 2, refreshes)
}

type accountTestApp struct {
	API
	deps             upstream.Accounts
	guard            sync.RWMutex
	accountPoolStore store.AccountPoolStore
	settingsService  *service.SettingsService
}

func newAccountPoolAPITestApp(t *testing.T) (*accountTestApp, *sql.DB) {
	t.Helper()
	core, err := tracking.OpenCoreDatabase(tracking.DatabaseConfig{DatabasePath: ":memory:"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, core.Close()) })
	require.NoError(t, core.InitSchema())
	return newAccountTestAppWithDB(t, core.DB()), core.DB()
}

func newAccountTestAppWithDB(t *testing.T, db *sql.DB) *accountTestApp {
	t.Helper()
	app := &accountTestApp{
		accountPoolStore: store.NewSQLiteAccountPoolStore(db),
		settingsService:  service.NewSettingsService(store.NewSQLiteSettingsStore(db)),
	}
	app.deps.Service = service.NewAccountPoolService(app.accountPoolStore, nil)
	app.deps.Service.SetSettingsService(app.settingsService)
	t.Cleanup(func() { require.NoError(t, app.deps.Service.Close()) })
	app.deps.Coordinator = new(upstream.Coordinator)
	app.deps.SyncMultipliers = func(context.Context) error { return nil }
	app.API = New(app.guard.RLocker(), func() upstream.Accounts { return app.deps })
	return app
}
