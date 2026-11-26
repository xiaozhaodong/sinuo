package codexhistory

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCodexHistoryOnlyObservedStoreIsCurrent(t *testing.T) {
	t.Setenv("CODEX_SQLITE_HOME", "")
	home := t.TempDir()
	cli := codexFixture(t, home, stateDBName, "")
	app := codexFixture(t, home, filepath.Join("sqlite", stateDBName), "")
	codexFixture(t, home, filepath.Join("backups", stateDBName), "")
	snapshot := []processStore{
		{path: cli, evidence: StoreUse{Client: "Codex CLI", Target: "openai"}},
		{path: cli, evidence: StoreUse{Client: "Codex App", Target: "openai"}},
	}
	state, err := discoverWithProcesses(t.Context(), home, "", fakeCodexFiles(snapshot))
	if err != nil || len(state.Stores) != 2 || state.Stores[0].Path != cli || state.Stores[0].Candidate ||
		len(state.Stores[0].Uses) != 2 || state.Stores[1].Path != app || !state.Stores[1].Candidate {
		t.Fatalf("detection: %+v, %v", state, err)
	}
	idle, err := discoverWithProcesses(t.Context(), home, "", fakeCodexFiles(nil))
	if err != nil || !idle.Stores[0].Candidate || !idle.Stores[1].Candidate || idle.SelectionReason == "" {
		t.Fatalf("ambiguity after exit: %+v, %v", idle, err)
	}
}

func TestCodexHistorySeparateStoresAndConflictingTargets(t *testing.T) {
	t.Setenv("CODEX_SQLITE_HOME", "")
	home := t.TempDir()
	cli := codexFixture(t, home, stateDBName, "")
	app := codexFixture(t, t.TempDir(), stateDBName, "")
	observed := fakeCodexFiles([]processStore{
		{path: cli, evidence: StoreUse{Client: "Codex CLI", Target: "openai"}},
		{path: app, evidence: StoreUse{Client: "Codex app-server", Target: "sinuo1"}},
	})
	state, err := discoverWithProcesses(t.Context(), home, "", observed)
	if err != nil || len(state.Stores) != 2 || state.Stores[0].Candidate || state.Stores[1].Candidate ||
		!slices.ContainsFunc(state.Stores, func(store Store) bool { return store.Path == app && store.Target == "sinuo1" }) ||
		!strings.Contains(state.SelectionReason, "分别") {
		t.Fatalf("separate targets: %+v, %v", state, err)
	}
	conflict := fakeCodexFiles([]processStore{
		{path: cli, evidence: StoreUse{Client: "Codex CLI", Target: "openai"}},
		{path: cli, evidence: StoreUse{Client: "Codex app-server", Target: "sinuo1"}},
	})
	state, err = discoverWithProcesses(t.Context(), home, "", conflict)
	if err != nil || len(state.Stores) != 1 || state.Stores[0].Target != "" || len(state.Stores[0].Uses) != 2 ||
		!strings.Contains(state.SelectionReason, "无法唯一确定") {
		t.Fatalf("same store conflicting targets: %+v, %v", state, err)
	}
}

func TestCodexHistoryFileIdentityAndAliasWAL(t *testing.T) {
	t.Setenv("CODEX_SQLITE_HOME", "")
	home := t.TempDir()
	cli := codexFixture(t, home, stateDBName, "same file")
	app := filepath.Join(filepath.Dir(cli), "sqlite", stateDBName)
	if err := os.MkdirAll(filepath.Dir(app), 0700); err != nil {
		t.Fatal(err)
	}
	id, atime, info, err := fileMetadata(cli)
	if err != nil || id == "" || atime.IsZero() {
		t.Fatalf("file metadata: %s %v %v", id, atime, err)
	}
	if err := os.Link(cli, app); err != nil {
		t.Fatal(err)
	}
	alias, _, newInfo, err := fileMetadata(app)
	if err != nil || alias != id || !os.SameFile(info, newInfo) {
		t.Fatalf("hard link identity: %s %s %v", id, alias, err)
	}
	if links, err := fileLinkCount(app, newInfo); err != nil || links != 2 {
		t.Fatalf("hard link count: %d %v", links, err)
	}
	state, err := discoverWithProcesses(t.Context(), home, "", fakeCodexFiles([]processStore{
		{path: cli, evidence: StoreUse{Client: "Codex CLI", Target: "openai"}},
		{path: app, evidence: StoreUse{Client: "Codex App", Target: "openai"}},
	}))
	if err != nil || len(state.Stores) != 1 || state.Stores[0].Target != "" || !state.Stores[0].ConflictingAliases || len(state.Stores[0].Aliases) != 1 {
		t.Fatalf("hardlink aliases and WAL ambiguity: %+v, %v", state, err)
	}
	replacement := codexFixture(t, filepath.Dir(cli), "replacement", "different file")
	if err := os.Rename(replacement, cli); err != nil {
		t.Fatal(err)
	}
	replacementID, _, _, err := fileMetadata(cli)
	if err != nil || replacementID == id {
		t.Fatalf("replacement identity: %s %s %v", id, replacementID, err)
	}
}

func fakeCodexFiles(files []processStore) func(context.Context, string, []Store) ([]processStore, error) {
	return func(context.Context, string, []Store) ([]processStore, error) { return files, nil }
}
