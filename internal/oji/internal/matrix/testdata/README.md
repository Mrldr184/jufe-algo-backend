# matrix fixtures

Captured 2026-12-09 from the public endpoints (HTTP 200, `curl -L`), used by
offline parser tests only. No test opens a network connection.

| File | Source | Bytes | Purpose |
| --- | --- | --- | --- |
| `codeforces_standings.json` | `https://codeforces.com/api/contest.standings?contestId=1` | 32634 | CF standings: 3 problems + 66 official rows (anonymous call carries only `contestId`) |
| `atcoder_tasks.html` | `https://atcoder.jp/contests/abc380/tasks` | 13306 | AtCoder tasks page: 7 tasks, each linked twice (letter + title) |
| `atcoder_history.json` | `https://atcoder.jp/users/tourist/history/json` | 46118 | AtCoder per-user history (`abc380` entry has `Place=9948`) |
| `nowcoder_contest.html` | `https://ac.nowcoder.com/acm/contest/1` | 20241 | Real ended NowCoder contest page: valid contest metadata but no problem links (degradation path) |
| `nowcoder_contest_ok.html` | synthetic, legacy-observed link shape (`/acm/contest/{id}/{index}`) | small | NowCoder problem-link parsing success path |
| `nowcoder_permission.html` | synthetic, marker from 08 §5.1 (`没有查看题目的权限`) | small | Denied-page rejection |

The two synthetic NowCoder files exist because a live contest page with problem
links requires an active contest; they use exactly the URL/text shape the legacy
parser (`legacy-before-greenfield` tag) matched, so the parser contract is still
pinned. The real captured page guards the opposite direction (a valid page whose
problem list is unavailable must degrade, never fake rows).
