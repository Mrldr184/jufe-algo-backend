package app

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// commentAllowedVars is the 74-name placeholder vocabulary frozen by the copy matrix.
var commentAllowedVars = map[string]struct{}{
	"platform": {}, "topLang": {}, "topLabel": {}, "peakDay": {}, "topVerdict": {}, "topRole": {}, "topDay": {},
	"ac": {}, "accounts": {}, "active": {}, "activeDays": {}, "approved": {}, "apps": {}, "avg": {}, "baselineUsers": {}, "best": {},
	"bulletins": {}, "claimed": {}, "complete": {}, "contests": {}, "count": {}, "coverage": {}, "created": {}, "delta": {}, "deltaAbs": {},
	"done": {}, "due": {}, "eligible": {}, "failed": {}, "failures": {}, "honors": {}, "increase": {}, "increasedUsers": {}, "interactions": {},
	"jobs": {}, "joined": {}, "members": {}, "n": {}, "ok": {}, "other": {}, "participants": {}, "peak": {}, "prev": {}, "prevJobs": {}, "prevSubmits": {},
	"published": {}, "r": {}, "rank": {}, "ranked": {}, "remaining": {}, "roster": {}, "rows": {}, "runs": {}, "second": {}, "share": {},
	"snapshotUsers": {}, "stale": {}, "submits": {}, "submitters": {}, "succeeded": {}, "teams": {}, "tieCount": {}, "top": {}, "topCount": {},
	"total": {}, "totalDays": {}, "touched": {}, "uncl": {}, "unclaimed": {}, "unknown": {}, "unlocks": {}, "views": {}, "watch": {}, "zero": {},
}

// commentVarMaxWidth is the widest a placeholder may render in the copy budget.
func commentVarMaxWidth(name string) int {
	switch name {
	case "platform", "topLang":
		return 10
	case "topLabel":
		return 7
	case "peakDay":
		return 5
	case "topVerdict":
		return 4
	case "topRole":
		return 3
	case "topDay":
		return 2
	default:
		return 6
	}
}

var commentPlaceholderRE = regexp.MustCompile(`\{([A-Za-z][A-Za-z0-9]*)\}`)

func commentPlaceholders(tpl string) []string {
	matches := commentPlaceholderRE.FindAllStringSubmatch(tpl, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m[1])
	}
	return out
}

// commentMaxWidthRunes replaces every placeholder with its widest value.
func commentMaxWidthRunes(tpl string) int {
	total := 0
	last := 0
	for _, loc := range commentPlaceholderRE.FindAllStringSubmatchIndex(tpl, -1) {
		total += utf8.RuneCountInString(tpl[last:loc[0]])
		total += commentVarMaxWidth(tpl[loc[2]:loc[3]])
		last = loc[1]
	}
	total += utf8.RuneCountInString(tpl[last:])
	return total
}

func commentWeekWindow() PeriodWindow {
	anchor := "2026-12-14"
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, shanghai)
	window, err := ResolvePeriodWindow(PeriodWeek, &anchor, now)
	if err != nil {
		panic(err)
	}
	return window
}

var commentForbiddenPunct = regexp.MustCompile(`[！？；：（）()「」『』“”"'/!?;:\n\r\t]`)

var commentForbiddenWording = regexp.MustCompile(`Asia|上海|时区|口径|SQL|actor_id|problem_key|solved_pairs|comparison\.basis|null|section|平台级|时间窗|分母|样本|按提交|含所有判定|归档快照|环比|加油|躺平|摆烂|遥遥领先|应该|需要|希望|继续努力|别偷懒|大佬|兄弟|哥们|统计`)

// checkCommentShape asserts the rendered/copy budget invariants shared by states and fallbacks.
func checkCommentShape(t *testing.T, label, text string) {
	t.Helper()
	if strings.TrimSpace(text) == "" {
		t.Fatalf("%s: comment is empty", label)
	}
	if strings.TrimSpace(text) != text {
		t.Fatalf("%s: comment has surrounding whitespace: %q", label, text)
	}
	if strings.ContainsAny(text, "\n\r\t") {
		t.Fatalf("%s: comment must be single-line: %q", label, text)
	}
	if got := utf8.RuneCountInString(text); got > 40 {
		t.Fatalf("%s: comment runes=%d > 40: %q", label, got, text)
	}
	if !strings.HasSuffix(text, "。") || strings.Count(text, "。") != 1 {
		t.Fatalf("%s: comment must end with exactly one 。: %q", label, text)
	}
	if commentForbiddenPunct.MatchString(text) {
		t.Fatalf("%s: comment has forbidden punctuation: %q", label, text)
	}
}

