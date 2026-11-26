package codexhistory

// 配置优先级改写自 codex-threadripper v0.3.6 src/codex_config.rs。
// 许可见 THIRD_PARTY_NOTICES.txt。

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
)

const (
	defaultProvider = "openai"
	stateDBName     = "state_5.sqlite"
)

type codexConfig struct {
	ModelProvider  *string
	SQLiteHome     *string
	Profile        *string
	LegacyProfiles any
}

type effectiveCodexConfig struct {
	profile         string
	target          string
	providerSource  string
	sqlitePath      string
	sqliteSource    string
	fingerprint     string
	fileFingerprint string
	configPaths     []string
}

func resolveCodexConfig(home, profile, sqliteEnv, workDir string) (effectiveCodexConfig, error) {
	mainPath := filepath.Join(home, "config.toml")
	var config codexConfig
	mainRaw, err := readCodexConfig(mainPath, &config, true)
	if err != nil {
		return effectiveCodexConfig{}, err
	}
	fp := sha256.New()
	hashConfigFile(fp, mainPath, mainRaw)
	result := effectiveCodexConfig{providerSource: "默认 openai", sqliteSource: "CODEX_HOME 默认目录"}
	if mainRaw != nil {
		result.configPaths = append(result.configPaths, mainPath)
	}
	if config.ModelProvider != nil {
		result.providerSource = mainPath
	}
	if config.SQLiteHome != nil {
		result.sqliteSource = mainPath
	}
	explicitProfile := profile != ""
	if !explicitProfile && config.Profile != nil {
		profile = *config.Profile
	}
	result.profile = profile
	if profile != "" {
		if !validCodexProfile(profile) {
			return effectiveCodexConfig{}, fmt.Errorf("Codex profile 名称只允许 ASCII 字母、数字、下划线和连字符")
		}
		profilePath := filepath.Join(home, profile+".config.toml")
		var overlay codexConfig
		profileRaw, err := readCodexConfig(profilePath, &overlay, false)
		if err != nil {
			return effectiveCodexConfig{}, err
		}
		hashConfigFile(fp, profilePath, profileRaw)
		if profileRaw != nil {
			result.configPaths = append(result.configPaths, profilePath)
			if overlay.ModelProvider != nil {
				config.ModelProvider = overlay.ModelProvider
				result.providerSource = profilePath
			}
			if overlay.SQLiteHome != nil {
				config.SQLiteHome = overlay.SQLiteHome
				result.sqliteSource = profilePath
			}
		} else {
			provider, found, err := legacyProvider(config.LegacyProfiles, profile)
			if err != nil {
				return effectiveCodexConfig{}, fmt.Errorf("解析 Codex 配置 %s: %w", mainPath, err)
			}
			if provider != nil {
				config.ModelProvider = provider
				result.providerSource = mainPath + " [profiles." + profile + "]"
			}
			if !found && explicitProfile {
				return effectiveCodexConfig{}, fmt.Errorf("找不到 Codex profile %q，已检查 %s 和 %s 中的 [profiles.%s]", profile, profilePath, mainPath, profile)
			}
		}
	}
	if config.ModelProvider != nil && strings.TrimSpace(*config.ModelProvider) != "" {
		result.target = *config.ModelProvider
	} else {
		result.target = defaultProvider
		result.providerSource = "默认 openai"
	}

	sqliteHome := home
	switch {
	case config.SQLiteHome != nil && strings.TrimSpace(*config.SQLiteHome) != "":
		sqliteHome = resolveConfigPath(home, strings.TrimSpace(*config.SQLiteHome))
	case strings.TrimSpace(sqliteEnv) != "":
		sqliteHome = resolveConfigPath(workDir, strings.TrimSpace(sqliteEnv))
		result.sqliteSource = "CODEX_SQLITE_HOME"
	default:
		result.sqliteSource = "CODEX_HOME 默认目录"
	}
	if !filepath.IsAbs(sqliteHome) {
		return effectiveCodexConfig{}, fmt.Errorf("无法确定 Codex SQLite 目录的绝对路径")
	}
	result.sqlitePath = filepath.Join(sqliteHome, stateDBName)
	hashConfigValue(fp, []byte(profile))
	result.fileFingerprint = fmt.Sprintf("%x", fp.Sum(nil))
	hashConfigValue(fp, []byte(result.sqlitePath))
	hashConfigValue(fp, []byte(result.sqliteSource))
	result.fingerprint = fmt.Sprintf("%x", fp.Sum(nil))
	return result, nil
}

