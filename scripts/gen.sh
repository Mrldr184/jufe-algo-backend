#!/usr/bin/env bash
# =============================================================================
# scripts/gen.sh — W0-03 生成链（唯一实现；Makefile 的 gen/sqlc/oapi/verify 都调它）
#
# 链路：redocly bundle -> {sqlc generate, oapi-codegen x2, openapi-typescript}
#   1. bundle root/public/private 到 .tmp/gen/（H §3-S8：生成器只读 bundle，不读带外部 $ref 的片段）
#   2. sqlc generate            -> internal/<domain>/internal/repo/db/        （11 域）
#   3. oapi-codegen public/priv -> api/gen/go/{public,private}/server.gen.go  （strict-server）
#   4. openapi-typescript root  -> 前端仓 src/api/gen/types.ts（可选；前端仓不存在则跳过）
#
# 用法：
#   bash scripts/gen.sh            # 全量（含前端，若存在）
#   bash scripts/gen.sh backend    # 只跑后端（sqlc + oapi-codegen）
# 幂等：同一 spec/DDL 连跑两次产物逐字节一致（verify 目标用 git diff --exit-code 兜底）。
# =============================================================================
set -euo pipefail

# 工具环境（固定版本 Go 工具 + Node22 + Redocly 2.87.0）；已 source 过则跳过。
if [ -z "${W0_REDOCLY:-}" ] && [ -f ../.tmp/w0-smoke/scripts/env.sh ]; then
  # shellcheck disable=SC1091
  . ../.tmp/w0-smoke/scripts/env.sh >/dev/null 2>&1 || true
fi

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"
FRONTEND_DIR="$REPO_ROOT/../juxfe-algo-frontend"
OUT="$REPO_ROOT/../.tmp/gen"
SCOPE="${1:-all}"

REDOCLY_NODE="${W0_NODE22:-node}"
REDOCLY_CLI="${W0_REDOCLY:-}"

log() { printf '\033[1m[gen]\033[0m %s\n' "$*"; }
die() { printf '\033[31m[gen] ERROR:\033[0m %s\n' "$*" >&2; exit 1; }

# --- 0. 工具在位检查（缺工具时明确报错，不要静默跳过）-----------------------------
need() { command -v "$1" >/dev/null 2>&1 || die "缺少工具 $1（先跑 make tools 或 source .tmp/w0-smoke/scripts/env.sh）"; }
need sqlc
need oapi-codegen

bundle() {
  local name="$1"
  if [ -n "$REDOCLY_CLI" ]; then
    "$REDOCLY_NODE" "$REDOCLY_CLI" bundle "api/openapi/$name.yaml" -o "$OUT/$name.bundle.yaml" >/dev/null
  else
    npx --yes @redocly/cli@2.87.0 bundle "api/openapi/$name.yaml" -o "$OUT/$name.bundle.yaml" >/dev/null
  fi
}

mkdir -p "$OUT"

# --- 1. bundle ------------------------------------------------------------------
log '1/4 redocly bundle (root/public/private)'
for n in root public private; do bundle "$n"; done

# --- 2. sqlc --------------------------------------------------------------------
log '2/4 sqlc generate (11 domains)'
sqlc generate

# --- 3. oapi-codegen ------------------------------------------------------------
log '3/4 oapi-codegen (public/private, strict-server)'
mkdir -p api/gen/go/public api/gen/go/private
oapi-codegen -config api/oapi-codegen.public.yaml  "$OUT/public.bundle.yaml"
oapi-codegen -config api/oapi-codegen.private.yaml "$OUT/private.bundle.yaml"

# --- 4. openapi-typescript（前端仓）---------------------------------------------
if [ "$SCOPE" = backend ]; then
  log '4/4 跳过前端 TS 生成（scope=backend）'
elif [ -x "$FRONTEND_DIR/node_modules/.bin/openapi-typescript" ] || [ -f "$FRONTEND_DIR/scripts/gen-api.mjs" ]; then
  log '4/4 openapi-typescript -> 前端 src/api/gen/types.ts'
  ( cd "$FRONTEND_DIR" && node scripts/gen-api.mjs "$OUT/root.bundle.yaml" )
else
  log '4/4 跳过：未找到前端仓（或尚未安装 openapi-typescript）'
fi

log 'done'