// checkCommentWording rejects method notes, lecturing and implementation vocabulary.
func checkCommentWording(t *testing.T, label, text string) {
	t.Helper()
	cleaned := strings.ReplaceAll(text, "可统计成员", "")
	if loc := commentForbiddenWording.FindString(cleaned); loc != "" {
		t.Fatalf("%s: comment contains forbidden wording %q: %q", label, loc, text)
	}
}

func checkCommentText(t *testing.T, label, text string) {
	t.Helper()
	checkCommentShape(t, label, text)
	checkCommentWording(t, label, text)
}

func assertCommentTable[S ~string](t *testing.T, key string, states []S, rules []commentRule[S], fallback string, tplSeen, fallbackSeen map[string]string) {
	t.Helper()
	if len(states) == 0 || len(states) != len(rules) {
		t.Fatalf("%s: states=%d rules=%d", key, len(states), len(rules))
	}
	seen := make(map[S]bool, len(states))
	for i, rule := range rules {
		if rule.state != states[i] {
			t.Fatalf("%s: rule[%d].state=%q, states[%d]=%q", key, i, rule.state, i, states[i])
		}
		if seen[rule.state] {
			t.Fatalf("%s: duplicate state %q", key, rule.state)
		}
		seen[rule.state] = true
		if rule.when == nil {
			t.Fatalf("%s: state %q has no predicate", key, rule.state)
		}
		if strings.TrimSpace(rule.tpl) == "" {
			t.Fatalf("%s: state %q has an empty template", key, rule.state)
		}
		if strings.ContainsAny(rule.tpl, "\n\r\t…") {
			t.Fatalf("%s: state %q template embeds forbidden whitespace or ellipsis: %q", key, rule.state, rule.tpl)
		}
		if got := commentMaxWidthRunes(rule.tpl); got > 40 {
			t.Fatalf("%s: state %q max-width runes=%d > 40: %q", key, rule.state, got, rule.tpl)
		}
		for _, name := range commentPlaceholders(rule.tpl) {
			if _, ok := commentAllowedVars[name]; !ok {
				t.Fatalf("%s: state %q uses placeholder {%s} outside the 74-name vocabulary", key, rule.state, name)
			}
		}
		if other, dup := tplSeen[rule.tpl]; dup {
			t.Fatalf("%s: state %q reuses the template of %s", key, rule.state, other)
		}
		tplSeen[rule.tpl] = key + "." + string(rule.state)
	}
	checkCommentText(t, key+".Fallback", fallback)
	if fallback == commentFallback {
		t.Fatalf("%s: section fallback equals the global fallback", key)
	}
	if other, dup := fallbackSeen[fallback]; dup {
		t.Fatalf("%s: fallback reuses the defense tail of %s", key, other)
	}
	fallbackSeen[fallback] = key
}

type commentFixture[S ~string] struct {
	want S
	rc   *reportContext
}

// assertCommentFixtures routes every fixture through pickComment and requires all rules covered.
func assertCommentFixtures[S ~string](t *testing.T, key string, rules []commentRule[S], fallback string, fixtures []commentFixture[S]) {
	t.Helper()
	seen := make(map[S]bool, len(fixtures))
	for i, fx := range fixtures {
		label := fmt.Sprintf("%s[%d]=%s", key, i, fx.want)
		state, text, ok := pickComment(rules, fx.rc, fallback)
		if !ok {
			t.Fatalf("%s: no rule matched; fallback=%q", label, text)
		}
		if state != fx.want {
			t.Fatalf("%s: routed to state %q", label, state)
		}
		if text == fallback || text == commentFallback {
			t.Fatalf("%s: rendered the defense fallback for a reachable state", label)
		}
		checkCommentText(t, label, text)
		seen[state] = true
	}
	for _, rule := range rules {
		if !seen[rule.state] {
			t.Errorf("%s: state %q has no fixture proving reachability", key, rule.state)
		}
	}
}

func assertCommentFallback[S ~string](t *testing.T, key string, rules []commentRule[S], fallback string, rc *reportContext) {
	t.Helper()
	state, text, ok := pickComment(rules, rc, fallback)
	if ok {
		t.Fatalf("%s: invalid fixture matched state %q: %q", key, state, text)
	}
	var zero S
	if state != zero {
		t.Fatalf("%s: fallback returned state %q, want zero", key, state)
	}
	if text != fallback {
		t.Fatalf("%s: fallback text mismatch: %q", key, text)
	}
	checkCommentText(t, key+".Fallback", text)
}
