package contract_test

// L4：主页个人统计总览与比赛列表新筛选参数的契约。

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

const overviewExample = `{
  "user_id": "0192f0c4-7a3b-7c4d-8e9f-000000000001",
  "career_ac_submits": 120,
  "career_solved_problems": 96,
  "today_ac_submits": 3,
  "year": {"ac_submits": 40, "previous_ac_submits": 32, "delta": 8, "delta_percent": 25.0, "direction": "UP"},
  "month": {"ac_submits": 12, "previous_ac_submits": 12, "delta": 0, "delta_percent": 0.0, "direction": "FLAT"},
  "week": {"ac_submits": 1, "previous_ac_submits": 0, "delta": 1, "delta_percent": null, "direction": "UP"},
  "submits": {
    "career": 200,
    "today": 4,
    "year": {"submits": 80, "previous_submits": 50, "delta": 30, "delta_percent": 60.0, "direction": "UP"},
    "month": {"submits": 20, "previous_submits": 20, "delta": 0, "delta_percent": 0.0, "direction": "FLAT"},
    "week": {"submits": 2, "previous_submits": 0, "delta": 2, "delta_percent": null, "direction": "UP"}
  },
  "availability": {
    "submit_history_available": true,
    "ac_detail_available": true,
    "excluded_platforms": ["LEETCODE"]
  }
}`

func TestUserStatisticsOverviewContract(t *testing.T) {
	doc := privateSpec(t)
	schema := schemaOf(t, doc, "UserStatisticsOverview")
	requireRequired(t, schema, "UserStatisticsOverview", []string{
		"user_id", "career_ac_submits", "career_solved_problems", "today_ac_submits",
		"year", "month", "week", "submits", "availability",
	})
	requireProperties(t, schema, "UserStatisticsOverview", []string{
		"career_ac_submits", "career_solved_problems", "today_ac_submits", "year", "month", "week", "submits",
	})
	if schema.AdditionalProperties.Has == nil || *schema.AdditionalProperties.Has {
		t.Error("UserStatisticsOverview must explicitly forbid additional properties")
	}
	comparison := schemaOf(t, doc, "StatisticsPeriodComparison")
	requireRequired(t, comparison, "StatisticsPeriodComparison", []string{
		"ac_submits", "previous_ac_submits", "delta", "delta_percent", "direction",
	})
	if comparison.AdditionalProperties.Has == nil || *comparison.AdditionalProperties.Has {
		t.Error("StatisticsPeriodComparison must explicitly forbid additional properties")
	}
	submits := schemaOf(t, doc, "StatisticsOverviewSubmits")
	requireRequired(t, submits, "StatisticsOverviewSubmits", []string{"career", "today", "year", "month", "week"})
	requireProperties(t, submits, "StatisticsOverviewSubmits", []string{"career", "today", "year", "month", "week"})
	if submits.AdditionalProperties.Has == nil || *submits.AdditionalProperties.Has {
		t.Error("StatisticsOverviewSubmits must explicitly forbid additional properties")
	}
	for _, member := range []string{"career", "today"} {
		prop := submits.Properties[member]
		if prop == nil || prop.Value == nil || prop.Value.Type == nil || !prop.Value.Type.Is("integer") {
			t.Errorf("StatisticsOverviewSubmits.%s must be an integer count", member)
		}
	}
	for _, member := range []string{"year", "month", "week"} {
		if submits.Properties[member] == nil {
			t.Errorf("StatisticsOverviewSubmits.%s missing comparison", member)
		}
	}
	submitComparison := schemaOf(t, doc, "StatisticsSubmitPeriodComparison")
	requireRequired(t, submitComparison, "StatisticsSubmitPeriodComparison", []string{"submits", "previous_submits", "delta", "delta_percent", "direction"})
	requireProperties(t, submitComparison, "StatisticsSubmitPeriodComparison", []string{"submits", "previous_submits", "delta", "delta_percent", "direction"})
	if submitComparison.AdditionalProperties.Has == nil || *submitComparison.AdditionalProperties.Has {
		t.Error("StatisticsSubmitPeriodComparison must explicitly forbid additional properties")
	}
	if doc.Paths.Find("/api/users/{id}/statistics/overview") == nil {
		t.Fatal("overview path missing from private contract")
	}
}

func TestUserStatisticsOverviewResponsesMatchSchema(t *testing.T) {
	doc := privateSpec(t)
	if err := checkBody(doc, "getUserStatisticsOverview", overviewExample); err != nil {
		t.Fatalf("valid overview response rejected: %v", err)
	}
	mutations := []struct {
		name string
		body string
	}{
		{"missing year", strings.Replace(overviewExample, `"year": {"ac_submits": 40, "previous_ac_submits": 32, "delta": 8, "delta_percent": 25.0, "direction": "UP"},`, "", 1)},
		{"missing delta_percent", strings.Replace(overviewExample, `, "delta_percent": 25.0`, "", 1)},
		{"string delta_percent", strings.Replace(overviewExample, `"delta_percent": 25.0`, `"delta_percent": "25.0"`, 1)},
		{"unknown direction", strings.Replace(overviewExample, `"direction": "UP"`, `"direction": "SIDEWAYS"`, 1)},
		{"string career count", strings.Replace(overviewExample, `"career_ac_submits": 120`, `"career_ac_submits": "120"`, 1)},
		{"extra property", strings.Replace(overviewExample, `"today_ac_submits": 3,`, `"today_ac_submits": 3, "career_ac": 3,`, 1)},
	}
	for _, mutation := range mutations {
		if err := checkBody(doc, "getUserStatisticsOverview", mutation.body); err == nil {
			t.Errorf("overview mutation %q must be rejected", mutation.name)
		}
	}
}

