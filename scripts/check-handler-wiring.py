#!/usr/bin/env python3
"""check-handler-wiring.py — 严格服务端接口 x 组合根装配 一致性护栏（只读，不改任何文件）

WHY（为什么常驻）
  cmd/server 用「嵌入多个域 handler + 一个临时 unimplemented 适配器」的方式凑齐生成的
  StrictServerInterface。这种结构有两个隐蔽失败模式：
    1) 某域 handler 明明实现了方法，但组合根忘了嵌入 -> 该方法落到 unimplemented -> 运行期 503；
       服务能正常编译启动，只有打那个接口才会发现（典型「假绿」）。
    2) 契约新增了 operation，但没有任何实现 -> 同样被 unimplemented 兜住 -> 503。
  编译器和现有测试都抓不到 (1)/(2)，本脚本专门抓它们。

W3 收口目标（重要，写在这里防止遗忘）
  基线（HEAD afd91c4）：private 接口 40 个方法中 13 个由 unimplemented 兜底，
  public 11 个方法中 5 个由 unimplemented 兜底。**这 13+5 就是 W3 要清零的余量**：
    · 每清掉一个，下面 TRANSITIONAL_STUBS 里的对应项就该删掉；
    · 全部清零后：删除 cmd/server/private_unimplemented.go、cmd/server/public_unimplemented.go，
      并删除本脚本的 TRANSITIONAL_STUBS 常量（届时 --require-zero-stubs 恒等于默认行为）。

退出码约定
  0 = PASS（无「有实现却仍 503」、无「接口方法无提供者」）
  1 = 有装配缺口（ALARM）：有实现未装配 / 接口方法无提供者 / --require-zero-stubs 下仍有桩
  2 = 环境错误（跑错目录、找不到生成接口、Python 版本过低等）

用法
  python3 scripts/check-handler-wiring.py [repo_root] [--json] [--require-zero-stubs] [--quiet]
  repo_root 默认当前目录；必须在含 api/gen 与 cmd/server 的仓库根（或其后端根）执行。
"""

import json
import os
import re
import sys

# W3 期间的已知临时桩（= unimplemented 适配器里的方法）。
# 收口时逐项删除；清零后连 unimplemented 两个文件一起删（见文件头）。
TRANSITIONAL_STUBS = {
    "private": {
        "DeleteOJAccount", "DeletePluginAuthorization", "GetClassStatistics",
        "GetOJAccountSyncState", "GetOJAccounts", "GetPluginAuthorizations",
        "GetSyncJob", "GetSyncJobs", "GetTeamStatistics", "PatchOJAccount",
        "PostOJAccount", "PostPluginAuthorization", "PostSyncJob",
    },
    "public": {
        "GetPluginSyncSession", "PostPluginClaim", "PostPluginSyncSession",
        "PostPluginSyncSessionPage", "PostPluginToken",
    },
}

DEFAULT_STRUCT = {
    "private": ("cmd/server/private_handlers.go", "privateHandlers", "privateapi"),
    "public": ("cmd/server/public_handlers.go", "publicHandlers", "publicapi"),
}
UNIMPLEMENTED_TYPE = {
    "private": "unimplementedPrivate",
    "public": "unimplementedPublicPlugin",
}


def read(path):
    with open(path, encoding="utf-8") as f:
        return f.read()


def interface_methods(repo, kind):
    d = os.path.join(repo, "api", "gen", "go", kind)
    names = set()
    if not os.path.isdir(d):
        return names
    for fn in sorted(os.listdir(d)):
        if not fn.endswith(".go") or fn.endswith("_test.go"):
            continue
        src = read(os.path.join(d, fn))
        m = re.search(r"type StrictServerInterface interface \{(.*?)\n\}", src, re.S)
        if not m:
            continue
        for line in m.group(1).splitlines():
            mm = re.match(r"^\s*([A-Z][A-Za-z0-9_]*)\(", line)
            if mm:
                names.add(mm.group(1))
    return names


def struct_fields(repo, relpath, struct_name):
    p = os.path.join(repo, relpath)
    if not os.path.isfile(p):
        return None
    src = read(p)
    m = re.search(r"type " + re.escape(struct_name) + r" struct \{(.*?)\n\}", src, re.S)
    if not m:
        return []
    fields = []
    for line in m.group(1).splitlines():
        s = line.strip()
        if not s or s.startswith("//"):
            continue
        s = s.lstrip("*")
        if re.match(r"^[A-Za-z0-9_.]+$", s):
            fields.append(s)
    return fields


def type_methods(repo, qual_type):
    """方法名集合：func (recv *T) Method(...)，T = qual_type 末段。"""
    t = qual_type.split(".")[-1]
    pat = re.compile(r"func \([A-Za-z_][A-Za-z0-9_]* \*?" + re.escape(t) + r"\) ([A-Z][A-Za-z0-9_]*)\(")
    names = set()
    for root, dirs, files in os.walk(repo):
        dirs[:] = [d for d in dirs if d not in (".git", ".tmp", "node_modules", "vendor", "dist")]
        for fn in files:
            if not fn.endswith(".go") or fn.endswith("_test.go"):
                continue
            try:
                src = read(os.path.join(root, fn))
            except OSError:
                continue
            for mm in pat.finditer(src):
                names.add(mm.group(1))
    return names


