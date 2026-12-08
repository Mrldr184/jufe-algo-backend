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
// the methods available on the domain handler types, and the stub files that implement
// the interface with 503 handlers.
//
// METHOD PROMOTION (W3 fix): cmd/server cannot import internal/<domain>/internal/http,
// so each domain exposes a wrapper type in its module.go, e.g.
//
//	type PrivateOJIBindingHandler struct{ *ojihttp.BindingHandler }
//
// The real methods live on the embedded (possibly cross-package) type and reach the
// wrapper through Go's embedding promotion. The checker therefore resolves embedded
// fields recursively (with a cycle guard) instead of only looking at receiver methods
// declared on the wrapper itself — otherwise every wrapper would need N forwarding
// boilerplate methods just to satisfy this gate.
//
// Baseline when the check was introduced (2026-12-08, commit 15eeb32):
//	private: 40 interface methods, 27 wired, 13 stubs
//	public:  11 interface methods,  6 wired,  5 stubs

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
	// HandlerDirs are the domain trees whose handler types count as "implemented".
	HandlerDirs []string
	// StubFiles are the files whose receiver methods count as "not implemented".
	StubFiles []string
	// RootDirs are the composition-root packages (cmd/server). When set, "wired" means
	// "reachable through the root's embedded fields" — the precise Go semantics incl.
	// same-depth ambiguity — instead of "somewhere in a domain". Leave empty for
	// synthetic fixtures that only need the domain-wide method set.
	RootDirs []string
}

// WiringReport is the outcome; all slices are sorted and hold method names.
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

// CheckHandlerWiring parses the strict-server interfaces, the domain handler types and
// the stub files, then compares the sets.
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

	index, err := buildTypeIndex(cfg.HandlerDirs, cfg.StubFiles)
	if err != nil {
		return WiringReport{}, err
	}
	var handlers map[string]bool
	if len(cfg.RootDirs) > 0 {
		// Precise mode: only methods reachable from the composition root's embedded
		// fields count as "wired" — this is what makes "a stub whose operation a
		// domain handler already provides" detectable, incl. Go's ambiguity rule.
		for _, dir := range cfg.RootDirs {
			if err := walkGoFiles(dir, func(path string) error {
				return index.parseFile(index.modulePath, index.root, path, false)
			}); err != nil {
				return WiringReport{}, err
			}
		}
		handlers = index.rootMethods()
	} else {
		handlers = index.allMethodNames()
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

// typeofKey identifies one declared type inside the walked trees.
type typeofKey struct {
	pkgPath string // import path when discoverable, otherwise "name:"+package name
	name    string
}

// embedRef is one embedded field of a struct: either same-package (pkgPath empty) or
// an imported package reached through the file's import alias.
type embedRef struct {
	pkgPath string
	name    string
}

// typeInfo is what the checker needs to know about one declared type.
type typeInfo struct {
	methods map[string]bool
	embeds  []embedRef
	// stub marks types declared in cmd/server/*_unimplemented.go: they provide the
	// method names but must never count as "wired" (that is the whole point).
	stub bool
}

// typeIndex resolves embedded-field promotion across packages inside the tree.
type typeIndex struct {
	types  map[typeofKey]*typeInfo
	byName map[string][]typeofKey // fallback for trees without go.mod
	// modulePath is empty when the tree has no go.mod (synthetic fixtures).
	modulePath string
	root       string
	// stubTypes are the declared type names in the configured stub files.
	stubTypes map[string]bool
	// aliases maps "type X = pkg.T" declarations to their target; modules expose their
	// internal handlers through such aliases (cmd/server cannot import internal/http).
	aliases map[typeofKey]embedRef
}

// buildTypeIndex parses every non-test Go file under dirs.
func buildTypeIndex(dirs []string, stubFiles []string) (*typeIndex, error) {
	index := &typeIndex{
		types:     map[typeofKey]*typeInfo{},
		byName:    map[string][]typeofKey{},
		stubTypes: map[string]bool{},
		aliases:   map[typeofKey]embedRef{},
	}
	allDirs := append([]string(nil), dirs...)
	modulePath, moduleRoot := detectModule(allDirs)
	index.modulePath, index.root = modulePath, moduleRoot

	stubSet := map[string]bool{}
	for _, file := range stubFiles {
		absolute, err := filepath.Abs(file)
		if err != nil {
			return nil, err
		}
		stubSet[filepath.Clean(absolute)] = true
		for _, name := range declaredTypeNames(file) {
			index.stubTypes[name] = true
		}
	}

	walk := func(dir string) error {
		return walkGoFiles(dir, func(path string) error {
			absolute, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			return index.parseFile(modulePath, moduleRoot, path, stubSet[filepath.Clean(absolute)])
		})
	}
	for _, dir := range allDirs {
		if err := walk(dir); err != nil {
			return nil, err
		}
	}
	return index, nil
}

// declaredTypeNames lists the type names declared in one file (for stub marking).
func declaredTypeNames(path string) []string {
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil
	}
	var names []string
	for _, decl := range parsed.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			if ts, ok := spec.(*ast.TypeSpec); ok {
				names = append(names, ts.Name.Name)
			}
		}
	}
	return names
}

