package clientaccess

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"sinuo/internal/service"
)

const claudeBaseURLKey = "ANTHROPIC_BASE_URL"

// Claude Code 优先用 Bearer Token，其次使用 API Key。
var claudeCredentialKeys = [...]string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY"}

// DisplayClaudeBaseURL 保留可辨认的地址，省略可能包含凭据的账号、路径和参数。
func DisplayClaudeBaseURL(u service.ClaudeBaseURL) string {
	if !u.Present {
		return "未设置"
	}
	if u.Value == "" {
		return "空字符串"
	}
	parsed, err := url.Parse(u.Value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return "自定义值（已隐藏）"
	}
	address := parsed.Scheme + "://" + parsed.Host
	if parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return address + "/…"
	}
	return address + parsed.Path
}

// ClaudeSettingsPath 返回本进程所见的 Claude Code 用户级设置路径。
func ClaudeSettingsPath() (string, error) {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir != "" && !filepath.IsAbs(dir) {
		return "", errors.New("CLAUDE_CONFIG_DIR 须使用绝对路径，才能确定 Claude Code 用户级配置的位置")
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("定位 Claude Code 用户目录: %w", err)
		}
		dir = filepath.Join(home, ".claude")
	}
	return filepath.Join(dir, "settings.json"), nil
}

// ClaudeSettings 是用户级 JSON 的只读快照，供预览与原子更新单个地址字段。
type ClaudeSettings struct {
	file    configFile
	root    map[string]json.RawMessage
	env     map[string]json.RawMessage
	BaseURL service.ClaudeBaseURL
}

func (s ClaudeSettings) ResolvedPath() string { return s.file.Path }

// Verify 核对文件位置、身份和内容仍与此次读取时一致。
func (s ClaudeSettings) Verify() error { return checkConfigFiles([]configFile{s.file}) }

func ReadClaudeSettings(path string) (ClaudeSettings, error) {
	file, raw, err := readConfigFile(path)
	if err != nil {
		return ClaudeSettings{}, fmt.Errorf("读取 Claude Code 用户设置失败: %w", err)
	}
	s := ClaudeSettings{file: file, root: make(map[string]json.RawMessage), env: make(map[string]json.RawMessage)}
	if file.Identity == "" {
		return s, nil
	}
	if s.root, err = decodeClaudeSettingsObject(raw); err != nil {
		return ClaudeSettings{}, fmt.Errorf("Claude Code settings.json %w", err)
	}
	if value, exists := s.root["env"]; exists {
		if s.env, err = decodeClaudeSettingsObject(value); err != nil {
			return ClaudeSettings{}, fmt.Errorf("Claude Code settings.json 的 env %w", err)
		}
	}
	if raw, exists := s.env[claudeBaseURLKey]; exists {
		value, ok := claudeSettingString(raw)
		if !ok {
			return ClaudeSettings{}, errors.New("Claude Code settings.json 的 env.ANTHROPIC_BASE_URL 必须是字符串")
		}
		s.BaseURL = service.ClaudeBaseURL{Present: true, Value: value}
	}
	return s, nil
}

func decodeClaudeSettingsObject(raw []byte) (map[string]json.RawMessage, error) {
	if trimmed := bytes.TrimSpace(raw); !json.Valid(trimmed) || trimmed[0] != '{' {
		return nil, errors.New("必须是有效的 JSON 对象")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	_, _ = d.Token() // json.Valid 已验证起始符、对象内容及末尾。
	object := make(map[string]json.RawMessage)
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, err
		}
		name := key.(string)
		if _, exists := object[name]; exists {
			return nil, errors.New("含有重复字段，无法安全更新")
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		object[name] = value
	}
	return object, nil
}

func claudeSettingString(raw json.RawMessage) (string, bool) {
	var value *string
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return "", false
	}
	return *value, true
}

// SubscriptionConflicts 只返回可能接管 Claude 订阅鉴权的字段名。
func (s ClaudeSettings) SubscriptionConflicts() []string {
	var conflicts []string
	for _, key := range claudeCredentialKeys {
		if _, present := s.credential(key); present {
			conflicts = append(conflicts, key)
		}
	}
	if claudeCredentialPresent(s.root["apiKeyHelper"]) {
		conflicts = append(conflicts, "apiKeyHelper")
	}
	return conflicts
}

func (s ClaudeSettings) credential(key string) (string, bool) {
	if raw, configured := s.env[key]; configured {
		value, _ := claudeSettingString(raw)
		return strings.TrimSpace(value), claudeCredentialPresent(raw)
	}
	value := strings.TrimSpace(os.Getenv(key))
	return value, value != ""
}

func claudeCredentialPresent(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return false
	}
	value, ok := claudeSettingString(raw)
	return !ok || strings.TrimSpace(value) != ""
}

// MatchesMainToken 仅核对明确已设置的令牌，不执行 apiKeyHelper。
func (s ClaudeSettings) MatchesMainToken(token string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	for _, key := range claudeCredentialKeys {
		if value, present := s.credential(key); present {
			return subtle.ConstantTimeCompare([]byte(token), []byte(value)) == 1
		}
	}
	return false
}

// WriteBaseURL 原子更新 env.ANTHROPIC_BASE_URL，保留 env 内外的其他值。
// fresh 在替换前复核外部条件，现有文件的内容和身份也会被重读校验。
func (s ClaudeSettings) WriteBaseURL(ctx context.Context, target service.ClaudeBaseURL, fresh func() error) (bool, error) {
	if s.BaseURL == target {
		return false, nil
	}
	root, env := maps.Clone(s.root), maps.Clone(s.env)
	if target.Present {
		env[claudeBaseURLKey], _ = json.Marshal(target.Value)
	} else {
		delete(env, claudeBaseURLKey)
	}
	envJSON, err := json.Marshal(env)
	if err != nil {
		return false, err
	}
	root["env"] = envJSON
	next, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return false, err
	}
	next = append(next, '\n')
	record := ConfigFileRecord{AfterHash: configHash(next)}
	_, committed, err := writeConfigFile(ctx, ConfigApplyOptions{Guard: fresh}, s.file, next, false, &record, s.Verify)
	if err != nil {
		return committed, fmt.Errorf("写入 Claude Code 用户设置失败: %w", err)
	}
	return committed, nil
}
