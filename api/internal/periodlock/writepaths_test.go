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

type writerKind int

const (
	// refusesNonAdmins checks Set.Refuse and passes store.RequireUnlocked.
	refusesNonAdmins writerKind = iota + 1
	// adminOnly is reached only by admins and audits locked months as period.revise.
	adminOnly
	// recalculation derives values and skips frozen cells.
	recalculation
	// passesGuards writes under the guards its caller passes.
	passesGuards
	// outsideRequests is a seed, CLI, devserver or test suite, never an API request.
	outsideRequests
)

type dataWriter struct {
	kind writerKind
	why  string
}

// dataWriters lists every function allowed to call PutDataPoints or
// changeset.Apply/ApplyVia directly; a key without a function names a whole
// package. A function not listed here that makes such a call fails the test.
// It checks callers per function, not per call, so a further write inside a
// listed function, or a new caller of a listed helper, passes.
var dataWriters = map[string]dataWriter{
	"internal/httpapi.(*Server).BatchSaveData":    {refusesNonAdmins, "checks writeDenial per write and passes lockGuards"},
	"internal/httpapi.(*Server).restoreCleared":   {recalculation, "after an admin's clear; frozen cells other than the cleared ones are skipped"},
	"internal/httpapi.(*Server).applyEntryImport": {refusesNonAdmins, "refuses a non-admin's locked month and passes lockGuards"},
	"internal/httpapi.(*Server).ApplyImport":      {adminOnly, "workbook apply"},
	"internal/httpapi.(*Server).recalculate":      {recalculation, "after a methodology publish"},
	"internal/changeset.ApplyVia":                 {passesGuards, "the change set apply its callers share"},
	"internal/recordimport.ApplyVia":              {recalculation, "records recalculation"},
	"internal/demo.seedData":                      {outsideRequests, "demo seed, before any lock exists"},
	"internal/demo.seedDerived":                   {outsideRequests, "demo seed, before any lock exists"},
	"cmd/devserver.startupImport":                 {outsideRequests, "local devserver startup import"},
	"cmd/opsvision-admin.Import":                  {outsideRequests, "operator CLI, run with store credentials outside the API"},
	"internal/store/storetest":                    {outsideRequests, "the store conformance suite, which exercises the guard itself"},
}

const changesetPath = "opsvision/internal/changeset"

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
		changesetNames := map[string]bool{}
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) != changesetPath {
				continue
			}
			if imp.Name != nil {
				changesetNames[imp.Name.Name] = true
			} else {
				changesetNames["changeset"] = true
			}
		}
		for _, decl := range f.Decls {
			fn := pkg + ".<package level>"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				fn = pkg + "." + funcName(fd)
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || !writesData(sel, changesetNames) {
					return true
				}
				key := fn
				if _, ok := dataWriters[pkg]; ok {
					key = pkg
				}
				if _, ok := dataWriters[key]; !ok {
					t.Errorf("%s: %s writes data points but is not in dataWriters; give it one of the writer kinds, then list it", path, fn)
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
		if w := dataWriters[k]; w.kind < refusesNonAdmins || w.kind > outsideRequests || strings.TrimSpace(w.why) == "" {
			t.Errorf("dataWriters entry %s has kind %d and reason %q; give it one of the writer kinds and say why it may write", k, w.kind, w.why)
		}
		if !used[k] {
			t.Errorf("dataWriters lists %s, which no longer writes data points; remove it", k)
		}
	}
}

func writesData(sel *ast.SelectorExpr, changesetNames map[string]bool) bool {
	if sel.Sel.Name == "PutDataPoints" {
		return true
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && changesetNames[x.Name] && (sel.Sel.Name == "Apply" || sel.Sel.Name == "ApplyVia")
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
