#!/usr/bin/env bash
# scripts/check-arch.sh — W1-B22/B28 架构门禁（03 §3.3 G1~G6）
#
# 模式：
#   bash scripts/check-arch.sh             # 门禁：真实仓库必须绿（CI 用这个）
#   bash scripts/check-arch.sh --self-test # 另跑违约样例，证明门禁真的会咬
#   bash scripts/check-arch.sh --e2e       # 在 .tmp 复制整个模块后「改坏→红→还原→绿」（证据用，较慢）
#
# 设计要点（task-28 硬要求）：
#   · 不做 SQL 字符串扫描：G1 读 sqlc.yaml 的 schema 列表；G2/G3/G4/G5/G6 走 AST/YAML。
#   · 违约样例一律作用于**副本**（t.TempDir() 或 .tmp/w1/violation/repo-copy），绝不改仓内文件。
#   · 失败即非零退出；禁止 continue-on-error（04 $9）。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

MODE="gate"
case "${1:-}" in
  --self-test) MODE="self-test" ;;
  --e2e)       MODE="e2e" ;;
  "" ) ;;
  *) echo "usage: $0 [--self-test|--e2e]" >&2; exit 2 ;;
esac

# Go 工具链：CI 自带；本机用 .tmp/w0-smoke/scripts/env.sh 的固定版本。
if ! command -v go >/dev/null 2>&1; then
  if [ -f ../.tmp/w0-smoke/scripts/env.sh ]; then
    # shellcheck disable=SC1091
    . ../.tmp/w0-smoke/scripts/env.sh >/dev/null 2>&1 || true
  fi
fi

echo "== arch gates (03 §3.3 G1~G6) =="
go test ./test/arch/ -count=1
go test ./test/hygiene/ -count=1

if [ "$MODE" = "self-test" ] || [ "$MODE" = "e2e" ]; then
  echo
  echo "== violation samples (each must produce its finding) =="
  # 用例把变异输入喂给同一个校验器，并断言「必须发现违规」：
  # 它们保持绿 = 门禁确实会咬；谁把校验器改松，这组立刻红。
  go test ./test/arch/ -count=1 -v -run 'Violation'
fi

if [ "$MODE" = "e2e" ]; then
  echo
  echo "== end-to-end: mutate a COPY of the module (repo untouched) =="
  WORK="${W1_VIOLATION_DIR:-../.tmp/w1/violation}"
  COPY="$WORK/repo-copy"
  rm -rf "$COPY"
  mkdir -p "$COPY"
  tar -cf - --exclude=.git --exclude=dist --exclude=bin --exclude=node_modules . \
    | (cd "$COPY" && tar -xf -)

  echo "-- baseline (copy must be green)"
  ( cd "$COPY" && go test ./test/arch/ -run 'TestG1SQLCSchemaOwnership' -count=1 )
  cp "$COPY/sqlc.yaml" "$WORK/sqlc.yaml.orig"

  echo "-- mutate ①: iam entry gains migrations/ (I-65 bypass)"
  awk '/^  - name: iam$/{iam=1} iam && /schema: \[/{sub(/schema: \[/, "schema: [\"migrations/00001_init.sql\", "); iam=0} {print}' \
    "$WORK/sqlc.yaml.orig" > "$COPY/sqlc.yaml"
  if ( cd "$COPY" && go test ./test/arch/ -run TestG1SQLCSchemaOwnership -count=1 >/dev/null 2>&1 ); then
    echo "FAIL: mutated sqlc config was accepted — the G1 gate is blind" >&2
    cp "$WORK/sqlc.yaml.orig" "$COPY/sqlc.yaml"
    exit 1
  fi
  echo "OK: red as expected (migrations/ rejected)"
  cp "$WORK/sqlc.yaml.orig" "$COPY/sqlc.yaml"
  ( cd "$COPY" && go test ./test/arch/ -run TestG1SQLCSchemaOwnership -count=1 >/dev/null )
  echo "OK: green after restore"

  echo "-- mutate ②: iam imports another domain's internals"
  mkdir -p "$COPY/internal/iam"
  cat > "$COPY/internal/iam/violation_import.go" <<'GO'
package iam

import (
	_ "jufe-algo/internal/org/internal/repo/db"
)
GO
  if ( cd "$COPY" && go test ./test/arch/ -run TestG2ImportDirection -count=1 >/dev/null 2>&1 ); then
    echo "FAIL: cross-domain import was accepted — the G2 gate is blind" >&2
    rm -f "$COPY/internal/iam/violation_import.go"
    exit 1
  fi
  echo "OK: red as expected (org internal import rejected)"
  rm -f "$COPY/internal/iam/violation_import.go"
  ( cd "$COPY" && go test ./test/arch/ -run TestG2ImportDirection -count=1 >/dev/null )
  echo "OK: green after restore"

  echo "-- mutate ③: 61-line function + 401-line file"
  mkdir -p "$COPY/internal/iam"
  {
    echo 'package iam'
    echo
    echo 'func tooLong() int {'
    echo '	t := 0'
    i=0; while [ "$i" -lt 60 ]; do echo '	t++'; i=$((i+1)); done
    echo '	return t'
    echo '}'
  } > "$COPY/internal/iam/violation_long.go"
  if ( cd "$COPY" && go test ./test/hygiene/ -run TestProductionFunctionsStayUnder60Lines -count=1 >/dev/null 2>&1 ); then
    echo "FAIL: 61-line function was accepted — the budget gate is blind" >&2
    rm -f "$COPY/internal/iam/violation_long.go"
    exit 1
  fi
  echo "OK: red as expected (61-line function rejected)"
  rm -f "$COPY/internal/iam/violation_long.go"
  ( cd "$COPY" && go test ./test/hygiene/ -run TestProductionFunctionsStayUnder60Lines -count=1 >/dev/null )
  echo "OK: green after restore"

  echo "-- mutate ④: duplicate a path from public into private.yaml"
  cp "$COPY/api/openapi/private.yaml" "$WORK/private.yaml.orig"
  {
    echo 'paths:'
    echo '  /api/auth/session:'
    echo '    get:'
    echo '      operationId: getAuthSession'
    echo '      responses:'
    echo "        '200':"
    echo '          description: duplicated for the gate demo'
  } > "$COPY/api/openapi/private.yaml"
  if ( cd "$COPY" && go test ./test/arch/ -run TestG4Routing -count=1 >/dev/null 2>&1 ); then
    echo "FAIL: duplicated path/operationId was accepted — the G4 gate is blind" >&2
    cp "$WORK/private.yaml.orig" "$COPY/api/openapi/private.yaml"
    exit 1
  fi
  echo "OK: red as expected (duplicate path + operationId rejected)"
  cp "$WORK/private.yaml.orig" "$COPY/api/openapi/private.yaml"
  ( cd "$COPY" && go test ./test/arch/ -run TestG4Routing -count=1 >/dev/null )
  echo "OK: green after restore"

  rm -rf "$COPY"
  echo "e2e done (repo untouched: $ROOT)"
fi

echo
echo "arch gates OK"
