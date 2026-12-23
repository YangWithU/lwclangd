package archtest

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const modulePath = "lwclangd"

type pkgInfo struct {
	ImportPath string
	Imports    []string
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot determine source file")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("go.mod not found at %s: %v", root, err)
	}
	return root
}

func listPackages(t *testing.T, root string) []pkgInfo {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "list", "-e",
		"-f", `{{.ImportPath}}|{{join .Imports ","}}`, "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	var pkgs []pkgInfo
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 2)
		info := pkgInfo{ImportPath: parts[0]}
		if len(parts) == 2 && parts[1] != "" {
			info.Imports = strings.Split(parts[1], ",")
		}
		pkgs = append(pkgs, info)
	}
	return pkgs
}

func internalPrefix(path string) string { return modulePath + "/internal/" }

func hasPrefixImport(imports []string, prefix string) bool {
	for _, imp := range imports {
		if imp == prefix || strings.HasPrefix(imp, prefix+"/") {
			return true
		}
	}
	return false
}

func TestImportBoundaries(t *testing.T) {
	root := moduleRoot(t)
	pkgs := listPackages(t, root)
	byPath := make(map[string]pkgInfo, len(pkgs))
	for _, p := range pkgs {
		byPath[p.ImportPath] = p
	}

	forbidden := map[string][]string{
		modulePath + "/internal/model":    {"lwclangd/internal/"},
		modulePath + "/internal/parse":    {"lwclangd/internal/index", "lwclangd/internal/extract", "lwclangd/internal/analysis", "lwclangd/internal/lsp", "lwclangd/internal/workspace"},
		modulePath + "/internal/extract":  {"lwclangd/internal/index/sqlite", "lwclangd/internal/lsp", "lwclangd/internal/workspace"},
		modulePath + "/internal/analysis": {"lwclangd/internal/parse", "lwclangd/internal/index/sqlite", "lwclangd/internal/lsp", "lwclangd/internal/workspace"},
		modulePath + "/internal/index":    {"lwclangd/internal/analysis", "lwclangd/internal/parse", "lwclangd/internal/lsp", "lwclangd/internal/workspace"},
		modulePath + "/internal/lsp":      {"lwclangd/internal/analysis", "lwclangd/internal/workspace", "lwclangd/internal/index/sqlite", "lwclangd/internal/parse"},
	}

	for pkg, forbiddenPrefixes := range forbidden {
		info, ok := byPath[pkg]
		if !ok {
			t.Errorf("expected package %s not found", pkg)
			continue
		}
		for _, imp := range info.Imports {
			for _, fp := range forbiddenPrefixes {
				if fp == internalPrefix("") {
					if strings.HasPrefix(imp, internalPrefix("")) {
						t.Errorf("%s imports %s (forbidden internal dependency)", pkg, imp)
					}
					continue
				}
				if imp == fp || strings.HasPrefix(imp, fp+"/") {
					t.Errorf("%s imports %s (forbidden dependency)", pkg, imp)
				}
			}
		}
	}

	// text may only depend on model among internal packages.
	if info, ok := byPath[modulePath+"/internal/text"]; ok {
		for _, imp := range info.Imports {
			if strings.HasPrefix(imp, internalPrefix("")) && imp != modulePath+"/internal/model" {
				t.Errorf("internal/text imports %s (only model allowed)", imp)
			}
		}
	}

	// testkit must not be imported by non-test code.
	for _, p := range pkgs {
		if p.ImportPath == modulePath+"/internal/testkit" {
			continue
		}
		for _, imp := range p.Imports {
			if imp == modulePath+"/internal/testkit" {
				t.Errorf("%s imports internal/testkit from non-test code", p.ImportPath)
			}
		}
	}

	// Only parse/gotree may import gotreesitter.
	for _, p := range pkgs {
		if p.ImportPath == modulePath+"/internal/parse/gotree" {
			continue
		}
		for _, imp := range p.Imports {
			if strings.HasPrefix(imp, "github.com/odvcencio/gotreesitter") {
				t.Errorf("%s imports %s (only internal/parse/gotree may import gotreesitter)", p.ImportPath, imp)
			}
		}
	}

	// Only index/sqlite may import modernc.org/sqlite.
	for _, p := range pkgs {
		if p.ImportPath == modulePath+"/internal/index/sqlite" {
			continue
		}
		for _, imp := range p.Imports {
			if imp == "modernc.org/sqlite" || strings.HasPrefix(imp, "modernc.org/sqlite/") {
				t.Errorf("%s imports %s (only internal/index/sqlite may import modernc.org/sqlite)", p.ImportPath, imp)
			}
		}
	}
}