// detectModule finds the module path and root above the first handler dir.
func detectModule(dirs []string) (string, string) {
	for _, dir := range dirs {
		current := dir
		for {
			goMod := filepath.Join(current, "go.mod")
			if data, err := os.ReadFile(goMod); err == nil {
				for _, line := range strings.Split(string(data), "\n") {
					line = strings.TrimSpace(line)
					if strings.HasPrefix(line, "module ") {
						return strings.TrimSpace(strings.TrimPrefix(line, "module ")), current
					}
				}
				return "", current
			}
			parent := filepath.Dir(current)
			if parent == current {
				break
			}
			current = parent
		}
	}
	return "", ""
}

// parseFile records declared methods and struct embedding for one file.
func (index *typeIndex) parseFile(modulePath, moduleRoot, path string, stub bool) error {
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	pkgName := parsed.Name.Name
	pkgPath := ""
	if modulePath != "" && moduleRoot != "" {
		if rel, err := filepath.Rel(moduleRoot, filepath.Dir(path)); err == nil {
			pkgPath = modulePath
			if rel != "." {
				pkgPath = modulePath + "/" + filepath.ToSlash(rel)
			}
		}
	}
	key := typeofKey{pkgPath: pkgPath, name: pkgName}
	if pkgPath == "" {
		key.pkgPath = "name:" + pkgName
	}

	// alias -> import path, for resolving embedded selector fields.
	imports := map[string]string{}
	for _, spec := range parsed.Imports {
		target := strings.Trim(spec.Path.Value, "\"")
		alias := ""
		if spec.Name != nil {
			alias = spec.Name.Name
		} else {
			parts := strings.Split(target, "/")
			alias = parts[len(parts)-1]
		}
		imports[alias] = target
	}

	// Type declarations -> aliases and embedded refs.
	for _, decl := range parsed.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || !ts.Assign.IsValid() {
				continue // alias only
			}
			ref, ok := typeExprRef(ts.Type, imports)
			if !ok {
				continue
			}
			index.aliases[typeofKey{pkgPath: key.pkgPath, name: ts.Name.Name}] = ref
		}
	}

	// Struct type declarations -> embedded refs.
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
			structType, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			refs := embeddedRefs(structType, imports)
			if len(refs) == 0 {
				continue
			}
			info := index.ensure(typeofKey{key.pkgPath, ts.Name.Name})
			info.embeds = append(info.embeds, refs...)
		}
	}

	// Receiver methods.
	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 {
			continue
		}
		receiver := receiverTypeName(fn.Recv.List[0].Type)
		if receiver == "" {
			continue
		}
		info := index.ensure(typeofKey{key.pkgPath, receiver})
		info.stub = info.stub || stub || index.stubTypes[receiver]
		info.methods[fn.Name.Name] = true
	}
	return nil
}

// ensure returns (and registers) the info record for one type.
func (index *typeIndex) ensure(key typeofKey) *typeInfo {
	if info, ok := index.types[key]; ok {
		return info
	}
	info := &typeInfo{methods: map[string]bool{}}
	index.types[key] = info
	index.byName[key.name] = append(index.byName[key.name], key)
	return info
}

