// lane.ts <视口> <遍数> <mid|midcp|stop|ask|err|busy|over> [TERM|KILL] [park|new]：【乱序修复】启动完成前排下的几条，和启动完成后再发的，按主人发出的先后执行
//   A 叫醒（或新建）并占住，B、C 在 agent 启动完成前发出（逐条核对过），D 在启动完成后发
//   mid   A 做完、B 已读还在跑、C 未读时再发 D            midcp 同上，这一刻重启控制面（第 5 个参数 TERM|KILL），起来后发 D；双数遍改成先发 D 再重启
//   stop  A 还在跑时点「中断」，再发 D：A 只停当前回合，其余照发出的先后    ask  B 是一道等作答的提问，C、D 排着：没有主人主动作答之前提问不撤
//   err   B 让模型报错：C、D 不因此丢掉、也不颠倒          over  全部发完再放行（A 未完时发 D）
//   busy  平常忙时（没有启动阶段）：Ctrl+Enter 排队一条 F，再插话一条 S：S 先于 F，和以前一样
// 每条恰好一次；先后不对算失败（NO463=1 时只计数）。反例：旧候选上 over 必定乱；FAKE=lose 不发 C；FAKE=dup C 再发一遍
import { FAKE, NAME, api, box, cell, ctl, disorder, done, has, maybe, miss, post, press, rel, restart, retire, send, sendBtn, sleep, state, stopBtn, stopOrb, thread, tidy, toasts, until, users, type Kind } from "./k.ts"; import { ranOrder } from "./mix.ts"; import { callText } from "./space.ts";
const [kind, reps, scene, a4 = "", a5 = ""] = process.argv.slice(2) as [Kind, string, string, string?, string?], sig = [a4, a5].find((x) => x === "TERM" || x === "KILL") ?? "TERM", from = [a4, a5].includes("new") ? "new" : "park", ver = NAME.startsWith("p") ? "0.3.4" : "被测", L = "ABCD";
await cell(`先后 ${ver} ${scene}${scene === "midcp" ? ` ${sig}` : ""} ${scene === "busy" ? "" : `${from} `}${kind}`, +reps, async (c) => {
	const [a, b, x, d] = ["a", "b", "x", "d"].map((k) => `${c.id}${k}`) as [string, string, string, string]; c.cleanup.push(() => retire(c.tid), () => ctl("delay"), () => rel(a), () => rel(b));
	const fresh = from === "new" && scene !== "busy", t = fresh ? { id: "", orbId: "" } : await thread(`RUN-${c.id}o 开场`); c.tid = t.id; const { page: p } = await c.open(kind, fresh ? "/" : `/t/${t.id}`); await box(p).waitFor(); await sleep(2000);
	/** 发一条：等它离开输入框（被上一条拦住时再按一次），不覆盖还没走的字 */
	const say = async (text: string, mark: string, key = "") => { for (let i = 0; i < 6; i++) { if (!(await box(p).inputValue()).includes(mark)) { await maybe(async () => !(await box(p).inputValue()).trim(), 5000, 10); await box(p).fill(text); } if (key) await box(p).press(key); else await press(p, kind, sendBtn(p)); if (await maybe(async () => !(await box(p).inputValue().catch(() => mark)).includes(mark), 2500, 10)) return; c.data.按了几次 = i + 2; } throw new Error(`${mark} 一直没离开输入框`); };
	if (scene === "busy") {
		await say(`HOLD-${a} 占着`, a); await until("占着", () => has(a, "start"), 40_000, 20); await stopBtn(p).waitFor(); await sleep(1500); c.crit(); await say(`RUN-${x} 排在后面的`, x, "Control+Enter"); await sleep(600); await say(`RUN-${d} 插话的`, d); c.hit(); await sleep(1500); await rel(a); await maybe(async () => { const u = (await users(t.id)).join("\n"); return u.includes(x) && u.includes(d); }, 40_000, 100); await sleep(2500); c.end();
		const u = (await users(t.id)).join("\n"), o = (await ranOrder(t.id, [x, d])).map((k) => "FS"[k]).join("→"); c.data.执行次序 = o; for (const [n, y] of [["排队的", x], ["插话的", d]] as const) if (u.split(y).length !== 2) c.bad(`${n}那条执行了 ${u.split(y).length - 1} 次`); if (o !== "S→F") c.bad(`平常忙时插话不再先于排队的：${o}`); return;
	}
	const ask = callText("ask", { html: `<form><fieldset><legend>选哪个 ${c.id}</legend><label><input type="radio" name="x" value="jia"> 甲方案</label><label><input type="radio" name="x" value="yi"> 乙方案</label></fieldset></form>` });
	ctl("delay", 4); if (!fresh) { await stopOrb(t.orbId); await sleep(800); } c.crit();
	await say(`HOLD-${a} 第 A 条`, a); if (fresh) { const id = await until("进线程页", () => /\/t\/(T-[0-9a-f-]+)/.exec(p.url())?.[1] ?? null, 15_000, 20); t.id = c.tid = id; await box(p).waitFor(); await sleep(300); }
	await say(scene === "ask" ? `${ask.text} ${b}` : scene === "err" ? `ERR-${b} 第 B 条` : `HOLD-${b} 第 B 条`, b); if (FAKE !== "lose") await say(`RUN-${x} 第 C 条`, x); if (await has(a, "start")) miss("B、C 发完之前 agent 已经启动完");
	await until("A 开始", () => has(a, "start"), 60_000, 20); ctl("delay"); await stopBtn(p).waitFor({ timeout: 20_000 }); await sleep([0, 200, 600, 1200][c.i % 4]!); const D = () => say(`RUN-${d} 第 D 条`, d); let stopped = false;
	if (scene === "over") { await D(); c.hit(); }
	if (scene === "stop") { await press(p, kind, stopBtn(p)); await until("A 停下", () => has(a, "aborted"), 15_000, 20); stopped = true; await sleep(300); await D(); c.hit(); }
	if (scene === "err" || scene === "mid" || scene === "midcp" || scene === "ask") {
		await rel(a); if (scene === "mid" || scene === "midcp") { await until("B 开始", () => has(b, "start"), 20_000, 20); if ((await users(t.id)).some((y) => y.includes(x))) { c.data.B已读时C也已读 = true; } } else if (scene === "ask") { await until("提问出来", async () => (await p.getByTestId("owner-questions").count()) > 0 || (await p.getByText(`选哪个 ${c.id}`).count()) > 0, 25_000, 100); await sleep(1500); if ((await users(t.id)).some((y) => y.includes(x))) c.bad("提问还等着，C 已经把它撤掉或越过去了"); } else await sleep(500);
		if (scene === "midcp") { if (c.i % 2 === 0) { c.data.次序 = "先发 D 再重启"; await D(); restart(sig); } else { c.data.次序 = "重启后发 D"; restart(sig); await maybe(async () => (await state(t.id)) === "working", 15_000, 50); await sleep(1500); await D(); } c.hit(); } else if (scene === "ask") { await sleep(2500); c.data.发D前提问还在 = (await p.getByText(`选哪个 ${c.id}`).count()) > 0; c.hit(); c.data.已知_主人直接打字会代替作答 = true; await D(); } else { await D(); c.hit(); }
	}
	if (FAKE === "dup") await post(t.id, `RUN-${x} 又一遍`); await sleep(1500); c.data.放行前会话里 = (await ranOrder(t.id, [a, b, x, d])).map((k) => L[k]).join("→"); await rel(a); await rel(b); const all = await maybe(async () => { const u = (await users(t.id)).join("\n"); return [a, b, x, d].every((y) => u.includes(y)); }, 60_000, 200); await maybe(async () => (await state(t.id)) === "idle", 30_000, 200); await sleep(2500); c.end();
	const u = (await users(t.id)).join("\n"), o = (await ranOrder(t.id, [a, b, x, d])).map((k) => L[k]).join("→"); Object.assign(c.data, { 执行次序: o, 都到了: !!all, 停过: stopped, 提示: (await toasts(p)).map(tidy).slice(0, 5) }); for (const [k, y] of [a, b, x, d].entries()) { const n = u.split(y).length - 1; if (n !== 1) c.bad(`${L[k]} 在会话里 ${n} 次`); } if (o !== "A→B→C→D") disorder(c, o);
	await p.reload(); await box(p).waitFor(); await sleep(3000); const left = await box(p).inputValue(); if (left.trim()) c.data.刷新后框里剩 = tidy(left); const st = await state(t.id); if (st !== "idle") c.bad(`结束后线程还是 ${st}`);
}); await done();
