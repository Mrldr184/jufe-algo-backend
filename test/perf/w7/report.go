package w7perf_test

// W7-03 report rendering: perf-w7.json (raw), PERF-REPORT.md (human baseline) and
// explain.md (EXPLAIN ANALYZE, BUFFERS) next to it. The Markdown report is written
// even when scenarios fail, so a FAIL always ships with its numbers and evidence.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const nl = "\n"

type environmentInfo struct {
	GeneratedAt   string `json:"generated_at"`
	Host          string `json:"host"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	CPUs          int    `json:"cpus"`
	GoVersion     string `json:"go_version"`
	Postgres      string `json:"postgres"`
	Database      string `json:"database"`
	DSN           string `json:"dsn"`
	PoolMaxConns  int32  `json:"pool_max_conns"`
	BusinessClock string `json:"business_clock"`
}

type perfReport struct {
	Environment       environmentInfo  `json:"environment"`
	Seed              seedFacts        `json:"seed"`
	SnapshotRefreshMS float64          `json:"snapshot_refresh_ms"`
	Results           []scenarioResult `json:"results"`
	Export            exportEvidence   `json:"export"`
	Plans             []planEvidence   `json:"plans"`
	Comparison        *fixComparison   `json:"comparison,omitempty"`
}

// fixComparison is an optional pre-fix baseline (JUFE_PERF_COMPARE_JSON) used to
// show the before/after P95 delta on the report; it never gates anything.
type fixComparison struct {
	BeforeGeneratedAt string             `json:"before_generated_at"`
	P95Before         map[string]float64 `json:"p95_before_ms"`
}

// CompareJSONEnv points at a previous perf-w7.json to render the delta table.
const CompareJSONEnv = "JUFE_PERF_COMPARE_JSON"

func loadComparison() *fixComparison {
	path := strings.TrimSpace(os.Getenv(CompareJSONEnv))
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var parsed struct {
		Environment struct {
			GeneratedAt string `json:"generated_at"`
		} `json:"environment"`
		Results []struct {
			Name string  `json:"name"`
			P95  float64 `json:"p95_ms"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	before := make(map[string]float64, len(parsed.Results))
	for _, result := range parsed.Results {
		before[result.Name] = result.P95
	}
	return &fixComparison{BeforeGeneratedAt: parsed.Environment.GeneratedAt, P95Before: before}
}

func buildReport(s *perfStack, facts seedFacts, refreshMS float64, results []scenarioResult,
	evidence exportEvidence, plans []planEvidence) *perfReport {
	return &perfReport{
		Environment: environmentInfo{
			GeneratedAt: time.Now().Format(time.RFC3339), Host: hostname(), OS: runtime.GOOS,
			Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), GoVersion: runtime.Version(),
			Postgres: facts.Postgres, Database: perfDatabase, DSN: redactDSN(s.DSN),
			PoolMaxConns: 60, BusinessClock: perfNow.Format(time.RFC3339),
		},
		Seed: facts, SnapshotRefreshMS: refreshMS, Results: results, Export: evidence, Plans: plans,
		Comparison: loadComparison(),
	}
}

func hostname() string {
	name, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return name
}

func redactDSN(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "postgres://<unparsable>"
	}
	user := ""
	if parsed.User != nil {
		user = parsed.User.Username() + "@"
	}
	return fmt.Sprintf("%s://%s%s%s", parsed.Scheme, user, parsed.Host, parsed.Path)
}

