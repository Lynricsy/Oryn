// burst.ts <视口> <遍数> <idle|park|busy> <单程延迟毫秒> <human|fast> <组合>：【连发对照】同一个主人在页面上连发几条，全程不重启、不断线，没有协调者
//   栈 m1 = 被测提交；p1 = 整套 0.3.4 发布版。组合：P 纯文字  I 带一张图
//   idle = agent 空闲时开始连发（第 1 条自己开回合）；park = 环境停着，由第 1 条叫醒；busy = agent 正忙着主人的上一条
//   human = 两次点发送隔 1～2 秒；fast = 上一条离开输入框就发下一条
// 每遍记：点发送的次序（就是组合的次序）、放行之前页面从上到下的次序、执行完页面的次序、agent 会话文件里的次序，以及每条发出时页面用的方式
// 要求：每条恰好执行一次；执行完，当前页、刷新后、另开页面都看得到每一条。乱序只计数（NO463=1）
// 反例：FAKE=hide 把第 1 条的气泡从当前页拿掉（应报当前页看不到）；FAKE=lose 最后一条不点发送（应报没执行）；FAKE=dup 最后再发一遍第 2 条
import { FAKE, NAME, PNG, box, cell, ctl, disorder, done, has, main, maybe, net, post, press, rel, retire, sendBtn, sleep, state, stopBtn, stopOrb, thread, tidy, toasts, until, users, log, type Kind, type Page } from "./k.ts"; import { ranOrder, say } from "./mix.ts";
const [kind, reps, scene, lagS, pace, combo] = process.argv.slice(2) as [Kind, string, "idle" | "park" | "busy", string, "human" | "fast", string]; const lag = +lagS, ops = combo.split(","), ver = NAME.startsWith("p") ? "0.3.4" : "被测";
await cell(`连发 ${ver} ${scene} 延迟${lag} ${pace} ${combo} ${kind}`, +reps, async (c) => {
	const t = await thread(`RUN-${c.id}o 开场`), m = ops.map((_, k) => `${c.id}m${k}x`), h = `${c.id}h`; c.tid = t.id; let n!: Awaited<ReturnType<typeof net>>; c.cleanup.push(() => retire(t.id), () => ctl("delay"), () => rel(h), () => rel(m[0]!));
	const { page: p } = await c.open(kind, `/t/${t.id}`, { before: async (x) => { n = await net(x, lag); } }); await box(p).waitFor(); await sleep(1500 + lag * 4);
	const seenIn = async (x: Page) => { const s = await main(x); return m.map((y, k) => [k, s.search(new RegExp(`(?:HOLD|RUN)-${y}`))] as const).filter((y) => y[1] >= 0).sort((a, b) => a[1] - b[1]).map((y) => y[0]); };
	const fire = async (text: string, img = false) => { for (let i = 0; i < 4; i++) { await box(p).fill(text); if (img) { await p.locator("input[type=file]").first().setInputFiles(PNG); await p.getByText("img.png").last().waitFor(); await until("可以发送", () => sendBtn(p).isEnabled(), 20_000, 20); } if ((await box(p).inputValue()) === text) break; c.data.打的字被清掉 = (c.data.打的字被清掉 ?? 0) + 1; } const at = Date.now(); await press(p, kind, sendBtn(p)); await maybe(async () => (await box(p).inputValue().catch(() => "")) !== text, 6000, 10); return at; };
	if (scene === "park") { await stopOrb(t.orbId); ctl("delay", 6); await sleep(1000); }
	if (scene === "busy") { await fire(`HOLD-${h} 正忙`); await until("忙起来", () => has(h, "start"), 40_000, 30); await stopBtn(p).waitFor({ timeout: 20_000 }); await sleep(1200 + lag * 2); }
	c.crit(); const at: number[] = [], gap = [1000, 1500, 2000, 1200, 1700];
	for (const [k, op] of ops.entries()) { if (FAKE === "lose" && k === ops.length - 1) break; if (k && pace === "human") await sleep(Math.max(0, gap[(k + c.i) % 5]! - (Date.now() - at[k - 1]!) - 150)); at.push(await fire(`${scene !== "busy" && !k ? "HOLD" : "RUN"}-${m[k]} 第 ${k + 1} 条`, op === "I")); }
	c.data.点发送间隔ms = at.slice(1).map((x, i) => x - at[i]!); c.hit(); const lead = scene === "busy" ? h : m[0]!; const go = await maybe(() => has(lead, "start"), 45_000, 50); if (!go) c.bad("第一条 45 秒还没开始"); await sleep(1500 + lag * 3);
	const how = (y: string) => { const f = n.sent.find((x) => x.x.includes(y))?.x; return f ? `${/"type":"(prompt|steer|follow_up)"/.exec(f)?.[1] ?? "?"}${/"streamingBehavior":"(\w+)"/.exec(f)?.[1] ?? ""}` : "没走连接"; }; c.data.发送方式 = m.map(how); c.data.放行前页面次序 = say(await seenIn(p)); if (scene !== "busy") c.data.放行前已执行 = say(await ranOrder(t.id, m));
	if (FAKE === "dup") await post(t.id, `RUN-${m[1]} 又一遍`); ctl("delay"); await rel(lead); await maybe(async () => { const u = (await users(t.id)).join("\n"); return m.every((x) => u.includes(x)); }, FAKE === "lose" ? 20_000 : 60_000, 200); await maybe(async () => (await state(t.id)) === "idle", 30_000, 200); await sleep(1500 + lag * 2); c.end();
	const u = (await users(t.id)).join("\n"), starts = await log(c.id); for (const [k, x] of m.entries()) { const r = u.split(x).length - 1, s = starts.filter((y) => y.e === `start ${x}`).length; if (r !== 1 || s > 1) c.bad(`第 ${k + 1} 条在会话里 ${r} 次，模型收到 ${s} 次`); }
	const ran = await ranOrder(t.id, m); c.data.执行次序 = say(ran); if (FAKE === "hide") await p.evaluate((y) => { for (const e of [...document.querySelectorAll("main *")]) if (!e.children.length && e.textContent?.includes(y)) e.textContent = ""; }, m[0]!);
	const t0 = Date.now(); let now = await seenIn(p); c.data.执行完页面次序 = say(now); const lack = ran.filter((k) => !now.includes(k)); if (lack.length) { const ok = await maybe(async () => { now = await seenIn(p); return ran.every((k) => now.includes(k)); }, 30_000, 200); c.data.当前页漏了 = lack.map((k) => k + 1); c.data.自己恢复用了ms = ok ? Date.now() - t0 : "30 秒没恢复"; c.bad(`执行了，当前页看不到第 ${lack.map((k) => k + 1).join("、")} 条`); await p.screenshot({ path: `${process.env.HOME}/orb-backup/round4/results/${process.env.RUN ?? "smoke"}/漏-${c.id}.png` }).catch(() => {}); }
	else if (say(now) !== say(ran)) c.data.页面与执行次序不同 = true; c.data.提示 = (await toasts(p)).map(tidy).slice(0, 6);
	await p.reload(); await box(p).waitFor(); const all = async (x: Page) => { let s: number[] = []; await maybe(async () => { s = await seenIn(x); return ran.every((k) => s.includes(k)); }, 15_000 + lag * 6, 200); return s; }; const r1 = await all(p); c.data.刷新后次序 = say(r1); const { page: q } = await c.open(kind, `/t/${t.id}`); await box(q).waitFor(); const r2 = await all(q); c.data.另开页面次序 = say(r2);
	for (const [w, s] of [["刷新后", r1], ["另开页面", r2]] as const) { const l = ran.filter((k) => !s.includes(k)); if (l.length) c.bad(`${w}看不到第 ${l.map((k) => k + 1).join("、")} 条`); }
	if (ran.some((k, i) => i && k < ran[i - 1]!)) disorder(c, say(ran));
}); await done();
