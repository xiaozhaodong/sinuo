package codexhistory_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"sinuo/internal/clientaccess"
	"sinuo/internal/codexhistory"
)

func TestMissingAncestorResolution(t *testing.T) {
	for _, tc := range []struct {
		name     string
		dangling bool
		run      func(t *testing.T, home, target string)
	}{
		{
			name: "history resolves missing home through symlink",
			run: func(t *testing.T, home, target string) {
				history := codexhistory.NewWithProcessChecks(home, t.TempDir(), nil, nil)
				discovery, err := history.ResolveLinkedConfig("")
				if err != nil || discovery.Home != target || len(discovery.ConfigPaths) != 0 {
					t.Fatalf("unexpected discovery: home=%q files=%v err=%v", discovery.Home, discovery.ConfigPaths, err)
				}
			},
		},
		{
			name:     "client preview rejects dangling ancestor",
			dangling: true,
			run: func(t *testing.T, home, _ string) {
				_, err := clientaccess.PlanConfig(clientaccess.ConfigOptions{
					Home: home, Action: clientaccess.ConfigEnroll, EnrollTarget: clientaccess.ManagedProvider, MainPort: 8088,
				})
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected dangling symlink error, got %v", err)
				}
			},
		},
		{
			name: "client apply creates missing directories at verified target",
			run: func(t *testing.T, home, target string) {
				plan, err := clientaccess.PlanConfig(clientaccess.ConfigOptions{
					Home: home, Action: clientaccess.ConfigEnroll, EnrollTarget: clientaccess.ManagedProvider, MainPort: 8088,
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("preview must leave the directory missing, got %v", err)
				}
				result, err := plan.Apply(t.Context(), clientaccess.ConfigApplyOptions{})
				configPath := filepath.Join(target, "config.toml")
				if err != nil || len(result.Files) != 1 || result.Files[0].Path != configPath {
					t.Fatalf("unexpected configuration write: files=%d err=%v", len(result.Files), err)
				}
				if _, err := os.Stat(configPath); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(base, "target")
			if !tc.dangling {
				if err := os.Mkdir(target, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(base, "link")
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("symlink unsupported: %v", err)
			}
			tc.run(t, filepath.Join(link, "nested", ".codex"), filepath.Join(target, "nested", ".codex"))
		})
	}
}
