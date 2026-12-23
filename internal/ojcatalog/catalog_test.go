package ojcatalog_test

import (
	"slices"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojkit"
)

func TestCatalogOrderChannelsAndLimits(t *testing.T) {
	wantCodes := []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE"}
	all := ojcatalog.All()
	if len(all) != 6 {
		t.Fatalf("catalogue rows = %d, want 6", len(all))
	}
	if got := ojcatalog.Codes(); !slices.Equal(got, wantCodes) {
		t.Fatalf("Codes() = %v, want %v", got, wantCodes)
	}
	if got := ojcatalog.PluginCodes(); !slices.Equal(got, []string{"ATCODER", "LUOGU", "QOJ"}) {
		t.Fatalf("PluginCodes() = %v", got)
	}
	wantChannels := map[string]ojcatalog.Channel{
		"CODEFORCES": ojcatalog.ChannelServer, "NOWCODER": ojcatalog.ChannelServer, "LEETCODE": ojcatalog.ChannelServer,
		"ATCODER": ojcatalog.ChannelPlugin, "LUOGU": ojcatalog.ChannelPlugin, "QOJ": ojcatalog.ChannelPlugin,
	}
	wantLimits := map[string]ojcatalog.PluginLimits{
		"LUOGU":   {PerPage: 20, MaxPages: 500, MaxRecords: 10000},
		"QOJ":     {PerPage: 100, MaxPages: 200, MaxRecords: 20000},
		"ATCODER": {PerPage: 100, MaxPages: 2000, MaxRecords: 200000},
	}
	for index, spec := range all {
		if spec.Code != wantCodes[index] {
			t.Fatalf("All()[%d] = %q, want %q", index, spec.Code, wantCodes[index])
		}
		if spec.Channel != wantChannels[spec.Code] {
			t.Errorf("%s channel = %q, want %q", spec.Code, spec.Channel, wantChannels[spec.Code])
		}
		if spec.Limits != wantLimits[spec.Code] {
			t.Errorf("%s limits = %+v, want %+v", spec.Code, spec.Limits, wantLimits[spec.Code])
		}
	}
	legacy := ojcatalog.All()
	legacy[0].Code = "MUTATED"
	if ojcatalog.All()[0].Code != "CODEFORCES" {
		t.Fatal("All() must return a copy")
	}
	if _, ok := ojcatalog.ByCode("codeforces"); ok {
		t.Fatal("ByCode must be exact canonical codes")
	}
	if spec, ok := ojcatalog.ByCode("ATCODER"); !ok || spec.Legacy != ojkit.AtCoder {
		t.Fatalf("ByCode(ATCODER) = %+v/%v", spec, ok)
	}
}

func TestNormalizeUsernameRules(t *testing.T) {
	if got, issue := ojcatalog.NormalizeUsername("CODEFORCES", "  Tourist  "); issue != ojcatalog.UsernameOK || got != "Tourist" {
		t.Fatalf("Codeforces trim = %q/%v", got, issue)
	}
	cases := []struct {
		raw   string
		want  string
		issue ojcatalog.UsernameIssue
	}{
		{"1001", "1001", ojcatalog.UsernameOK},
		{"  https://ac.nowcoder.com/acm/contest/profile/12345/practice-coding ", "12345", ojcatalog.UsernameOK},
		{"/users/9876", "9876", ojcatalog.UsernameOK},
		{"nickname", "", ojcatalog.UsernameInvalidDigits},
		{"https://example.com/users/123", "", ojcatalog.UsernameInvalidDigits},
		{"123456789012345678901", "", ojcatalog.UsernameInvalidDigits},
		{"", "", ojcatalog.UsernameInvalidDigits},
	}
	for _, tc := range cases {
		got, issue := ojcatalog.NormalizeUsername("NOWCODER", tc.raw)
		if got != tc.want || issue != tc.issue {
			t.Errorf("NormalizeUsername(NOWCODER, %q) = %q/%v, want %q/%v", tc.raw, got, issue, tc.want, tc.issue)
		}
	}
	long := make([]byte, 65)
	for i := range long {
		long[i] = 'a'
	}
	if _, issue := ojcatalog.NormalizeUsername("LEETCODE", string(long)); issue != ojcatalog.UsernameInvalidLength {
		t.Fatalf("65-char handle issue = %v, want invalid length", issue)
	}
	if got, issue := ojcatalog.NormalizeUsername("LEETCODE", "  slug  "); issue != ojcatalog.UsernameOK || got != "slug" {
		t.Fatalf("LeetCode trim = %q/%v", got, issue)
	}
}

