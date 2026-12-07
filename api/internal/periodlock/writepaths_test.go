package periodlock

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// dataWriters are the functions allowed to write data points, each with why
// its writes respect the lock. A new write path must refuse non-admins on a
// locked month (Set.Refuse plus store.RequireUnlocked) before it joins.
var dataWriters = map[string]string{
	"internal/httpapi.(*Server).BatchSaveData":    "checks writeDenial per write and passes lockGuards",
	"internal/httpapi.(*Server).restoreCleared":   "recalculation after an admin's clear; frozen cells other than the cleared ones are skipped",
	"internal/httpapi.(*Server).applyEntryImport": "refuses a non-admin's locked month and passes lockGuards",
	"internal/httpapi.(*Server).ApplyImport":      "workbook apply is admin only and audits locked months as period.revise",
	"internal/httpapi.(*Server).recalculate":      "recalculation after a methodology publish skips frozen cells",
	"internal/changeset.ApplyVia":                 "saves under the guards its caller passes",
	"internal/recordimport.ApplyVia":              "records recalculation skips frozen cells",
	"internal/demo.seedData":                      "demo seed, before any lock exists",
	"internal/demo.seedDerived":                   "demo seed, before any lock exists",
	"cmd/devserver.startupImport":                 "local devserver startup import",
	"cmd/opsvision-admin.Import":                  "operator CLI, run with store credentials outside the API",
	"internal/store/storetest":                    "the store conformance suite, which exercises the guard itself",
}

// TestOnlyListedFunctionsWriteDataPoints fails when code under api/ writes
// data points (PutDataPoints, changeset.Apply, changeset.ApplyVia) from a
// function dataWriters does not list, so a new write path cannot skip the
// lock unnoticed.
func TestOnlyListedFunctionsWriteDataPoints(t *testing.T) {
	root := filepath.Join("..", "..")
	used := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) && path != root {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(rel)
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			fn := pkg + ".<package level>"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				fn = pkg + "." + funcName(fd)
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || !writesData(sel) {
					return true
				}
				key := fn
				if _, ok := dataWriters[pkg]; ok {
					key = pkg
				}
				if _, ok := dataWriters[key]; !ok {
					t.Errorf("%s: %s writes data points but is not in dataWriters; refuse non-admins on a locked month there, then list it", path, fn)
				}
				used[key] = true
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range slices.Sorted(maps.Keys(dataWriters)) {
		if !used[k] {
			t.Errorf("dataWriters lists %s, which no longer writes data points; remove it", k)
		}
	}
}

func writesData(sel *ast.SelectorExpr) bool {
	if sel.Sel.Name == "PutDataPoints" {
		return true
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == "changeset" && (sel.Sel.Name == "Apply" || sel.Sel.Name == "ApplyVia")
}

func funcName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	recv := fd.Recv.List[0].Type
	if idx, ok := recv.(*ast.IndexExpr); ok {
		recv = idx.X
	}
	switch r := recv.(type) {
	case *ast.StarExpr:
		if id, ok := r.X.(*ast.Ident); ok {
			return "(*" + id.Name + ")." + fd.Name.Name
		}
	case *ast.Ident:
		return "(" + r.Name + ")." + fd.Name.Name
	}
	return fd.Name.Name
}