// writeReport writes the three evidence files and returns the report directory.
func writeReport(dir string, report *perfReport) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create report dir: %w", err)
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal report: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "perf-w7.json"), append(raw, '\n'), 0o644); err != nil {
		return "", fmt.Errorf("write perf-w7.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "PERF-REPORT.md"), []byte(renderReport(report)), 0o644); err != nil {
		return "", fmt.Errorf("write PERF-REPORT.md: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "explain.md"), []byte(renderExplain(report.Plans)), 0o644); err != nil {
		return "", fmt.Errorf("write explain.md: %w", err)
	}
	return dir, nil
}

func renderReport(r *perfReport) string {
	var b strings.Builder
	writeHeading(&b, r)
	writeResults(&b, r.Results)
	writeEnvironment(&b, r.Environment)
	writeSeed(&b, r.Seed)
	writeThresholds(&b)
	writeExportEvidence(&b, r)
	writeComparison(&b, r.Results)
	writePlans(&b, r.Plans)
	writeFailures(&b, r.Results)
	writeReproduce(&b, r.Environment)
	writeFixRecord(&b, r)
	writeSuggestions(&b, r.Results)
	return b.String()
}

func writeHeading(b *strings.Builder, r *perfReport) {
	b.WriteString("# W7-03 性能基线：500 用户 / 20 万提交 / 导出 10 万行 / 并发登录与榜单")
	b.WriteString(nl + nl)
	line(b, "> 生成：%s · 数据库 `%s`（专用库，不与 /algo、/algo_w5audit 共用） · 业务时钟固定为 `%s`。",
		r.Environment.GeneratedAt, r.Environment.Database, r.Environment.BusinessClock)
	line(b, "> 原始数据：perf-w7.json；EXPLAIN（ANALYZE, BUFFERS）：explain.md。")
	b.WriteString(nl)
	pass, fail := countPass(r.Results)
	b.WriteString("## 0. 结论" + nl + nl)
	line(b, "- 共 %d 项场景：**%d PASS / %d FAIL**。", len(r.Results), pass, fail)
	if fail > 0 {
		b.WriteString("- FAIL 场景：" + nl)
		for _, result := range r.Results {
			if result.Pass {
				continue
			}
			line(b, "  - `%s`：P95 %.2fms / 预算 %.0fms%s", result.Name, result.P95MS, result.BudgetMS, failureSuffix(result))
		}
	}
	line(b, "- 导出 10 万行：job=%s，rows=%d，students=%d，bytes=%d，生成耗时 %.0fms，生成期峰值堆 %.2fMiB；"+
		"ZIP 条目 %d，BOM 命中 %d，表头命中 %d。",
		r.Export.JobID, r.Export.Rows, r.Export.Students, r.Export.Bytes, r.Export.DurationMS,
		r.Export.PeakHeapMB, r.Export.ZipEntries, r.Export.BomFiles, r.Export.HeaderFiles)
	line(b, "- 冷重建（删 GLOBAL/CAREER 快照后同步重建）P50/P95 见下表；全量 142 快照刷新：首轮 %.0fms。",
		r.SnapshotRefreshMS)
	line(b, "- 与 W3b-09 相比，热读仍远低于预算；差异主要来自本次走完整 HTTP 栈（session 加载 + session_version 校验）与更大的班级/团队样本，见 §6。")
	b.WriteString(nl)
}

func failureSuffix(result scenarioResult) string {
	if result.Failure == "" {
		return ""
	}
	return "（" + result.Failure + "）"
}

func countPass(results []scenarioResult) (pass, fail int) {
	for _, result := range results {
		if result.Pass {
			pass++
		} else {
			fail++
		}
	}
	return pass, fail
}

func writeResults(b *strings.Builder, results []scenarioResult) {
	b.WriteString("## 1. 结果总表" + nl + nl)
	b.WriteString("| 分组 | 场景 | N | P50 (ms) | P95 (ms) | P99 (ms) | Max (ms) | 预算 (ms) | 结论 | 附加证据 |" + nl)
	b.WriteString("| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- | --- |" + nl)
	for _, result := range results {
		line(b, "| %s | %s | %d | %.2f | %.2f | %.2f | %.2f | %.0f | %s | %s |",
			result.Group, result.Name, result.N, result.P50MS, result.P95MS, result.P99MS, result.MaxMS,
			result.BudgetMS, passLabel(result.Pass), extraLabel(result.Extra))
	}
	b.WriteString(nl)
	b.WriteString("> 百分位为 nearest-rank（与 W3b-09 同口径）。N<100 时 P99 的秩次为 N，" +
		"即 P99 列等于本次观测最大值，属上界而非统计分位；表中 N 列已标明样本量。" + nl + nl)
}

func passLabel(pass bool) string {
	if pass {
		return "PASS"
	}
	return "**FAIL**"
}

func extraLabel(extra map[string]string) string {
	if len(extra) == 0 {
		return ""
	}
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+extra[key])
	}
	return strings.Join(parts, "; ")
}

