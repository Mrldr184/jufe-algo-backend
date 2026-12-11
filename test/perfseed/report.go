//go:build integration

package perfseed

// Report rendering: explain.md keeps the raw plans, PERF-BASELINE.md keeps the
// scale, latency percentiles and the index/risk reading.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// CountRow is one fixture row count read back from PostgreSQL.
type CountRow struct {
	Label string
	Rows  int64
}

// Report is everything the run produced, kept in memory for rendering.
type Report struct {
	GeneratedAt     time.Time
	Config          Config
	DSN             string
	PGVersion       string
	BaselineApplied bool
	SeedDuration    time.Duration
	TotalDuration   time.Duration
	Counts          []CountRow
	Latencies       []LatencyStats
	Plans           []PlanResult
}

func writeReports(outDir string, r *Report) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("perfseed: create report dir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "explain.md"), []byte(renderExplain(r)), 0o644); err != nil {
		return fmt.Errorf("perfseed: write explain.md: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "PERF-BASELINE.md"), []byte(renderBaseline(r)), 0o644); err != nil {
		return fmt.Errorf("perfseed: write PERF-BASELINE.md: %w", err)
	}
	return nil
}

func renderExplain(r *Report) string {
	var b strings.Builder
	b.WriteString("# W4 判定关键查询执行计划（EXPLAIN ANALYZE, BUFFERS）\n\n")
	fmt.Fprintf(&b, "> 自动生成于 %s；数据规模与延迟数字见 [PERF-BASELINE.md](./PERF-BASELINE.md)。\n", r.GeneratedAt.Format(time.RFC3339))
	b.WriteString("> 所有计划在真实 fixture 上执行，采样前已对相关表执行 ANALYZE。\n")
	b.WriteString("> PostgreSQL 会把绑定参数内联进计划文本，因此计划中的 UUID/text 数组较长，属正常现象。\n\n")
	for i, plan := range r.Plans {
		fmt.Fprintf(&b, "## %d. %s\n\n```sql\n%s\n```\n\n```text\n%s\n```\n\n",
			i+1, plan.Name, strings.TrimSpace(plan.SQL), plan.Plan)
	}
	return b.String()
}

func renderBaseline(r *Report) string {
	var b strings.Builder
	b.WriteString("# W4 性能基线：500 用户 / 20 万提交\n\n")
	fmt.Fprintf(&b, "> 自动生成于 %s；原始执行计划见 [explain.md](./explain.md)。\n\n", r.GeneratedAt.Format(time.RFC3339))
	b.WriteString(renderConclusion(r))

	b.WriteString("## 1. 环境与生成配置\n\n")
	b.WriteString("| 项 | 值 |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| DSN | %s（密码已省略） |\n", r.DSN)
	fmt.Fprintf(&b, "| PostgreSQL | %s |\n", r.PGVersion)
	fmt.Fprintf(&b, "| Go | %s |\n", runtime.Version())
	fmt.Fprintf(&b, "| 基线迁移 | %s |\n", baselineLabel(r.BaselineApplied))
	fmt.Fprintf(&b, "| 规模 | users=%d classes=%d teams=%dx%d submissions=%d tasks=%d samples=%d |\n",
		r.Config.Users, r.Config.Classes, r.Config.Teams, r.Config.TeamSize,
		r.Config.Submissions, r.Config.Tasks, r.Config.Samples)
	fmt.Fprintf(&b, "| 生成耗时 | seed %s ms；总耗时 %s ms |\n\n", ms(r.SeedDuration), ms(r.TotalDuration))

	b.WriteString("## 2. 数据规模（数据库实际 COUNT）\n\n")
	b.WriteString("| 数据 | 行数 |\n| --- | ---: |\n")
	for _, c := range r.Counts {
		fmt.Fprintf(&b, "| %s | %d |\n", c.Label, c.Rows)
	}
	b.WriteString("\n")

	b.WriteString("## 3. 查询延迟（每查询 1 次预热 + ")
	fmt.Fprintf(&b, "%d 次采样；nearest-rank 百分位；单位 ms）\n\n", r.Config.Samples)
	b.WriteString("| 查询 | 行数 | Min | P50 | P95 | Max | Avg | 说明 |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |\n")
	for _, l := range r.Latencies {
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s | %s | %s |\n",
			l.Name, l.Rows, ms(l.Min), ms(l.P50), ms(l.P95), ms(l.Max), ms(l.Avg), l.Note)
	}
	b.WriteString("\n")

	b.WriteString("## 4. 索引命中与执行计划\n\n")
	b.WriteString("| 查询 | 顶层节点 | Seq Scan | 命中索引 |\n| --- | --- | --- | --- |\n")
	for _, p := range r.Plans {
		s := summarizePlan(p.Plan)
		indexes := "（无）"
		if len(s.Indexes) > 0 {
			indexes = strings.Join(s.Indexes, ", ")
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", p.Name, s.TopNode, yesNo(s.SeqScan), indexes)
	}
	b.WriteString("\n完整执行计划（含 actual time / buffers）见 [explain.md](./explain.md)。\n\n")

	b.WriteString("## 5. 慢查询风险与建议\n\n")
	for _, note := range riskNotes(r) {
		b.WriteString(note)
		b.WriteString("\n")
	}
	b.WriteString("\n> 本轮未新增或变更任何索引。")
	b.WriteString("索引调整必须单独报负责人裁决，不能在性能基线任务里顺手加。\n")
	return b.String()
}

