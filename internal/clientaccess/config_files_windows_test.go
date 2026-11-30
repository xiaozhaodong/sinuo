//go:build windows

package clientaccess

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestEnsureConfigDirRejectsWindowsJunction(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "real-target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	rootDir := filepath.Join(base, "root")
	if err := os.MkdirAll(rootDir, 0o700); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(rootDir, ".codex")
	cmd := exec.Command("cmd", "/c", "mklink", "/J", junction, target)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, string(out))
	}
	cfgPath := filepath.Join(junction, "sub", "config.toml")
	if root, _, err := openVerifiedConfigDir(configFile{LogicalPath: cfgPath, Path: cfgPath}, true); err == nil {
		_ = root.Close()
		t.Fatal("expected openVerifiedConfigDir to reject Windows directory junction")
	}
}

func TestRenameConfigFileNoReplacePreservesExisting(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := os.WriteFile(filepath.Join(dir, "stage.tmp"), []byte("new-stage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	existingContent := "user-created-concurrently\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(existingContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := renameConfigFileNoReplace(root, "stage.tmp", "config.toml"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist when target already exists, got %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	if err != nil || string(got) != existingContent {
		t.Fatalf("existing file must be preserved byte-for-byte, err=%v got=%q", err, string(got))
	}
}