// embeddedRefs extracts embedded field types (value or pointer, local or selector).
func embeddedRefs(structType *ast.StructType, imports map[string]string) []embedRef {
	var refs []embedRef
	if structType.Fields == nil {
		return refs
	}
	for _, field := range structType.Fields.List {
		if len(field.Names) != 0 {
			continue // named fields are not embedded
		}
		switch expr := field.Type.(type) {
		case *ast.Ident:
			refs = append(refs, embedRef{name: expr.Name})
		case *ast.StarExpr:
			switch inner := expr.X.(type) {
			case *ast.Ident:
				refs = append(refs, embedRef{name: inner.Name})
			case *ast.SelectorExpr:
				if pkg, ok := inner.X.(*ast.Ident); ok {
					refs = append(refs, embedRef{pkgPath: imports[pkg.Name], name: inner.Sel.Name})
				}
			}
		case *ast.SelectorExpr:
			if pkg, ok := expr.X.(*ast.Ident); ok {
				refs = append(refs, embedRef{pkgPath: imports[pkg.Name], name: expr.Sel.Name})
			}
		}
	}
	return refs
}

// typeExprRef converts a type expression into an embedRef (for aliases).
func typeExprRef(expr ast.Expr, imports map[string]string) (embedRef, bool) {
	switch typed := expr.(type) {
	case *ast.Ident:
		return embedRef{name: typed.Name}, true
	case *ast.StarExpr:
		return typeExprRef(typed.X, imports)
	case *ast.SelectorExpr:
		if pkg, ok := typed.X.(*ast.Ident); ok {
			return embedRef{pkgPath: imports[pkg.Name], name: typed.Sel.Name}, true
		}
	}
	return embedRef{}, false
}

// receiverTypeName extracts T from (*T) / (T).
func receiverTypeName(expr ast.Expr) string {
	switch typed := expr.(type) {
	case *ast.Ident:
		return typed.Name
	case *ast.StarExpr:
		return receiverTypeName(typed.X)
	}
	return ""
}

// lookup finds the key of an embedded/imported type.
func (index *typeIndex) lookup(fromPkg, pkgPath, typeName string) (typeofKey, bool) {
	if pkgPath == "" {
		// Same-package reference: it may be a local alias. cmd/server renames CNT's
		// handler through one (both domains export the name PrivateHandler, and the
		// embedded field name comes from the identifier written in the struct).
		return index.resolveSamePackage(fromPkg, typeName)
	}
	key := typeofKey{pkgPath: pkgPath, name: typeName}
	if resolved, ok := index.resolveAlias(key); ok {
		return resolved, true
	}
	if _, ok := index.types[key]; ok {
		return key, true
	}
	// Fixture trees without go.mod: fall back to the last path element as package name.
	parts := strings.Split(pkgPath, "/")
	fallback := typeofKey{pkgPath: "name:" + parts[len(parts)-1], name: typeName}
	if _, ok := index.types[fallback]; ok {
		return fallback, true
	}
	return typeofKey{}, false
}

// resolveSamePackage follows "type X = ..." declarations inside one package.
//
// An alias is a different spelling of the SAME type, so a struct embedding *X must
// expose the target's methods exactly like *T would. Without this the CNT merge in
// cmd/server looked like 14 unwired operations even though the binary compiled — a
// false ALARM, which is the failure mode this gate exists to avoid.
func (index *typeIndex) resolveSamePackage(pkgPath, name string) (typeofKey, bool) {
	key := typeofKey{pkgPath: pkgPath, name: name}
	seen := map[typeofKey]bool{}
	for depth := 0; depth < 8; depth++ {
		if seen[key] {
			return typeofKey{}, false
		}
		seen[key] = true
		ref, isAlias := index.aliases[key]
		if !isAlias {
			if _, exists := index.types[key]; exists {
				return key, true
			}
			return typeofKey{}, false
		}
		if ref.pkgPath != "" {
			return index.lookup(key.pkgPath, ref.pkgPath, ref.name)
		}
		key = typeofKey{pkgPath: key.pkgPath, name: ref.name}
	}
	return typeofKey{}, false
}

// resolveAlias follows "type X = T" chains (cycle-guarded).
func (index *typeIndex) resolveAlias(key typeofKey) (typeofKey, bool) {
	seen := map[typeofKey]bool{}
	for depth := 0; depth < 8; depth++ {
		if seen[key] {
			return typeofKey{}, false
		}
		seen[key] = true
		ref, ok := index.aliases[key]
		if !ok {
			if _, exists := index.types[key]; exists {
				return key, true
			}
			return typeofKey{}, false
		}
		next, ok := index.lookup(key.pkgPath, ref.pkgPath, ref.name)
		if !ok {
			return typeofKey{}, false
		}
		key = next
	}
	return typeofKey{}, false
}

