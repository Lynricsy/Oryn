// valve.ts <ctl 目录> <omp> <参数…>：夹在守护进程与真实 omp 之间，原样转发两个方向，只在 ctl/hold-<线程> 存在时按住 get_state 的应答
//   文件内容 inf = 一直按住，文件删掉才放（迟到的应答照样送出）；数字 = 从收到查询起满这么多毫秒才放。每次按住、放开都记到 ctl/holdlog-<线程>
import { appendFileSync, existsSync, readFileSync } from "node:fs";
const [dir, bin, ...args] = process.argv.slice(2) as [string, string, ...string[]]; const tid = /T-[0-9a-f-]{36}/.exec(args.join(" "))?.[0] ?? "none", file = `${dir}/hold-${tid}`, note = (x: string) => appendFileSync(`${dir}/holdlog-${tid}`, `${Date.now()} ${x}\n`);
const child = Bun.spawn([bin, ...args], { stdin: "pipe", stdout: "pipe", stderr: "inherit" }), asked = new Map<string, number>(); note(`start ${process.pid} ${child.pid}`);
for (const s of ["SIGTERM", "SIGINT", "SIGHUP"] as const) process.on(s, () => child.kill(s));
const lines = async (src: ReadableStream<Uint8Array>, f: (l: string) => void) => { const d = new TextDecoder(); let rest = ""; for await (const c of src) { rest += d.decode(c, { stream: true }); let i: number; while ((i = rest.indexOf("\n")) >= 0) { f(rest.slice(0, i + 1)); rest = rest.slice(i + 1); } } if (rest) f(rest); };
void lines(Bun.stdin.stream(), (l) => { if (l.length < 400 && l.includes('"get_state"')) { try { const o = JSON.parse(l); if (o.type === "get_state") asked.set(String(o.id), Date.now()); } catch {} } child.stdin.write(l); child.stdin.flush(); }).then(() => child.stdin.end());
const out = (l: string) => process.stdout.write(l);
await lines(child.stdout, (l) => {
	if (existsSync(file) && l.includes('"get_state"') && l.includes('"response"')) { let o: any; try { o = JSON.parse(l); } catch {}
		if (o?.type === "response" && o.command === "get_state") { const v = readFileSync(file, "utf8").trim(), at = asked.get(String(o.id)) ?? Date.now(); note(`hold ${v} ${o.id}`); const go = () => { note(`free ${o.id}`); out(l); };
			if (v !== "inf") return void setTimeout(go, Math.max(0, at + Number(v) - Date.now())); const h = setInterval(() => { if (!existsSync(file)) { clearInterval(h); go(); } }, 20); return; } }
	out(l); });
process.exit(await child.exited);
