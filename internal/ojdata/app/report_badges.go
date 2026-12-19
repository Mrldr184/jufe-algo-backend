package app

import "jufe-algo/internal/ojdata/internal/achievement"

// PeriodReportBadge is the public metadata view of an achievement definition.
type PeriodReportBadge struct {
	Key    string
	Name   string
	Hidden bool
}

// PeriodReportBadgeCatalog exposes the existing achievement registry to the
// read-only admin report composer without duplicating badge keys or labels.
func PeriodReportBadgeCatalog() []PeriodReportBadge {
	defs := achievement.All()
	out := make([]PeriodReportBadge, 0, len(defs))
	for _, d := range defs {
		out = append(out, PeriodReportBadge{Key: d.Key, Name: d.Name, Hidden: d.Hidden})
	}
	return out
}