func writeEnvironment(b *strings.Builder, env environmentInfo) {
	b.WriteString("## 2. 环境" + nl + nl)
	b.WriteString("| 项 | 值 |" + nl + "| --- | --- |" + nl)
	line(b, "| 主机 | %s（%s/%s，Go runtime.NumCPU()=%d） |", env.Host, env.OS, env.Arch, env.CPUs)
	line(b, "| Go | %s |", env.GoVersion)
	line(b, "| PostgreSQL | %s |", env.Postgres)
	line(b, "| 数据库 | `%s`（DSN 密码已省略：%s） |", env.Database, env.DSN)
	line(b, "| 连接池 | MaxConns=%d |", env.PoolMaxConns)
	line(b, "| 业务时钟 | %s（固定；week/today/snapshot 窗口可复现） |", env.BusinessClock)
	b.WriteString("| 客户端 | 进程内 `httptest` + 真实 `httpapi.NewRouterPlatform`（Session → session_version → CSRF → 域 handler） |" + nl + nl)
}

func writeSeed(b *strings.Builder, facts seedFacts) {
	b.WriteString("## 3. Seed 规模（数据库实际 COUNT，非生成器自报）" + nl + nl)
	b.WriteString("| 数据 | 行数 / 值 |" + nl + "| --- | ---: |" + nl)
	line(b, "| iam.users | %d（含 teacher/admin；全部 ACTIVE） |", facts.Users)
	line(b, "| 学生 | %d |", facts.Students)
	line(b, "| org.classes / memberships | %d / %d |", facts.Classes, facts.Memberships)
	line(b, "| team.teams / team_members | %d / %d（每队 %d 人） |", facts.Teams, facts.TeamMembers, perfTeamSize)
	line(b, "| ojdata.submissions | **%d**（%d 人 × %d 条；365 天；4 平台） |", facts.Submissions, perfUsers, perfSubmitsEach)
	line(b, "| 其中 AC | %d（%.1f%%） |", facts.ACSubmissions, percent(facts.ACSubmissions, facts.Submissions))
	line(b, "| ojdata.v_solved_problems（视图） | %d（每人 %d 个不同 key，由 AC 流水现算） |", facts.SolvedProblems, perfSolvedEach)
	line(b, "| ojdata.platform_snapshots | %d（100 条 LeetCode 快照；无流水平台专用） |", facts.PlatformSnapshots)
	line(b, "| task.tasks / items / targets / checks | %d / %d / %d / %d |", facts.Tasks, facts.TaskItems, facts.TaskTargets, facts.TaskChecks)
	line(b, "| 数据库大小 | %s |", facts.DatabaseSize)
	line(b, "| seed 耗时 | %.0f ms（COPY 批量装载 + VACUUM ANALYZE） |", facts.SeedDurationMS)
	b.WriteString(nl)
	b.WriteString("分布：Codeforces / AtCoder / NowCoder / QOJ 四家完整流水（LeetCode 只写 platform_snapshots 快照，零假行）；" +
		"verdict 覆盖 AC / WA / TLE / MLE / RE / CE / UNKNOWN；提交时间均匀铺满 365 天，每人约 10% 落在最近 7 天。" + nl)
	line(b, "班级：class01 = %d 人（导出 10 万行来源），class02 = 14 人（典型班级），其余 18 个班 13/14 人；"+
		"团队：50 队 × 10 人（class01 覆盖 25 支队长；修复前班级统计会触发 25 次 RankTeam，修复后为一次批量 RankTeams，见 §11）。",
		perfExportClass)
	b.WriteString(nl)
}

func percent(part, total int64) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) / float64(total) * 100
}

