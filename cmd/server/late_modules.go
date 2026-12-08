package main

// Late-bound account-deletion hooks (08 §2.18).
//
// IAM owns the users row and orchestrates deletion, but each business domain owns
// its rows and exposes a DB-only Purger. The W5 modules cannot be passed to IAM's
// constructor because they need IAM's reader to exist first, so IAM receives the
// adapters below and they resolve the module pointers at call time.
//
// bind runs inside newDomains, before the HTTP server starts. An unbound slot fails
// loudly: silently skipping a domain's rows during account deletion would be a data
// leak, not a degraded mode.

import (
	"context"
	"fmt"

	"jufe-algo/internal/content"
	"jufe-algo/internal/culture"
	"jufe-algo/internal/export"
	iamapp "jufe-algo/internal/iam/app"
)

// lateModules holds the W5 modules IAM's deletion path needs.
type lateModules struct {
	culture *culture.Module
	content *content.Module
	export  *export.Module
}

// bind attaches the constructed W5 modules; newDomains calls it before serving.
func (m *lateModules) bind(cultureModule *culture.Module, contentModule *content.Module,
	exportModule *export.Module) {
	m.culture, m.content, m.export = cultureModule, contentModule, exportModule
}

// purgers returns the W5 slice of IAM's per-domain deletion set.
func (m *lateModules) purgers() iamapp.Purgers {
	return iamapp.Purgers{
		Culture: purgerFunc(m.deleteCulture),
		Content: purgerFunc(m.deleteContent),
		Export:  purgerFunc(m.deleteExport),
	}
}

// exportFiles is IAM's after-commit EXP archive hook (08 §2.18 #2: zero file IO
// inside the deletion transaction).
func (m *lateModules) exportFiles() iamapp.FilePurger { return filePurgerFunc(m.deleteExportFiles) }

// deleteCulture purges CUL rows inside IAM's transaction.
func (m *lateModules) deleteCulture(ctx context.Context, userID string) error {
	if m.culture == nil {
		return errHookUnbound("culture")
	}
	return m.culture.DeleteUserData(ctx, userID)
}

// deleteContent purges CNT conversations + broadcast deliveries.
func (m *lateModules) deleteContent(ctx context.Context, userID string) error {
	if m.content == nil || m.content.Purger == nil {
		return errHookUnbound("content")
	}
	return m.content.Purger.DeleteUserData(ctx, userID)
}

// deleteExport purges EXP job rows (archive files are removed after commit).
func (m *lateModules) deleteExport(ctx context.Context, userID string) error {
	if m.export == nil || m.export.Purger == nil {
		return errHookUnbound("export")
	}
	return m.export.Purger.DeleteUserData(ctx, userID)
}

// deleteExportFiles removes one user's archive directory after the deletion tx commits.
func (m *lateModules) deleteExportFiles(ctx context.Context, userID string) error {
	if m.export == nil || m.export.FilePurger == nil {
		return errHookUnbound("export files")
	}
	return m.export.FilePurger.DeleteUserFiles(ctx, userID)
}

// purgerFunc adapts a method value to iam/app.Purger.
type purgerFunc func(ctx context.Context, userID string) error

// DeleteUserData implements iam/app.Purger.
func (f purgerFunc) DeleteUserData(ctx context.Context, userID string) error { return f(ctx, userID) }

// filePurgerFunc adapts a method value to iam/app.FilePurger.
type filePurgerFunc func(ctx context.Context, userID string) error

// DeleteUserFiles implements iam/app.FilePurger.
func (f filePurgerFunc) DeleteUserFiles(ctx context.Context, userID string) error {
	return f(ctx, userID)
}

// errHookUnbound reports a composition-root bug instead of skipping the purge.
func errHookUnbound(domain string) error {
	return fmt.Errorf("cmd/server: %s deletion hook is not bound (account deletion would skip its rows)", domain)
}
