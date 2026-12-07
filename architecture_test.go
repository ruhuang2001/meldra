package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestProductionImports(t *testing.T) {
	allowed := map[string][]string{
		".":                 {"meldra/internal/app"},
		"internal/app":      {"meldra/internal/provider", "meldra/internal/store", "meldra/internal/task", "meldra/internal/tool"},
		"internal/provider": {"meldra/internal/tool"},
		"internal/store":    {"meldra/internal/task"},
		"internal/task":     {},
		"internal/tool":     {},
	}
	err := fs.WalkDir(os.DirFS("."), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name != "." && name != "internal" && !strings.HasPrefix(name, "internal/") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir := path.Dir(name)
		for _, spec := range file.Imports {
			dep, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			switch {
			case strings.HasPrefix(dep, "meldra/internal/") && !slices.Contains(allowed[dir], dep):
				t.Errorf("%s: %s is not a production dependency of %s", name, dep, dir)
			case strings.HasPrefix(dep, "github.com/openai/") && dir != "internal/provider":
				t.Errorf("%s: %s belongs in internal/provider", name, dep)
			case (strings.HasPrefix(dep, "charm.land/") || strings.HasPrefix(dep, "github.com/charmbracelet/")) && dir != "internal/app":
				t.Errorf("%s: %s belongs in internal/app", name, dep)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
