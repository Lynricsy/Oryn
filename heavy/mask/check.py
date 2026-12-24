"""check.py <记录> <应跑清单> pending|failed|report|mutant：按格子核对逐遍记录。没跑够、作废、未判定都不算通过。
mutant 用于反例：每一格都要失败，而且只因为模型收到了没遮的原图；超时、脚本错误、没跑到都算反例无效。"""
import collections
import json
import os
import re
import sys

rec, want, mode = sys.argv[1:4]
need = {}
for line in open(want):
    s, at, n = line.rstrip("\n").split("\t")
    need[(s, at)] = int(n)
got = collections.defaultdict(dict)
void = collections.Counter()
errs = collections.defaultdict(list)
slow = 0
for line in open(rec):
    r = json.loads(line)
    c = (r["suite"], r["at"])
    slow = max(slow, r["slowMs"])
    if r["result"] in ("通过", "失败"):
        got[c][r["n"]] = r["result"]
        if r["result"] == "失败":
            errs[c] += [f"第 {r['n']} 遍 {e}" for e in r.get("errs") or ["见日志"]]
    else:
        void[c] += 1
count = lambda c, x: sum(v == x for v in got[c].values())
if mode == "pending":
    for c, n in need.items():
        if len(got[c]) < n and not count(c, "失败"):
            print(*c, n, sep="\t")
elif mode == "failed":
    for c, n in need.items():
        if count(c, "失败") and len(got[c]) < 10:
            print(*c, n, sep="\t")
elif mode == "mutant":
    here = os.path.dirname(rec)
    read = lambda n: open(os.path.join(here, n), errors="replace").read() if os.path.exists(os.path.join(here, n)) else ""
    leaks = [l.split("\t") for l in read("leaks.txt").splitlines()]
    logs = "".join(read(n) for n in os.listdir(here) if n.startswith("s2-") and n.endswith(".log"))
    other = re.findall(r"探针无效[^\n]*|Condition never satisfied|未达到期望状态|^panic[^\n]*|test timed out[^\n]*", logs, re.M)
    ok = bool(need) and not other
    for c in need:
        if c[0] == "go":
            why = [m for n, m in leaks if n.startswith(c[1] + "/")]
        else:
            why = [e for e in errs[c] if "泄露：这次发送的消息里有没遮的原图" in e]
            ok &= len(why) == len(errs[c])
        good = count(c, "失败") > 0 and count(c, "通过") == 0 and bool(why)
        ok &= good
        print(f"RV-SUM 反例 {c[0]} {c[1]}\t{'因泄露而失败' if good else '没有因泄露失败  <== 无效'}\t{'；'.join(why)[:200]}")
    for o in other:
        print("RV-SUM 反例里混进了别的失败：", o[:200])
    print("反例成立：每格都因模型收到没遮的原图而失败" if ok else "反例无效")
else:
    ok = True
    print("RV-SUM 格子\t应跑\t通过\t失败\t作废或未判定")
    for c, n in need.items():
        p, f = count(c, "通过"), count(c, "失败")
        ok &= not f and p >= n
        print(f"RV-SUM {c[0]} {c[1]}\t{n}\t{p}\t{f}\t{void[c]}{'' if not f and p >= n else '  <== 没过'}")
        for e in errs[c]:
            print("RV-SUM    ", e[:300])
    print(f"RV-SUM 合计 通过 {sum(count(c, '通过') for c in need)}/{sum(need.values())}，失败 {sum(count(c, '失败') for c in need)}，作废或未判定 {sum(void.values())}，落盘最慢 {slow} ms")
    if not need:
        ok = False
    sys.exit(0 if ok else 1)
