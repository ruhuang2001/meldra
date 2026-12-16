package app

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceWalkSkipsLinkedWorktreeGitFile(t *testing.T) {
	t.Parallel()
	_, git := commitFixture(t)
	linked := filepath.Join(t.TempDir(), "linked")
	git("worktree", "add", "-q", "--detach", linked, "HEAD")
	writeFileMode(t, filepath.Join(linked, "note.txt"), "gitdir: visible\n", 0o644)
	w, _ := testWorkspace(t, linked, "", false)
	listing, err := callTool(t, w, "list_files", map[string]any{"path": "."})
	if err != nil || strings.Contains(listing, ".git") || !strings.Contains(listing, "note.txt") {
		t.Errorf("list_files = %q, %v", listing, err)
	}
	hits, err := callTool(t, w, "search_files", map[string]any{"query": "gitdir:"})
	if err != nil || hits != "note.txt:1:gitdir: visible\n" {
		t.Errorf("search_files = %q, %v", hits, err)
	}
}
