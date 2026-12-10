package http

// R43: a roster upload with an unsupported extension is a media-type error. The
// ORG HTTP boundary must render 415 UNSUPPORTED_MEDIA_TYPE (contract declares
// the 415 problem response for postRosterImport), not 400 INVALID_ARGUMENT.

import (
	"errors"
	"testing"

	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/org/internal/parser"
	"jufe-algo/internal/platform/problem"
)

func TestMapDomainErrorUnsupportedMediaType(t *testing.T) {
	template, err := parser.For(domain.RosterSourceTemplate)
	if err != nil {
		t.Fatalf("For(TEMPLATE): %v", err)
	}
	_, parseErr := template.Parse("ADMIN", "roster.txt", []byte("x"))
	if parseErr == nil {
		t.Fatal("parser accepted an unsupported extension")
	}
	var mediaTypeErr *parser.UnsupportedMediaTypeError
	if !errors.As(parseErr, &mediaTypeErr) {
		t.Fatalf("parse err = %T (%v), want *parser.UnsupportedMediaTypeError", parseErr, parseErr)
	}

	mapped := problem.AsError(mapDomainError(parseErr))
	if mapped == nil {
		t.Fatalf("mapDomainError(%v) is not a *problem.Error", parseErr)
	}
	if mapped.Status != 415 || mapped.Code != problem.UnsupportedMediaType {
		t.Fatalf("mapped problem = %d/%s, want 415 UNSUPPORTED_MEDIA_TYPE", mapped.Status, mapped.Code)
	}
}
