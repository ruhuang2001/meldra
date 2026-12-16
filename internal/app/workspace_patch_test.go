package app

import (
	"os"
	"path/filepath"
	"testing"
)

func checkPatchFile(t *testing.T, root, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(root, name))
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, %v; want %q", name, got, err, want)
	}
}

func TestWorkspacePatchLineBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, before, hunks, after string }{
		{"prepend", "A\nB\n", "@@ -0,0 +1 @@\n+X\n", "X\nA\nB\n"},
		{"insert", "A\nB\n", "@@ -1,0 +2 @@\n+X\n", "A\nX\nB\n"},
		{"append", "A\nB\n", "@@ -2,0 +3 @@\n+X\n", "A\nB\nX\n"},
		{"empty", "", "@@ -0,0 +1 @@\n+X\n", "X\n"},
		{"blank line", "", "@@ -0,0 +1 @@\n+\n", "\n"},
		{"unterminated", "A\nB", "@@ -1,0 +2 @@\n+X\n", "A\nX\nB"},
		{"SQL", "-- name\nselect 1;\n", "@@ -1,2 +1,2 @@\n--- name\n+-- changed\n select 1;\n", "-- changed\nselect 1;\n"},
		{"header-like text", "-- old\nB\n", "@@ -1 +1 @@\n--- old\n+++ new\n@@ -2,0 +3 @@\n+X\n", "++ new\nB\nX\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "f"), []byte(tc.before), 0o600); err != nil {
				t.Fatal(err)
			}
			w, _ := testWorkspace(t, root, "", true)
			if _, err := callTool(t, w, "apply_patch", map[string]any{"patch": "--- a/f\n+++ b/f\n" + tc.hunks}); err != nil {
				t.Fatal(err)
			}
			checkPatchFile(t, root, "f", tc.after)
			if _, err := callTool(t, w, "undo_last_change", map[string]any{}); err != nil {
				t.Fatal(err)
			}
			checkPatchFile(t, root, "f", tc.before)
		})
	}
}

func TestWorkspacePatchPathWithSpaces(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "a b.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("same\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w, _ := testWorkspace(t, root, "", true)
	patch := "--- a/a b.txt\t2026-01-01\n+++ b/a b.txt\t\n@@ -1 +1 @@\n-same\n+updated\n"
	if _, err := callTool(t, w, "apply_patch", map[string]any{"patch": patch}); err != nil {
		t.Fatal(err)
	}
	checkPatchFile(t, root, "a", "same\n")
	checkPatchFile(t, root, "a b.txt", "updated\n")
	patch = "--- \"a/a b.txt\"\n+++ \"b/a b.txt\"\n@@ -1 +1 @@\n-updated\n+quoted\n"
	if _, err := callTool(t, w, "apply_patch", map[string]any{"patch": patch}); err != nil {
		t.Fatal(err)
	}
	checkPatchFile(t, root, "a b.txt", "quoted\n")
	patch = "--- /dev/null\n+++ \"b/broken path\n@@ -0,0 +1 @@\n+invalid\n"
	if _, err := callTool(t, w, "apply_patch", map[string]any{"patch": patch}); err == nil {
		t.Fatal("created a file from an unterminated quoted path")
	}
}

