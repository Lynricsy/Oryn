"""check.py <记录> <应跑清单> pending|failed|report：按格子核对逐遍记录。没跑够、作废、未判定都不算通过。"""
import collections
import json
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