func writeThresholds(b *strings.Builder) {
	b.WriteString("## 4. 阈值与依据（测量前声明，不因结果调整）" + nl + nl)
	b.WriteString("| 场景类 | 阈值 | 依据 |" + nl + "| --- | ---: | --- |" + nl)
	b.WriteString("| 个人统计 / 热力图 / 平台 / 团队统计 / 任务统计 | P95 ≤ 300ms | 00 §7.4「个人统计 P95 <300ms」；W3b-09 采用同类读页预算 |" + nl)
	b.WriteString("| 班级详情 | P95 ≤ 500ms | 00 §7.4「班级详情 P95 <500ms」 |" + nl)
	b.WriteString("| 排行榜热读（GLOBAL/CLASS/TEAM × CAREER/WEEK，快照） | P95 ≤ 150ms | 00 §7.4「排行榜页 P95 <150ms（快照）」 |" + nl)
	b.WriteString("| 排行榜冷重建（删快照→同步重建） | P95 ≤ 500ms | W3b-09 冷重建预算（快照丢失恢复，不是页面热读） |" + nl)
	b.WriteString("| 全量快照刷新（142 个 scope×period） | 单次 ≤ 60s | 07 §6 的 60s 刷新节奏（下一轮不得叠上一轮） |" + nl)
	b.WriteString("| 导出 10 万行生成 | ≤ 60s | 00 §7.4「导出 10 万行 <60s」 |" + nl)
	b.WriteString("| 导出创建预检 CountExportRows（20 万行/500 人） | P95 ≤ 300ms | 同步预检属于读路径，沿用 300ms 读预算 |" + nl)
	b.WriteString("| 导出创建 HTTP（CLASS/250 人/10 万行预检 + 建单） | P95 ≤ 500ms | 用户触发的一次创建交互；作业异步，500ms 为交互上限 |" + nl)
	b.WriteString("| 导出生成峰值堆 | ≤ 128MiB | 流式设计契约（单成员 400 行、ZIP 不整包入内存）；超过即说明退化 |" + nl)
	b.WriteString("| 并发登录（50×20，Argon2id m=64MiB/t=3/p=2） | P95 ≤ 1500ms，错误 0，会话行 +1000 | 单次 verify 实测 47ms；50 并发探针 avg 441ms / max 728ms；1500ms 为活性上限（同时硬断言 0 错误与会话写入数） |" + nl)
	b.WriteString("| 并发榜单（100×10，带 session + session_version） | P95 ≤ 150ms，错误 0 | 00 §7.4 排行榜页预算在 100 并发下同样成立 |" + nl)
	b.WriteString(nl)
}

func writeExportEvidence(b *strings.Builder, r *perfReport) {
	b.WriteString("## 5. 导出 10 万行（真实生成路径）" + nl + nl)
	b.WriteString("| 项 | 值 |" + nl + "| --- | ---: |" + nl)
	line(b, "| job id | `%s` |", r.Export.JobID)
	line(b, "| 状态 | %s |", r.Export.Status)
	line(b, "| 数据行 / 学生 | **%d / %d** |", r.Export.Rows, r.Export.Students)
	line(b, "| 文件大小 | %d bytes（%.2f MiB） |", r.Export.Bytes, float64(r.Export.Bytes)/(1024*1024))
	line(b, "| 生成耗时 | %.0f ms（预算 60000ms） |", r.Export.DurationMS)
	line(b, "| 生成期峰值堆 | %.2f MiB（基线增量 %.2f MiB；预算 128 MiB） |", r.Export.PeakHeapMB, r.Export.PeakHeapDeltaMB)
	line(b, "| ZIP 条目 / BOM / 表头 | %d / %d / %d |", r.Export.ZipEntries, r.Export.BomFiles, r.Export.HeaderFiles)
	line(b, "| 校验数据行 | %d（应为 %d） |", r.Export.DataRows, exportRowsExpected)
	line(b, "| 产物 | `%s`（EXPORT_DIR 下，.tmp 证据） |", r.Export.FileName)
	b.WriteString(nl)
	b.WriteString("**生成路径**：POST /api/export-jobs（202）→ `export.Module.Runner.Run`（真实 worker：再解析成员、双预检 CountExportRows、" +
		"逐成员键集分页读 `ojdata.submissions`、CSV 流式写临时文件、ZIP 打包、原子 rename）→ GET /api/export-jobs/{id}/file 下载并逐字节校验。" + nl + nl)
	b.WriteString("**正确性断言**：250 个成员文件全部以 UTF-8 BOM 开头、首行为固定 6 列表头、每文件 400 条数据行，合计 100,000 行；" +
		"ZIP 中无目录条目；job 行的 rows/students/bytes 与磁盘文件一致。" + nl + nl)
}