func TestCatalogLabelsAggregateOnlyAndValidation(t *testing.T) {
	want := map[string]struct {
		label     string
		contest   string
		aggregate bool
	}{
		"CODEFORCES": {"Codeforces", "Codeforces", false},
		"ATCODER":    {"AtCoder", "AtCoder", false},
		"NOWCODER":   {"牛客", "NowCoder", false},
		"LUOGU":      {"洛谷", "洛谷", false},
		"QOJ":        {"QOJ", "QOJ", false},
		"LEETCODE":   {"力扣", "力扣", true},
	}
	if len(want) != len(ojcatalog.All()) {
		t.Fatalf("expected table has %d entries, catalogue has %d", len(want), len(ojcatalog.All()))
	}
	labels := map[string]bool{}
	for _, spec := range ojcatalog.All() {
		expected, ok := want[spec.Code]
		if !ok {
			t.Fatalf("catalogue code %q missing from expected table", spec.Code)
		}
		if spec.Label != expected.label || spec.ContestLabel != expected.contest {
			t.Errorf("%s labels = %q/%q, want %q/%q", spec.Code, spec.Label, spec.ContestLabel, expected.label, expected.contest)
		}
		if spec.AggregateOnly != expected.aggregate {
			t.Errorf("%s AggregateOnly = %v, want %v", spec.Code, spec.AggregateOnly, expected.aggregate)
		}
		if labels[spec.Label] {
			t.Errorf("duplicate display label %q", spec.Label)
		}
		labels[spec.Label] = true
		if ojcatalog.LabelFor(spec.Code) != expected.label || ojcatalog.ContestLabelFor(spec.Code) != expected.contest {
			t.Errorf("label helpers mismatch for %s", spec.Code)
		}
		if !ojcatalog.ValidCode(spec.Code) {
			t.Errorf("ValidCode(%s) = false", spec.Code)
		}
		if got, ok := ojcatalog.ByLegacy(spec.Legacy); !ok || got.Code != spec.Code {
			t.Errorf("ByLegacy(%v) = %+v/%v, want %s", spec.Legacy, got, ok, spec.Code)
		}
	}
	if !slices.Equal(ojcatalog.HistoryCodes(), []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ"}) {
		t.Fatalf("HistoryCodes() = %v", ojcatalog.HistoryCodes())
	}
	if !slices.Equal(ojcatalog.AggregateOnlyCodes(), []string{"LEETCODE"}) {
		t.Fatalf("AggregateOnlyCodes() = %v", ojcatalog.AggregateOnlyCodes())
	}
	if !ojcatalog.IsAggregateOnly("LEETCODE") || ojcatalog.IsAggregateOnly("CODEFORCES") || ojcatalog.IsAggregateOnly("OTHER") {
		t.Fatal("IsAggregateOnly must be true only for aggregate-only catalogue codes")
	}
	if ojcatalog.LabelFor("other") != "other" || ojcatalog.ContestLabelFor("other") != "other" {
		t.Fatal("unknown labels must fall back to the raw code")
	}
	for _, invalid := range []string{"", "codeforces", "OTHER", "CODEFORCES "} {
		if ojcatalog.ValidCode(invalid) {
			t.Errorf("ValidCode(%q) = true, want false", invalid)
		}
	}
}

