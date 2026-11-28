package clientaccess

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

var (
	mainSelection        = []string{"model_provider"}
	mainProfile          = []string{"profile"}
	subscriptionAddress  = []string{"openai_base_url"}
	managedProviderTable = []string{"model_providers", ManagedProvider}
	localProviderTable   = []string{"model_providers", "local"}
)

// ConfigFieldValue 用于私有恢复记录。用户原填的 openai_base_url 字面量可能包含密钥。
type ConfigFieldValue struct {
	Present bool   `json:"present"`
	Digest  string `json:"digest,omitempty"`
	Literal string `json:"literal,omitempty"`
}

type ConfigFieldRecord struct {
	Path   []string         `json:"path"`
	Before ConfigFieldValue `json:"before"`
	After  ConfigFieldValue `json:"after"`
}

type configValue struct {
	present bool
	literal string
	value   any
}

func (d *configDoc) field(path []string) (configValue, error) {
	value, found, err := d.lookup(path)
	if err != nil || !found {
		return configValue{}, err
	}
	location, indexed := d.fields[configKey(path)]
	switch value.(type) {
	case string, int64, bool:
		if indexed {
			return configValue{true, string(d.raw[location.value.start:location.value.end]), value}, nil
		}
	}
	return configValue{}, errConfigLayout
}

func (d *configDoc) stringField(path []string) (configValue, error) {
	field, err := d.field(path)
	if err == nil && field.present {
		if _, ok := field.value.(string); !ok {
			err = errors.New("字段应为字符串")
		}
	}
	return field, err
}

func configScalar(value any) configValue {
	switch v := value.(type) {
	case int64:
		return configValue{true, fmt.Sprint(v), v}
	case bool:
		return configValue{true, fmt.Sprint(v), v}
	case string:
		// JSON 双引号字面量的转义包含于 TOML 基本字符串语法，
		// 额外转义 TOML 禁止直接出现的 DEL。
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(v)
		literal := strings.ReplaceAll(strings.TrimSuffix(encoded.String(), "\n"), "\x7f", `\u007F`)
		return configValue{true, literal, v}
	}
	return configValue{}
}

func (v configValue) stringValue() string {
	s, _ := v.value.(string)
	return s
}

func (v configValue) saved(path []string, keepLiteral bool) ConfigFieldValue {
	if !v.present {
		return ConfigFieldValue{}
	}
	content, _ := json.Marshal(v.value)
	out := ConfigFieldValue{Present: true, Digest: configHash(content)}
	if keepLiteral && canSaveConfigLiteral(path, v) {
		out.Literal = v.literal
	}
	return out
}

func (v ConfigFieldValue) equal(other ConfigFieldValue) bool {
	return v.Present == other.Present && v.Digest == other.Digest
}

func (v ConfigFieldValue) restore(path []string) (configValue, error) {
	if !v.Present {
		return configValue{}, nil
	}
	if v.Literal == "" {
		return configValue{}, errors.New("原值含敏感内容，须手工恢复")
	}
	const key = "original"
	doc, err := parseConfigDoc([]byte(key + " = " + v.Literal))
	if err != nil || len(doc.values) != 1 {
		return configValue{}, errors.New("私有记录中的字段原值无效")
	}
	value, err := doc.field([]string{key})
	if err != nil || value.literal != v.Literal || !v.equal(value.saved(path, false)) || !canSaveConfigLiteral(path, value) {
		return configValue{}, errors.New("私有记录中的字段原值无法验证")
	}
	return value, nil
}

func configHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func canSaveConfigLiteral(path []string, value configValue) bool {
	s, isString := value.value.(string)
	switch path[len(path)-1] {
	case "model_provider":
		return isString && safeConfigProvider(s)
	case "openai_base_url":
		return isString
	case "base_url", "model_catalog_url":
		return isString && (s == "" || safeConfigURL(s))
	case "experimental_bearer_token":
		return isString && s == ""
	case "wire_api":
		return isString && s == "responses"
	case "requires_openai_auth", "supports_websockets", "api_key_model_discovery":
		_, ok := value.value.(bool)
		return ok
	case "stream_max_retries":
		_, ok := value.value.(int64)
		return ok
	}
	return false
}

func safeConfigProvider(s string) bool {
	if len(s) > 128 || strings.TrimSpace(s) != s {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_.-", c)) {
			return false
		}
	}
	return true
}

func safeConfigURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") || u.RawPath != "" {
		return false
	}
	// 这些地址可直接展示，也可保存为受管 provider 表的字段原值。
	if u.Scheme == "https" && (u.Host == "api.openai.com" || u.Host == "chatgpt.com") {
		return slices.Contains([]string{"", "/", "/v1", "/backend-api", "/backend-api/codex"}, u.Path)
	}
	if u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1") {
		return slices.Contains([]string{"", "/", "/v1", "/v1/models", "/backend-api", "/backend-api/codex"}, u.Path)
	}
	return false
}

func displayConfigValue(path []string, value configValue) string {
	if !value.present {
		return "（缺省）"
	}
	switch path[len(path)-1] {
	case "experimental_bearer_token":
		return "（令牌已隐藏）"
	case "openai_base_url", "base_url", "model_catalog_url":
		if !safeConfigURL(value.stringValue()) {
			return "（地址已隐藏）"
		}
	case "model_provider":
		if !safeConfigProvider(value.stringValue()) {
			return "（值已隐藏）"
		}
	case "name":
		// 名称由用户提供，界面不展示其中可能误填的凭据。
		if value.stringValue() != "OpenAI" {
			return "（保留的模板名称）"
		}
	}
	return configScalar(value.value).literal
}

func configFieldPath(table []string, name string) []string {
	return append(append([]string(nil), table...), name)
}

func validMainBearer(token string) bool {
	return token != "" && !strings.ContainsFunc(token, func(c rune) bool {
		return unicode.IsSpace(c) || unicode.IsControl(c)
	})
}
