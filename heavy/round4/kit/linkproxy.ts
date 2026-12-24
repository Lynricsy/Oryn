// linkproxy.ts <监听端口> <控制面端口>：orbd 到控制面的链路。GET 控制端口（监听端口 +1）上的：
//   /cut?linger=ms   掐断现有连接：orbd 那头立刻断，控制面那头过 linger 毫秒才看到（旧连接的断开比新连接就绪更晚到，#455 的先后）
//   /arm?after=ms&linger=ms   下一条新连接建立后 after 毫秒掐断它，只一次（唤醒那一刻断线）
//   /block、/open    不许新连接、恢复   /last 最近连上的是哪台、/shut?k= 只断那一台   /stat 连接数与累计
import * as net from "node:net";
const [lp, up] = process.argv.slice(2).map(Number) as [number, number];
/** 哪台环境：按升级请求里的认证头区分，只在内存里留摘要 */ let last = ""; const shut = new Set<string>(); const keyOf = (h: string) => { const a = /^authorization: *(.*)$/im.exec(h)?.[1]; return a ? String(Bun.hash(a)) : ""; };
type P = { /** 吞掉哪个方向：down = 控制面写出的，orbd 收不到；up = orbd 的应答，控制面收不到。只对现有这条连接，控制面重启后的新连接正常 */ hole?: "down" | "up"; k?: string; c: net.Socket; s: net.Socket; at: number; cut: boolean }; const live = new Set<P>(); let blocked = false, arm: { after: number; linger: number } | null = null, total = 0; const ev: { t: number; e: string }[] = [];
const note = (e: string) => { ev.push({ t: Date.now(), e }); if (ev.length > 2000) ev.shift(); };
const cut = (p: P, linger: number) => { if (p.cut) return; p.cut = true; note(`cut linger=${linger}`); p.c.destroy(); const end = () => { p.s.destroy(); live.delete(p); note("控制面看到断开"); }; linger ? setTimeout(end, linger) : end(); };
net.createServer((c) => {
	if (blocked) return void c.destroy();
	const p: P = { c, s: net.connect(up, "127.0.0.1"), at: Date.now(), cut: false }; live.add(p); total++; let first = true;
	c.on("data", (d) => { if (first) { first = false; if (/upgrade: *websocket/i.test(d.toString("latin1"))) { p.k = keyOf(d.toString("latin1")); if (shut.has(p.k)) { p.cut = true; live.delete(p); c.destroy(); p.s.destroy(); return; } last = p.k; note("link 建立"); if (arm) { const a = arm; arm = null; setTimeout(() => cut(p, a.linger), a.after); } } } if (p.hole === "up") return void note("吞掉上行"); p.s.write(d); });
	p.s.on("data", (d) => { if (p.hole === "down") return void note("吞掉下行"); if (!p.cut) c.write(d); });
	c.on("close", () => { if (!p.cut) { p.s.end(); live.delete(p); } }); p.s.on("close", () => { c.destroy(); live.delete(p); }); c.on("error", () => {}); p.s.on("error", () => {});
}).listen(lp, "127.0.0.1");
Bun.serve({ hostname: "127.0.0.1", port: lp + 1, fetch(req) {
	const u = new URL(req.url), q = (k: string) => +(u.searchParams.get(k) ?? 0);
	if (u.pathname === "/cut") { const n = [...live].filter((p) => !p.cut); for (const p of n) cut(p, q("linger")); return Response.json({ cut: n.length }); }
	if (u.pathname === "/arm") { arm = { after: q("after"), linger: q("linger") }; return Response.json(arm); }
	if (u.pathname === "/disarm") { const was = arm; arm = null; return Response.json({ unused: !!was }); }
	if (u.pathname === "/block") { blocked = true; for (const p of [...live]) cut(p, 0); return Response.json({ blocked }); }
	if (u.pathname === "/last") return Response.json({ k: last });
	if (u.pathname === "/shut") { const k = u.searchParams.get("k")!; shut.add(k); for (const p of [...live]) if (p.k === k) cut(p, 0); return Response.json({ shut: shut.size }); }
	if (u.pathname === "/hole") { let n = 0; for (const p of live) if (p.k === u.searchParams.get("k")) { p.hole = u.searchParams.get("dir") as "down" | "up"; n++; } return Response.json({ hole: n }); }
	if (u.pathname === "/open") { shut.clear(); blocked = false; return Response.json({ blocked }); }
	return Response.json({ live: live.size, total, blocked, armed: !!arm, ev: ev.filter((x) => x.t >= q("from")) });
} });
