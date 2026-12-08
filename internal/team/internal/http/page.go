package http

import (
	"net/url"
	"strconv"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/problem"
)

// requestLimit validates the contract page size (1..100, default 20).
func requestLimit(raw *privateapi.Limit) (int, error) {
	if raw == nil {
		return 20, nil
	}
	if *raw < 1 || *raw > 100 {
		return 0, problem.ErrInvalid("limit 必须在 1..100 之间。")
	}
	return int(*raw), nil
}

// linkLimit renders the limit into page links (absent means the default).
func linkLimit(raw *privateapi.Limit) int {
	if raw == nil {
		return 20
	}
	return int(*raw)
}

// teamsPageURL renders /api/teams links; cursor nil means the first page.
func teamsPageURL(params privateapi.GetTeamsParams, cursor *string) string {
	values := url.Values{}
	values.Set("limit", strconv.Itoa(linkLimit(params.Limit)))
	if params.Keyword != nil && *params.Keyword != "" {
		values.Set("keyword", *params.Keyword)
	}
	if params.Status != nil {
		values.Set("status", string(*params.Status))
	}
	if cursor != nil && *cursor != "" {
		values.Set("cursor", *cursor)
	}
	return "/api/teams?" + values.Encode()
}

// applicationsPageURL renders /api/team-applications links.
func applicationsPageURL(params privateapi.GetTeamApplicationsParams, cursor *string) string {
	values := url.Values{}
	values.Set("limit", strconv.Itoa(linkLimit(params.Limit)))
	scope := "MINE"
	if params.Scope != nil {
		scope = string(*params.Scope)
	}
	values.Set("scope", scope)
	if params.Status != nil {
		values.Set("status", string(*params.Status))
	}
	if cursor != nil && *cursor != "" {
		values.Set("cursor", *cursor)
	}
	return "/api/team-applications?" + values.Encode()
}
