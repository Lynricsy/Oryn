// 每 400ms 一次小文件 fsync；超过 200ms 的记进 logs/disk.log：开始时刻 时间 耗时。心跳写 logs/disk.beat
import { openSync, writeSync, fsync, appendFileSync, writeFileSync } from "node:fs"; import { promisify } from "node:util";
const f = promisify(fsync), fd = openSync("/var/tmp/oryn-rv-disk.probe", "w");
for (;;) { const t = Date.now(); writeSync(fd, `${t}\n`, 0); await f(fd); const d = Date.now() - t; if (d > 200) appendFileSync("/tmp/rv/logs/disk.log", `${t} ${new Date(t).toISOString().slice(11, 23)} ${d}\n`); writeFileSync("/tmp/rv/logs/disk.beat", String(Date.now())); await Bun.sleep(400); }