// mutateOverviewJSON clones the valid example, applies change to the decoded
// object, and returns the mutated body for schema rejection checks.
func mutateOverviewJSON(t *testing.T, change func(map[string]any)) []byte {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(overviewExample), &root); err != nil {
		t.Fatalf("decode overview example: %v", err)
	}
	change(root)
	body, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("encode mutated overview: %v", err)
	}
	return body
}

func overviewObjectMember(t *testing.T, root map[string]any, key string) map[string]any {
	t.Helper()
	object, ok := root[key].(map[string]any)
	if !ok {
		t.Fatalf("overview %s is not an object: %v", key, root[key])
	}
	return object
}

// TestUserStatisticsOverviewSubmitsSchemaRejectsBadBodies covers the submit
// comparison's own required/type/enum/additionalProperties rules, separately
// from the AC comparison (which must stay unchanged).
func TestUserStatisticsOverviewSubmitsSchemaRejectsBadBodies(t *testing.T) {
	doc := privateSpec(t)
	// previous_submits == 0 is the only case where delta_percent is nullable.
	nullPercent := mutateOverviewJSON(t, func(root map[string]any) {
		root["submits"].(map[string]any)["year"].(map[string]any)["delta_percent"] = nil
	})
	if err := checkBody(doc, "getUserStatisticsOverview", string(nullPercent)); err != nil {
		t.Fatalf("valid overview with delta_percent null rejected: %v", err)
	}
	cases := []struct {
		name   string
		change func(map[string]any)
	}{
		{"missing submits", func(root map[string]any) { delete(root, "submits") }},
		{"submits missing career", func(root map[string]any) {
			delete(overviewObjectMember(t, root, "submits"), "career")
		}},
		{"submits missing year", func(root map[string]any) {
			delete(overviewObjectMember(t, root, "submits"), "year")
		}},
		{"submits missing week", func(root map[string]any) {
			delete(overviewObjectMember(t, root, "submits"), "week")
		}},
		{"submit comparison missing delta_percent", func(root map[string]any) {
			delete(overviewObjectMember(t, overviewObjectMember(t, root, "submits"), "year"), "delta_percent")
		}},
		{"string submit count", func(root map[string]any) {
			root["submits"].(map[string]any)["career"] = "200"
		}},
		{"string delta_percent", func(root map[string]any) {
			root["submits"].(map[string]any)["month"].(map[string]any)["delta_percent"] = "0.0"
		}},
		{"unknown submit direction", func(root map[string]any) {
			root["submits"].(map[string]any)["year"].(map[string]any)["direction"] = "SIDEWAYS"
		}},
		{"submits extra property", func(root map[string]any) {
			root["submits"].(map[string]any)["extra"] = 1
		}},
		{"submit comparison extra property", func(root map[string]any) {
			root["submits"].(map[string]any)["year"].(map[string]any)["extra"] = 1
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := mutateOverviewJSON(t, tc.change)
			if err := checkBody(doc, "getUserStatisticsOverview", string(body)); err == nil {
				t.Fatalf("overview mutation %q must be rejected", tc.name)
			}
		})
	}
}

func TestContestsQueryContractDeclaresFilters(t *testing.T) {
	doc := privateSpec(t)
	pathItem := doc.Paths.Find("/api/contests")
	if pathItem == nil || pathItem.Get == nil {
		t.Fatal("GET /api/contests missing")
	}
	params := make(map[string]*openapi3.Parameter, len(pathItem.Get.Parameters))
	for _, ref := range pathItem.Get.Parameters {
		if ref.Value != nil {
			params[ref.Value.Name] = ref.Value
		}
	}
	for _, name := range []string{"scope", "q", "from", "to", "joined"} {
		if params[name] == nil {
			t.Fatalf("GET /api/contests missing query parameter %q", name)
		}
	}
	scope := params["scope"].Schema.Value
	if scope == nil || len(scope.Enum) != 2 || scope.Enum[0] != "MINE" || scope.Enum[1] != "ALL" {
		t.Fatalf("scope enum = %v, want [MINE ALL]", scope.Enum)
	}
	if params["q"].Schema.Value == nil || params["q"].Schema.Value.MaxLength == nil || *params["q"].Schema.Value.MaxLength != 100 {
		t.Fatal("q must declare maxLength 100")
	}
	for _, name := range []string{"from", "to"} {
		if params[name].Schema.Value == nil || params[name].Schema.Value.Format != "date-time" {
			t.Fatalf("%s must be a date-time string", name)
		}
	}
	if params["joined"].Schema.Value == nil || params["joined"].Schema.Value.Type == nil ||
		!params["joined"].Schema.Value.Type.Is("boolean") {
		t.Fatal("joined must be a boolean")
	}
	if !strings.Contains(pathItem.Get.Description, "scope=ALL") {
		t.Fatal("getContests description must document scope=ALL semantics")
	}
}
