package app

import (
	"time"

	taskapp "jufe-algo/internal/task/app"
)

// PeriodReport is the pure response model. JSON tags are the contract field names;
// the HTTP adapter converts it into the generated strict-server response type.
type PeriodReport struct {
	Period      string                 `json:"period"`
	AnchorDate  string                 `json:"anchor_date"`
	StartsAt    time.Time              `json:"starts_at"`
	EndsAt      time.Time              `json:"ends_at"`
	WindowEnd   time.Time              `json:"window_end"`
	IsComplete  bool                   `json:"is_complete"`
	GeneratedAt time.Time              `json:"generated_at"`
	Comparison  PeriodReportComparison `json:"comparison"`
	Scope       PeriodReportScope      `json:"scope"`
	Notes       []string               `json:"notes"`
	Sections    []ReportSection        `json:"sections"`
}

// PeriodReportComparison is the resolved comparison window.
type PeriodReportComparison struct {
	Basis     string    `json:"basis"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
	WindowEnd time.Time `json:"window_end"`
}

// PeriodReportScope is the report-level membership projection.
type PeriodReportScope struct {
	EligibleMembers   int64    `json:"eligible_members"`
	ActiveMembers     int64    `json:"active_members"`
	ExcludedPlatforms []string `json:"excluded_platforms"`
}

const (
	SectionKindMetrics = "METRICS"
	SectionKindBars    = "BARS"
	SectionKindSeries  = "SERIES"
	SectionKindTable   = "TABLE"
	SectionOK          = "OK"
	SectionEmpty       = "EMPTY"
	UnitCount          = "COUNT"
	UnitPercent        = "PERCENT"
	UnitDecimal        = "DECIMAL"
	AlignLeft          = "LEFT"
	AlignRight         = "RIGHT"
)

// ReportSection is one generic section; only the group matching Kind is populated.
type ReportSection struct {
	Key     string               `json:"key"`
	Title   string               `json:"title"`
	Kind    string               `json:"kind"`
	Status  string               `json:"status"`
	Note    *string              `json:"note"`
	Comment string               `json:"comment"`
	Metrics *[]ReportMetric      `json:"metrics,omitempty"`
	Bars    *[]ReportBar         `json:"bars,omitempty"`
	Series  *[]ReportSeriesPoint `json:"series,omitempty"`
	Columns *[]ReportTableColumn `json:"columns,omitempty"`
	Rows    *[]ReportTableRow    `json:"rows,omitempty"`
}

// ReportMetric is a comparable numeric metric; nil means not computable.
type ReportMetric struct {
	Key           string   `json:"key"`
	Label         string   `json:"label"`
	Value         *float64 `json:"value"`
	Unit          string   `json:"unit"`
	Previous      *float64 `json:"previous"`
	DeltaAbsolute *float64 `json:"delta_absolute"`
	DeltaPercent  *float64 `json:"delta_percent"`
}

// ReportBar is one count bucket with a section-level share.
type ReportBar struct {
	Key    string   `json:"key"`
	Label  string   `json:"label"`
	Value  int64    `json:"value"`
	Share  *float64 `json:"share"`
	Detail *string  `json:"detail"`
}

// ReportSeriesPoint is one Shanghai calendar day of activity.
type ReportSeriesPoint struct {
	Date        string `json:"date"`
	Submits     int64  `json:"submits"`
	ACSubmits   int64  `json:"ac_submits"`
	ActiveUsers int64  `json:"active_users"`
	SolvedPairs int64  `json:"solved_pairs"`
}

// ReportTableColumn describes one text table column.
type ReportTableColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Align string `json:"align"`
}

// ReportTableRow holds nullable string cells; nil is rendered as an em dash.
type ReportTableRow struct {
	Cells []*string `json:"cells"`
}

// PeriodReportInput is the HTTP-independent generate request.
type PeriodReportInput struct {
	Period string
	Anchor *string
	// Actor is the authenticated admin, forwarded to TASK.Statistics without forging.
	Actor taskapp.Actor
}