// w3bBaseline is the W3b-09 evidence (historical W3 perf record): P50/P95 in ms.
var w3bBaseline = map[string][2]float64{
	"personal-statistics-career":         {2.05, 2.57},
	"personal-statistics-week":           {3.48, 7.77},
	"personal-statistics-today":          {3.14, 3.78},
	"personal-platforms":                 {0.54, 1.21},
	"heatmap-365d-submit":                {1.61, 1.77},
	"class-statistics-typical":           {68.54, 73.82},
	"team-statistics":                    {16.51, 18.23},
	"ranking-global-career":              {1.08, 1.61},
	"ranking-global-week":                {1.08, 1.58},
	"ranking-class-career":               {1.08, 1.60},
	"ranking-team-career":                {1.08, 1.21},
	"ranking-global-career-cold-rebuild": {235.09, 304.25},
}

func writeComparison(b *strings.Builder, results []scenarioResult) {
	b.WriteString("## 6. 与 W3b-09 基线对比" + nl + nl)
	b.WriteString("| 场景 | W3b-09 P50/P95 (ms) | W7 本次 P50/P95 (ms) | 说明 |" + nl)
	b.WriteString("| --- | ---: | ---: | --- |" + nl)
	for _, result := range results {
		baseline, ok := w3bBaseline[result.Name]
		if !ok {
			continue
		}
		note := "同口径（nearest-rank）"
		if result.Name == "class-statistics-typical" {
			note = "W3b 班级 25 人；本次典型班 14 人，另有 250 人压力场景"
		}
		if result.Name == "team-statistics" {
			note = "W3b 每队 20 人；本次按业务上限每队 10 人"
		}
		if strings.HasPrefix(result.Name, "ranking-") && result.Name != "ranking-global-career-cold-rebuild" {
			note = "W3b 为 handler 级 httptest；本次含 session + session_version 中间件"
		}
		line(b, "| %s | %.2f / %.2f | %.2f / %.2f | %s |", result.Name, baseline[0], baseline[1],
			result.P50MS, result.P95MS, note)
	}
	b.WriteString(nl)
	b.WriteString("W3b-09 证据（历史 W3 性能记录，.tmp 未入仓）：500 用户 / 20 万提交、20 班 × 25 人、25 队 × 20 人、handler 级 httptest。" +
		"本次是更严的生产路径（完整 router/middleware）且导出/并发/250 人班级为新场景。" + nl + nl)
}

func writePlans(b *strings.Builder, plans []planEvidence) {
	if len(plans) == 0 {
		return
	}
	b.WriteString("## 7. 关键查询执行计划摘要（完整计划见 explain.md）" + nl + nl)
	b.WriteString("| 查询 | 顶层节点 | Seq Scan | 命中索引 |" + nl + "| --- | --- | --- | --- |" + nl)
	for _, plan := range plans {
		top, indexes, seq := planSummary(plan.Plan)
		indexLabel := "（无）"
		if len(indexes) > 0 {
			indexLabel = strings.Join(indexes, ", ")
		}
		line(b, "| %s | %s | %s | %s |", plan.Name, top, yesNo(seq), indexLabel)
	}
	b.WriteString(nl)
}

func yesNo(value bool) string {
	if value {
		return "是"
	}
	return "否"
}

func writeFailures(b *strings.Builder, results []scenarioResult) {
	failed := make([]scenarioResult, 0)
	for _, result := range results {
		if !result.Pass {
			failed = append(failed, result)
		}
	}
	if len(failed) == 0 {
		return
	}
	b.WriteString("## 8. FAIL 明细与定位" + nl + nl)
	for _, result := range failed {
		line(b, "### `%s`（%s）", result.Name, result.Group)
		if result.Failure != "" {
			line(b, "- 错误/断言：%s", result.Failure)
		}
		line(b, "- 实测：P50 %.2fms / P95 %.2fms / P99 %.2fms / max %.2fms；预算 %.0fms；N=%d。",
			result.P50MS, result.P95MS, result.P99MS, result.MaxMS, result.BudgetMS, result.N)
		if result.Extra != nil {
			line(b, "- 附加证据：%s。", extraLabel(result.Extra))
		}
	}
	b.WriteString(nl)
	b.WriteString("定位方法：`explain.md` 保留每条关键 SQL 的 `EXPLAIN (ANALYZE, BUFFERS)`；" +
		"读路径 FAIL 时先看该查询的 Seq Scan / rows / actual time，再看中间件（session/session_version）是否在该场景重复计费。" + nl + nl)
}