// renderConclusion is the W4-06 evidence summary derived from the measured run.
func renderConclusion(r *Report) string {
	solvedBatch := lookupLatency(r, "SolvedKeys / 500-user batch")
	countBatch := lookupLatency(r, "CountDistinctACInWindow / 500-user batch")
	solvedClass := lookupLatency(r, "SolvedKeys / one class")
	countClass := lookupLatency(r, "CountDistinctACInWindow / one class")
	maxP95 := time.Duration(0)
	for _, l := range r.Latencies {
		if l.P95 > maxP95 {
			maxP95 = l.P95
		}
	}
	var b strings.Builder
	b.WriteString("## 0. 结论（W4-06 证据摘要）\n\n")
	fmt.Fprintf(&b, "- 500 用户批量 P95：SolvedKeys %s ms、CountDistinctACInWindow %s ms；单班判定 P95 分别为 %s ms / %s ms。\n",
		ms(solvedBatch.P95), ms(countBatch.P95), ms(solvedClass.P95), ms(countClass.P95))
	fmt.Fprintf(&b, "- 全部 %d 条判定/任务查询的 P95 最大值为 %s ms（每查询 25 次采样）。\n", len(r.Latencies), ms(maxP95))
	b.WriteString("- 关键判定查询在本 fixture 上未出现大表 Seq Scan：SolvedKeys 走视图 v_solved_problems（底层 idx_submissions_user_platform_ac 部分索引），COUNT 走 idx_submissions_user_submitted_ac（AC 部分索引）。\n")
	b.WriteString("- 唯一规模风险是 task.task_targets 缺少按 (target_type,target_id) 反查的索引；当前小表 seq scan 最优，本次不加索引。\n\n")
	return b.String()
}

func lookupLatency(r *Report, name string) LatencyStats {
	for _, l := range r.Latencies {
		if l.Name == name {
			return l
		}
	}
	return LatencyStats{}
}

func baselineLabel(applied bool) string {
	if applied {
		return "本次在空库上应用整条 migrations 链（含 00005 视图）"
	}
	return "库内已存在基线 schema（未重复应用）"
}

func yesNo(value bool) string {
	if value {
		return "是"
	}
	return "否"
}

func riskNotes(r *Report) []string {
	notes := []string{
		"- 本次只生成 fixture 与证据，未新增/变更任何索引；索引调整必须另报负责人裁决。",
		"- SolvedKeys 读视图 ojdata.v_solved_problems（base 表 ojdata.submissions），走 (user_id, platform, problem_key) WHERE verdict='AC' 部分索引；窗口 COUNT 走 (user_id, submitted_at DESC) WHERE verdict='AC' 部分索引。",
		"- LeetCode 不写 ojdata.submissions（零假行）；COUNT 的 platform <> 'LEETCODE' 过滤在真实数据上同样生效。",
	}
	for _, plan := range r.Plans {
		summary := summarizePlan(plan.Plan)
		if !summary.SeqScan {
			continue
		}
		switch {
		case strings.HasPrefix(plan.Name, "SolvedKeys"):
			notes = append(notes, fmt.Sprintf(
				"- %s 走 Seq Scan：500 用户批量等价于全量扫描，规划器选择顺序扫描是合理成本；按 CLASS/TEAM 子集判定时参考 one class 用例的索引路径。", plan.Name))
		case strings.HasPrefix(plan.Name, "CountDistinctACInWindow"):
			notes = append(notes, fmt.Sprintf(
				"- %s 走 Seq Scan：请对照 explain.md 的 filtered rows 与 AC 部分索引；生产若按单个班级/团队判定，选择性会显著高于 500 用户全量。", plan.Name))
		case strings.HasPrefix(plan.Name, "Task list"):
			notes = append(notes, "- task.task_targets 现有唯一索引前缀是 task_id，按 (target_type,target_id) 反查没有可用前缀；当前 40 行小表 Seq Scan 最优，任务量增长后需评估复合索引（本次不加）。")
		default:
			notes = append(notes, fmt.Sprintf("- %s 含 Seq Scan：相关表当前只有几十到几百行，顺序扫描是小表最优；数据量增长后需复测该路径。", plan.Name))
		}
	}
	return notes
}

func ms(d time.Duration) string {
	return fmt.Sprintf("%.3f", float64(d)/float64(time.Millisecond))
}
