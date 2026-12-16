package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkSearchFiles_SmallRepo(b *testing.B) {
	w := setupBenchWorkspace(b, 100, 5*1024)
	benchmarkSearch(b, w, `{"query":"TODO","path":null,"glob":null,"max_results":100}`, 100)
}

func BenchmarkSearchFiles_LargeRepo(b *testing.B) {
	w := setupBenchWorkspace(b, 1000, 10*1024)
	benchmarkSearch(b, w, `{"query":"func","path":null,"glob":null,"max_results":500}`, 500)
}

func BenchmarkSearchFiles_NoMatches(b *testing.B) {
	w := setupBenchWorkspace(b, 500, 10*1024)
	benchmarkSearch(b, w, `{"query":"ZZZNOMATCHPATTERN","path":null,"glob":null,"max_results":100}`, 0)
}

func BenchmarkSearchFiles_GlobFilter(b *testing.B) {
	w := setupBenchWorkspace(b, 500, 10*1024)
	for i := range 100 {
		path := filepath.Join(w.root, fmt.Sprintf("file%d.txt", i))
		if err := os.WriteFile(path, []byte("some content\n"), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	benchmarkSearch(b, w, `{"query":"content","path":null,"glob":"*.go","max_results":100}`, 0)
}

func benchmarkSearch(b *testing.B, w *Workspace, input string, want int) {
	query := json.RawMessage(input)
	b.ReportAllocs()
	var result string
	for b.Loop() {
		var err error
		result, err = w.searchFiles(query)
		if err != nil {
			b.Fatal(err)
		}
	}
	if got := strings.Count(result, ".go:"); got != want || want == 0 && result != "" {
		b.Fatalf("expected %d matches, got %.200q", want, result)
	}
}

func BenchmarkReadFile_Sequential(b *testing.B) {
	w := setupBenchWorkspace(b, 10, 50*1024)
	queries := make([]json.RawMessage, 10)
	for i := range queries {
		queries[i] = json.RawMessage(fmt.Sprintf(`{"path":"file%d.go","offset":0,"limit":100}`, i))
	}

	b.ReportAllocs()
	for b.Loop() {
		for _, query := range queries {
			_, err := w.readFile(query)
			if err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkListFiles_FlatDirectory(b *testing.B) {
	w := setupBenchWorkspace(b, 1000, 1024)
	benchmarkList(b, w)
}

func BenchmarkListFiles_NestedDirectory(b *testing.B) {
	w := setupBenchWorkspace(b, 0, 0)
	for d := range 10 {
		subdir := filepath.Join(w.root, fmt.Sprintf("pkg%d", d))
		if err := os.Mkdir(subdir, 0o755); err != nil {
			b.Fatal(err)
		}
		writeBenchFiles(b, subdir, 10, 10*1024)
	}
	benchmarkList(b, w)
}

func benchmarkList(b *testing.B, w *Workspace) {
	query := json.RawMessage(`{"path":null}`)
	b.ReportAllocs()
	for b.Loop() {
		_, err := w.listFiles(query)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func setupBenchWorkspace(b *testing.B, fileCount, avgSize int) *Workspace {
	b.Helper()
	w, _ := testWorkspace(b, b.TempDir(), "", false)
	w.projectContext = NewProjectContext(w)
	writeBenchFiles(b, w.root, fileCount, avgSize)
	return w
}

func writeBenchFiles(b *testing.B, dir string, count, size int) {
	b.Helper()
	for i := range count {
		var code strings.Builder
		code.Grow(size)
		fmt.Fprintf(&code, "package bench%d\n\nimport (\n\t\"fmt\"\n\t\"strings\"\n)\n\n", i)
		for n := 0; code.Len() < size; n++ {
			fmt.Fprintf(&code, "// TODO: Implement func%d\nfunc Process%d(input string) (string, error) {\n", n, n)
			code.WriteString("\tif input == \"\" {\n\t\treturn \"\", fmt.Errorf(\"empty input\")\n\t}\n\tresult := strings.ToUpper(input)\n\treturn result, nil\n}\n\n")
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file%d.go", i)), []byte(code.String()), 0o644); err != nil {
			b.Fatal(err)
		}
	}
}
