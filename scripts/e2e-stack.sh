#!/usr/bin/env bash
# =============================================================================
# scripts/e2e-stack.sh — W2-20 e2e 一次性起栈/清栈脚本
#
# 用法：
#   bash scripts/e2e-stack.sh up       # 建一次性库 → migrate → seed → serve(随机高位端口)
#                                     # → 前端 vite dev(随机端口) → 等两边 ready → 写状态文件
#   bash scripts/e2e-stack.sh down     # 停进程 + DROP 一次性库 + 删临时目录（幂等、可重复）
#   bash scripts/e2e-stack.sh status   # 打印当前状态（进程/端口/库）
#
# 约束：
#   · 只创建/删除 algo_e2e_* 库；protected 库（algo / algo_w0_05 / jufe_w0_04 / postgres 等）一律拒绝。
#   · 后端端口随机（18000-18999 里挑空闲），前端端口随机（5173-5272 起挑空闲）。
#   · 前端 vite dev 的 /api 代理硬编码 127.0.0.1:8000（vite.config.ts 不是本任务写域），
#     因此 e2e 在 Playwright context 层把 /api/** 转发到本脚本书写的后端端口（见 e2e/fixtures.ts）。
#   · 状态文件 .tmp/e2e/stack.json；日志 .tmp/e2e/{backend,frontend}.log。
# =============================================================================
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

WS="$(cd "$ROOT/.." && pwd)"          # 工作区（含 .tmp 与前端仓）
STATE_DIR="$WS/.tmp/e2e"
STATE="$STATE_DIR/stack.json"
FRONTEND="$WS/juxfe-algo-frontend"
BIN="$STATE_DIR/bin/jufe-algo"

PG_CONTAINER="${E2E_PG_CONTAINER:-}"
[ -n "$PG_CONTAINER" ] || PG_CONTAINER=jufe-pg
PG_PORT="${E2E_PG_PORT:-}"
[ -n "$PG_PORT" ] || PG_PORT=55432
PG_USER="${E2E_PG_USER:-}"
[ -n "$PG_USER" ] || PG_USER=postgres
PG_PASS="${E2E_PG_PASS:-}"
[ -n "$PG_PASS" ] || PG_PASS=dev

ADMIN_USER="${E2E_ADMIN_USER:-}"
[ -n "$ADMIN_USER" ] || ADMIN_USER=jufe_admin
ADMIN_PASS="${E2E_ADMIN_PASS:-}"
[ -n "$ADMIN_PASS" ] || ADMIN_PASS='e2eAdminPass123!'

log()  { printf '[e2e-stack] %s\n' "$*"; }
die()  { printf '[e2e-stack] ERROR: %s\n' "$*" >&2; exit 1; }

psqlq() { docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -v ON_ERROR_STOP=1 -Atq "$@"; }

# 保护名单：任何情况下都不允许 DROP/CREATE 到这些库
assert_safe_db() {
  case "$1" in
    algo|algo_w0_05|algo_w0_05_goose|algo_goose|jufe_w0_04|jufe_w0_04_migdir|postgres|template0|template1)
      die "拒绝操作受保护库：$1" ;;
  esac
  case "$1" in
    algo_e2e_*) ;;
    *) die "库名不在白名单 ^algo_e2e_*：$1" ;;
  esac
}

port_free() { ! (echo > "/dev/tcp/127.0.0.1/$1") >/dev/null 2>&1; }

pick_port() { # pick_port <start> <count>
  local start="$1" count="$2" i p
  for ((i = 0; i < count; i++)); do
    p=$((start + RANDOM % count))
    if port_free "$p"; then printf '%s' "$p"; return 0; fi
  done
  for ((i = start; i < start + count; i++)); do
    if port_free "$i"; then printf '%s' "$i"; return 0; fi
  done
  return 1
}

wait_http() { # wait_http <url> <seconds>
  local url="$1" secs="$2" i code
  [ -n "$secs" ] || secs=60
  for ((i = 0; i < secs * 2; i++)); do
    if curl -fsS -o /dev/null --max-time 2 "$url" 2>/dev/null; then return 0; fi
    code="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 2 "$url" 2>/dev/null || true)"
    if [ -n "$code" ] && [ "$code" != "000" ]; then return 0; fi
    sleep 0.5
  done
  return 1
}

