#!/usr/bin/env bash
# 文档防回潮门禁（docs/07 第六节验收清单；第 4 批 OPS-10）。
#
# 扫描面向人的对外文档（README.md、AGENTS.md、DEPLOYMENT.md 与 deploy/*.md，排除 CHANGELOG.md）：
#   1) 命中已下线组件/敏感词即失败（禁词表与 docs/07 第四节一致）；
#   2) 围栏代码块必须带语言标记（便于复制与高亮）；
#   3) Markdown 相对链接目标必须真实存在（外链与页内锚点跳过）。
# CI 在 shellcheck 步骤之后执行：bash .github/scripts/check-docs.sh
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${repo_root}"

# 禁止回潮的已下线组件/敏感词。
banned_pattern='ju.?fe2026|AutoMigrate|RabbitMQ|Consul|wust-gateway|18080|Bearer[[:space:]]|localStorage|8088'

targets=()
for doc in README.md AGENTS.md DEPLOYMENT.md; do
  [[ -f "${doc}" ]] && targets+=("${doc}")
done
while IFS= read -r doc; do
  [[ "$(basename "${doc}")" == "CHANGELOG.md" ]] && continue
  targets+=("${doc}")
done < <(find deploy -maxdepth 1 -type f -name '*.md' 2>/dev/null | sort)

if (( ${#targets[@]} == 0 )); then
  echo "check-docs: 未找到待扫描文档（README.md / deploy/*.md）" >&2
  exit 1
fi

echo "check-docs: 扫描 ${targets[*]}"
status=0

# 1) 禁词扫描：命中即报红并输出 file:line。
if hits="$(grep -nEi "${banned_pattern}" "${targets[@]}" 2>/dev/null)"; then
  echo "" >&2
  echo "ERROR: 文档中出现已下线组件/敏感词（禁止回潮）：" >&2
  printf '%s\n' "${hits}" >&2
  status=1
fi

# 2) 围栏代码块必须带语言标记（单独的三个反引号行会被视为缺少语言标记）。
for doc in "${targets[@]}"; do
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

# 3) Markdown 相对链接目标必须存在。
for doc in "${targets[@]}"; do
  doc_dir="$(dirname "${doc}")"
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
      echo "ERROR: ${doc}: 相对链接目标不存在：${target}" >&2
      status=1
    fi
  done < <(grep -oE '\]\([^)]+\)' "${doc}" || true)
done

if (( status != 0 )); then
  echo "" >&2
  echo "check-docs: FAILED（修复上述文档问题后重新执行）" >&2
  exit 1
fi

echo "check-docs: OK（${#targets[@]} 个文档，禁词 0 命中，代码块与相对链接校验通过）"
