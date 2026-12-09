#!/usr/bin/env bash
# 文档防回潮门禁（两仓同源脚本）
#
# 扫描：
#   1) 对外文档（README.md / AGENTS.md / DEPLOYMENT.md / deploy/*.md，排除 CHANGELOG.md）：
#      禁词 + 围栏代码块语言标记 + Markdown 相对链接；
#   2) 架构/历史文档（仓库 config 里 scan_docs_tree=1 才扫 docs/**）：代码块语言 + 相对链接
#      （不扫禁词：00/01/附录等历史证据会合法提到旧组件/旧端口）。
#
# 同源与防漂移（重要）：
#   - 本脚本在 juxfe-algo-backend 与 juxfe-algo-frontend 各有一份，**shared-core 段必须
#     逐字节一致**（两个 # >>> shared-core >>> / # <<< shared-core <<< 标记之间的内容）；
#     仓库差异只能写进 “repo config” 段。
#   - core 段任何改动都必须两仓同步，并更新下面这行哈希 + 在提交信息写明原因。
#     启动时脚本会重算 core 段（统一去 CR）的 sha256 并与本行比对，不一致立即红：
#     防的是「只改一个仓 / 改了忘了同步」的静默漂移。
# SHARED-CORE-SHA256: 5ce20a96616d833da3978f2c0297abf879d03873317e35132f31b4fb47553d1f
#
# CI：在 shellcheck 之后执行；不依赖网络。

# ---- repo config（唯一允许两仓不同的段落；改这里不需要重算 shared-core hash）----
public_docs=(README.md AGENTS.md DEPLOYMENT.md)
scan_docs_tree=1
docs_link_allowlist=(
  "docs/README.md|../research-notes.md" # TODO(W7-07/W7-F10): 修复 docs/README.md 后删除
)
# ---- end repo config ----

# >>> shared-core >>>
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${repo_root}" || exit 1

# 禁止回潮的已下线组件/敏感词（只约束对外文档）。
banned_pattern='ju.?fe2026|AutoMigrate|RabbitMQ|Consul|wust-gateway|18080|Bearer[[:space:]]|localStorage|8088'

failed=0

# 目标列表在顶层声明（函数里只做填充），便于 shellcheck 追踪全局使用。
public_targets=()
docs_targets=()

shared_core_hash() {
  awk '/^# >>> shared-core >>>$/{inside=1; next} /^# <<< shared-core <<<$/{inside=0} inside' "${BASH_SOURCE[0]}" \
    | tr -d '\r' \
    | sha256sum \
    | cut -d' ' -f1
}

declared_core_hash() {
  sed -n 's/^# SHARED-CORE-SHA256: *//p' "${BASH_SOURCE[0]}" | head -n 1
}

verify_shared_core() {
  local actual declared
  actual="$(shared_core_hash)"
  declared="$(declared_core_hash)"
  echo "check-docs: shared-core sha256=${actual}"
  if [[ -z "${declared}" ]]; then
    echo "ERROR: 缺少 '# SHARED-CORE-SHA256:' 头注释（两仓同源脚本必须有）" >&2
    exit 1
  fi
  if [[ "${actual}" != "${declared}" ]]; then
    echo "ERROR: shared-core 段被修改但未更新哈希：declared=${declared} actual=${actual}" >&2
    echo "       修复：确认改动刻意，然后同步两仓 .github/scripts/check-docs.sh 并更新该行。" >&2
    exit 1
  fi
}

