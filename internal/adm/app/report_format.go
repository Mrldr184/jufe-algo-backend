package app

import (
	"math"
	"strconv"
	"time"
)

// round1 is the single rounding rule for percentages, averages and deltas.
func round1(v float64) float64 {
	r := math.Round(v*10) / 10
	if r == 0 {
		return 0
	}
	return r
}

func num(v float64) *float64 {
	x := v
	return &x
}

func roundedNum(v float64) *float64 { return num(round1(v)) }

// metricValues builds current/previous/delta fields from nullable values.
func metricValues(key, label, unit string, cur, prev *float64) ReportMetric {
	m := ReportMetric{Key: key, Label: label, Unit: unit}
	if cur != nil {
		v := round1(*cur)
		m.Value = &v
	}
	if prev != nil {
		v := round1(*prev)
		m.Previous = &v
	}
	if m.Value != nil && m.Previous != nil {
		d := round1(*m.Value - *m.Previous)
		m.DeltaAbsolute = &d
		if unit != UnitPercent && *m.Previous != 0 {
			p := round1((*m.Value - *m.Previous) / *m.Previous * 100)
			m.DeltaPercent = &p
		}
	}
	return m
}

func countMetric(key, label string, cur, prev int64) ReportMetric {
	return metricValues(key, label, UnitCount, num(float64(cur)), num(float64(prev)))
}

func countMetricCurrentOnly(key, label string, cur int64) ReportMetric {
	return metricValues(key, label, UnitCount, num(float64(cur)), nil)
}

// percentOrNil is numerator/denominator*100 rounded to one decimal, nil for 0 denominator.
func percentOrNil(numerator, denominator int64) *float64 {
	if denominator == 0 {
		return nil
	}
	return roundedNum(float64(numerator) * 100 / float64(denominator))
}

// meanOrNil is sum/count rounded to one decimal, nil for 0 denominator.
func meanOrNil(sum, count int64) *float64 {
	if count == 0 {
		return nil
	}
	return roundedNum(float64(sum) / float64(count))
}

func notePtr(note string) *string {
	if note == "" {
		return nil
	}
	return &note
}

type barSpec struct {
	Key   string
	Label string
	Value int64
}

func shareOf(value, total int64) *float64 {
	if total == 0 {
		return nil
	}
	return roundedNum(float64(value) * 100 / float64(total))
}

func makeBars(specs []barSpec, total int64) []ReportBar {
	barValues := make([]ReportBar, 0, len(specs))
	for _, spec := range specs {
		barValues = append(barValues, ReportBar{Key: spec.Key, Label: spec.Label, Value: spec.Value, Share: shareOf(spec.Value, total)})
	}
	return barValues
}

// barsSection returns EMPTY when the section-level denominator is zero.
func barsSection(key, title, note string, specs []barSpec, total int64) ReportSection {
	if total == 0 {
		return emptySection(key, title, SectionKindBars, note)
	}
	values := makeBars(specs, total)
	return ReportSection{Key: key, Title: title, Kind: SectionKindBars, Status: SectionOK, Note: notePtr(note), Bars: &values}
}

func metricsSection(key, title, note string, metrics []ReportMetric) ReportSection {
	return ReportSection{Key: key, Title: title, Kind: SectionKindMetrics, Status: SectionOK, Note: notePtr(note), Metrics: &metrics}
}

func tableColumns(cols ...ReportTableColumn) []ReportTableColumn { return cols }

func tableColumn(key, label, align string) ReportTableColumn {
	return ReportTableColumn{Key: key, Label: label, Align: align}
}

// tableSection returns EMPTY when there are no qualified rows.
func tableSection(key, title, note string, cols []ReportTableColumn, rows []ReportTableRow) ReportSection {
	if len(rows) == 0 {
		return emptySection(key, title, SectionKindTable, note)
	}
	return ReportSection{Key: key, Title: title, Kind: SectionKindTable, Status: SectionOK, Note: notePtr(note), Columns: &cols, Rows: &rows}
}

func emptySection(key, title, kind, note string) ReportSection {
	return ReportSection{Key: key, Title: title, Kind: kind, Status: SectionEmpty, Note: notePtr(note)}
}

func cell(v string) *string   { return &v }
func cellInt(v int64) *string { return cell(strconv.FormatInt(v, 10)) }
func cellIntNullable(v *int64) *string {
	if v == nil {
		return nil
	}
	return cellInt(*v)
}
func cellPercent(v *float64) *string {
	if v == nil {
		return nil
	}
	return cell(strconv.FormatFloat(round1(*v), 'f', 1, 64) + "%")
}

func fmtDateTime(t time.Time) string { return t.In(shanghai).Format("2006-01-02 15:04") }
func fmtDate(t time.Time) string     { return t.In(shanghai).Format("2006-01-02") }
func signedChange(delta int64) string {
	if delta > 0 {
		return "+" + strconv.FormatInt(delta, 10)
	}
	return strconv.FormatInt(delta, 10)
}
