#!/usr/bin/env bash
# =============================================================================
# scripts/ci-local.sh — 本地一条命令跑完「与 CI PR 档等价」的全部门禁。
#
# 为什么需要它（task-39 背景）：本轮 CI 红了 4 次，全是「本地绿 / Linux 红」或新门禁
# 首跑 bug（PG 硬连、Windows 盘符、gitleaks 误报、sh/bash、缺 Node、跨仓 ref）。
# 根因不是架构，而是没有一个「跑完 CI 同等门禁」的入口：代理只验证自己那一小块就 push。
#
# 用法:
#   bash scripts/ci-local.sh                    # PR 档门禁（不需要数据库）
#   bash scripts/ci-local.sh --with-integration # 额外跑 L3 集成测试（需要 JUFE_TEST_POSTGRES_DSN）
#   bash scripts/ci-local.sh --help
#
# 镜像关系（对应 .github/workflows/ci.yml 的 secrets/backend/docs 三个 job）：
#   backend : go build / go vet / go test -race / verify-gen / 生成物已提交 / check-arch
#             / OpenAPI lint(root+public+private) / check-error-codes
#   docs    : shellcheck(deploy/scripts) / check-docs.sh / check-nginx.sh
#   integration（可选）：go test -p 1 -tags=integration ./...（nightly 档，PR 档不跑）
#
# 不镜像的步骤（本地无法等价，如实标注）：
#   secrets  : gitleaks 全历史扫描（需 gitleaks + 远端历史；CI 专用）
#   breaking : oasdiff 需要 origin/main 基线契约（push 前本地 origin/main 可能过期）
#
# 退出码: 0=全 PASS（或仅 SKIP）／1=有 FAIL／2=环境前置不满足（缺工具等）。
# 约束: 只读仓库（生成本身会重写生成物，由 verify-gen 对拍后还原期望值）；不连生产。
# =============================================================================
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT" || exit 2

WITH_INTEGRATION=0
for arg in "$@"; do
  case "$arg" in
    --with-integration) WITH_INTEGRATION=1 ;;
    -h|--help) sed -n "2,31p" "$0"; exit 0 ;;
    *) echo "unknown arg: $arg (see --help)" >&2; exit 2 ;;
  esac
done

TS="$(date +%Y%m%d-%H%M%S)"
LOGDIR="$ROOT/.tmp/ci-local"
mkdir -p "$LOGDIR"
LOG="$LOGDIR/ci-local-$TS.log"
: >"$LOG"

PASS_N=0; FAIL_N=0; SKIP_N=0
FAILED_STEPS=()

log()  { printf "%s\n" "$*" | tee -a "$LOG"; }
hr()   { log "-------------------------------------------------------------------------------"; }
pass() { PASS_N=$((PASS_N+1)); log "PASS  $1"; }
skip() { SKIP_N=$((SKIP_N+1)); log "SKIP  $1"; }
fail() { FAIL_N=$((FAIL_N+1)); FAILED_STEPS+=("$1"); log "FAIL  $1"; }

# 运行一步：step <名称> <命令...>；输出全部进日志，失败时打印尾部定位信息。
step() {
  local name="$1"; shift
  local step_log
  step_log="$LOGDIR/step-$(printf "%s" "$name" | tr " /:." "____")-$TS.log"
  hr; log "[step] $name"
  log "  cmd : $*"
  log "  log : $step_log"
  if "$@" >>"$step_log" 2>&1; then
    pass "$name"
    return 0
  fi
  fail "$name"
  log "----- $name 失败，日志尾部（完整日志: $step_log）-----"
  tail -25 "$step_log" 2>/dev/null | sed "s/^/  | /" | tee -a "$LOG"
  log "------------------------------------------------------------"
  return 1
}

need() {
  local tool="$1" hint="${2:-}"
  if command -v "$tool" >/dev/null 2>&1; then return 0; fi
  log "ERROR: 缺少工具 [$tool] ${hint:+（$hint）}"
  return 1
}

hr
log "CI-local 等价门禁  $(date -Is)"
log "repo      : $ROOT"
log "log       : $LOG"
log "mode      : $([ "$WITH_INTEGRATION" = 1 ] && echo "PR 档 + 集成测试" || echo "PR 档（无 DB）")"
hr

