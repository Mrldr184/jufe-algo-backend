#!/usr/bin/env bash
# =============================================================================
# scripts/tools-check.sh — 校验固定版本生成器在位（被 make tools 调用）
#
# 从 Makefile 里拆出来单独成脚本的原因：原实现在 make recipe 里用 $( ... ) 包住
# node -e "console.log(require('...'))"，三层引号嵌套导致 sh 解析断裂
# （make tools 直接 exit 2 / unexpected EOF while looking for matching '）。
# 拆成脚本后 Makefile 只需 `sh scripts/tools-check.sh`，Ubuntu CI 与本机行为一致。
# =============================================================================
set -uo pipefail

WANT_SQLC="${1:-}"
WANT_GOOSE="${2:-}"
WANT_OAPI="${3:-}"
WANT_REDOCLY="${4:-}"
WANT_OASDIFF="${5:-}"

row() { printf '%-14s wanted=%-12s got=%s\n' "$1" "$2" "$3"; }
have() { command -v "$1" >/dev/null 2>&1; }

echo '--- pinned generator versions ---'

if have sqlc; then row sqlc "$WANT_SQLC" "$(sqlc version 2>/dev/null || echo UNKNOWN)"; else row sqlc "$WANT_SQLC" MISSING; fi
if have oapi-codegen; then row oapi-codegen "$WANT_OAPI" "$(oapi-codegen --version 2>/dev/null | tail -1 || echo UNKNOWN)"; else row oapi-codegen "$WANT_OAPI" MISSING; fi
if have goose; then row goose "$WANT_GOOSE" "$(goose -version 2>/dev/null | head -1 || echo UNKNOWN)"; else row goose "$WANT_GOOSE" MISSING; fi
if have oasdiff; then row oasdiff "$WANT_OASDIFF" "$(oasdiff --version 2>/dev/null | head -1 || echo UNKNOWN)"; else row oasdiff "$WANT_OASDIFF" MISSING; fi

# redocly 版本：先试本地 devDependency，再退回 npx（不嵌套引号：用 --version 子命令）。
if have node; then
  REDOCLY_GOT="$(node "${W0_REDOCLY:-}" --version 2>/dev/null || true)"
  if [ -z "$REDOCLY_GOT" ]; then
    REDOCLY_GOT="$(npx --yes @redocly/cli@"$WANT_REDOCLY" --version 2>/dev/null || true)"
  fi
  row redocly "$WANT_REDOCLY" "${REDOCLY_GOT:-MISSING}"
else
  row redocly "$WANT_REDOCLY" MISSING
fi

echo
echo 'NOTE: 缺工具时先 `source .tmp/w0-smoke/scripts/env.sh`（W0-04A 固定版本安装点）。'
