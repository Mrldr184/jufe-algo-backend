package http

import (
	"net/url"

	privateapi "jufe-algo/api/gen/go/private"
)

// teamsBaseURL keeps the list filters on page links; httpkit.BuildLinks owns
// limit and cursor.
func teamsBaseURL(params privateapi.GetTeamsParams) *url.URL {
	values := url.Values{}
	if params.Keyword != nil && *params.Keyword != "" {
		values.Set("keyword", *params.Keyword)
	}
	if params.Status != nil {
		values.Set("status", string(*params.Status))
	}
	return &url.URL{Path: "/api/teams", RawQuery: values.Encode()}
}

// applicationsBaseURL keeps scope/status on page links; httpkit.BuildLinks owns
// limit and cursor.
func applicationsBaseURL(params privateapi.GetTeamApplicationsParams) *url.URL {
	values := url.Values{}
	scope := "MINE"
	if params.Scope != nil {
		scope = string(*params.Scope)
	}
	values.Set("scope", scope)
	if params.Status != nil {
		values.Set("status", string(*params.Status))
	}
	return &url.URL{Path: "/api/team-applications", RawQuery: values.Encode()}
}
