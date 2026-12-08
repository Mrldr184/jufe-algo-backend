package archsupport

// Handler wiring check (W3 · 装配完整性).
//
// WHY: the composition root (cmd/server) embeds one handler per domain. When a domain
// implements an operation but the root forgets to embed it, the generated mux still
// routes the request — into a 503 stub in cmd/server/*_unimplemented.go. The endpoint
// then looks "missing" even though the domain handler exists. That false gap cost us a
// whole review round, so it is now a machine-checked invariant:
//
//	ifaceMethods − domainHandlerMethods == stubMethods
//
// where the two sides come from the generated StrictServerInterface (public+private),
// the receiver methods declared under the domain trees, and the stub files that
// implement the interface with 503 handlers.
//
// Baseline when the check was introduced (2026-12-08, commit 15eeb32):
//	private: 40 interface methods, 27 wired, 13 stubs
//	public:  11 interface methods,  6 wired,  5 stubs
// The 18 stubs are the W3 remainder; when they reach zero the two *_unimplemented.go
// files and this exception list are deleted — the invariant stays valid.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// WiringConfig points the checker at one tree (real repo or synthetic fixture).
type WiringConfig struct {
	// InterfaceFiles maps a label ("public"/"private") to a generated server file.
	InterfaceFiles map[string]string
	// HandlerDirs are the domain trees whose receiver methods count as "implemented".
	HandlerDirs []string
	// StubFiles are the files whose receiver methods count as "not implemented".
	StubFiles []string
}

// WiringReport is the outcome; both slices are sorted and hold method names.
type WiringReport struct {
	InterfaceMethods []string
	HandlerMethods   []string
	StubMethods      []string
	// MissingStubs: interface methods with no domain handler AND no stub — the root
	// would answer 404/405 because nothing implements them.
	MissingStubs []string
	// ExtraStubs: stub methods whose operation a domain handler already implements —
	// the stub shadows the real handler (the false-gap bug).
	ExtraStubs []string
}

// OK reports whether the wiring is complete and consistent.
func (r WiringReport) OK() bool { return len(r.MissingStubs) == 0 && len(r.ExtraStubs) == 0 }

// CheckHandlerWiring parses the strict-server interfaces, the domain handlers and the
// stub files, then compares the sets as described above.
func CheckHandlerWiring(cfg WiringConfig) (WiringReport, error) {
	iface := map[string]bool{}
	for label, file := range cfg.InterfaceFiles {
		methods, err := ParseInterfaceMethods(file)
		if err != nil {
			return WiringReport{}, fmt.Errorf("%s interface (%s): %w", label, file, err)
		}
		if len(methods) == 0 {
			return WiringReport{}, fmt.Errorf("%s interface (%s) has no methods", label, file)
		}
		for _, method := range methods {
			iface[method] = true
		}
	}

	handlers := map[string]bool{}
	for _, dir := range cfg.HandlerDirs {
		if err := walkGoFiles(dir, func(path string) error {
			methods, err := ParseReceiverMethods(path)
			if err != nil {
				return err
			}
			for _, method := range methods {
				handlers[method] = true
			}
			return nil
		}); err != nil {
			return WiringReport{}, err
		}
	}

	stubs := map[string]bool{}
	for _, file := range cfg.StubFiles {
		methods, err := ParseReceiverMethods(file)
		if err != nil {
			return WiringReport{}, fmt.Errorf("stub file %s: %w", file, err)
		}
		for _, method := range methods {
			stubs[method] = true
		}
	}

	report := WiringReport{}
	for method := range iface {
		report.InterfaceMethods = append(report.InterfaceMethods, method)
	}
	for method := range handlers {
		if iface[method] {
			report.HandlerMethods = append(report.HandlerMethods, method)
		}
	}
	for method := range stubs {
		report.StubMethods = append(report.StubMethods, method)
	}
	for method := range iface {
		if handlers[method] || stubs[method] {
			continue
		}
		report.MissingStubs = append(report.MissingStubs, method)
	}
	for method := range stubs {
		if handlers[method] {
			report.ExtraStubs = append(report.ExtraStubs, method)
			continue
		}
		if !iface[method] {
			report.MissingStubs = append(report.MissingStubs, method)
		}
	}
	sort.Strings(report.InterfaceMethods)
	sort.Strings(report.HandlerMethods)
	sort.Strings(report.StubMethods)
	sort.Strings(report.MissingStubs)
	sort.Strings(report.ExtraStubs)
	return report, nil
}

// ParseInterfaceMethods collects the method names of the first interface declaration
// in file (source order), including methods promoted from interfaces embedded by name
// inside the same file.
func ParseInterfaceMethods(file string) ([]string, error) {
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		return nil, err
	}
	byName := map[string]*ast.InterfaceType{}
	for _, decl := range parsed.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			if iface, ok := ts.Type.(*ast.InterfaceType); ok {
				byName[ts.Name.Name] = iface
			}
		}
	}
	if len(byName) == 0 {
		return nil, fmt.Errorf("no interface declaration found")
	}
	// Prefer the conventional name, otherwise the first declaration.
	root := byName["StrictServerInterface"]
	if root == nil {
		for _, iface := range byName {
			root = iface
			break
		}
	}
	seen := map[string]bool{}
	var out []string
	var collect func(iface *ast.InterfaceType, depth int)
	collect = func(iface *ast.InterfaceType, depth int) {
		if iface == nil || depth > 8 {
			return
		}
		for _, field := range iface.Methods.List {
			if fn, ok := field.Type.(*ast.FuncType); ok {
				for _, name := range field.Names {
					if !seen[name.Name] {
						seen[name.Name] = true
						out = append(out, name.Name)
					}
				}
				_ = fn
				continue
			}
			// Embedded interface: recurse when it is declared in the same file.
			if ident, ok := field.Type.(*ast.Ident); ok {
				collect(byName[ident.Name], depth+1)
			}
		}
	}
	collect(root, 0)
	return out, nil
}

// ParseReceiverMethods returns the method names declared with a receiver in one file.
func ParseReceiverMethods(file string) ([]string, error) {
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 {
			continue
		}
		out = append(out, fn.Name.Name)
	}
	return out, nil
}

// walkGoFiles calls visit for every non-test .go file under root (recursively).
func walkGoFiles(root string, visit func(path string) error) error {
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("handler dir %s: %w", root, err)
	}
	if !info.IsDir() {
		return visit(root)
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "testdata" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		return visit(path)
	})
}
