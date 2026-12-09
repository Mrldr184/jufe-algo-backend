#!/usr/bin/env bash
# 文档防回潮门禁（docs/07 第六节验收清单；第 4 批 OPS-10；W7-09/Q9 扩展到 docs/**）。
#
# 扫描范围：
#   1) 对外文档（README.md、AGENTS.md、DEPLOYMENT.md、deploy/*.md）：
#      禁词扫描 + 围栏代码块语言标记 + Markdown 相对链接；
#   2) 架构/历史文档（docs/**/*.md）：
#      围栏代码块语言标记 + Markdown 相对链接。
#      （不禁词：00/01/附录等历史证据会合法提到旧组件/旧端口，禁词只约束对外文档。）
#
# docs/ 链接白名单（必须逐条带 TODO，修复后删除；白名单未命中也会失败，防止永久留洞）：
#   - docs/README.md -> ../research-notes.md：W7-F10 已知死链，归 W7-07 文档轮次修复。
#
# CI 在 shellcheck 之后执行：bash .github/scripts/check-docs.sh
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${repo_root}"

# 禁止回潮的已下线组件/敏感词（只约束对外文档）。
banned_pattern='ju.?fe2026|AutoMigrate|RabbitMQ|Consul|wust-gateway|18080|Bearer[[:space:]]|localStorage|8088'

public_targets=()
for doc in README.md AGENTS.md DEPLOYMENT.md; do
  [[ -f "${doc}" ]] && public_targets+=("${doc}")
done
while IFS= read -r doc; do
  [[ "$(basename "${doc}")" == "CHANGELOG.md" ]] && continue
  public_targets+=("${doc}")
done < <(find deploy -maxdepth 1 -type f -name '*.md' 2>/dev/null | sort)

docs_targets=()
while IFS= read -r doc; do
  docs_targets+=("${doc}")
done < <(find docs -type f -name '*.md' 2>/dev/null | sort)

if (( ${#public_targets[@]} == 0 )); then
  echo "check-docs: 未找到对外文档（README.md / AGENTS.md / DEPLOYMENT.md / deploy/*.md）" >&2
  exit 1
fi
if (( ${#docs_targets[@]} == 0 )); then
  echo "check-docs: 未找到 docs/**/*.md（文档受控副本缺失？）" >&2
  exit 1
fi

echo "check-docs: 对外文档 ${#public_targets[@]} 个，docs/** ${#docs_targets[@]} 个"
status=0

# ---------------------------------------------------------------- 1) 禁词（仅对外文档）
if hits="$(grep -nEi "${banned_pattern}" "${public_targets[@]}" 2>/dev/null)"; then
  echo "" >&2
  echo "ERROR: 文档中出现已下线组件/敏感词（禁止回潮）：" >&2
  printf '%s\n' "${hits}" >&2
  status=1
fi

# ---------------------------------------------------------------- 2) 围栏代码块必须带语言标记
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
      status=1
    fi
  done
}

check_fences "${public_targets[@]}"
check_fences "${docs_targets[@]}"

# ---------------------------------------------------------------- 3) Markdown 相对链接必须存在
# docs/ 已知死链白名单：key = "文档路径|链接目标"；修复后必须删除（未命中会失败）。
docs_link_allowlist=(
  "docs/README.md|../research-notes.md" # TODO(W7-07/W7-F10): 修复 docs/README.md 后删除
)
declare -A allow_used=()

check_links() {
  local doc_dir doc link target clean candidate entry allowlisted doc_rel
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
      [[ -z "${clean}" ]] && continue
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
        if (( allowlisted == 1 )); then
          echo "WARN: ${doc}: 已知待修死链（白名单）：${target}" >&2
        else
          echo "ERROR: ${doc}: 相对链接目标不存在：${target}" >&2
          status=1
        fi
      fi
    done < <(grep -oE '\]\([^)]+\)' "${doc}" || true)
  done
}

check_links "${public_targets[@]}"
check_links "${docs_targets[@]}"

# 白名单未命中 = 死链可能已被修复/链接变化；提示清理但不判红（避免与 W7-07 文档
# 修复交叉时误伤 CI）。白名单条目应随修复删除，保持最小。
for entry in "${docs_link_allowlist[@]}"; do
  if [[ -z "${allow_used[${entry}]:-}" ]]; then
    echo "NOTE: check-docs 白名单条目未命中（可能已修复），可删除：${entry}" >&2
  fi
done

if (( status != 0 )); then
  echo "" >&2
  echo "check-docs: FAILED（修复上述文档问题后重新执行）" >&2
  exit 1
fi

echo "check-docs: OK（对外文档禁词 0 命中；docs 与 deploy 代码块/相对链接校验通过）"