# 增量写状态文件：up 的每一步之后都落盘，保证「up 中途失败 → down 仍能清干净」。
save_state() {
  {
    printf '{\n'
    printf '  "database": "%s",\n' "${DB:-}"
    printf '  "database_url": "%s",\n' "${DB_URL:-}"
    printf '  "backend_url": "%s",\n' "${BACKEND_URL:-}"
    printf '  "frontend_url": "%s",\n' "${FRONTEND_URL:-}"
    printf '  "backend_pid": %s,\n' "${BE_PID:-0}"
    printf '  "frontend_pid": %s,\n' "${FE_PID:-0}"
    printf '  "admin_user": "%s",\n' "$ADMIN_USER"
    printf '  "admin_password": "%s",\n' "$ADMIN_PASS"
    printf '  "started_at": "%s"\n' "$(date -Is)"
    printf '}\n'
  } >"$STATE"
}

# 取监听某端口的进程 PID（Windows netstat；避免只杀 bash 子壳而留下孤儿进程）
pid_on_port() {
  netstat -ano -p tcp 2>/dev/null | awk -v p=":$1" '$2 ~ p && $4 == "LISTENING" {print $5; exit}'
}

# 杀进程树（Windows 上没有进程组信号；taskkill /T 连带子进程）
kill_tree() {
  local pid="$1"
  case "$pid" in ''|*[!0-9]*|0) return 0 ;; esac
  if kill -0 "$pid" 2>/dev/null; then kill -TERM "$pid" 2>/dev/null || true; fi
  taskkill //F //T //PID "$pid" >/dev/null 2>&1 || true
}

json_field() { # json_field <file> <key>  （状态文件是我们自己写的扁平 JSON）
  sed -n 's/.*"'"$2"'"[[:space:]]*:[[:space:]]*"\{0,1\}\([-A-Za-z0-9_.:/!]*\)"\{0,1\}.*/\1/p' "$1" | head -1
}

cmd_down() {
  if [ ! -f "$STATE" ]; then log '没有栈状态文件，改为清理孤儿库'; cleanup_orphans; return 0; fi
  local db be_pid fe_pid pid
  db="$(json_field "$STATE" database)"
  be_pid="$(json_field "$STATE" backend_pid)"
  fe_pid="$(json_field "$STATE" frontend_pid)"
  for pid in "$fe_pid" "$be_pid"; do
    case "$pid" in ''|*[!0-9]*|0) continue ;; esac
    log "停止进程树 $pid"
    kill_tree "$pid"
  done
  local be_url fe_url be_port fe_port
  be_url="$(json_field "$STATE" backend_url)"
  fe_url="$(json_field "$STATE" frontend_url)"
  be_port="${be_url##*:}"
  fe_port="${fe_url##*:}"
  sleep 1
  if [ -n "$be_port" ] && ! port_free "$be_port"; then
    log "WARN: 后端端口 $be_port 仍被占用，按端口反查再杀"
    kill_tree "$(pid_on_port "$be_port")"
  fi
  if [ -n "$fe_port" ] && ! port_free "$fe_port"; then
    log "WARN: 前端端口 $fe_port 仍被占用，按端口反查再杀"
    kill_tree "$(pid_on_port "$fe_port")"
  fi
  if [ -n "$db" ]; then
    assert_safe_db "$db"
    log "DROP 一次性库 $db"
    psqlq postgres -c "DROP DATABASE IF EXISTS \"$db\" WITH (FORCE);" >/dev/null 2>&1 || log "WARN: drop $db 失败（可能已不存在）"
  fi
  rm -f "$STATE"
  rm -rf "$STATE_DIR/data"
  report_leftovers
  log '已清理（进程已停、库已删、临时数据目录已删、状态文件已移除）'
}