def implemented_api_methods(repo, apipkg):
    """internal/** 里是否有该 operation 的真实实现（按 request 类型签名识别）。"""
    pat = re.compile(r"func \([^)]*\) ([A-Z][A-Za-z0-9_]*)\("
                     r"[^)]*" + re.escape(apipkg) + r"\.[A-Za-z0-9_]+RequestObject")
    names = set()
    base = os.path.join(repo, "internal")
    if not os.path.isdir(base):
        return names
    for root, dirs, files in os.walk(base):
        dirs[:] = [d for d in dirs if d not in (".git",)]
        for fn in files:
            if not fn.endswith(".go") or fn.endswith("_test.go"):
                continue
            try:
                src = read(os.path.join(root, fn))
            except OSError:
                continue
            for mm in pat.finditer(src):
                names.add(mm.group(1))
    return names


def check_kind(repo, kind, require_zero_stubs):
    relpath, struct_name, apipkg = DEFAULT_STRUCT[kind]
    iface = interface_methods(repo, kind)
    if not iface:
        raise EnvironmentError("找不到生成接口 %s（api/gen/go/%s）" % (kind, kind))
    fields = struct_fields(repo, relpath, struct_name)
    if fields is None:
        raise EnvironmentError("找不到组合根文件 %s" % relpath)

    stub_type = UNIMPLEMENTED_TYPE[kind]
    served = {}
    for f in fields:
        is_stub = f.split(".")[-1] == stub_type
        for m in sorted(type_methods(repo, f)):
            if m in iface and m not in served:
                served[m] = (f, is_stub)

    real = {m for m, (_, is_stub) in served.items() if not is_stub}
    stubs = {m for m, (_, is_stub) in served.items() if is_stub}
    missing = sorted(iface - set(served))            # 无提供者（编译本应失败）
    impl = implemented_api_methods(repo, apipkg)
    shadowed = sorted((impl & iface) - real)          # 有实现却没装配（会被 503 兜住）
    unexpected = sorted(stubs - TRANSITIONAL_STUBS.get(kind, set()))
    return {
        "kind": kind,
        "interface_methods": len(iface),
        "embedded_fields": fields,
        "served_by_real": sorted(real),
        "served_by_stub": sorted(stubs),
        "implemented_in_internal": sorted(impl),
        "missing": missing,
        "shadowed": shadowed,
        "unexpected_stubs": unexpected,
        "require_zero_stubs": require_zero_stubs,
        "stub_target_remaining": len(stubs),
    }


def main(argv):
    repo = "."
    as_json = False
    require_zero = False
    quiet = False
    for a in argv[1:]:
        if a == "--json":
            as_json = True
        elif a == "--require-zero-stubs":
            require_zero = True
        elif a == "--quiet":
            quiet = True
        elif a.startswith("-"):
            sys.stderr.write("unknown flag: %s\n" % a)
            return 2
        else:
            repo = a

    repo = os.path.abspath(repo)
    if not os.path.isdir(os.path.join(repo, "api", "gen")):
        sys.stderr.write("ENV-ERROR: %s 不是后端仓库根（缺 api/gen）\n" % repo)
        return 2

    try:
        results = [check_kind(repo, "private", require_zero),
                   check_kind(repo, "public", require_zero)]
    except EnvironmentError as exc:
        sys.stderr.write("ENV-ERROR: %s\n" % exc)
        return 2

    failed = False
    for r in results:
        if r["missing"] or r["shadowed"]:
            failed = True
        if require_zero and r["served_by_stub"]:
            failed = True

    if as_json:
        print(json.dumps({"repo": repo, "results": results,
                          "result": "FAIL" if failed else "PASS"},
                         ensure_ascii=False, indent=2))
        return 1 if failed else 0

    if not quiet:
        for r in results:
            print("=== %s" % r["kind"])
            print("  interface methods      : %d" % r["interface_methods"])
            print("  embedded fields        : %s" % ", ".join(r["embedded_fields"]))
            print("  served by real handlers : %d" % len(r["served_by_real"]))
            print("  served by unimplemented : %d%s"
                  % (len(r["served_by_stub"]),
                     " (" + ", ".join(r["served_by_stub"]) + ")" if r["served_by_stub"] else ""))
            print("  implemented in internal : %d" % len(r["implemented_in_internal"]))
            if r["missing"]:
                print("  ALARM 接口方法无提供者（编译应失败）: %s" % ", ".join(r["missing"]))
            if r["shadowed"]:
                print("  ALARM 有实现却仍 503（internal 有实现但未装配）: %s" % ", ".join(r["shadowed"]))
            if r["unexpected_stubs"]:
                print("  WARN 新增临时桩（不在 W3 基线清单）: %s" % ", ".join(r["unexpected_stubs"]))
            if require_zero and r["served_by_stub"]:
                print("  ALARM --require-zero-stubs：仍有 %d 个桩未清零" % len(r["served_by_stub"]))
            if not (r["missing"] or r["shadowed"]):
                print("  OK 无装配缺口")
        print()
    print("WIRING_RESULT=%s" % ("FAIL" if failed else "PASS"))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
