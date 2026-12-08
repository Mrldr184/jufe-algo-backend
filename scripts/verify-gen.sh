#!/usr/bin/env bash
# =============================================================================
# scripts/verify-gen.sh — 生成物门禁（被 make verify 调用）
#
# 判据：**连跑两次生成，产物逐字节一致**（确定性）。这是「生成物 diff 0」的正确语义。
#
# 三个实测踩到的坑（2026-12-08）：
#   A. 不能用裸 `git diff --exit-code -- api/gen` 当作「生成物未漂移」的判据：
#      W0 阶段生成物尚未 git add（`?? api/gen/`），git diff 对未跟踪文件不可见 → 永远 exit 0
#      → 门禁形同失效。要抓「有人手改了生成物」，正确做法是 gen 前/后对拍（下方实现），
#      而不是和 HEAD 比——HEAD 里根本没有这些文件。
#   B. 不能把整个 `internal` 当生成物路径：里面混有手写的 queries/*.sql。只比 db/*.go。
#   C. make 可执行名跨平台不同：CI=make，本机 Git Bash=mingw32-make。
# =============================================================================
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit 1

MAKE_BIN=""
for cand in make mingw32-make gmake; do
  command -v "$cand" >/dev/null 2>&1 && { MAKE_BIN="$cand"; break; }
done
[ -n "$MAKE_BIN" ] || { echo 'ERROR: 找不到 make / mingw32-make / gmake'; exit 1; }

ART_PATHS() { find api/gen -type f 2>/dev/null; ls internal/*/internal/repo/db/*.go 2>/dev/null; }

snapshot() {
  local dest="$1"
  rm -rf "$dest"; mkdir -p "$dest"
  ART_PATHS > "$dest/.filelist"
  while IFS= read -r f; do
    [ -z "$f" ] && continue
    mkdir -p "$dest/$(dirname "$f")"
    cp "$f" "$dest/$f" 2>/dev/null || true
  done < "$dest/.filelist"
}

echo "--- 构建器: $MAKE_BIN ---"
echo '--- 生成物确定性（两次生成逐字节比对）---'

SNAP_A=$(mktemp -d); SNAP_B=$(mktemp -d)
snapshot "$SNAP_A"
n_before=$(wc -l < "$SNAP_A/.filelist" | tr -d ' ')

if ! gen_out=$("$MAKE_BIN" --no-print-directory gen 2>&1); then
  # 失败时必须回显生成器输出，否则 CI 上只看到一行 FAILED 无法定位（实测踩过）。
  echo '  第二次生成 FAILED，输出末尾：'
  printf '%s\n' "$gen_out" | tail -25 | sed 's/^/    /'
  rm -rf "$SNAP_A" "$SNAP_B"; exit 1
fi
snapshot "$SNAP_B"

fail=0
if diff -rq "$SNAP_A" "$SNAP_B" --exclude=.filelist >/dev/null 2>&1; then
  echo "  确定性: OK（$n_before 个生成物逐字节一致）"
else
  echo '  确定性: FAILED —— 同一输入两次生成结果不同（生成器不确定 / 有手改残留）'
  diff -rq "$SNAP_A" "$SNAP_B" --exclude=.filelist 2>&1 | head -10 | sed 's/^/    /'
  fail=1
fi
rm -rf "$SNAP_A" "$SNAP_B"

# --- 3) 前端生成物必须 prettier-clean（W0-16 format:check 门禁） -----------------
# 生成侧负责格式化（scripts/gen-api.mjs 生成后调用仓库既有 prettier 配置）；
# 这里只断言结果，防止有人绕过脚本手改 types.ts 或回退格式化步骤。
FRONTEND_DIR="$(cd .. && pwd)/juxfe-algo-frontend"
TYPES_FILE="$FRONTEND_DIR/src/api/gen/types.ts"
PRETTIER_BIN="$FRONTEND_DIR/node_modules/.bin/prettier"
echo '--- 前端 types.ts prettier 格式 ---'
if [ -f "$TYPES_FILE" ] && [ -x "$PRETTIER_BIN" ]; then
  if ( cd "$FRONTEND_DIR" && "$PRETTIER_BIN" --check src/api/gen/types.ts >/dev/null 2>&1 ); then
    echo '  prettier --check: OK'
  else
    echo '  prettier --check: FAILED（生成物不满足 format:check）'
    fail=1
  fi
elif [ -f "$TYPES_FILE" ]; then
  echo '  SKIP: 前端未安装 prettier（CI 上 npm ci 后必然存在）'
else
  echo '  SKIP: 尚无前端生成物'
fi

[ "$fail" -eq 0 ] || { echo '--- verify-gen: FAILED ---'; exit 1; }
echo '--- verify-gen: OK ---'
