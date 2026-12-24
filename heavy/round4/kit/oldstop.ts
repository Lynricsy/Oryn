// oldstop.ts <视口> <遍数> <first|old> <plain|restart|lost>：【清单 1】旧环境（v0.3.4 的 orbd、扩展 + omp 19.8.6）新线程第一条，停止后点「仍然停止」
//   first = 第一条刚交给 agent 就让它停顿 2 秒；old = 控制面刚认出是旧 Core（verifiable:false）时停顿 2 秒，强停必须落在停顿里
//   first 配 restart / lost：agent 先恢复、弹框出来，强停发出那一刻再停顿（不恢复的话弹框等不到应答，永远不出来）
//   plain = 停顿后恢复；restart = 强停写出、应答之前强杀控制面再起；lost = 同时杀掉 agent，应答永远不来。双数遍带一张图
// 关页换新会话重开后，第一条只能是执行一次、完整退回（图也在）或标明无法确认；再连看 10 秒，不能一直「发送中」
// 反例：FAKE=lose 重开前删掉这条的记录与卡片；FAKE=dup 把执行过的正文又塞回输入框；FAKE=sending 页面上一直挂着「发送中」
import { BASE, FAKE, T, attach, box, cards, cell, done, forceBtn, inBox, log, main, maybe, miss, oneOf, open, pidOf, press, rel, restart, retire, sendBtn, sends, sleep, state, stopBtn, tidy, toasts, until, where, type Kind } from "./k.ts"; import { Database } from "bun:sqlite";
const [kind, reps, at, mode] = process.argv.slice(2) as [Kind, string, "first" | "old", "plain" | "restart" | "lost"];
await cell(`1 旧环境仍然停止 ${at} ${mode} ${kind}`, +reps, async (c) => {
	const a = `${c.id}a`, img = c.i % 2 === 0; let pid = 0, froze = 0, forced = 0, thawed = 0;
	const thaw = () => { if (pid && !thawed) { try { process.kill(pid, mode === "lost" ? "SIGKILL" : "SIGCONT"); } catch {} thawed = Date.now(); } }; c.cleanup.push(() => retire(c.tid), () => rel(a), thaw);
	const { page, ctx } = await c.open(kind, "/", { before: (p) => p.routeWebSocket(/.*/, (ws) => { const sv = ws.connectToServer();
		ws.onMessage((m) => { if (/orynForce/.test(String(m)) && !forced) { forced = Date.now(); if (at === "first" && mode !== "plain" && pid) { process.kill(pid, "SIGSTOP"); froze = Date.now(); thawed = 0; } } sv.send(m); });
		sv.onMessage((m) => { const x = String(m); if (!froze && /"agent\.turn"/.test(x) && x.includes(a) && (at === "first" || /"verifiable":false/.test(x))) { pid = pidOf(/"threadId":"([^"]+)"/.exec(x)![1]!); if (pid) { process.kill(pid, "SIGSTOP"); froze = Date.now(); if (mode === "plain") setTimeout(thaw, 2000); else if (at === "first") setTimeout(() => { if (!forced) { process.kill(pid, "SIGCONT"); thawed = Date.now(); } }, 2000); } } ws.send(m); }); }) });
	await box(page).waitFor(); await sleep(700); if (img) await attach(page); await box(page).focus(); await page.keyboard.type(`HOLD-${a} 第一条 尾巴${a}`); await sleep(200); c.crit(); await press(page, kind, sendBtn(page)); await page.waitForURL(/\/t\/T-/, { timeout: 30_000 }); c.tid = page.url().split("/t/")[1]!.split(/[?#]/)[0]!;
	await stopBtn(page).waitFor({ timeout: 40_000 }); if (at === "first") await until("agent 停顿", () => froze, 10_000, 20); await press(page, kind, stopBtn(page));
	const asked = await forceBtn(page).waitFor({ timeout: 7000 }).then(() => true, () => false); if (asked) { await sleep(500); await press(page, kind, forceBtn(page)); await until("强停发出", () => forced, 3000, 10); }
	if (mode !== "plain" && asked) { await sleep(150); restart("KILL"); thaw(); await sleep(3000); } else { if (mode === "plain" && froze) await until("恢复", () => thawed, 5000, 20); thaw(); await sleep(3500); }
	const inside = !!froze && (forced >= froze || (at === "first" && mode !== "plain" && froze - forced < 200)) && (mode !== "plain" || !thawed || forced < thawed); Object.assign(c.data, { 弹框: asked, 停顿到强停ms: froze && forced ? forced - froze : null, 强停落在停顿里: inside, 带图: img, 提示: (await toasts(page)).map(tidy) });
	if (asked && (at === "first" || inside)) c.hit(); await ctx.close();
	if (FAKE === "lose") { restart("TERM", "down"); const d = new Database(`${T}/data/oryn.db`); d.run("PRAGMA busy_timeout=5000"); d.run("DELETE FROM thread_sends WHERE thread_id=?", [c.tid]); d.run("UPDATE threads SET startup_frames=NULL WHERE id=?", [c.tid]); for (const t of ["thread_composer_conflicts", "thread_composer_drafts"]) try { d.run(`DELETE FROM ${t} WHERE thread_id=?`, [c.tid]); } catch {} d.close(); restart("TERM", "up"); }
	const { page: p } = await c.open(kind, `/t/${c.tid}`); await box(p).waitFor({ timeout: 20_000 }); if (FAKE === "dup") await inBox(p, `HOLD-${a} 又回来了`); if (FAKE === "sending") await p.evaluate(() => { const d = document.createElement("div"); d.textContent = "发送中"; document.querySelector("main")!.append(d); });
	await sleep(4000); await maybe(async () => { const o = oneOf(await where(p, c.tid!, a)); return !o.bad || o.to !== "没了"; }, 26_000, 1000); let sending = true; for (let k = 0; k < 10; k++) { if (!/发送中/.test(await main(p))) sending = false; await sleep(1000); }
	const d = await where(p, c.tid, a), o = oneOf(d); c.data.结局 = o.to; c.data.去向 = d; c.data.库 = sends(c.tid).map((x) => x.state); c.data.状态 = await state(c.tid); c.data.模型 = (await log(a)).map((x) => x.e.split(" ")[0]);
	if (c.data.状态 !== "idle") { const t0 = Date.now(); while (Date.now() - t0 < 30_000 && (await state(c.tid)) !== "idle") await sleep(500); c.data.又过30秒状态 = await state(c.tid); c.data.多久后静止ms = c.data.又过30秒状态 === "idle" ? Date.now() - t0 : "30 秒没静止"; }
	{ const b = `${c.id}z`; await box(p).focus(); await box(p).press("Control+End"); await p.keyboard.type(`RUN-${b} 下一条`); await sleep(200); await press(p, kind, sendBtn(p)); const ok = await maybe(async () => (await log(b)).some((x) => x.e.startsWith("start")), 30_000); c.data.下一条 = ok ? "执行了" : `没执行：${sends(c.tid).at(-1)?.state}`; if (!ok) c.bad("停止之后再发的下一条没有执行"); }
	if (o.bad) c.bad(o.bad); if (sending) c.bad("重开后连看 10 秒一直显示发送中"); if (img && /退回|无法确认/.test(o.to) && !d.图在) c.bad("退回时图不见了"); if (!c.reached) { if (c.bads.length) c.hit(); else miss(asked ? "强停晚于恢复，没落在停顿里" : `没弹「仍然停止」，结局 ${o.to}`); }
}); await done();
