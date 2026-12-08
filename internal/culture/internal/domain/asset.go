package domain

import "time"

// Asset is the projection of culture.assets. The stored name never leaves the
// server: the HTTP contract exposes only id/uploader/mime/original_name/size.
type Asset struct {
	ID           string
	UploaderID   string
	StoredName   string
	OriginalName string
	MIME         string
	SizeBytes    int
	CreatedAt    time.Time
}