// methodsOf returns the full method set of one type including embedded promotion.
func (index *typeIndex) methodsOf(key typeofKey, visited map[typeofKey]bool) map[string]bool {
	out := map[string]bool{}
	if visited[key] {
		return out
	}
	visited[key] = true
	info, ok := index.types[key]
	if !ok {
		return out
	}
	for method := range info.methods {
		out[method] = true
	}
	for _, ref := range info.embeds {
		embedded, ok := index.lookup(key.pkgPath, ref.pkgPath, ref.name)
		if !ok {
			continue
		}
		for method := range index.methodsOf(embedded, visited) {
			out[method] = true
		}
	}
	return out
}

// allMethodNames unions every reachable handler type's method set.
func (index *typeIndex) allMethodNames() map[string]bool {
	out := map[string]bool{}
	for key := range index.types {
		for method := range index.methodsOf(key, map[typeofKey]bool{}) {
			out[method] = true
		}
	}
	return out
}

// ParseInterfaceMethods collects the method names of StrictServerInterface in file,
// following embedded interfaces declared in the same file.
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
			if _, ok := field.Type.(*ast.FuncType); ok {
				for _, name := range field.Names {
					if !seen[name.Name] {
						seen[name.Name] = true
						out = append(out, name.Name)
					}
				}
				continue
			}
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

// rootMethods computes the method set reachable from the composition root's types,
// following Go's embedding rules:
//
//   - direct (depth 0) methods win;
//   - a name found on two or more embedded types at the SAME depth is ambiguous and
//     therefore NOT part of the method set (Go spec: the selector is illegal, so the
//     wrapper does not implement that operation — the stub is the real provider);
//   - a name provided only by a stub type never counts as wired;
//   - shallow wins over deeper.
//
// This is what makes the gate agree with a real build: a method the root cannot
// actually reach must not be reported as wired.
func (index *typeIndex) rootMethods() map[string]bool {
	wired := map[string]bool{}
	for key, info := range index.types {
		if info.stub || len(info.embeds) == 0 {
			continue
		}
		// A composition-root struct is one whose embedded types resolve to handler types.
		resolved := index.methodSet(key)
		resolvable := false
		for _, ref := range info.embeds {
			if _, ok := index.lookup(key.pkgPath, ref.pkgPath, ref.name); ok {
				resolvable = true
				break
			}
		}
		if !resolvable {
			continue
		}
		for name := range resolved {
			wired[name] = true
		}
	}
	return wired
}

// methodSet resolves one type's method set with Go's promotion/ambiguity semantics.
func (index *typeIndex) methodSet(key typeofKey) map[string]bool {
	resolved := map[string]bool{} // wired names (provider is not a stub)
	blocked := map[string]bool{}  // ambiguous at a shallower depth

	frontier := []typeofKey{key}
	visited := map[typeofKey]bool{}
	for depth := 0; depth < 16 && len(frontier) > 0; depth++ {
		counts := map[string]int{}
		nonStub := map[string]bool{}
		next := make([]typeofKey, 0, len(frontier))
		for _, current := range frontier {
			if visited[current] {
				continue
			}
			visited[current] = true
			info, ok := index.types[current]
			if !ok {
				continue
			}
			for name := range info.methods {
				counts[name]++
				if !info.stub {
					nonStub[name] = true
				}
			}
			for _, ref := range info.embeds {
				target, ok := index.lookup(current.pkgPath, ref.pkgPath, ref.name)
				if !ok {
					continue
				}
				next = append(next, target)
			}
		}
		for name, count := range counts {
			if blocked[name] || resolved[name] {
				continue
			}
			if count > 1 {
				// Ambiguous at this depth: Go removes it from the method set and
				// deeper declarations are shadowed too.
				blocked[name] = true
				continue
			}
			if !nonStub[name] {
				// Provided only by stub types: the stub is the real provider.
				blocked[name] = true
				continue
			}
			resolved[name] = true
		}
		frontier = next
	}
	return resolved
}
