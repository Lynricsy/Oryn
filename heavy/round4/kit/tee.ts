// tee.ts <文件>：把标准输入原样转给标准输出，每行另记一份「毫秒时刻 内容」
import { appendFileSync } from "node:fs"; let rest = ""; const d = new TextDecoder();
for await (const c of Bun.stdin.stream()) { process.stdout.write(c); rest += d.decode(c, { stream: true }); const l = rest.split("\n"); rest = l.pop()!; for (const x of l) appendFileSync(process.argv[2]!, `${Date.now()} ${x}\n`); }