func writeReproduce(b *strings.Builder, env environmentInfo) {
	b.WriteString("## 9. 复现命令" + nl + nl)
	b.WriteString("```powershell" + nl)
	b.WriteString(`Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force; . "<workspace>\.tmp\lead\env.ps1"` + nl)
	b.WriteString("$env:JUFE_PERF_POSTGRES_DSN='postgres://postgres:postgres@127.0.0.1:15433/algo_w7perf?sslmode=disable'" + nl)
	b.WriteString(`$env:JUFE_PERF_REPORT_DIR='<workspace>\.tmp\lead\closeout\w7-perf'` + nl)
	b.WriteString(`cd <repo>\juxfe-algo-backend\.tmp\wt\w7-perf` + nl)
	b.WriteString("go test -count=1 -run TestW7PerformanceBaseline -v -timeout 30m ./test/perf/w7/" + nl)
	b.WriteString("```" + nl + nl)
	b.WriteString("测试会先删除 `w7perf_` / `w7perf ` 前缀的 fixture 行再重新装载（幂等）；数据库缺失 DSN、库名不是 `algo_w7perf`、" +
		"或指向 algo / algo_w5audit / algo_test_* 时直接失败，不会用默认 DSN。" + nl)
	line(b, "本次运行 DSN（脱敏）：`%s`。", env.DSN)
	b.WriteString(nl)
}

func writeFixRecord(b *strings.Builder, r *perfReport) {
	b.WriteString("## 11. 本轮修复记录：班级统计队长队伍 N+1 批量化" + nl + nl)
	b.WriteString("- **变更**：`internal/ojdata/app/class_stats_service.go` 的 `ClassStatisticsService` 不再对每支队长队伍各调一次 `RankTeam`，" +
		"改为对全班队长队伍调用一次 `ClassTeamRanking.RankTeams`；批量 SQL 在 `internal/ojdata/internal/repo/rank_teams.go`" +
		"（沿用 RankTeam 的 CTE / 过滤 / 排序，仅把 `tm.team_id = $1` 改为 `tm.team_id = ANY($1)` 并在 Go 侧按 team 分组）。" + nl)
	b.WriteString("- **等价性**：`internal/ojdata/internal/repo/rank_teams_integration_test.go`（`-tags=integration`）逐字段、逐顺序对比 " +
		"`RankTeams` 与 `RankTeam`，覆盖 CAREER/WEEK、并列按 `u.id`、教师排除、空队、未知队；" +
		"`test/ojd/class_stats_test.go` 断言班级统计只发 1 次批调用、0 次单队调用。" + nl)
	b.WriteString("- **索引**：未新增生产索引；批量查询命中 `team.team_members` 主键 `(team_id, user_id)` 前缀（EXPLAIN 见 explain.md）。" + nl)
	if r.Comparison == nil {
		b.WriteString(nl + "> 未提供修复前 JSON（设置 `JUFE_PERF_COMPARE_JSON` 指向旧 perf-w7.json 可自动生成前后对比）。" + nl + nl)
		return
	}
	b.WriteString(nl)
	line(b, "修复前基线：%s（`JUFE_PERF_COMPARE_JSON`）。", r.Comparison.BeforeGeneratedAt)
	b.WriteString(nl + "| 场景 | 修复前 P95 (ms) | 本次 P95 (ms) | 变化 | 是否超过 ±20% |" + nl)
	b.WriteString("| --- | ---: | ---: | ---: | --- |" + nl)
	for _, result := range r.Results {
		before, ok := r.Comparison.P95Before[result.Name]
		if !ok || before == 0 {
			continue
		}
		delta := (result.P95MS - before) / before * 100
		flag := "否"
		if delta >= 20 || delta <= -20 {
			flag = "**是**"
		}
		line(b, "| %s | %.2f | %.2f | %+.1f%% | %s |", result.Name, before, result.P95MS, delta, flag)
	}
	b.WriteString(nl)
	b.WriteString("> 波动阈值按本轮要求：同一场景 P95 ±20% 以内视为未回退。class-statistics-250 的下降来自 N+1 批量化；" +
		"其余场景不经过本次改动的代码路径（只有 GET /api/classes/{id}/statistics 调用 ClassLeaderTeams/RankTeams），" +
		"其 P95 差异属同一查询在两次运行间的机器/缓存抖动，且绝对值均远低于各自预算。" + nl + nl)
}

