// typeedit.ts <视口> <遍数> <busy|idle|park|assistant|bot|space> <动作>：【丢字】发送后、草稿保存还没回来时改输入框（#475 的修法按「有没有动到已发那段」判断，这里专打判断的边界）
//   第一次草稿保存（PUT composer-draft）一直扣着，动作做完才放行，次序固定，不靠碰运气
//   type      末尾接着打：新字一个不少，已发那段去掉
//   pasteplus 全选，粘贴「原文加后续」：一个字不少，有「上一条已经发出」的提示      pastesame 全选，粘贴完全相同的内容：留下，有提示
//   undo      末尾接着打，保存在途时 Ctrl+Z 再 Ctrl+Shift+Z：重做之后新字不少      undoafter 已发那段去掉以后 Ctrl+Z：已发的回没回来，回来了有没有提示，再发会不会又执行
//   caret     末尾接着打，光标往回移 5 格：去掉已发那段后光标还在原处（再打一个字看落点）
//   drop      往末尾拖进一段文字（浏览器自己的拖放，经 CDP）  autofix 自动更正（CDP 按范围替换最后几个字，模拟）  mid 在已发那段中间插字：都不能少字
//   dev2      等待期间另一台设备改了草稿：两边写的都要有去处
// 反例：FAKE=wipe 结束时清空（应失败）；FAKE=resend 再发时把已发那段加回去（应失败：执行两次）；FAKE=late 等已发的离开才动（type 应通过）
import { FAKE, NAME, api, box, cards, cell, ctl, done, has, idle, maybe, miss, net, press, rel, retire, sendBtn, sleep, stopBtn, stopOrb, thread, tidy, toasts, until, users, type Kind, type Page } from "./k.ts"; import { newAssistant, newSpace } from "./space.ts";
const [kind, reps, scene, act] = process.argv.slice(2) as [Kind, string, "busy" | "idle" | "park" | "assistant" | "bot" | "space", string], ver = NAME.startsWith("p") ? "0.3.4" : "被测", B = "接着写的下一条内容一二三四五六七八九十", D = "别的设备写的甲乙丙丁", HINT = /上一条已经发出/;
const FIX = process.env.FIX === "1"; let conv = "", path = "";
const where = async () => { if (conv) return; if (scene === "space") { const s = await newSpace(); conv = s.threadId; path = `/space/${s.id}`; } else if (scene === "assistant") { conv = await newAssistant(); path = `/assistant/${conv}`; } else { const b = await api("POST", "/api/v1/bots", { name: `复测${Date.now() % 1e6}` }), id = (b.bot ?? b).id as string, m = await api("GET", `/api/v1/bots/${id}/main`); conv = (m.thread ?? m).id; path = `/assistant/b/${id}`; } await idle(conv, 90_000); };
const show = async (p: Page) => { if (kind === "touch" && scene === "space") { await sleep(1500); if (!(await box(p).isVisible().catch(() => false))) await p.getByRole("tab", { name: "聊天" }).tap(); } await box(p).waitFor(); await sleep(2000); };
await cell(`改输入框 ${ver} ${scene} ${act} ${kind}`, +reps, async (c) => {
	const h = `${c.id}h`, a = `RUN-${c.id}a 前一条`, conversation = scene === "assistant" || scene === "bot" || scene === "space"; let go = false, arm = false, held = 0; c.cleanup.push(() => { go = true; }, () => ctl("delay"), () => rel(h));
	if (conversation) { await where(); c.tid = conv; } else { const t = await thread(`RUN-${c.id}o 开场`); c.tid = conv = t.id; path = `/t/${t.id}`; c.cleanup.push(() => retire(t.id)); if (scene === "park") { await stopOrb(t.orbId); ctl("delay", 3); await sleep(2500); } }
	const tid = c.tid!, ran = async (x: string) => (await users(tid)).filter((y) => y.includes(x)).length;
	const { page: p, ctx } = await c.open(kind, path, { before: async (x) => { await net(x); await x.route("**/composer-draft*", async (r) => { const mine = r.request().method() === "PUT" && arm; if (mine) { arm = false; held++; const t0 = Date.now(); while (!go && Date.now() - t0 < 20_000) await sleep(10); } await r.continue().catch(() => {}); }); } }); await show(p);
	const text = () => box(p).inputValue(), key = (k: string) => p.keyboard.press(k); let q: Page | null = null; if (act === "dev2") { q = (await c.open(kind, path)).page; await show(q); }
	if (scene === "busy" || conversation) { await box(p).fill(`HOLD-${h} 正忙`); await sleep(100); await press(p, kind, sendBtn(p)); await until("忙起来", () => has(h, "start"), 40_000, 30); await stopBtn(p).waitFor({ timeout: 20_000 }); await sleep(2500); }
	if (act.startsWith("paste")) { await ctx.grantPermissions(["clipboard-read", "clipboard-write"]); await p.evaluate((x) => navigator.clipboard.writeText(x), act === "pasteplus" ? `${a}加后续${B}` : a); }
	await box(p).focus(); arm = true; c.crit(); await p.keyboard.type(a, { delay: 30 }); await until("保存被扣住", () => held > 0, 5000, 5); await sleep(100);
	if (kind === "touch") { await press(p, kind, sendBtn(p)); await box(p).focus(); } else await key("Enter"); await sleep(150);
	if (FAKE === "late") { go = true; await until("已发的离开", async () => !(await text()).includes(a), 15_000, 20); } else if (!(await text()).includes(a)) miss("动手之前已发的那段已经离开输入框");
	const tail = async () => { await key("Control+End"); await p.keyboard.type(B, { delay: 25 }); }, cd = await ctx.newCDPSession(p); let want = B, want2 = ""; const bb = (await box(p).boundingBox())!;
	if (["type", "undo", "undoafter", "caret", "dev2", "drop"].includes(act)) await tail();
	if (act.startsWith("paste")) { await key("Control+A"); await key("Control+V"); want = act === "pasteplus" ? `${a}加后续${B}` : a; await sleep(200); if ((await text()) !== want) miss(`没粘上：${tidy(await text())}`); }
	if (act === "undo") { await key("Control+Z"); await sleep(200); c.data.撤销后 = tidy(await text()); await key("Control+Shift+Z"); await sleep(200); c.data.重做后 = tidy(await text()); if (!(await text()).includes(B)) miss("浏览器没把字重做回来，比不了"); }
	if (act === "caret") { for (let i = 0; i < 5; i++) await key("ArrowLeft"); }
	if (act === "mid") { await key("Control+Home"); for (let i = 0; i < 4; i++) await key("ArrowRight"); await p.keyboard.type(B, { delay: 25 }); }
	if (act === "drop") { want2 = "拖进来的一段"; const data = { items: [{ mimeType: "text/plain", data: want2 }], dragOperationsMask: 1 }, at = { x: Math.round(bb.x + bb.width - 12), y: Math.round(bb.y + bb.height / 2) }; for (const type of ["dragEnter", "dragOver", "drop"] as const) { await cd.send("Input.dispatchDragEvent", { type, ...at, data }); await sleep(120); } if (!(await text()).includes(want2)) miss(`没拖进去：${tidy(await text())}`); }
	if (act === "autofix") { await tail(); const n = (await text()).length; await cd.send("Input.imeSetComposition", { text: "拾", selectionStart: 1, selectionEnd: 1, replacementStart: n - 1, replacementEnd: n }); await sleep(80); await cd.send("Input.insertText", { text: "拾" }); want = `${B.slice(0, -1)}拾`; await sleep(150); if (!(await text()).includes(want)) miss(`没替换上：${tidy(await text())}`); }
	if (act === "dev2") { await box(q!).fill(D); await sleep(2500); c.data.另一台写完 = tidy(await box(q!).inputValue()); }
	c.hit(); c.data.放行前 = tidy(await text()); go = true; await maybe(async () => !(await text()).includes(a), 6000, 20); await sleep(2500);
	if (act === "caret") { await p.keyboard.type("X"); await sleep(300); const s = await text(); c.data.光标落点 = tidy(s); want = `${B.slice(0, -5)}X${B.slice(-5)}`; if (!s.includes(want) && s.includes(B.slice(0, 5))) c.bad("光标跳了"); }
	if (act === "undoafter") { c.data.已发的先去掉了 = !(await text()).includes(a); await key("Control+Z"); await sleep(500); const s = await text(); c.data.撤销后 = tidy(s); c.data.撤销后已发的回来了 = s.includes(a); await sleep(1200); want = ""; }
	if (FAKE === "wipe") await box(p).fill(""); await sleep(800); const now = await text(), tips = (await toasts(p)).map(tidy), hint = tips.some((x) => HINT.test(x)); Object.assign(c.data, { 当前: tidy(now), 已发的还在框里: now.includes(a), 提示了: hint, 提示: tips.slice(0, 5) });
	const inDev = async (x: Page, y: string) => (await box(x).inputValue()).includes(y) || (await cards(x).allInnerTexts().catch(() => [])).some((z) => z.includes(y));
	if (act === "dev2") { await sleep(2500); c.data.另一台现在 = tidy(await box(q!).inputValue()); for (const [n, y] of [["这台写的", B], ["另一台写的", D]] as const) { const any = (await inDev(p, y)) || (await inDev(q!, y)); c.data[`${n}还在`] = any; if (!any) c.bad(`${n}两台上都找不到了`); } }
	else { if (want && !now.includes(want)) c.bad(`写的字少了：${tidy(now).slice(0, 80)}`); if (want2 && !now.includes(want2)) c.bad("拖进来的字没了"); }
	if (FIX && now.includes(a) && act !== "undoafter" && !hint) c.bad("已发的还在框里，又没有提示"); if (FIX && act.startsWith("paste") && !hint) c.bad("没有「上一条已经发出」的提示"); if (FIX && ["type", "caret"].includes(act) && now.includes(a)) c.bad("只在末尾接着打，已发的没去掉");
	await p.reload(); await show(p); const re = await text(); c.data.刷新后 = tidy(re); if (want && act !== "dev2" && !re.includes(want)) c.bad("刷新后写的字少了");
	await rel(h); await until("前一条执行", async () => (await ran(`${c.id}a`)) > 0, 45_000, 200); await sleep(1500); const one = await ran(`${c.id}a`); c.data.前一条执行次数 = one; if (one !== 1) c.bad(`前一条执行了 ${one} 次`);
	if (FAKE === "resend") await box(p).fill(`${a}${re}`); if (["type", "undoafter", "caret"].includes(act) && (await text()).trim()) { const s = await text(); await press(p, kind, sendBtn(p)); await sleep(6000); const n = await ran(`${c.id}a`); c.data.再发之后 = n; if (n > 1 && !(act === "undoafter" && hint)) c.bad(`再按一次发送，前一条又执行了（共 ${n} 次），框里是：${tidy(s).slice(0, 80)}`); } else if (conversation) { await box(p).fill(""); await sleep(1500); }
	c.end(); if (conversation) await idle(conv, 30_000).catch(() => {});
}); await done();
