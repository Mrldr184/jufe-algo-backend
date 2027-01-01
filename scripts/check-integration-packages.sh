#!/usr/bin/env bash
# scripts/check-integration-packages.sh — 集成包清单校验与分片查询
#
# 用途：
#   bash scripts/check-integration-packages.sh             # 校验清单覆盖全部真 PG/集成测试包
#   bash scripts/check-integration-packages.sh --list api  # 输出某个分片的包参数（./pkg ...）
#   bash scripts/check-integration-packages.sh --list-all  # 输出全部清单包参数（nightly 用）
#
# 发现规则：目录内任一 .go 文件带 `//go:build ... integration`，或任一 *_test.go 使用
# 真 PG 环境变量 / testutil 夹具 / pgx 连接（JUFE_TEST_POSTGRES_DSN、JUFE_PERF_POSTGRES_DSN、
# DATABASE_URL_TEST、RequirePostgres、NewTestDatabase、NewTestDB、NewTestPool、NewOrgStack、
# PostgresDSN、MaintenanceDSN、ApplyMigrations、MigrateDatabase、DropTestDatabase、
# pgxpool.New、pgx.Connect），即视为需要真 PG 的包。
# 未列入 scripts/integration-packages.txt 的包直接失败；清单里已不再需要 PG 的包打印提示。
# 分片只能是 api / web / internal；清单解析失败（列数不对或未知分片）直接非零退出。
#
# 显式豁免（性能档，不进 PR 集成）：
#   test/testutil   共享测试辅助库本身不需要 PG（它的单测在 backend job 跑）
#   test/perf       //go:build integration + JUFE_PERF=1，由 nightly perf job 运行
#   test/perf/w7    手动性能基线，需要 JUFE_PERF_POSTGRES_DSN
#   test/perfseed   演练库种子器，需要 JUFE_PERF=1 + 127.0.0.1:15433/algo
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

PACKAGES_FILE="scripts/integration-packages.txt"
EXEMPT_DIRS=(
  "test/testutil"
  "test/perf"
  "test/perf/w7"
  "test/perfseed"
)

usage() {
  echo "usage: $0 [--list <api|web|internal> | --list-all]" >&2
  exit 2
}

shard_allowed() {
  case "$1" in
    api | web | internal) return 0 ;;
    *) return 1 ;;
  esac
}

parse_pairs() {
  awk '
    /^[[:space:]]*#/ || NF == 0 { next }
    NF != 2 {
      printf "ERROR: %s:%d: want <shard> <package>\n", FILENAME, FNR > "/dev/stderr"
      bad = 1
      next
    }
    $1 !~ /^(api|web|internal)$/ {
      printf "ERROR: %s:%d: unknown shard \"%s\" (want api, web or internal)\n", FILENAME, FNR, $1 > "/dev/stderr"
      bad = 1
      next
    }
    { print $1, $2 }
    END { exit (bad ? 1 : 0) }
  ' "$PACKAGES_FILE"
}

if [ "${1:-}" = "--list" ]; then
  [ "$#" -eq 2 ] || usage
  shard="$2"
  if ! shard_allowed "$shard"; then
    echo "ERROR: unknown integration shard ${shard} (want api, web or internal)" >&2
    exit 2
  fi
  pairs="$(parse_pairs)" || exit 1
  out="$(awk -v want="$shard" '$1 == want { printf "%s./%s", sep, $2; sep = " " }' <<< "$pairs")"
  if [ -z "$out" ]; then
    echo "ERROR: integration shard ${shard} has no packages in ${PACKAGES_FILE}" >&2
    exit 1
  fi
  printf '%s\n' "$out"
  exit 0
fi

if [ "${1:-}" = "--list-all" ]; then
  [ "$#" -eq 1 ] || usage
  pairs="$(parse_pairs)" || exit 1
  out="$(awk '{ printf "%s./%s", sep, $2; sep = " " }' <<< "$pairs")"
  printf '%s\n' "$out"
  exit 0
fi

if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
  usage
fi
[ "$#" -eq 0 ] || usage

pairs="$(parse_pairs)" || exit 1

declare -A listed=()
declare -A listed_shard=()
status=0
count=0

while read -r shard pkg; do
  [ -n "$pkg" ] || continue
  count=$((count + 1))
  if [ -n "${listed[$pkg]:-}" ]; then
    echo "ERROR: package ${pkg} is listed more than once (${listed_shard[$pkg]} and ${shard})" >&2
    status=1
    continue
  fi
  listed["$pkg"]=1
  listed_shard["$pkg"]="$shard"
  if [ ! -d "$pkg" ]; then
    echo "ERROR: listed package directory is missing: ${pkg}" >&2
    status=1
  fi
done <<< "$pairs"

discovered="$(
  {
    if grep -rlE '^//go:build .*\bintegration\b' \
      --include='*.go' \
      --exclude-dir=.git --exclude-dir=.tmp --exclude-dir=vendor --exclude-dir=dist --exclude-dir=bin \
      .; then :; fi
    if grep -rlE 'JUFE_TEST_POSTGRES_DSN|JUFE_PERF_POSTGRES_DSN|DATABASE_URL_TEST|RequirePostgres|NewTestDatabase|NewTestDB|NewTestPool|NewOrgStack|PostgresDSN|MaintenanceDSN|ApplyMigrations|MigrateDatabase|DropTestDatabase|pgxpool\.New|pgx\.Connect' \
      --include='*_test.go' \
      --exclude-dir=.git --exclude-dir=.tmp --exclude-dir=vendor --exclude-dir=dist --exclude-dir=bin \
      .; then :; fi
  } | sed 's|^\./||' | while IFS= read -r file; do
    dirname "$file"
  done | sort -u
)"

while IFS= read -r pkg; do
  [ -n "$pkg" ] || continue
  skip=0
  for exempt in "${EXEMPT_DIRS[@]}"; do
    if [ "$pkg" = "$exempt" ]; then
      skip=1
      break
    fi
  done
  if [ "$skip" -eq 1 ]; then
    continue
  fi
  if [ -z "${listed[$pkg]:-}" ]; then
    echo "ERROR: package ${pkg} has PostgreSQL/integration tests but is missing from ${PACKAGES_FILE}" >&2
    status=1
  fi
done <<< "$discovered"

while read -r _shard pkg; do
  if [ -n "$pkg" ] && ! grep -Fxq "$pkg" <<< "$discovered"; then
    if [ -d "$pkg" ]; then
      echo "NOTE: listed package ${pkg} no longer has PostgreSQL/integration tests; remove it from ${PACKAGES_FILE}" >&2
    fi
  fi
done <<< "$pairs"

if [ "$status" -ne 0 ]; then
  exit 1
fi
echo "integration packages OK: ${count} packages, shards: $(awk '{ seen[$1] = 1 } END { for (s in seen) print s }' <<< "$pairs" | sort | tr '\n' ' ')"
