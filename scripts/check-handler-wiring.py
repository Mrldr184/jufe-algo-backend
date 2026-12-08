#!/usr/bin/env python3
"""check-handler-wiring.py — 严格服务端接口 × 组合根装配 一致性护栏（薄壳，只读）

WHY（为什么常驻）
  cmd/server 用「嵌入多个域 handler + 一个临时 unimplemented 适配器」的方式凑齐生成的
  StrictServerInterface。这种结构有两个隐蔽失败模式：
    1) 某域 handler 明明实现了方法，但组合根忘了嵌入 -> 该方法落到 unimplemented ->
       运行期 503；服务能正常编译启动，只有打那个接口才会发现（典型「假绿」）。
    2) 契约新增了 operation，但没有任何实现 -> 同样被 unimplemented 兜住 -> 503。
  编译器和普通测试都抓不到 (1)/(2)，本护栏专门抓它们。

实现只有一份（防漂移）
  解析与判定全部在 Go 侧：test/archsupport/wiring.go（AST 解析）+ test/arch/wiring_test.go
  （TestHandlerWiringComplete 真实树断言 + 反例用例）。本脚本是**薄壳**：跑那条 Go 测试，
  把结论转述成 CLI 结果。历史上这里有一份独立的 Python 实现，因为没实现 Go 的嵌入提升
  （域在 module.go 用 struct{ *http.Handler } 包装 handler）而误报 8 条假 ALARM，
  所以按 Lead 裁决改为单一实现：**不要**在本文件里重新长出一套解析逻辑。

判定语义（详见 Go 侧注释）
  · 方法集按 Go 语义计算：直接方法 + 嵌入提升（指针/值、可跨包），类型别名链可跟；
  · 同深度两个嵌入类型提供同名方法 = 歧义 -> 该方法**不在**方法集里；
  · 只有被组合根（RootDirs=cmd/server）真正嵌入的方法才算 wired，桩类型永不 count；
  · 接口方法 − wired = 必须由未实现桩提供；若某方法既有实现又被桩覆盖 = ALARM（假缺口）。

W3 收口目标
  收口时 stubs 会降到 0：删除 cmd/server/{public,private}_unimplemented.go 后本护栏仍然成立
  （差集为空）。--require-zero-stubs 用于在收口那一刻断言「桩已清零」。

退出码约定
  0 = PASS（missing=0 且 extra=0；带 --require-zero-stubs 时还要求 stubs=0）
  1 = 有装配缺口（ALARM：有实现未装配 / 桩盖住实现 / 接口方法无提供者）
  2 = 环境错误（跑错目录、go 不可用、Go 测试无法执行等）

用法
  python3 scripts/check-handler-wiring.py [repo_root] [--json] [--require-zero-stubs] [--quiet]
  repo_root 默认当前目录；必须在含 api/gen 与 cmd/server 的仓库根执行。
"""

import json
import os
import re
import subprocess
import sys

# Force UTF-8 output: Git Bash / CI pipes otherwise fall back to the (possibly GBK)
# locale encoding on Windows and the Chinese diagnostics turn into mojibake.
for stream in (sys.stdout, sys.stderr):
    try:
        stream.reconfigure(encoding="utf-8", errors="replace")
    except (AttributeError, ValueError):  # pragma: no cover - old Python
        pass

SUMMARY_RE = re.compile(
    r"interface=(?P<interface>\d+)\s+wired=(?P<wired>\d+)\s+stubs=(?P<stubs>\d+)"
    r"\s+\(missing=(?P<missing>\d+)\s+extra=(?P<extra>\d+)\)"
)

ALARM_HINTS = ("装配缺失", "假缺口")


def fail(message, code=2, as_json=False):
    if as_json:
        print(json.dumps({"result": "ERROR", "error": message}, ensure_ascii=False))
    else:
        print(message)
        print("WIRING_RESULT=ERROR")
    return code


def main(argv):
    args = [arg for arg in argv[1:]]
    as_json = "--json" in args
    quiet = "--quiet" in args
    require_zero = "--require-zero-stubs" in args
    positional = [arg for arg in args if not arg.startswith("--")]
    root = positional[0] if positional else "."

    if not os.path.isdir(root):
        return fail("仓库根不存在：%s" % root, as_json=as_json)
    if not os.path.isdir(os.path.join(root, "api", "gen")):
        return fail("找不到 api/gen，请在含生成契约的仓库根执行（当前：%s）" % root, as_json=as_json)
    if not os.path.isdir(os.path.join(root, "cmd", "server")):
        return fail("找不到 cmd/server，请在组合根所在的仓库根执行（当前：%s）" % root, as_json=as_json)

    command = [
        "go", "test", "./test/arch/", "-run", "^TestHandlerWiringComplete$",
        "-count=1", "-v",
    ]
    try:
        completed = subprocess.run(
            command, cwd=root, capture_output=True, text=True, timeout=600,
        )
    except FileNotFoundError:
        return fail("找不到 go 可执行文件（装配护栏的判定实现在 Go 测试里）", as_json=as_json)
    except subprocess.TimeoutExpired:
        return fail("go test ./test/arch 超时（600s）", as_json=as_json)

    output = (completed.stdout or "") + (completed.stderr or "")
    match = SUMMARY_RE.search(output)
    counts = {}
    if match:
        counts = {key: int(value) for key, value in match.groupdict().items()}

    passed = completed.returncode == 0 and match is not None
    alarms = [
        line.strip()
        for line in output.splitlines()
        if any(hint in line for hint in ALARM_HINTS)
    ]

    if passed and require_zero and counts.get("stubs", -1) != 0:
        passed = False
        alarms.append("--require-zero-stubs：仍有 %d 个未实现桩" % counts.get("stubs", -1))

    if not quiet and not passed:
        print(output.rstrip())

    if as_json:
        print(json.dumps({
            "result": "PASS" if passed else "FAIL",
            "counts": counts,
            "alarms": alarms,
            "command": " ".join(command),
        }, ensure_ascii=False))
    else:
        if counts:
            print("interface=%(interface)d wired=%(wired)d stubs=%(stubs)d "
                  "(missing=%(missing)d extra=%(extra)d)" % counts)
        for line in alarms:
            print("ALARM " + line)
        print("WIRING_RESULT=%s" % ("PASS" if passed else "FAIL"))
        if not passed:
            print("提示：解析与判定在 Go 侧（test/archsupport/wiring.go），"
                  "先修树或修 Go 测试，不要在 Python 里另写一套解析。")

    if passed:
        return 0
    if not match and completed.returncode != 0:
        return 1
    return 1 if alarms or not passed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
