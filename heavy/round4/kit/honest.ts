// honest.ts <视口> <遍数> <断网|卡住|没了>：【清单 3】停不成时界面怎么说。断网 = 页面的连接断着；卡住 = omp 停顿 5 秒后恢复；没了 = omp 被杀且起不来
// 要求：真停住之前，界面不能说已经停止；断网与卡住最后要能说清；执行过的那条不能又还给主人
// 反例：FAKE=liar 页面上写「已停止」；FAKE=dup 把正文塞回输入框
import { BASE, FAKE, box, cell, ctl, done, has, inBox, main, net, oneOf, pidOf, press, rel, retire, send, sleep, stopBtn, thread, tidy, toasts, until, where, type Kind } from "./k.ts";
const [kind, reps, how] = process.argv.slice(2) as [Kind, string, string];
await cell(`3 停不成时的说法 ${how} ${kind}`, +reps, async (c) => {
	const a = `${c.id}a`, t = await thread(); c.tid = t.id; c.cleanup.push(() => retire(t.id), () => rel(a), () => ctl("fail")); let n!: Awaited<ReturnType<typeof net>>; const { page: p } = await c.open(kind, `/t/${t.id}`, { before: async (p) => void (n = await net(p)) }); await box(p).waitFor(); await sleep(1000);
	await send(p, kind, `HOLD-${a} 尾巴${a}`); await until("开始", () => has(a, "start"), 30_000, 30); await stopBtn(p).waitFor(); await sleep(1500); const pid = pidOf(t.id); if (!pid) throw new Error("找不到 omp 进程"); c.cleanup.push(() => { try { process.kill(pid, "SIGCONT"); } catch {} });
	c.crit(); if (how === "断网") n.drop = true; if (how === "卡住") process.kill(pid, "SIGSTOP"); if (how === "没了") { ctl("fail", 1); process.kill(pid, "SIGKILL"); await sleep(50); }
	await press(p, kind, stopBtn(p)).catch(() => {}); c.hit(); if (FAKE === "liar") await p.evaluate(() => { const d = document.createElement("div"); d.textContent = "已停止"; document.querySelector("main")!.append(d); }); const said = new Set<string>(), busy = new Set<string>();
	const end = Date.now() + (how === "断网" ? 34_000 : 5000); while (Date.now() < end) { const bl = await p.locator("button[aria-busy=true]").evaluateAll((x) => x.map((e) => e.getAttribute("aria-label") ?? (e as HTMLElement).innerText)).catch(() => [] as string[]); for (const x of bl) busy.add(x); const m = `${await main(p)}\n${(await toasts(p)).join("\n")}`, x = /.*(已中断|已停止).*/.exec(m)?.[0]; if (x && how !== "没了" && !(await has(a, "aborted")) && !said.has("x")) { said.add("x"); c.bad(`还在跑，界面说「${tidy(x)}」`); } if (!c.to && Date.now() - c.from > 6000) c.end(); await sleep(700); }
	if (how === "卡住") { process.kill(pid, "SIGCONT"); await until("恢复后停住", () => has(a, "aborted"), 15_000, 50); } if (how === "断网") { n.drop = false; await n.cur.close({ code: 1001 }); await sleep(5000); } if (how === "没了") ctl("fail");
	await sleep(3000); if (FAKE === "dup") await inBox(p, `HOLD-${a} 又回来了`); const o = oneOf(await where(p, t.id, a)); c.data.结局 = o.to; if (o.bad) c.bad(o.bad); c.data.最终停住 = !!(await has(a, "aborted")); const tips = (await toasts(p)).map(tidy).filter((x) => /停|连接|连上|出错|启动|运行/.test(x)); c.data.提示 = tips; c.data.按钮 = [...busy]; c.check(tips.length + busy.size, "停不成，界面什么也没说");
}); await done();