collect_targets() {
  local doc
  public_targets=()
  for doc in "${public_docs[@]}"; do
    if [[ -f "${doc}" ]]; then
      public_targets+=("${doc}")
    fi
  done
  while IFS= read -r doc; do
    if [[ "$(basename "${doc}")" == "CHANGELOG.md" ]]; then
      continue
    fi
    public_targets+=("${doc}")
  done < <(find deploy -maxdepth 1 -type f -name '*.md' 2>/dev/null | sort)

  docs_targets=()
  if ((scan_docs_tree == 1)); then
    if [[ ! -d docs ]]; then
      echo "ERROR: 本仓要求扫描 docs/**，但 docs/ 目录不存在" >&2
      exit 1
    fi
    while IFS= read -r doc; do
      docs_targets+=("${doc}")
    done < <(find docs -type f -name '*.md' 2>/dev/null | sort)
    if ((${#docs_targets[@]} == 0)); then
      echo "ERROR: docs/ 存在但没有 *.md（受控副本缺失？）" >&2
      exit 1
    fi
  fi
}

check_banned() {
  local hits
  if ((${#public_targets[@]} == 0)); then
    echo "ERROR: 未找到对外文档（README.md / AGENTS.md / DEPLOYMENT.md / deploy/*.md）" >&2
    failed=1
    return 0
  fi
  if hits="$(grep -nEi "${banned_pattern}" "${public_targets[@]}" 2>/dev/null)"; then
    echo "" >&2
    echo "ERROR: 文档中出现已下线组件/敏感词（禁止回潮）：" >&2
    printf '%s\n' "${hits}" >&2
    failed=1
  fi
}

check_fences() {
  local doc
  for doc in "$@"; do
    if ! awk '
      /^[[:space:]]*```/ {
        rest = $0
        sub(/^[[:space:]]*```/, "", rest)
        if (!in_fence) {
          if (rest ~ /^[[:space:]]*$/) {
            printf "%s:%d: 围栏代码块缺少语言标记\n", FILENAME, NR > "/dev/stderr"
            bad = 1
          }
          in_fence = 1
        } else {
          in_fence = 0
        }
      }
      END { exit (bad ? 1 : 0) }
    ' "${doc}"; then
      failed=1
    fi
  done
}

check_links() {
  local doc doc_dir doc_rel link target clean candidate entry allowlisted
  for doc in "$@"; do
    doc_dir="$(dirname "${doc}")"
    doc_rel="${doc}"
    while IFS= read -r link; do
      target="${link#*](}"
      target="${target%)}"
      case "${target}" in
        http://* | https://* | mailto:* | '#'* | '') continue ;;
      esac
      clean="${target%%#*}"
      clean="${clean%%\?*}"
      if [[ -z "${clean}" ]]; then
        continue
      fi
      case "${clean}" in
        /*) candidate=".${clean}" ;;
        *) candidate="${doc_dir}/${clean}" ;;
      esac
      if [[ ! -e "${candidate}" ]]; then
        allowlisted=0
        for entry in "${docs_link_allowlist[@]}"; do
          if [[ "${doc_rel}|${target}" == "${entry}" ]]; then
            allowlisted=1
            allow_used["${entry}"]=1
            break
          fi
        done
        if ((allowlisted == 1)); then
          echo "WARN: ${doc}: 已知待修死链（白名单）：${target}" >&2
        else
          echo "ERROR: ${doc}: 相对链接目标不存在：${target}" >&2
          failed=1
        fi
      fi
    done < <(grep -oE '\]\([^)]+\)' "${doc}" || true)
  done
}

check_docs_main() {
  verify_shared_core
  collect_targets

  check_banned
  check_fences "${public_targets[@]}"
  if ((${#docs_targets[@]} > 0)); then
    check_fences "${docs_targets[@]}"
  fi
  check_links "${public_targets[@]}"
  if ((${#docs_targets[@]} > 0)); then
    check_links "${docs_targets[@]}"
  fi

  # 白名单未命中只提示不判红（避免与文档修复交叉时误伤）；条目应随修复删除。
  local entry
  for entry in "${docs_link_allowlist[@]}"; do
    if ! [[ -v "allow_used[${entry}]" ]]; then
      echo "NOTE: check-docs 白名单条目未命中（可能已修复），可删除：${entry}" >&2
    fi
  done

  if ((failed != 0)); then
    echo "" >&2
    echo "check-docs: FAILED（修复上述文档问题后重新执行）" >&2
    exit 1
  fi
  echo "check-docs: OK（对外文档 ${#public_targets[@]} 个；docs/** ${#docs_targets[@]} 个；禁词 0 命中）"
}

declare -A allow_used=()
check_docs_main
# <<< shared-core <<<
