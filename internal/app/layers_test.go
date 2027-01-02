package app_test

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Layers may only import what is listed here, so they stay replaceable.
// Only app, which wires everything together, may import them all.
func TestLayersStaySeparate(t *testing.T) {
	const root = "github.com/dhawalhost/hookento/internal/"
	allowed := map[string][]string{
		"domain":     {},
		"security":   {},
		"transform":  {},
		"web":        {},
		"license":    {"security"},
		"provider":   {"security"},
		"repository": {"domain", "security"},
		"service":    {"domain", "license", "provider", "security", "transform"},
		"worker":     {"domain", "provider", "service", "transform"},
		"handler":    {"domain", "license", "provider", "security", "service", "transform", "web"},
	}
	for layer, may := range allowed {
		files, err := filepath.Glob("../" + layer + "/*.go")
		if err != nil || len(files) == 0 {
			t.Fatalf("no files in %s", layer)
		}
		for _, name := range files {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, i := range f.Imports {
				path, _ := strconv.Unquote(i.Path.Value)
				if dep, ok := strings.CutPrefix(path, root); ok && dep != layer && !slices.Contains(may, dep) {
					t.Errorf("%s imports %s, which %s may not depend on", name, dep, layer)
				}
				if layer != "repository" && strings.Contains(path, "jackc/pgx") {
					t.Errorf("%s talks to the database directly", name)
				}
				if (layer == "domain" || layer == "service") && strings.Contains(path, "go-chi") {
					t.Errorf("%s depends on the router", name)
				}
			}
		}
	}
}
