// valve.ts <ctl 目录> <omp> <参数…>：夹在守护进程与真实 omp 之间，原样转发两个方向，只在 ctl/hold-<线程> 存在时按住 get_state 的应答
//   文件内容 inf = 一直按住，文件删掉才放（迟到的应答照样送出）；数字 = 从收到查询起满这么多毫秒才放。每次按住、放开都记到 ctl/holdlog-<线程>
import { appendFileSync, existsSync, readFileSync, rmSync } from "node:fs";
const [dir, bin, ...args] = process.argv.slice(2) as [string, string, ...string[]]; const tid = /T-[0-9a-f-]{36}/.exec(args.join(" "))?.[0] ?? "none", file = `${dir}/hold-${tid}`, note = (x: string) => appendFileSync(`${dir}/holdlog-${tid}`, `${Date.now()} ${x}\n`);
const child = Bun.spawn([bin, ...args], { stdin: "pipe", stdout: "pipe", stderr: "inherit" }), asked = new Map<string, number>(); note(`start ${process.pid} ${child.pid}`);
for (const s of ["SIGTERM", "SIGINT", "SIGHUP"] as const) process.on(s, () => child.kill(s));
const lines = async (src: ReadableStream<Uint8Array>, f: (l: string) => void) => { const d = new TextDecoder(); let rest = ""; for await (const c of src) { rest += d.decode(c, { stream: true }); let i: number; while ((i = rest.indexOf("\n")) >= 0) { f(rest.slice(0, i + 1)); rest = rest.slice(i + 1); } } if (rest) f(rest); };
// #471 复核用，文件都按线程分：late-<线程> = 正文含这个记号的命令先扣着，文件删掉才交给 omp（内容改成 drop 就丢掉）；ask-<线程> = 按键问的 get_queue 先扣着；eat-<线程> = 正文含这个记号的命令照交，应答吞掉；fill-<线程> = 另外塞这么多条带键的只读命令，让 omp 忘掉旧键
const late = `${dir}/late-${tid}`, ask = `${dir}/ask-${tid}`, eat = `${dir}/eat-${tid}`, fill = `${dir}/fill-${tid}`, eaten = new Set<string>(), txt = (f: string) => (existsSync(f) ? readFileSync(f, "utf8").trim() : ""), write = (l: string) => { child.stdin.write(l); child.stdin.flush(); };
const hold = (f: string, l: string, what: string) => { note(`${what} 扣住`); const h = setInterval(() => { const x = txt(f); if (x && x !== "drop") return; clearInterval(h); note(`${what} ${x === "drop" ? "丢掉" : "放行"}`); if (x !== "drop") write(l); }, 20); };
const feed = (l: string) => { const asks = l.includes('"get_queue"') && l.includes('"orynKey"'); if (asks) { note("问键"); if (existsSync(`${dir}/eatask-${tid}`)) { const id = /"id":"([^"]+)"/.exec(l)?.[1]; if (id) { eaten.add(id); note(`问键 应答要吞 ${id}`); } } } if (asks && existsSync(ask)) return hold(ask, l, "问键"); const m = txt(late); if (m && m !== "drop" && l.includes(m)) return hold(late, l, "原命令"); const e = txt(eat); if (e && l.includes(e)) { const id = /"id":"([^"]+)"/.exec(l)?.[1]; if (id) { eaten.add(id); note(`交了，应答要吞 ${id}`); } } write(l); };
setInterval(() => { const n = +txt(fill); if (!n) return; rmSync(fill); for (let i = 0; i < n; i++) write(`${JSON.stringify({ id: `inj-${i}`, type: "get_queue", orynKey: `inj_${process.pid}_${i}` })}\n`); note(`塞了 ${n} 条`); }, 50);
void lines(Bun.stdin.stream(), (l) => { if (l.length < 400 && l.includes('"get_state"')) { try { const o = JSON.parse(l); if (o.type === "get_state") asked.set(String(o.id), Date.now()); } catch {} } feed(l); }).then(() => child.stdin.end());
const out = (l: string) => process.stdout.write(l);
await lines(child.stdout, (l) => {
	if (l.includes('"response"')) { const id = /"id":"([^"]+)"/.exec(l)?.[1] ?? ""; if (id.startsWith("inj-")) return; if (eaten.has(id)) { note(`吞了应答 ${id}`); return; } }
	if (existsSync(file) && l.includes('"get_state"') && l.includes('"response"')) { let o: any; try { o = JSON.parse(l); } catch {}
		if (o?.type === "response" && o.command === "get_state") { const v = readFileSync(file, "utf8").trim(), at = asked.get(String(o.id)) ?? Date.now(); note(`hold ${v} ${o.id}`); const go = () => { note(`free ${o.id}`); out(l); };
			if (v !== "inf") return void setTimeout(go, Math.max(0, at + Number(v) - Date.now())); const h = setInterval(() => { if (!existsSync(file)) { clearInterval(h); go(); } }, 20); return; } }
	out(l); });
process.exit(await child.exited);
