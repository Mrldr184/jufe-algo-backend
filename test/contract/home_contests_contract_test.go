package contract_test

// L4：主页个人统计总览与比赛列表新筛选参数的契约。

import (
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
		"year", "month", "week", "availability",
	})
	requireProperties(t, schema, "UserStatisticsOverview", []string{
		"career_ac_submits", "career_solved_problems", "today_ac_submits", "year", "month", "week",
	})
	if schema.AdditionalProperties.Has != nil && *schema.AdditionalProperties.Has {
		t.Error("UserStatisticsOverview must forbid additional properties")
	}
	comparison := schemaOf(t, doc, "StatisticsPeriodComparison")
	requireRequired(t, comparison, "StatisticsPeriodComparison", []string{
		"ac_submits", "previous_ac_submits", "delta", "delta_percent", "direction",
	})
	if comparison.AdditionalProperties.Has != nil && *comparison.AdditionalProperties.Has {
		t.Error("StatisticsPeriodComparison must forbid additional properties")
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