# ---------------------------------------------------------------- 0. 前置工具
log "[preflight] 检查本地工具"
MISSING=0
need go "Go 1.26" || MISSING=1
need git || MISSING=1
need npx "Node/npm：生成链要跑 redocly bundle，与 CI backend job 相同" || MISSING=1
need sqlc "工具链固定版本；可 source .tmp/w0-smoke/scripts/env.sh 或 go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0" || MISSING=1
need oapi-codegen "工具链固定版本；go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0" || MISSING=1
need shellcheck "CI docs job 用；Windows 可 winget/conda 安装" || MISSING=1
if [ "$MISSING" -ne 0 ]; then
  log ""
  log "ERROR: 环境前置不满足（缺工具）。提示：本仓库常用工具有一键环境脚本："
  log "         source .tmp/w0-smoke/scripts/env.sh   # 提供 sqlc/goose/oapi-codegen/oasdiff/Node22"
  log "       或按上面的 go install 命令逐个安装后重跑。"
  log "RESULT: ENV-PREREQ-MISSING"
  exit 2
fi
pass "preflight: go/git/npx/sqlc/oapi-codegen/shellcheck 就位"

# ---------------------------------------------------------------- 1. 构建与静态检查
step "go build ./..." go build ./...
step "go vet ./..." go vet ./...
step "go test -race ./...（PR 档，无 DB）" go test -race ./...

# ---------------------------------------------------------------- 2. 生成物门禁
step "verify-gen（两次生成逐字节一致 + 前端 types prettier）" bash scripts/verify-gen.sh

# CI 的第二步「生成物已提交」：git status 能同时看见 modified 与 untracked（裸 git diff 看不见 ??）。
# 作为 step 参数间接调用（shellcheck 静态看���到调用点），屏蔽 SC2329。
# shellcheck disable=SC2329
gen_committed() {
  local changed
  changed="$(git status --porcelain -- api/gen db/schema internal)"
  if [ -n "$changed" ]; then
    echo "生成物与仓库不一致（改了 spec/schema 却没提交重新生成的产物）："
    echo "$changed"
    return 1
  fi
  echo "generated artifacts: clean and committed"
}
step "生成物已提交（git status -- api/gen db/schema internal 为空）" gen_committed

# ---------------------------------------------------------------- 3. 架构/契约/错误码
step "check-arch（G1~G6 架构边界）" bash scripts/check-arch.sh

# 作为 step 参数间接调用（shellcheck 静态看���到调用点），屏蔽 SC2329。
# shellcheck disable=SC2329
openapi_lint() {
  for name in root public private; do
    echo "-- api/openapi/$name.yaml"
    npx --yes @redocly/cli@2.87.0 lint "api/openapi/$name.yaml" || return 1
  done
}
step "OpenAPI lint（root+public+private，redocly 2.87.0）" openapi_lint
step "check-error-codes（Go 常量 == spec 枚举）" bash scripts/check-error-codes.sh

# ---------------------------------------------------------------- 4. docs job 等价
step "check-docs.sh（禁词/代码块语言/相对链接）" bash .github/scripts/check-docs.sh

# 作为 step 参数间接调用（shellcheck 静态看���到调用点），屏蔽 SC2329。
# shellcheck disable=SC2329
shellcheck_deploy() {
  local files=(deploy/scripts/*.sh)
  shellcheck -x -P deploy/scripts "${files[@]}"
}
step "shellcheck（deploy/scripts/*.sh）" shellcheck_deploy
step "check-nginx.sh（渲染模板 + nginx -t；需要 docker）" bash deploy/scripts/check-nginx.sh

# ---------------------------------------------------------------- 5. 可选：集成测试
if [ "$WITH_INTEGRATION" = 1 ]; then
  if [ -z "${JUFE_TEST_POSTGRES_DSN:-}" ]; then
    skip "集成测试（--with-integration 已开启，但未设置 JUFE_TEST_POSTGRES_DSN；示例: postgres://postgres:dev@127.0.0.1:55432/postgres?sslmode=disable）"
  else
    step "go test -p 1 -tags=integration ./...（L3，串行）" go test -p 1 -tags=integration ./...
  fi
else
  skip "集成测试（PR 档不跑；需要时加 --with-integration 并设置 JUFE_TEST_POSTGRES_DSN）"
fi

# ---------------------------------------------------------------- 汇总
hr
log "汇总  PASS=$PASS_N  FAIL=$FAIL_N  SKIP=$SKIP_N"
if [ "$FAIL_N" -gt 0 ]; then
  log "失败步骤："
  for name in "${FAILED_STEPS[@]}"; do log "  - $name"; done
  log ""
  log "定位：每个失败步骤的完整日志在 $LOGDIR/step-*-$TS.log"
  log "RESULT: FAIL"
  exit 1
fi
log "RESULT: PASS（本机等价门禁全绿）"
log "注意：本脚本不覆盖 gitleaks（全历史）与 oasdiff（需 origin/main 基线）—— 这两项由 CI 负责。"
exit 0
