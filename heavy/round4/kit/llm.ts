// llm.ts：假模型端（端口 P，缺省 7998）。用户消息里最后一个记号决定怎么答：
//   HOLD-名字 停到 /release?n=名字   RUN-名字 直接答   ERR-名字 立刻回 400   SLOW-名字 3.5 秒后答完
//   同一条里写 WAIT-名字：等到 release 才发出那次工具调用
//   AGAIN-名字 第一次请求直接答，之后的（目标自动续跑）停到 release
//   CALL{"id","tool","args"}LLAC 让 agent 真的调一次工具，结果记成 toolres；同一条里再写 THEN-名字，拿到结果后停到 release
// /log?q= 看先后；每条主请求记 start 名字、带着哪些记号（marks，按对话先后）与那条消息的图片数；/imgs?n=名字 取那条消息的图片
const gates = new Map<string, PromiseWithResolvers<void>>(), calls = new Map<string, string>(), pics = new Map<string, string[]>();
const log: { t: number; e: string; imgs?: number; marks?: string[]; mem?: string[]; res?: string }[] = [];
const gate = (n: string) => { let g = gates.get(n); if (!g) gates.set(n, (g = Promise.withResolvers<void>())); return g; };
const textOf = (c: any): string => (Array.isArray(c) ? c.map((p) => p.text ?? "").join("\n") : String(c ?? "")); const RE = /(HOLD|RUN|ERR|SLOW|AGAIN)-([a-z0-9]+)/g;
const enc = new TextEncoder(), chunk = (d: any, f: any) => enc.encode(`data: ${JSON.stringify({ id: "c", object: "chat.completion.chunk", created: 0, model: "m", choices: [{ index: 0, delta: d, finish_reason: f }] })}\n\n`), END = enc.encode("data: [DONE]\n\n"), SSE = { headers: { "content-type": "text/event-stream" } };
Bun.serve({ hostname: "127.0.0.1", port: Number(process.env.P ?? 7998), idleTimeout: 255, async fetch(req) {
	const u = new URL(req.url), n = u.searchParams.get("n") ?? "", q = u.searchParams.get("q");
	if (u.pathname === "/release") { gate(n).resolve(); log.push({ t: Date.now(), e: `release ${n}` }); return new Response("ok"); }
	if (u.pathname === "/log") return Response.json(q ? log.filter((x) => x.e.includes(q)) : log);
	if (u.pathname === "/seen") return Response.json(log.filter((x) => x.marks?.includes(n)).length);
	if (u.pathname === "/imgs") return Response.json(pics.get(n) ?? []);
	if (!u.pathname.endsWith("/chat/completions")) return new Response("nf", { status: 404 });
	const b: any = await req.json(), marks: string[] = []; let name = "", kind = "", imgs = 0;
	for (const m of b.messages) { if (m.role !== "user") continue; const s = textOf(m.content);
		if (s.includes("CALL{") || s.includes("Oryn thread report")) { name = kind = ""; imgs = 0; const then = s.includes("CALL{") && /THEN-([a-z0-9]+)/.exec(s); if (then) { name = then[1]!; kind = "HOLD"; marks.push(name); } continue; }
		const all = [...s.matchAll(RE)]; for (const r of all) marks.push(r[2]!); const r = all.at(-1); if (!r) continue;
		name = r[2]!; kind = r[1]!; const p = Array.isArray(m.content) ? m.content.filter((x: any) => x.type === "image_url") : []; imgs = p.length; if (p.length) pics.set(name, p.map((x: any) => x.image_url.url)); }
	const last = b.messages.at(-1), tail = textOf(last?.content), main = (b.tools?.length ?? 0) > 4 && !/<title-request>|<composer-prediction>/.test(tail);
	if (main) log.push({ t: Date.now(), e: `start ${name}`, imgs, marks, mem: b.tools.map((x: any) => x.function?.name).filter((x: string) => /^(retain|recall|reflect)$/.test(x)) });
	if (main) for (const m of b.messages) { const id = m.role === "tool" && /^call_(.+)$/.exec(String(m.tool_call_id))?.[1]; if (id && calls.get(id) === id) { calls.set(id, ""); log.push({ t: Date.now(), e: `toolres ${id}`, res: textOf(m.content) }); } } // 线程回报可能插在结果后面，所以按标识找，不看最后一条
	const cm = main && last?.role === "user" ? /CALL(\{.*?\})LLAC/s.exec(tail) : null;
	if (cm) { const c = JSON.parse(cm[1]!.includes('\\"') ? JSON.parse(`"${cm[1]}"`) : cm[1]!); /* 线程回话写在报告的 JSON 里，引号是转义过的 */ if (!calls.has(c.id)) { calls.set(c.id, c.id); const have = b.tools.map((x: any) => x.function?.name); const w = /WAIT-([a-z0-9]+)/.exec(tail); if (w) { log.push({ t: Date.now(), e: `wait ${w[1]}` }); await gate(w[1]!).promise; } log.push({ t: Date.now(), e: `call ${c.id} ${have.includes(c.tool) ? "" : `没有工具 ${c.tool}：${have.join(",")}`}` });
		return new Response(new ReadableStream({ start(s) { s.enqueue(chunk({ role: "assistant", content: "" }, null)); s.enqueue(chunk({ tool_calls: [{ index: 0, id: `call_${c.id}`, type: "function", function: { name: c.tool, arguments: JSON.stringify(c.args) } }] }, null)); s.enqueue(chunk({}, "tool_calls")); s.enqueue(END); s.close(); } }), SSE); } }
	if (main && kind === "ERR") { log.push({ t: Date.now(), e: `error ${name}` }); return Response.json({ error: { message: "model not available for this account", type: "invalid_request_error", code: "model_not_found" } }, { status: 400 }); }
	const wait = !main || !name ? null : kind === "HOLD" || (kind === "AGAIN" && log.filter((x) => x.e === `start ${name}`).length > 1) ? gate(name).promise : kind === "SLOW" ? Bun.sleep(3500) : null;
	return new Response(new ReadableStream({ async start(s) {
		s.enqueue(chunk({ role: "assistant", content: `正在处理 ${name}… ` }, null));
		if (wait) { const r = await Promise.race([wait.then(() => "ok"), new Promise((r) => req.signal.addEventListener("abort", () => r("abort")))]); if (r === "abort") { log.push({ t: Date.now(), e: `aborted ${name}` }); try { s.close(); } catch {} return; } }
		if (main) log.push({ t: Date.now(), e: `done ${name}` });
		try { s.enqueue(chunk({ content: `${name} 完成。` }, "stop")); s.enqueue(END); s.close(); } catch {}
	} }), SSE);
} });
