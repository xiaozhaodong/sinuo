package privacy

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"sinuo/internal/store"
)

func TestPrivacyConfigSourceAPI(t *testing.T) {
	svc := newPrivacyTestService(t)
	app := newPrivacyTestAPI(t, svc)
	path := filepath.Join(t.TempDir(), ".env")
	const secret = "synthetic-source-api-secret"
	if err := os.WriteFile(path, []byte("PASSWORD="+secret+"\nHOST=source-api-review.example.invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	saved, err := app.SavePrivacyConfigSource(store.PrivacyConfigSourceRecord{Path: path, ResolvedPath: "/forged/.env", Kind: "file", Enabled: true, LastError: secret, LastSuccessAt: "forged", ContentHash: "forged"})
	if err != nil || saved.ID <= 0 || saved.LastError != "" || saved.LastSuccessAt != "" || saved.ContentHash != "" {
		t.Fatal("客户端不能伪造状态", err)
	}
	wantPath, err := filepath.EvalSymlinks(path)
	if err != nil || saved.ResolvedPath != wantPath {
		t.Fatal("实际读取路径必须由服务端生成", err)
	}
	if err := app.SyncPrivacyConfigSources(saved.ID); err != nil {
		t.Fatal(err)
	}
	state, err := app.ListPrivacyConfigSources()
	if err != nil || len(state.Sources) != 1 || state.Sources[0].ValueCount != 1 || state.Sources[0].ReviewCount != 1 || state.Sources[0].LastSuccessAt == "" {
		t.Fatal(state, err)
	}
	wire, err := json.Marshal(state)
	if err != nil || bytes.Contains(wire, []byte(secret)) || bytes.Contains(wire, []byte("content_hash")) || bytes.Contains(wire, []byte("resolved_path")) {
		t.Fatal("API 暴露原值或内容摘要", err)
	}
	preview, err := app.PreviewPrivacyConfigSourceImport(saved.ID)
	if err != nil || len(preview.Files) != 1 {
		t.Fatal("按来源 ID 直接加载预览失败", err)
	}
	wire, _ = json.Marshal(preview)
	if bytes.Contains(wire, []byte("source-api-review.example.invalid")) || bytes.Contains(wire, []byte(secret)) {
		t.Fatal("来源预览 API 暴露原值")
	}
	var selected []string
	for _, candidate := range preview.Candidates {
		if candidate.Status == "review" {
			selected = append(selected, candidate.ID)
		}
	}
	if result, err := app.CommitPrivacyConfigImport(preview.ID, selected); err != nil || result.Added != 1 {
		t.Fatal("来源预览应复用现有确认 API", result, err)
	}
	state, err = app.ListPrivacyConfigSources()
	if err != nil || state.Sources[0].ReviewCount != 0 {
		t.Fatal("确认后 API 应返回最新剩余数量", err)
	}
	if _, err := app.PreviewPrivacyConfigSourceImport(0); err == nil {
		t.Fatal("来源预览必须拒绝无效 ID")
	}
	if err := app.DeletePrivacyConfigSource(saved.ID); err != nil {
		t.Fatal(err)
	}
	if exists, err := svc.ExactSecretExists(context.Background(), secret); err != nil || !exists {
		t.Fatal("移除来源不得移除词典原值", err)
	}
	if err := app.SyncPrivacyConfigSources(-1); err == nil {
		t.Fatal("非法 ID 被接受")
	}
}

func TestPrivacyConfigImportAPI_CancelDiscardsPreview(t *testing.T) {
	app := newPrivacyTestAPI(t, newPrivacyTestService(t))
	const secret = "synthetic-config-cancel-password"
	preview, err := app.PreviewPrivacyConfigImport([]PrivacyConfigImportFile{{Name: ".env", Content: "PASSWORD=" + secret}})
	if err != nil || preview.ID == "" || len(preview.Candidates) != 1 || !preview.Candidates[0].Selectable {
		t.Fatalf("配置预览应返回可选候选: %v", err)
	}
	if wire, err := json.Marshal(preview); err != nil || bytes.Contains(wire, []byte(secret)) {
		t.Fatal("配置预览不能返回原值")
	}
	if err := app.CancelPrivacyConfigImport(preview.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.CommitPrivacyConfigImport(preview.ID, []string{preview.Candidates[0].ID}); err == nil {
		t.Fatal("取消的预览不能再提交")
	}
	if secrets, err := app.ListPrivacyExactSecrets(); err != nil || len(secrets) != 0 {
		t.Fatalf("取消预览后不应写入词典: %v", err)
	}
}

type testPrivacySources struct {
	endpoint store.EndpointRecord
	account  store.UpstreamAccountRecord
}

func (s *testPrivacySources) ListEndpoints(context.Context) ([]*store.EndpointRecord, error) {
	return []*store.EndpointRecord{&s.endpoint}, nil
}

func (s *testPrivacySources) ListAccounts(_ context.Context, includeDisabled bool) ([]*store.UpstreamAccountRecord, error) {
	if !includeDisabled {
		return nil, nil
	}
	return []*store.UpstreamAccountRecord{&s.account, {ID: 3, ProviderType: "oauth", CredentialRaw: "synthetic-ignored"}}, nil
}

func (s *testPrivacySources) GetAccount(_ context.Context, id int64) (*store.UpstreamAccountRecord, error) {
	if id != s.account.ID {
		return nil, nil
	}
	return &s.account, nil
}

func TestPrivacySecretImportAPI_MasksAndReloadsCandidates(t *testing.T) {
	ctx := context.Background()
	app := newPrivacyTestAPI(t, newPrivacyTestService(t))
	const endpointBefore, accountBefore = "synthetic-endpoint-original", "synthetic-account-original"
	const endpointAfter, accountAfter = "synthetic-endpoint-updated", "synthetic-account-updated"
	sources := &testPrivacySources{
		endpoint: store.EndpointRecord{ID: 1, Name: "测试端点", Token: endpointBefore},
		account:  store.UpstreamAccountRecord{ID: 2, AccountName: "测试账号", ProviderType: "api_key", CredentialRaw: accountBefore},
	}
	app.Endpoints, app.Accounts = sources, sources
	candidates, err := app.ListPrivacySecretImportCandidates()
	if err != nil || len(candidates) != 2 || candidates[0].SourceType != "endpoint_token" || candidates[1].SourceType != "upstream_account" {
		t.Fatalf("只应列出端点和 API Key 账号候选: %v", err)
	}
	sources.endpoint.Token, sources.account.CredentialRaw = endpointAfter, accountAfter
	for _, candidate := range candidates {
		if _, err := app.ImportPrivacySecretCandidate(ImportPrivacySecretCandidateInput{
			SourceType: candidate.SourceType, SourceRef: candidate.SourceRef, SecretValue: "synthetic-client-override",
		}); err != nil {
			t.Fatal(err)
		}
	}
	secrets, err := app.ListPrivacyExactSecrets()
	if err != nil || len(secrets) != 2 {
		t.Fatalf("应从两个来源导入各一项: %v", err)
	}
	wire, err := json.Marshal([]any{candidates, secrets})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{endpointBefore, accountBefore, endpointAfter, accountAfter} {
		if bytes.Contains(wire, []byte(value)) {
			t.Fatal("候选或词典列表暴露了敏感值原文")
		}
	}
	for _, value := range []string{endpointAfter, accountAfter} {
		if exists, err := app.Privacy.ExactSecretExists(ctx, value); err != nil || !exists {
			t.Fatalf("导入应由后端重新读取来源当前值: %v", err)
		}
	}
}