func TestNoInitFunctions(t *testing.T) {
	root := moduleRoot(t)
	for _, dir := range []string{"internal", "cmd"} {
		base := filepath.Join(root, dir)
		err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Errorf("parse %s: %v", path, err)
				return nil
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || fn.Name == nil || fn.Name.Name != "init" {
					continue
				}
				rel, _ := filepath.Rel(root, path)
				t.Errorf("%s defines init() (package-level initialization is forbidden)", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}
}

// TestReferencesPipelineIsolation enforces the references (C3/C4) invariants:
// the analysis references pipeline must not depend on the concrete SQLite
// store (it consumes the Facts/OccurrencesByName interface seam), and the
// transport and workspace adapter must not import SQLite or the indexer
// directly (they go through the narrow Service/Facts interfaces).
func TestReferencesPipelineIsolation(t *testing.T) {
	root := moduleRoot(t)
	pkgs := make(map[string]pkgInfo, 16)
	for _, info := range listPackages(t, root) {
		pkgs[info.ImportPath] = info
	}
	check := func(pkg string, forbidden []string) {
		info, ok := pkgs[pkg]
		if !ok {
			t.Fatalf("package %s missing from module graph", pkg)
		}
		for _, imp := range info.Imports {
			for _, fp := range forbidden {
				if imp == fp || strings.HasPrefix(imp, fp+"/") {
					t.Errorf("%s imports %s (references pipeline must go through interfaces)", pkg, imp)
				}
			}
		}
	}
	check(modulePath+"/internal/analysis", []string{modulePath + "/internal/index/sqlite", modulePath + "/internal/indexer"})
	check(modulePath+"/internal/lsp", []string{modulePath + "/internal/index/sqlite", modulePath + "/internal/indexer"})
	check(modulePath+"/internal/workspace", []string{modulePath + "/internal/index/sqlite", modulePath + "/internal/indexer"})
	// The references query adapter must not touch the concrete store; app
	// wiring (newIndexEnv) is the one sanctioned composition point.
	checkFileImportsOnly(t, root, filepath.Join("internal", "app", "adapter.go"), modulePath+"/internal/index/sqlite")
}

// checkFileImportsOnly parses one file and rejects the forbidden imports.
func checkFileImportsOnly(t *testing.T, root, rel string, forbidden string) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join(root, rel), nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", rel, err)
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path == forbidden || strings.HasPrefix(path, forbidden+"/") {
			t.Errorf("%s imports %s (query adapter must go through interfaces)", rel, forbidden)
		}
	}
}

// TestCompletionSnapshotIsolation enforces the completion/signatureHelp single
// snapshot invariant (design 4.2): the app query adapter captures the engine
// once per request and must not reach into the workspace directly. Analysis
// already cannot import workspace (TestImportBoundaries).
func TestCompletionSnapshotIsolation(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join(root, "internal", "app", "adapter.go"), nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse adapter.go: %v", err)
	}
	for _, method := range []string{"Completion", "SignatureHelp"} {
		var fn *ast.FuncDecl
		for _, decl := range file.Decls {
			f, ok := decl.(*ast.FuncDecl)
			if ok && f.Recv != nil && f.Name != nil && f.Name.Name == method {
				fn = f
				break
			}
		}
		if fn == nil {
			t.Fatalf("adapter method %s not found", method)
		}
		engineCalls := 0
		workspaceUses := 0
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "a" && sel.Sel.Name == "engine" {
						engineCalls++
					}
				}
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && id.Name == "a" && x.Sel.Name == "ws" {
					workspaceUses++
				}
			}
			return true
		})
		if engineCalls != 1 {
			t.Errorf("%s calls a.engine() %d times, want exactly one snapshot", method, engineCalls)
		}
		if workspaceUses != 0 {
			t.Errorf("%s accesses a.ws directly (%d uses); it must use the snapshot", method, workspaceUses)
		}
	}
}
