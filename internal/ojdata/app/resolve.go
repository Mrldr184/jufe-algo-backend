package app

// ProblemsResolve: pure ojkit parsing, no DB (08 §2.23 / contract description).

import (
	"context"
	"fmt"
	"strings"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojkit"
	"jufe-algo/internal/platform/problem"
)

// maxResolveInputs is the contract cap for POST /api/problems/resolve.
const maxResolveInputs = 50

// ResolveService parses pasted links/text into platform + canonical key + URL.
type ResolveService struct{}

// NewResolveService builds the resolver.
func NewResolveService() *ResolveService { return &ResolveService{} }

// Resolve maps every input to a result; unrecognized inputs keep recognized=false
// and no fabricated fields. More than 50 combined inputs is a 400, never a
// silent truncation (R30-1: the contract promises output order/length).
func (s *ResolveService) Resolve(_ context.Context, urls []string, text string) ([]ResolveItem, error) {
	inputs := make([]string, 0, len(urls)+8)
	inputs = append(inputs, urls...)
	inputs = append(inputs, splitText(text)...)
	if len(inputs) == 0 {
		return nil, domain.ErrUnsupportedInput
	}
	if len(inputs) > maxResolveInputs {
		return nil, problem.ErrInvalid(fmt.Sprintf("单次最多解析 %d 条链接或文本，收到 %d 条。", maxResolveInputs, len(inputs)))
	}
	items := make([]ResolveItem, 0, len(inputs))
	for _, input := range inputs {
		items = append(items, resolveOne(input))
	}
	return items, nil
}

// resolveOne parses one candidate; links only (text tokens without a URL stay
// unrecognized rather than guessing a platform).
func resolveOne(input string) ResolveItem {
	item := ResolveItem{Input: input}
	platform, key, ok := ojkit.ParseURL(input)
	if !ok {
		return item
	}
	canonical, ok := ojkit.CanonicalKey(platform, key)
	if !ok {
		return item
	}
	item.Recognized = true
	code := domain.DBPlatform(platform)
	item.Platform = code
	item.ProblemKey = &canonical
	if link, ok := ojkit.URL(platform, canonical); ok {
		item.URL = &link
	}
	return item
}

// splitText splits free text into whitespace-separated candidates.
func splitText(text string) []string {
	fields := strings.Fields(text)
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		field = strings.Trim(field, "，。；,;()（）[]【】")
		if field != "" {
			out = append(out, field)
		}
	}
	return out
}
