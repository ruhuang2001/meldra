package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"meldra/internal/tool"
)

func TestWorkspaceVerifyFormatBatchesAllGoFiles(t *testing.T) {
	for _, tc := range []struct {
		files, commands int
		status          string
	}{{254, 1, tool.Succeeded}, {255, 2, tool.Succeeded}, {509, 3, tool.Failed}} {
		t.Run(fmt.Sprint(tc.files), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeFileMode(t, filepath.Join(root, "go.mod"), "module example.invalid/format\n", 0o644)
			for i := range tc.files {
				path := filepath.Join(root, fmt.Sprintf("file%03d.go", i))
				content := "package fixture\n"
				if tc.status == tool.Failed {
					content += fmt.Sprintf("\nfunc F%03d( ){}\n", i)
				}
				writeFileMode(t, path, content, 0o644)
			}
			w, _ := testWorkspace(t, root, "", false)
			registry, err := tool.New(w.ToolDefinitions())
			if err != nil {
				t.Fatal(err)
			}
			result, err := registry.Invoke(t.Context(), "verify", []byte(`{"preset":"format"}`))
			if err != nil || result.Status != tc.status {
				t.Fatalf("verify status %s, want %s: %v", result.Status, tc.status, err)
			}
			if got := strings.Count(result.Output, "command: gofmt -d -- "); got != tc.commands {
				t.Fatalf("got %d gofmt commands, want %d", got, tc.commands)
			}
			for i := range tc.files {
				want := fmt.Sprintf("file%03d.go", i)
				if tc.status == tool.Failed {
					want = fmt.Sprintf("+func F%03d() {}", i)
				}
				if n := strings.Count(result.Output, want); n != 1 {
					t.Fatalf("got %d occurrences of %q, want 1", n, want)
				}
			}
		})
	}
}