# down 之后的清理断言：端口/库/残留进程（含 Playwright 浏览器进程）逐项报告，便于 CI 判断环境是否干净。
report_leftovers() {
  local bad=0
  local db_left
  db_left="$(psqlq postgres -c "select count(*) from pg_database where datname like 'algo_e2e_%';" 2>/dev/null)"
  db_left="${db_left:-0}"
  if [ "$db_left" = '0' ]; then log 'clean: 无 algo_e2e_* 残留库'; else log "LEFTOVER: $db_left 个 algo_e2e_* 库"; bad=1; fi
  local be_port_after fe_port_after
  be_port_after="${be_port:-}"
  fe_port_after="${fe_port:-}"
  if [ -z "$be_port_after" ] || port_free "$be_port_after"; then
    log "clean: 后端端口 ${be_port_after:-（未起过）} 已释放"
  else
    log "LEFTOVER: 后端端口 $be_port_after 仍被占用"; bad=1
  fi
  if [ -z "$fe_port_after" ] || port_free "$fe_port_after"; then
    log "clean: 前端端口 ${fe_port_after:-（未起过）} 已释放"
  else
    log "LEFTOVER: 前端端口 $fe_port_after 仍被占用"; bad=1
  fi
  local n_algo n_pw
  n_algo="$(tasklist //NH //FI "IMAGENAME eq jufe-algo.exe" 2>/dev/null | grep -ci 'jufe-algo' || true)"
  n_pw="$(tasklist //NH //FI "IMAGENAME eq headless_shell.exe" 2>/dev/null | grep -ci 'headless_shell' || true)"
  if [ "$n_algo" = '0' ]; then log 'clean: 无残留 jufe-algo.exe'; else log "NOTE: 仍有 $n_algo 个 jufe-algo.exe（可能是其它 agent 的 smoke 栈，本脚本不擅自 kill）"; fi
  if [ "$n_pw" = '0' ]; then log 'clean: 无残留 Playwright 浏览器进程（headless_shell.exe）'; else log "LEFTOVER: $n_pw 个 headless_shell.exe"; bad=1; fi
  [ "$bad" -eq 0 ] || log 'WARN: 清理断言有未通过项（见上）'
}

cleanup_orphans() {
  local db
  for db in $(docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -Atq -c "select datname from pg_database where datname like 'algo_e2e_%';" 2>/dev/null); do
    assert_safe_db "$db"
    log "清理孤儿库 $db"
    psqlq postgres -c "DROP DATABASE IF EXISTS \"$db\" WITH (FORCE);" >/dev/null 2>&1 || true
  done
}

