package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// commentRule is one row of a section-owned ordered comment rule table:
// the state, its predicate, the wording and its facts sit together.
type commentRule[S ~string] struct {
	state S
	when  func(*reportContext) bool
	tpl   string
	vars  func(*reportContext) map[string]string
}

// pickComment only dispatches in order and formats the first matching template.
func pickComment[S ~string](rules []commentRule[S], rc *reportContext, fallback string) (S, string, bool) {
	for _, rule := range rules {
		if rule.when(rc) {
			var values map[string]string
			if rule.vars != nil {
				values = rule.vars(rc)
			}
			return rule.state, formatComment(rule.tpl, values), true
		}
	}
	var zero S
	return zero, fallback, false
}

func sectionComment[S ~string](rules []commentRule[S], rc *reportContext, fallback string) string {
	_, text, ok := pickComment(rules, rc, fallback)
	if !ok || text == "" {
		return fallback
	}
	return text
}

// commentFallback is the last safety net when a section fallback itself is missing.
const commentFallback = "暂无点评。"

// formatComment substitutes {name} placeholders only; malformed templates are bugs.
func formatComment(tpl string, vars map[string]string) string {
	out, err := renderComment(tpl, vars)
	if err != nil {
		panic(err)
	}
	return out
}

func renderComment(tpl string, vars map[string]string) (string, error) {
	if strings.TrimSpace(tpl) == "" {
		return "", fmt.Errorf("comment template is empty")
	}
	var b strings.Builder
	for i := 0; i < len(tpl); {
		switch tpl[i] {
		case '{':
			end := strings.IndexByte(tpl[i:], '}')
			if end < 0 {
				return "", fmt.Errorf("comment template %q has an unclosed placeholder", tpl)
			}
			name := tpl[i+1 : i+end]
			if name == "" || strings.ContainsAny(name, "{}") {
				return "", fmt.Errorf("comment template %q has an invalid placeholder", tpl)
			}
			value, ok := vars[name]
			if !ok || strings.TrimSpace(value) == "" {
				return "", fmt.Errorf("comment template %q misses a value for {%s}", tpl, name)
			}
			if strings.ContainsAny(value, "{}") {
				return "", fmt.Errorf("comment value for {%s} contains a brace", name)
			}
			b.WriteString(value)
			i += end + 1
		case '}':
			return "", fmt.Errorf("comment template %q has an unmatched brace", tpl)
		default:
			b.WriteByte(tpl[i])
			i++
		}
	}
	return b.String(), nil
}

// fmtCount renders counts without thousands separators; from a million on it
// abbreviates with 万/亿 so a single placeholder stays within six runes.
func fmtCount(n int64) string {
	if n < 1_000_000 {
		return strconv.FormatInt(n, 10)
	}
	type countUnit struct {
		div    int64
		suffix string
	}
	units := []countUnit{{1e4, "万"}, {1e8, "亿"}, {1e12, "万亿"}, {1e16, "亿亿"}}
	for i := len(units) - 1; i >= 0; i-- {
		u := units[i]
		if n < u.div {
			continue
		}
		v := float64(n) / float64(u.div)
		twoRunes := utf8.RuneCountInString(u.suffix) == 2
		decimals := (!twoRunes && v < 1000) || (twoRunes && v < 100)
		var rounded float64
		var text string
		if decimals {
			rounded = math.Round(v*10) / 10
			text = strings.TrimSuffix(strconv.FormatFloat(rounded, 'f', 1, 64), ".0")
		} else {
			rounded = math.Round(v)
			text = strconv.FormatFloat(rounded, 'f', 0, 64)
		}
		if rounded >= 10000 && i+1 < len(units) {
			return "1" + units[i+1].suffix
		}
		return text + u.suffix
	}
	return strconv.FormatInt(n, 10)
}

// fmtPct mirrors shareOf/percentOrNil: round1 with one decimal and a percent sign.
func fmtPct(part, whole int64) string {
	if whole == 0 {
		return "0.0%"
	}
	return strconv.FormatFloat(round1(float64(part)*100/float64(whole)), 'f', 1, 64) + "%"
}

// fmtPctValue renders an already-rounded percentage metric value.
func fmtPctValue(v float64) string {
	return strconv.FormatFloat(round1(v), 'f', 1, 64) + "%"
}

// topStats returns the maximum, how many buckets reach it and the runner-up value.
func topStats(values []int64) (top int64, topCount int, second int64) {
	if len(values) == 0 {
		return 0, 0, 0
	}
	top = values[0]
	for _, v := range values {
		if v > top {
			top = v
		}
	}
	for _, v := range values {
		switch {
		case v == top:
			topCount++
		case v > second:
			second = v
		}
	}
	return top, topCount, second
}

func topIndex(values []int64) int {
	idx := 0
	for i := 1; i < len(values); i++ {
		if values[i] > values[idx] {
			idx = i
		}
	}
	return idx
}

func sumInts(values []int64) int64 {
	var total int64
	for _, v := range values {
		total += v
	}
	return total
}

func allNonNegative(values []int64) bool {
	for _, v := range values {
		if v < 0 {
			return false
		}
	}
	return true
}

// truncateCommentLabel keeps a raw display label within its comment budget.
func truncateCommentLabel(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max-1]) + "…"
}
