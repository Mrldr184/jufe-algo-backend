// Package storage (continued): the two ownership-scoped stores from 03 §1.5.
//
// File ownership is explicit so domains cannot silently write to shared paths:
//   - UPLOAD_DIR belongs to CUL (culture images);
//   - EXPORT_DIR belongs to EXP (export archives).
//
// Both are derived from DATA_DIR by platform/config; composition root opens each
// store once and injects it into the owning domain only.
package storage

import (
	"fmt"

	"jufe-algo/internal/platform/config"
)

// OpenUpload opens the CUL-owned upload store (DATA_DIR/uploads by default).
func OpenUpload(cfg config.Config) (*Store, error) {
	store, err := New(cfg.UploadDir)
	if err != nil {
		return nil, fmt.Errorf("open upload store: %w", err)
	}
	return store, nil
}

// OpenExport opens the EXP-owned export store (DATA_DIR/exports by default).
func OpenExport(cfg config.Config) (*Store, error) {
	store, err := New(cfg.ExportDir)
	if err != nil {
		return nil, fmt.Errorf("open export store: %w", err)
	}
	return store, nil
}