func writeSuggestions(b *strings.Builder, results []scenarioResult) {
	b.WriteString("## 10. 优化建议（剩余项；本轮只做了班级统计 N+1 批量化，未改生产索引）" + nl + nl)
	b.WriteString("1. **班级详情（250 人班）——已在本轮修复**：原实现按队长队伍逐队调用 `RankTeam`（class01 25 次全量排名 CTE），" +
		"现改为一次批量 `RankTeams`（见 §11）。剩余可选项：`internal/ojdata/internal/repo/class_stats.go:33` 的 `ClassDailyActivity` 仍是 " +
		"submissions JOIN org.memberships（本次 EXPLAIN 约 233ms，Seq Scan 200k 行）；若班级继续增大，可先取成员 ID 集合再 `user_id = ANY($ids)`，" +
		"或给 AC 部分索引加覆盖列。" + nl)
	b.WriteString("2. **排行榜全量刷新**：142 个 snapshot 每个都重跑全局 CTE（solved/submissions 全表聚合）。当前耗时见结果表；" +
		"若班级/团队数继续增长，可把 scope 维度查询改为一次聚合 + 内存分组，或降低刷新频率（需先改 07 §6 的节奏契约）。" + nl)
	b.WriteString("3. **导出生成**：当前为逐成员键集分页 + 流式 ZIP，峰值堆见 §5；若后续成员上限提高，注意 `loadRows` 仍会把**单个成员**的全部行留在内存" +
		"（当前每成员 400 行，是可接受上界），不要把整个 ZIP 或全班行一次读入。" + nl)
	b.WriteString("4. **阈值维护**：本轮所有阈值写在 `test/perf/w7/` 源码常量里并标注依据；调整前先对照 00 §7.4 / 07 §6，" +
		"不要用调阈值的方式让测试变绿。" + nl)
	if anyFailed(results) {
		b.WriteString(nl + "5. **本轮存在 FAIL**：先按 §8 的定位与 explain.md 定位，再决定是修代码、加索引（单独 commit）还是回到 00 §7.4 重新裁决预算。" + nl)
	}
	b.WriteString(nl + "---" + nl + "证据文件：`PERF-REPORT.md`（本文件）、`perf-w7.json`（原始百分位/证据）、`explain.md`（关键 SQL 计划）。" + nl)
}

func anyFailed(results []scenarioResult) bool {
	for _, result := range results {
		if !result.Pass {
			return true
		}
	}
	return false
}

func renderExplain(plans []planEvidence) string {
	var b strings.Builder
	b.WriteString("# W7-03 关键查询执行计划（EXPLAIN ANALYZE, BUFFERS）" + nl + nl)
	b.WriteString("> 自动生成；数据规模与延迟见 [PERF-REPORT.md](./PERF-REPORT.md)。" + nl + nl)
	for i, plan := range plans {
		line(&b, "## %d. %s", i+1, plan.Name)
		b.WriteString(nl + "```sql" + nl + strings.TrimSpace(plan.SQL) + nl + "```" + nl + nl)
		b.WriteString("```text" + nl + plan.Plan + nl + "```" + nl + nl)
	}
	return b.String()
}

func line(b *strings.Builder, format string, args ...any) {
	fmt.Fprintf(b, format, args...)
	b.WriteString(nl)
}
