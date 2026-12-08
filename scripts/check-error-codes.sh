#!/usr/bin/env bash
# =============================================================================
# scripts/check-error-codes.sh — 错误码词表一致性门禁（W0-17）
#
# 为什么需要这个脚本：
#   api/openapi/components/errors.yaml 的 ErrorCode 同时写了 enum 与 x-extensible-enum。
#   x-extensible-enum 让 oasdiff 不把「新增错误码」当破坏性变更（词表按 00 §5.3 只增），
#   但代价是 oasdiff 连「删码 / 写错码」也不比对了。本脚本补回这半边保护：
#     ① Go 侧 internal/platform/problem/codes.go 的每个错误码常量都必须在 spec 枚举里；
#     ② spec 枚举里的每个值都必须在 Go 侧有常量（防止文档写了代码没有）。
#   两者必须**完全相等**，任何一侧漂移都红。
#
# 用法： bash scripts/check-error-codes.sh    # exit 0 = 一致
# =============================================================================
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit 1

GO_FILE="internal/platform/problem/codes.go"
SPEC_FILE="api/openapi/components/errors.yaml"

[ -f "$GO_FILE" ]   || { echo "ERROR: 缺少 $GO_FILE" >&2; exit 1; }
[ -f "$SPEC_FILE" ] || { echo "ERROR: 缺少 $SPEC_FILE" >&2; exit 1; }

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

# Go 常量：形如 `	InvalidArgument       Code = "INVALID_ARGUMENT"`（只取引号内值）。
grep -oE 'Code += "[A-Z_]+"' "$GO_FILE" | grep -oE '"[A-Z_]+"' | tr -d '"' | sort -u > "$TMP/go.txt"

# spec enum：只取 `  enum:` 之后、缩进 4 的 `- VALUE` 行（排除 x-extensible-enum 区块）。
awk '
  /^  enum:/ { in_enum = 1; next }
  in_enum && /^  [a-zA-Zx-]/ { in_enum = 0 }
  in_enum && /^    - [A-Z_]+/ { line = $0; sub(/.*- /, "", line); sub(/[[:space:]].*/, "", line); print line }
' "$SPEC_FILE" | sort -u > "$TMP/spec.txt"

# x-extensible-enum 必须与 enum 同集合（两者漂移同样危险）。
awk '
  /^  x-extensible-enum:/ { in_ext = 1; next }
  in_ext && /^  [a-zA-Zx-]/ { in_ext = 0 }
  in_ext && /^    - [A-Z_]+/ { line = $0; sub(/.*- /, "", line); sub(/[[:space:]].*/, "", line); print line }
' "$SPEC_FILE" | sort -u > "$TMP/ext.txt"

go_count=$(wc -l < "$TMP/go.txt" | tr -d ' ')
spec_count=$(wc -l < "$TMP/spec.txt" | tr -d ' ')
ext_count=$(wc -l < "$TMP/ext.txt" | tr -d ' ')
echo "--- error code vocabulary ---"
echo "  go constants      : $go_count"
echo "  spec enum         : $spec_count"
echo "  x-extensible-enum : $ext_count"

fail=0

only_go=$(comm -23 "$TMP/go.txt" "$TMP/spec.txt")
if [ -n "$only_go" ]; then
  echo '  FAIL: Go 有但 spec 枚举缺失（文档漏更新）：'
  echo "$only_go" | sed 's/^/    - /'
  fail=1
fi

only_spec=$(comm -13 "$TMP/go.txt" "$TMP/spec.txt")
if [ -n "$only_spec" ]; then
  echo '  FAIL: spec 枚举有但 Go 无对应常量（写了不存在的码）：'
  echo "$only_spec" | sed 's/^/    - /'
  fail=1
fi

if ! diff -q "$TMP/spec.txt" "$TMP/ext.txt" >/dev/null; then
  echo '  FAIL: enum 与 x-extensible-enum 值集合不一致（两者必须同步）：'
  diff "$TMP/spec.txt" "$TMP/ext.txt" | sed 's/^/    /'
  fail=1
fi

if [ "$fail" -eq 0 ]; then
  echo '--- check-error-codes: OK ---'
  exit 0
fi
echo '--- check-error-codes: FAILED ---'
exit 1