// TestCatalogCoversOpenAPIEnums locks the catalogue against the generated contract
// enums: a platform added to one without the other fails here.
func TestCatalogCoversOpenAPIEnums(t *testing.T) {
	contractPlatforms := []privateapi.Platform{
		privateapi.PlatformCODEFORCES, privateapi.PlatformATCODER, privateapi.PlatformNOWCODER,
		privateapi.PlatformLUOGU, privateapi.PlatformQOJ, privateapi.PlatformLEETCODE,
	}
	if len(contractPlatforms) != len(ojcatalog.Codes()) {
		t.Fatalf("OpenAPI Platform enum has %d values, catalogue has %d", len(contractPlatforms), len(ojcatalog.Codes()))
	}
	inContract := map[string]bool{}
	for _, platform := range contractPlatforms {
		if !platform.Valid() {
			t.Errorf("generated Platform %q is not valid according to its own Valid() method", platform)
		}
		inContract[string(platform)] = true
		if !ojcatalog.ValidCode(string(platform)) {
			t.Errorf("OpenAPI Platform %q missing from ojcatalog", platform)
		}
	}
	for _, code := range ojcatalog.Codes() {
		if !inContract[code] {
			t.Errorf("catalogue platform %q missing from OpenAPI Platform enum", code)
		}
	}
	contractPlugin := []privateapi.PluginPlatform{
		privateapi.PluginPlatformATCODER, privateapi.PluginPlatformLUOGU, privateapi.PluginPlatformQOJ,
	}
	plugins := ojcatalog.PluginCodes()
	if len(contractPlugin) != len(plugins) {
		t.Fatalf("OpenAPI PluginPlatform enum has %d values, catalogue plugin subset has %d", len(contractPlugin), len(plugins))
	}
	for _, platform := range contractPlugin {
		if !slices.Contains(plugins, string(platform)) {
			t.Errorf("OpenAPI PluginPlatform %q missing from ojcatalog.PluginCodes()", platform)
		}
	}
}

func TestCatalogTaskAndBackfillCapabilities(t *testing.T) {
	var taskCodes, backfillCodes []string
	for _, spec := range ojcatalog.All() {
		supportsTask := ojcatalog.SupportsTaskProblem(spec.Legacy)
		if supportsTask != !spec.AggregateOnly {
			t.Errorf("%s SupportsTaskProblem = %v, want !AggregateOnly (%v)", spec.Code, supportsTask, !spec.AggregateOnly)
		}
		if supportsTask {
			taskCodes = append(taskCodes, spec.Code)
		}
		backfill := ojcatalog.SupportsLanguageBackfill(spec.Legacy)
		if backfill != spec.LanguageBackfill {
			t.Errorf("%s SupportsLanguageBackfill = %v, want catalogue flag %v", spec.Code, backfill, spec.LanguageBackfill)
		}
		if backfill {
			backfillCodes = append(backfillCodes, spec.Code)
		}
	}
	if want := []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ"}; !slices.Equal(taskCodes, want) {
		t.Fatalf("task-problem platforms = %v, want %v", taskCodes, want)
	}
	if want := []string{"LUOGU"}; !slices.Equal(backfillCodes, want) {
		t.Fatalf("language-backfill platforms = %v, want %v", backfillCodes, want)
	}
	if ojcatalog.SupportsTaskProblem(ojkit.Platform("kattis")) || ojcatalog.SupportsLanguageBackfill(ojkit.Platform("kattis")) {
		t.Fatal("unknown platform accepted by a catalogue capability")
	}
	for _, pluginCode := range ojcatalog.PluginCodes() {
		spec, ok := ojcatalog.ByCode(pluginCode)
		if !ok || spec.Channel != ojcatalog.ChannelPlugin {
			t.Errorf("PluginCodes entry %s is not ChannelPlugin", pluginCode)
		}
	}
}
