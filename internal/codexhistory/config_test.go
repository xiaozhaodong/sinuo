package codexhistory

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexHistoryConfigProfileSources(t *testing.T) {
	home, workDir := codexTempDir(t), codexTempDir(t)
	main := codexFixture(t, home, "config.toml", `model_provider = "main"
profile = "selected"
sqlite_home = "explicit"

[profiles.selected]
model_provider = "legacy"
sqlite_home = "ignored"
`)
	profile := codexFixture(t, home, "selected.config.toml", `# 继承主配置字段，不走旧表
[features]
foo = true
`)
	override := codexFixture(t, home, "Work-2_profile.config.toml", `model_provider = "custom"
sqlite_home = "private"
`)
	config, err := resolveCodexConfig(home, "", "env", workDir)
	if err != nil || config.target != "main" || config.providerSource != main ||
		config.sqlitePath != filepath.Join(home, "explicit", stateDBName) || config.sqliteSource != main ||
		len(config.configPaths) != 2 || config.configPaths[1] != profile {
		t.Fatalf("independent profile inheritance: %+v, %v", config, err)
	}
	selected, err := resolveCodexConfig(home, "Work-2_profile", "env", workDir)
	if err != nil || selected.target != "custom" || selected.configPaths[1] != override ||
		selected.providerSource != override || selected.sqliteSource != override ||
		selected.sqlitePath != filepath.Join(home, "private", stateDBName) || selected.fingerprint == config.fingerprint {
		t.Fatalf("profile override: %+v, %v", selected, err)
	}
	if err := os.Remove(profile); err != nil {
		t.Fatal(err)
	}
	legacy, err := resolveCodexConfig(home, "", "env", workDir)
	if err != nil || legacy.target != "legacy" || legacy.providerSource != main+" [profiles.selected]" ||
		legacy.sqlitePath != config.sqlitePath || len(legacy.configPaths) != 1 || legacy.fingerprint == config.fingerprint {
		t.Fatalf("legacy profile: %+v, %v", legacy, err)
	}
}

func TestCodexHistoryConfigDefaultAndEnvironment(t *testing.T) {
	home, dir := codexTempDir(t), codexTempDir(t)
	config, err := resolveCodexConfig(home, "", "", dir)
	if err != nil || config.target != "openai" || config.sqlitePath != filepath.Join(home, stateDBName) || len(config.configPaths) != 0 {
		t.Fatalf("missing optional config: %+v %v", config, err)
	}
	env, err := resolveCodexConfig(home, "", "relative", dir)
	if err != nil || env.sqlitePath != filepath.Join(dir, "relative", stateDBName) ||
		env.sqliteSource != "CODEX_SQLITE_HOME" || env.fingerprint == config.fingerprint {
		t.Fatalf("environment fallback: %+v %v", env, err)
	}
	path := codexFixture(t, home, "config.toml", "profile = \"absent\"\nmodel_provider = \" \"\n")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	implicit, err := resolveCodexConfig(home, "", "", dir)
	if err != nil || implicit.target != "openai" || len(implicit.configPaths) != 1 {
		t.Fatalf("missing implicit profile: %+v %v", implicit, err)
	}
	for _, profile := range []string{"absent", "../escape", "Work 2", "测试"} {
		if _, err := resolveCodexConfig(home, profile, "", dir); err == nil {
			t.Errorf("invalid or missing profile %q accepted", profile)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("config modified by reading: %v", err)
	}
}

func TestCodexHistoryConfigInvalidTypesAndSyntax(t *testing.T) {
	for _, raw := range []string{
		"model_provider = 123", "sqlite_home = [\"dir\"]", "profile = true",
		"profile = \"selected\"\nprofiles.selected.model_provider = false",
		"model_provider = \"unclosed secret-value",
	} {
		home := codexTempDir(t)
		path := codexFixture(t, home, "config.toml", raw)
		_, err := resolveCodexConfig(home, "", "", home)
		if err == nil || !strings.Contains(err.Error(), path) || strings.Contains(err.Error(), "secret-value") {
			t.Errorf("unsafe or missing configuration diagnostic: %v", err)
		}
	}
	home := codexTempDir(t)
	codexFixture(t, home, "config.toml", "profile = \"work\"\n[profiles.work]\nmodel_provider = \"legacy\"")
	path := codexFixture(t, home, "work.config.toml", "model_provider = 123")
	if _, err := resolveCodexConfig(home, "", "", home); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("invalid independent file fell back to legacy: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveCodexConfig(home, "", "", home); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("unreadable independent file fell back to legacy: %v", err)
	}
}

func TestCodexHistoryConfigKeysAreCaseSensitive(t *testing.T) {
	home := codexTempDir(t)
	codexFixture(t, home, "config.toml", "MODEL_PROVIDER = 'custom'\nsqlite_Home = 'unexpected'\nPROFILE = 18\n")
	config, err := resolveCodexConfig(home, "", "", home)
	if err != nil || config.target != defaultProvider || config.sqlitePath != filepath.Join(home, stateDBName) {
		t.Fatalf("capitalized unknown fields affected config: %+v, %v", config, err)
	}
}

func codexTempDir(t *testing.T) string {
	t.Helper()
	dir, err := canonicalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func codexFixture(t *testing.T, dir, name, value string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	path, err := canonicalPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestIndependentProfileIgnoresUnusedLegacyTypes(t *testing.T) {
	home := codexTempDir(t)
	codexFixture(t, home, "config.toml", "profile='work'\n[profiles.work]\nmodel_provider = 123\n[profiles.unrelated]\nmodel_provider = true")
	codexFixture(t, home, "work.config.toml", "model_provider='sinuo1'")
	actual, err := resolveCodexConfig(home, "", "", "")
	if err != nil || actual.target != "sinuo1" {
		t.Fatal(actual, err)
	}
}
