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
#   backend : go build / go vet（含 -tags=integration）/ go test -race（arch/hygiene 由 check-arch 跑一次）
#             / check-arch / 集成包清单校验 / verify-gen / 生成物已提交 / check-handler-wiring
#             / OpenAPI lint / check-error-codes
#   docs    : shellcheck(deploy/scripts) / check-docs.sh / check-nginx.sh
#   integration（可选）：按 scripts/integration-packages.txt 跑真 PG 集成包（-p 1 -tags=integration）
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
need go "Go 1.27" || MISSING=1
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
step "go vet -tags=integration ./..." go vet -tags=integration ./...

# arch/hygiene 是纯静态门禁，由下面的 check-arch 跑一次，不在 race 命令中重复。
# shellcheck disable=SC2329
race_tests() {
  local packages
  packages="$(go list ./... | grep -vE '/test/(arch|hygiene)$')"
  # shellcheck disable=SC2086
  go test -race $packages
}
step "go test -race ./...（不含 arch/hygiene，由 check-arch 覆盖）" race_tests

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
step "check-integration-packages（集成包清单覆盖）" bash scripts/check-integration-packages.sh

# 装配护栏：生成的 StrictServerInterface 必须由真实域 handler 覆盖；未覆盖部分只允许是
# *_unimplemented.go 的临时桩。它能抓两类编译器和普通测试都抓不到的问题：
#   1) 域 handler 实现了方法但组合根忘了嵌入 -> 运行期静默 503（假绿）；
#   2) 契约新增 operation 但无人实现 -> 同样 503。
# 豁免清单与 W3 收口目标写在 scripts/check-handler-wiring.py 文件头。
# shellcheck disable=SC2329
handler_wiring() {
  # 解释器探测：Windows 上 `python3` 常是 Microsoft Store 的占位别名（能找到但执行退出 49），
  # 所以必须真的跑一句 python 才算可用；python3 优先（CI/Ubuntu），失败再退 python / py。
  local py="" cand
  for cand in python3 python py; do
    if command -v "$cand" >/dev/null 2>&1 && "$cand" -c "import sys" >/dev/null 2>&1; then
      py="$cand"
      break
    fi
  done
  if [ -z "$py" ]; then
    echo "缺少可用的 python 解释器（已尝试 python3/python/py，均不可执行）"
    return 2
  fi
  "$py" scripts/check-handler-wiring.py .
}
step "check-handler-wiring（接口 × 组合根装配一致性）" handler_wiring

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
    # shellcheck disable=SC2329
    integration_tests() {
      local packages
      packages="$(bash scripts/check-integration-packages.sh --list-all)"
      # shellcheck disable=SC2086
      go test -p 1 -tags=integration -count=1 $packages
    }
    step "go test -p 1 -tags=integration <集成包清单>（L3，串行）" integration_tests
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
