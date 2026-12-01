package clientaccess

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"sinuo/internal/service"
)

func TestClaudeSettings_FieldLevelChangesAndRestoration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	seed := `{"theme":"dark","permissions":{"allow":["Read"]},"env":{"LANG":"zh_CN","ANTHROPIC_BASE_URL":""}}`
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := ReadClaudeSettings(path)
	if err != nil || state.BaseURL != (service.ClaudeBaseURL{Present: true}) {
		t.Fatalf("读取空字符串: %+v %v", state.BaseURL, err)
	}
	target := service.ClaudeBaseURL{Present: true, Value: "http://127.0.0.1:18088"}
	if written, err := state.WriteBaseURL(context.Background(), target, nil); !written || err != nil {
		t.Fatalf("接入失败: written=%v err=%v", written, err)
	}
	after, err := ReadClaudeSettings(path)
	if err != nil || after.BaseURL != target {
		t.Fatalf("接入地址未生效: %+v %v", after.BaseURL, err)
	}
	if _, err := after.WriteBaseURL(context.Background(), state.BaseURL, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var before, restored any
	if err := json.Unmarshal([]byte(seed), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, restored) {
		t.Fatal("解除接入未完整保留其他字段")
	}
}

func TestClaudeSettings_MissingMalformedAndConcurrentChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude", "settings.json")
	state, err := ReadClaudeSettings(path)
	if err != nil || state.BaseURL.Present {
		t.Fatalf("缺文件应读取为空: %+v %v", state.BaseURL, err)
	}
	target := service.ClaudeBaseURL{Present: true, Value: "http://127.0.0.1:18088"}
	if _, err := state.WriteBaseURL(context.Background(), target, nil); err != nil {
		t.Fatal(err)
	}
	state, err = ReadClaudeSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := `{"env":{"FOO":"bar","ANTHROPIC_BASE_URL":"https://example.test/"}}`
	if err := os.WriteFile(path, []byte(replacement), 0o600); err != nil {
		t.Fatal(err)
	}
	if written, err := state.WriteBaseURL(context.Background(), service.ClaudeBaseURL{}, nil); written || err == nil {
		t.Fatalf("同时编辑应拒绝覆盖: written=%v err=%v", written, err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != replacement {
		t.Fatalf("手改文件应原样保留: err=%v", err)
	}
	for _, malformed := range []string{`{`, `null`, `{"env":null}`, `{"env":{"ANTHROPIC_BASE_URL":null}}`, `{"env":{"A":1,"A":2}}`} {
		if err := os.WriteFile(path, []byte(malformed), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadClaudeSettings(path); err == nil {
			t.Fatalf("不安全结构应拒绝处理: %s", malformed)
		}
	}
}

func TestClaudeSettings_CredentialPrecedenceAndMaskedURL(t *testing.T) {
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "process-token")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	path, err := ClaudeSettingsPath()
	if err != nil || path != filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json") {
		t.Fatalf("未使用 CLAUDE_CONFIG_DIR: %q %v", path, err)
	}
	if err := os.WriteFile(path, []byte(`{"apiKeyHelper":"private command","env":{"ANTHROPIC_AUTH_TOKEN":"wrong-token","ANTHROPIC_API_KEY":"main-token","ANTHROPIC_BASE_URL":"https://user:password@example.test/private-path?a=private-query"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := ReadClaudeSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if state.MatchesMainToken("main-token") || state.MatchesMainToken("process-token") || !state.MatchesMainToken("wrong-token") {
		t.Fatal("应按用户设置里的 AUTH_TOKEN 核验，不能跳到 API Key 或同名进程值")
	}
	if got := strings.Join(state.SubscriptionConflicts(), ","); got != "ANTHROPIC_AUTH_TOKEN,ANTHROPIC_API_KEY,apiKeyHelper" {
		t.Fatalf("只返回凭据字段名: %q", got)
	}
	if got := DisplayClaudeBaseURL(state.BaseURL); got != "https://example.test/…" {
		t.Fatalf("预览地址应隐藏可能包含凭据的部分: %q", got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "relative")
	if _, err := ClaudeSettingsPath(); err == nil {
		t.Fatal("相对配置目录的结果会依赖 Claude Code 启动位置，应拒绝")
	}
}
