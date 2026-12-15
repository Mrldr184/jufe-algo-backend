package arch_test

// Dependency-direction gate for the contest matrix wiring (《代码怎么组织》).
//
// G2 already forbids a domain importing another domain's internals but explicitly
// ALLOWS any domain to import another domain's app package. That is not enough for
// the matrix: the external data belongs to OJI, so the dependency must be
// OJI -> OJD (OJD's ContestAggregateReader). An OJD -> OJI edge would create a
// composition-root cycle and reverse the documented direction.
//
// The positive assertion matters as much as the negative one: it proves OJI
// consumes OJD through the app contract instead of growing a second copy.

import (
	"go/token"
	"strings"
	"testing"

	"jufe-algo/test/archsupport"
)

func TestDependencyDirection(t *testing.T) {
	fset := token.NewFileSet()
	files := productionFiles(t)

	ojdFiles, ojiFiles, rootFiles := 0, 0, 0
	ojiImportsOJDApp := 0
	for _, file := range files {
		imports, err := archsupport.Imports(fset, file)
		if err != nil {
			t.Fatalf("%s: %v", file.RelPath, err)
		}
		switch {
		case strings.HasPrefix(file.RelPath, "internal/ojdata/"):
			ojdFiles++
			for _, importPath := range imports {
				if strings.HasPrefix(importPath, "jufe-algo/internal/oji") {
					t.Errorf("%s imports %q: OJD must never depend on OJI (matrix external data is OJI-owned)",
						file.RelPath, importPath)
				}
			}
		case strings.HasPrefix(file.RelPath, "internal/oji/"):
			ojiFiles++
			for _, importPath := range imports {
				if importPath == "jufe-algo/internal/ojdata/app" {
					ojiImportsOJDApp++
				}
				if strings.HasPrefix(importPath, "jufe-algo/internal/ojdata/internal/") {
					t.Errorf("%s imports %q: cross-domain reads go through OJD/app, never its internals",
						file.RelPath, importPath)
				}
			}
		case strings.HasPrefix(file.RelPath, "cmd/server/"):
			rootFiles++
			for _, importPath := range imports {
				if importsPrivatePackage(importPath) {
					t.Errorf("%s imports %q: cmd/server must only consume domain app/module surfaces",
						file.RelPath, importPath)
				}
			}
		}
	}
	if ojdFiles == 0 || ojiFiles == 0 || rootFiles == 0 {
		t.Fatalf("scanned ojd=%d oji=%d cmd=%d files; the walker found nothing to check", ojdFiles, ojiFiles, rootFiles)
	}
	if ojiImportsOJDApp == 0 {
		t.Fatalf("no OJI file imports jufe-algo/internal/ojdata/app; the allowed direction is not wired")
	}
}

// importsPrivatePackage reports one of the module's <domain>/internal/... paths.
func importsPrivatePackage(importPath string) bool {
	const prefix = "jufe-algo/internal/"
	if !strings.HasPrefix(importPath, prefix) {
		return false
	}
	segments := strings.Split(strings.TrimPrefix(importPath, prefix), "/")
	return len(segments) >= 2 && segments[1] == "internal"
}