func validCodexProfile(profile string) bool {
	for _, c := range profile {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return profile != ""
}

func resolveConfigPath(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}

func readCodexConfig(path string, config *codexConfig, main bool) ([]byte, error) {
	// 区分不存在的可选文件与存在但无法读取的链接或目录。
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("检查 Codex 配置 %s: %w", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("读取 Codex 配置 %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Codex 配置 %s 不是普通文件", path)
	}
	file, err := os.OpenFile(path, os.O_RDONLY|rolloutOpenFlags, 0)
	if err != nil {
		return nil, fmt.Errorf("读取 Codex 配置 %s: %w", path, err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("读取 Codex 配置 %s: %w", path, err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("读取时 Codex 配置 %s 已变化", path)
	}
	raw, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("读取 Codex 配置 %s: %w", path, err)
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("Codex 配置 %s 不是有效的 UTF-8 文件", path)
	}
	// TOML 键区分大小写，按实际键读取，避免结构体解码的大小写折叠。
	var values map[string]any
	if err := toml.Unmarshal(raw, &values); err != nil {
		// TOML 内容可能含令牌，报错只展示位置。
		var invalid *toml.DecodeError
		if errors.As(err, &invalid) {
			line, col := invalid.Position()
			return nil, fmt.Errorf("解析 Codex 配置 %s 第 %d 行第 %d 列失败（TOML 语法或字段类型错误）", path, line, col)
		}
		return nil, fmt.Errorf("解析 Codex 配置 %s 失败（TOML 语法或字段类型错误）", path)
	}
	for _, field := range []struct {
		key   string
		value **string
	}{
		{"model_provider", &config.ModelProvider},
		{"sqlite_home", &config.SQLiteHome},
	} {
		value, err := configString(values, field.key)
		if err != nil {
			return nil, fmt.Errorf("解析 Codex 配置 %s: %w", path, err)
		}
		*field.value = value
	}
	if main {
		config.Profile, err = configString(values, "profile")
		if err != nil {
			return nil, fmt.Errorf("解析 Codex 配置 %s: %w", path, err)
		}
		config.LegacyProfiles = values["profiles"]
	}
	return raw, nil
}

func legacyProvider(raw any, name string) (*string, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	profiles, ok := raw.(map[string]any)
	if !ok {
		return nil, false, errors.New("profiles 应为表")
	}
	value, found := profiles[name]
	if !found {
		return nil, false, nil
	}
	profile, ok := value.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("profiles.%s 应为表", name)
	}
	provider, err := configString(profile, "model_provider")
	return provider, true, err
}

func configString(values map[string]any, key string) (*string, error) {
	raw, found := values[key]
	if !found {
		return nil, nil
	}
	value, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("%s 应为字符串", key)
	}
	return &value, nil
}

func hashConfigFile(fp hash.Hash, path string, raw []byte) {
	hashConfigValue(fp, []byte(path))
	if raw == nil {
		_, _ = fp.Write([]byte{0})
		return
	}
	_, _ = fp.Write([]byte{1})
	hashConfigValue(fp, raw)
}

func hashConfigValue(fp hash.Hash, value []byte) {
	var length [8]byte
	binary.LittleEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = fp.Write(length[:])
	_, _ = fp.Write(value)
}
