package contract

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const rootModulePath = "github.com/xingchenmengguichu/gpu-reconcile-scheduler"

// The default service paths are the admission HTTP service, the standard
// extender, the bundled plugin core, the kube-scheduler adapter, and the
// serve/extender/recover command entry files. They must not consume the
// opt-in mechanisms. The guard is intentionally scoped to these paths:
// scenarios, experiments, and plugins/partition may keep using pkg/gang,
// pkg/ledger, pkg/execute.IdleCUSUM, or pkg/trust.
var defaultServiceDirectories = []string{
	"pkg/admission",
	"pkg/extender",
	"pkg/plugin",
	"plugins/kube-scheduler",
}

var defaultServiceFiles = []string{
	"internal/cli/serve.go",
	"internal/cli/extender.go",
	"internal/cli/recover.go",
}

var optInImportPaths = map[string]bool{
	rootModulePath + "/pkg/gang":   true,
	rootModulePath + "/pkg/ledger": true,
	rootModulePath + "/pkg/trust":  true,
}

// These identifiers cover both the package-level constructors and the types
// they build. Checking identifiers as well as imports catches a same-package
// move of IdleCUSUM or ServiceLedger that would not need an import.
var optInIdentifiers = map[string]bool{
	"IdleCUSUM":       true,
	"IdleCUSUMConfig": true,
	"NewIdleCUSUM":    true,
	"ServiceLedger":   true,
	"NewService":      true,
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	workingDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(workingDirectory, "..", ".."))
}

func defaultServiceGoFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	for _, directory := range defaultServiceDirectories {
		base := filepath.Join(root, filepath.FromSlash(directory))
		info, err := os.Stat(base)
		if err != nil {
			t.Fatalf("default service directory %s: %v", directory, err)
		}
		if !info.IsDir() {
			t.Fatalf("default service path %s is not a directory", directory)
		}
		err = filepath.WalkDir(base, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				switch entry.Name() {
				case ".git", "vendor", "testdata", "node_modules":
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".go") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", directory, err)
		}
	}
	for _, file := range defaultServiceFiles {
		absolute := filepath.Join(root, filepath.FromSlash(file))
		info, err := os.Stat(absolute)
		if err != nil {
			t.Fatalf("default service file %s: %v", file, err)
		}
		if info.IsDir() {
			t.Fatalf("default service file %s is a directory", file)
		}
		files = append(files, absolute)
	}
	return files
}

// TestDefaultServicePathsExcludeOptInMechanisms uses go/parser and go/ast to
// pin the opt-in boundary without a repository-wide ban. It scans every Go
// file under the default service directories (including package tests) and
// the explicit CLI entry files, and reports the exact position of any opt-in
// import or identifier.
func TestDefaultServicePathsExcludeOptInMechanisms(t *testing.T) {
	root := repositoryRoot(t)
	files := defaultServiceGoFiles(t, root)
	if len(files) == 0 {
		t.Fatal("no default service Go files found")
	}
	fileSet := token.NewFileSet()
	for _, path := range files {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		rel = filepath.ToSlash(rel)
		file, err := parser.ParseFile(fileSet, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		for _, importSpec := range file.Imports {
			importPath, err := strconv.Unquote(importSpec.Path.Value)
			if err != nil {
				t.Errorf("%s: unquote import %s: %v", rel, importSpec.Path.Value, err)
				continue
			}
			if optInImportPaths[importPath] || isOptInSubpackage(importPath) {
				position := fileSet.Position(importSpec.Pos())
				t.Errorf("%s: default service path imports opt-in package %s", position, importPath)
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			identifier, ok := node.(*ast.Ident)
			if !ok {
				return true
			}
			if optInIdentifiers[identifier.Name] {
				position := fileSet.Position(identifier.Pos())
				t.Errorf("%s: default service path references opt-in identifier %s", position, identifier.Name)
			}
			return true
		})
	}
}

func isOptInSubpackage(importPath string) bool {
	for banned := range optInImportPaths {
		if strings.HasPrefix(importPath, banned+"/") {
			return true
		}
	}
	return false
}