func TestWorkspacePatchRenamePreview(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "before"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, out := testWorkspace(t, root, "", true)
	if _, err := callTool(t, w, "apply_patch", map[string]any{"patch": "--- a/before\n+++ b/after\n"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "--- a/before\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-one\n--- /dev/null\n+++ b/after\n@@ -0,0 +1,1 @@\n+one\n" {
		t.Errorf("incorrect rename preview: %q", out.String())
	}
	out.Reset()
	if _, err := callTool(t, w, "undo_last_change", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "--- /dev/null\n+++ b/before\n@@ -0,0 +1,1 @@\n+one\n--- a/after\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-one\n" {
		t.Errorf("incorrect undo preview: %q", out.String())
	}
}

func TestWorkspaceExactEditInputs(t *testing.T) {
	for name, change := range map[string]map[string]any{
		"missing new": {"path": "a", "old_str": "aaa\n"},
		"null new":    {"path": "a", "old_str": "aaa\n", "new_str": nil},
		"missing old": {"path": "new", "new_str": "created"},
		"null old":    {"path": "new", "old_str": nil, "new_str": "created"},
		"unknown":     {"path": "a", "old_str": "aaa\n", "new_str": "", "typo": true},
		"overlap":     {"path": "a", "old_str": "aa", "new_str": "b"},
		"delete":      {"path": "a", "old_str": "aaa\n", "new_str": ""},
	} {
		for _, tool := range []string{"edit_file", "apply_patch"} {
			t.Run(tool+"/"+name, func(t *testing.T) {
				root := t.TempDir()
				for _, file := range []string{"a", "b"} {
					if err := os.WriteFile(filepath.Join(root, file), []byte("aaa\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				w, out := testWorkspace(t, root, "", true)
				input := change
				if tool == "apply_patch" {
					input = map[string]any{"changes": []map[string]any{{"path": "b", "old_str": "aaa", "new_str": "updated"}, change}}
				}
				_, err := callTool(t, w, tool, input)
				if name == "delete" {
					if err != nil {
						t.Fatal(err)
					}
					checkPatchFile(t, root, "a", "")
					if _, err := callTool(t, w, "undo_last_change", map[string]any{}); err != nil {
						t.Fatal(err)
					}
				} else if err == nil || out.Len() != 0 {
					t.Errorf("invalid edit reached approval: %q, %v", out.String(), err)
				}
				checkPatchFile(t, root, "a", "aaa\n")
				checkPatchFile(t, root, "b", "aaa\n")
				if _, err := os.Stat(filepath.Join(root, "new")); !os.IsNotExist(err) {
					t.Errorf("unexpected new file: %v", err)
				}
			})
		}
	}
}

func TestWorkspacePatchCaseAliases(t *testing.T) {
	for _, kind := range []string{"changes", "unified"} {
		for _, scenario := range []string{"create", "existing", "nested"} {
			t.Run(kind+"/"+scenario, func(t *testing.T) {
				root := t.TempDir()
				if err := os.WriteFile(filepath.Join(root, "marker"), []byte("unchanged\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				_, err := os.Stat(filepath.Join(root, "MARKER"))
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				aliases := err == nil
				names := []string{"Name.txt", "name.txt"}
				if scenario == "nested" {
					names = []string{"Dir/Name.txt", "dir/name.txt"}
				}
				changes := []changeInput{{"marker", "unchanged\n", "updated\n"}}
				patch := "--- a/marker\n+++ b/marker\n@@ -1 +1 @@\n-unchanged\n+updated\n"
				for i, path := range names {
					old, next := "", []string{"first\n", "second\n"}[i]
					if scenario == "existing" {
						old = "original\n"
						if !aliases || i == 0 {
							if err := os.WriteFile(filepath.Join(root, path), []byte(old), 0o600); err != nil {
								t.Fatal(err)
							}
						}
						patch += "--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n-" + old + "+" + next
					} else {
						patch += "--- /dev/null\n+++ b/" + path + "\n@@ -0,0 +1 @@\n+" + next
					}
					changes = append(changes, changeInput{path, old, next})
				}
				input := map[string]any{"changes": changes}
				if kind == "unified" {
					input = map[string]any{"patch": patch}
				}
				before, err := os.ReadDir(root)
				if err != nil {
					t.Fatal(err)
				}
				w, _ := testWorkspace(t, root, "", true)
				syncs := 0
				w.syncDir = func(string) error { syncs++; return nil }
				_, err = callTool(t, w, "apply_patch", input)
				if aliases {
					if err == nil || syncs != 0 || len(w.undoHistory) > 0 {
						t.Errorf("alias batch: err=%v, syncs=%d, undo=%d", err, syncs, len(w.undoHistory))
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					for _, c := range changes {
						checkPatchFile(t, root, c.Path, c.NewStr)
					}
					if _, err := callTool(t, w, "undo_last_change", map[string]any{}); err != nil {
						t.Fatal(err)
					}
				}
				for _, c := range changes {
					if c.OldStr != "" {
						checkPatchFile(t, root, c.Path, c.OldStr)
					} else if _, err := os.Stat(filepath.Join(root, c.Path)); !os.IsNotExist(err) {
						t.Errorf("unexpected target %s: %v", c.Path, err)
					}
				}
				if after, err := os.ReadDir(root); err != nil || len(after) != len(before) {
					t.Errorf("unexpected directory contents: %v, %v", after, err)
				}
			})
		}
	}
}

func TestWorkspacePatchRefusesNewTargetAppearingDuringBatch(t *testing.T) {
	root := t.TempDir()
	w, _ := testWorkspace(t, root, "", true)
	w.syncDir = func(string) error {
		w.syncDir = nil
		return os.WriteFile(filepath.Join(root, "later"), []byte("external"), 0o600)
	}
	changes := []changeInput{{"first", "", "one"}, {"later", "", "two"}}
	if _, err := callTool(t, w, "apply_patch", map[string]any{"changes": changes}); err == nil {
		t.Fatal("overwrote a file created during the batch")
	}
	checkPatchFile(t, root, "later", "external")
	if _, err := os.Stat(filepath.Join(root, "first")); !os.IsNotExist(err) {
		t.Fatalf("first change was not rolled back: %v", err)
	}
}