cmd_up() {
  docker exec "$PG_CONTAINER" pg_isready -U "$PG_USER" >/dev/null 2>&1 \
    || die "PostgreSQL 容器 $PG_CONTAINER 未就绪（先 bash .tmp/w0-smoke/scripts/start-pg.sh）"
  command -v go >/dev/null || die '缺少 go'
  command -v npx >/dev/null || die '缺少 npx（前端要用 Node 22；source .tmp/w0-smoke/scripts/env.sh）'
  [ -d "$FRONTEND/node_modules" ] || die "前端 node_modules 缺失（先在 $FRONTEND 跑 npm ci）"

  if [ -f "$STATE" ]; then log '发现残留栈，先 down'; cmd_down || true; fi
  mkdir -p "$STATE_DIR/bin"

  local db db_url be_port fe_port be_pid fe_pid
  db="algo_e2e_$(date +%s)_$RANDOM"
  assert_safe_db "$db"
  log "创建一次性库 $db"
  psqlq postgres -c "CREATE DATABASE \"$db\";" >/dev/null || die '建库失败'
  DB="$db"
  save_state   # 库已建：即使后续步骤失败，down 也能删掉它

  # 测试钩子：故意让 up 在指定阶段失败，用于验证「up 中途失败 → down 仍能清场」。
  #   E2E_STACK_FORCE_FAIL=migrate  bash scripts/e2e-stack.sh up
  if [ "${E2E_STACK_FORCE_FAIL:-}" = "migrate" ]; then
    die 'forced failure at stage=migrate（E2E_STACK_FORCE_FAIL 测试钩子）'
  fi

  db_url="postgres://$PG_USER:$PG_PASS@127.0.0.1:$PG_PORT/$db?sslmode=disable"
  DB_URL="$db_url"

  log "构建后端二进制 → $BIN"
  ( cd "$ROOT" && go build -o "$BIN" ./cmd/server ) || die 'go build ./cmd/server 失败'

  log 'migrate（goose + River）'
  ( cd "$ROOT" && DATABASE_URL="$db_url" APP_ENV=dev DATA_DIR="$STATE_DIR/data" \
      "$BIN" migrate -migrations "$ROOT/migrations" ) >>"$STATE_DIR/migrate.log" 2>&1 \
    || die "migrate 失败（见 $STATE_DIR/migrate.log）"

  log "seed 初始管理员（$ADMIN_USER）"
  ( cd "$ROOT" && DATABASE_URL="$db_url" APP_ENV=dev DATA_DIR="$STATE_DIR/data" \
      BOOTSTRAP_ADMIN_USERNAME="$ADMIN_USER" BOOTSTRAP_ADMIN_PASSWORD="$ADMIN_PASS" \
      "$BIN" seed ) >>"$STATE_DIR/seed.log" 2>&1 \
    || die "seed 失败（见 $STATE_DIR/seed.log）"

  be_port="$(pick_port 18000 1000)" || die '找不到空闲后端端口'
  log "启动后端 serve（127.0.0.1:$be_port）"
  ( cd "$ROOT" && DATABASE_URL="$db_url" APP_ENV=dev DATA_DIR="$STATE_DIR/data" \
      HTTP_ADDR="127.0.0.1:$be_port" LOG_LEVEL=info \
      exec "$BIN" serve ) >"$STATE_DIR/backend.log" 2>&1 &
  if ! wait_http "http://127.0.0.1:$be_port/healthz" 60; then
    log '--- backend.log 尾部 ---'; tail -20 "$STATE_DIR/backend.log" 2>/dev/null
    die '后端 60s 内未 ready'
  fi
  be_pid="$(pid_on_port "$be_port")"
  BE_PID="${be_pid:-0}"
  BACKEND_URL="http://127.0.0.1:$be_port"
  save_state   # 后端进程已起：down 能按 pid 停（端口反查真实监听进程）

  fe_port="$(pick_port 5173 100)" || die '找不到空闲前端端口'
  log "启动前端 vite dev（127.0.0.1:$fe_port）"
  ( cd "$FRONTEND" && exec npx vite --host 127.0.0.1 --port "$fe_port" --strictPort ) \
    >"$STATE_DIR/frontend.log" 2>&1 &
  if ! wait_http "http://127.0.0.1:$fe_port/" 120; then
    log '--- frontend.log 尾部 ---'; tail -20 "$STATE_DIR/frontend.log" 2>/dev/null
    die '前端 120s 内未 ready'
  fi
  fe_pid="$(pid_on_port "$fe_port")"
  FE_PID="${fe_pid:-0}"
  FRONTEND_URL="http://127.0.0.1:$fe_port"
  save_state

  log "栈已就绪：frontend=http://127.0.0.1:$fe_port backend=http://127.0.0.1:$be_port db=$db"
  log "下一步：cd $FRONTEND && E2E_BASE_URL=http://127.0.0.1:$fe_port E2E_BACKEND_URL=http://127.0.0.1:$be_port npx playwright test"
}

cmd_status() {
  if [ ! -f "$STATE" ]; then log "栈未启动（无 $STATE）"; exit 1; fi
  log "状态文件：$STATE"
  cat "$STATE"
  local be_pid fe_pid
  be_pid="$(json_field "$STATE" backend_pid)"
  fe_pid="$(json_field "$STATE" frontend_pid)"
  if kill -0 "$be_pid" 2>/dev/null; then log "backend pid $be_pid 存活"; else log "backend pid $be_pid 已退出"; fi
  if kill -0 "$fe_pid" 2>/dev/null; then log "frontend pid $fe_pid 存活"; else log "frontend pid $fe_pid 已退出"; fi
}

arg="$1"
case "$arg" in
  up) cmd_up ;;
  down) cmd_down ;;
  status) cmd_status ;;
  *) echo 'usage: bash scripts/e2e-stack.sh {up|down|status}' >&2; exit 2 ;;
esac
