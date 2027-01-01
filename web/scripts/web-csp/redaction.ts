/**
 * 打码保护（T28）在真实控制面上的双设备用例，由 `web-csp-probe.ts` 跑。原图左上角有一块品红色当作要遮住的内容；
 * 判断只看 agent 实际收到的图片像素——会话文件里的内联图片，加上投递到 orb 磁盘上的附件——不看附件 id，也不看界面。
 */
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Page, Route } from "playwright-core";
import { dragOn } from "./annotate.ts";
import { assert, type Device, type Scenario } from "./device.ts";

const NAME = "shot.png";
const COPY = "shot-annotated.png";
const GREEN = "green.png";
const IN_HISTORY = "打码收不回来";
const HELD = "没有打码，不会发送";
const PARTIAL = "另一次打码遮住的地方，这份可能没遮";
const UNFINISHED = "有一次打码没有画完";
const CONFIRM = "确认发送这一份";

/** 白底图片；`secret` 时左上角一块品红，否则是绿色（与打码无关的图片）。 */
async function draw(page: Page, secret: boolean): Promise<Buffer> {
	const b64 = await page.evaluate((secret) => {
		const c = document.createElement("canvas");
		c.width = 400;
		c.height = 300;
		const x = c.getContext("2d");
		if (!x) throw new Error("no 2d canvas");
		x.fillStyle = "#fff";
		x.fillRect(0, 0, 400, 300);
		x.fillStyle = secret ? "#f0f" : "#0a0";
		x.fillRect(0, 0, 160, 120);
		return c.toDataURL("image/png").split(",")[1] ?? "";
	}, secret);
	return Buffer.from(b64, "base64");
}

/** 图片里看得到什么：`secret` 是没遮住的内容，`redacted` 是打码的实色块，`plain` 是无关的图片。 */
type Seen = "secret" | "redacted" | "plain";

function look(page: Page, bytes: Buffer): Promise<Seen> {
	return page.evaluate(async (b64) => {
		const bin = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
		const bmp = await createImageBitmap(new Blob([bin]));
		const c = document.createElement("canvas");
		c.width = bmp.width;
		c.height = bmp.height;
		const x = c.getContext("2d");
		if (!x) throw new Error("no 2d canvas");
		x.drawImage(bmp, 0, 0);
		const px = x.getImageData(0, 0, c.width, c.height).data;
		let secret = 0;
		let dark = 0;
		for (let i = 0; i < px.length; i += 4) {
			const [r = 0, g = 0, b = 0] = px.subarray(i, i + 3);
			if (r > 180 && g < 90 && b > 180) secret++;
			if (r < 40 && g < 40 && b < 40) dark++;
		}
		if (secret > 0) return "secret";
		return dark > (px.length / 4) * 0.05 ? "redacted" : "plain";
	}, bytes.toString("base64"));
}

function filesUnder(dir: string): string[] {
	try {
		return readdirSync(dir, { recursive: true, withFileTypes: true })
			.filter((f) => f.isFile())
			.map((f) => join(f.parentPath, f.name));
	} catch {
		return [];
	}
}

/** 三处要遮的内容，各用一种高对比条纹：位置（占图的比例）与颜色。 */
const SPOTS = {
	X: { at: [0.05, 0.07, 0.3, 0.4], rgb: [255, 0, 255] },
	Y: { at: [0.7, 0.07, 0.95, 0.4], rgb: [0, 0, 255] },
	Z: { at: [0.7, 0.6, 0.95, 0.93], rgb: [255, 128, 0] },
} as const;
type Spot = keyof typeof SPOTS;

function drawSpots(page: Page): Promise<string> {
	return page.evaluate((spots) => {
		const c = document.createElement("canvas");
		c.width = 400;
		c.height = 300;
		const x = c.getContext("2d");
		if (!x) throw new Error("no 2d canvas");
		x.fillStyle = "#fff";
		x.fillRect(0, 0, 400, 300);
		for (const { at, rgb } of Object.values(spots)) {
			x.fillStyle = `rgb(${rgb.join()})`;
			for (let y = at[1] * 300; y < at[3] * 300; y += 20)
				x.fillRect(at[0] * 400, y, (at[2] - at[0]) * 400, 10);
		}
		return c.toDataURL("image/png").split(",")[1] ?? "";
	}, SPOTS);
}

/** 图片里还看得见哪几处，按字母连成一串；全遮住时是空串。 */
function lookSpots(page: Page, bytes: Buffer): Promise<string> {
	return page.evaluate(
		async ([b64, spots]) => {
			const bin = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
			const bmp = await createImageBitmap(new Blob([bin]));
			const c = document.createElement("canvas");
			c.width = bmp.width;
			c.height = bmp.height;
			const x = c.getContext("2d");
			if (!x) throw new Error("no 2d canvas");
			x.drawImage(bmp, 0, 0);
			const px = x.getImageData(0, 0, c.width, c.height).data;
			return Object.entries(spots)
				.filter(([, { rgb }]) => {
					let n = 0;
					for (let i = 0; i < px.length; i += 4)
						if (rgb.every((v, k) => Math.abs(v - (px[i + k] ?? 0)) < 60)) n++;
					return n > 100;
				})
				.map(([name]) => name)
				.join("");
		},
		[bytes.toString("base64"), SPOTS] as const,
	);
}

/** agent 到现在为止收到的全部图片。 */
async function received(d: Device, thread: string): Promise<Seen[]> {
	const out: Seen[] = [];
	for (const b of imagesOf(d, thread)) out.push(await look(d.page, b));
	return out;
}

function imagesOf(d: Device, thread: string): Buffer[] {
	const images: Buffer[] = [];
	for (const file of filesUnder(join(d.m.home, ".oryn", "threads", thread)))
		if (file.endsWith(".jsonl"))
			for (const m of readFileSync(file, "utf8").matchAll(
				/"data":"([A-Za-z0-9+/=]{40,})"/g,
			))
				images.push(Buffer.from(m[1] ?? "", "base64"));
	for (const file of filesUnder(join(d.m.home, ".oryn", "attachments", thread)))
		if (/\.(png|jpe?g|webp)$/.test(file)) images.push(readFileSync(file));
	return images;
}

/** agent 收到过几张这样的图片。 */
const countOf = async (d: Device, thread: string, kind: Seen) =>
	(await received(d, thread)).filter((s) => s === kind).length;

/** agent 收到的用户消息里有没有这段文字。 */
function heard(d: Device, thread: string, text: string): boolean {
	return filesUnder(join(d.m.home, ".oryn", "threads", thread)).some(
		(f) => f.endsWith(".jsonl") && readFileSync(f, "utf8").includes(text),
	);
}

export async function until(ok: () => boolean | Promise<boolean>, why: string) {
	for (let i = 0; i < 100; i++) {
		if (await ok()) return;
		await Bun.sleep(150);
	}
	throw new Error(why);
}

const strip = (d: Device) => d.page.getByTestId("attachment-strip");
const chip = (d: Device, name: string) =>
	strip(d).locator(`li[title="${name}"]`);
export const box = (d: Device) => d.page.locator("textarea").first();

async function attachSpots(d: Device) {
	const input = d.page.getByTestId("attach-file-input").first();
	await input.waitFor({ state: "attached" });
	await input.setInputFiles({
		name: NAME,
		mimeType: "image/png",
		buffer: Buffer.from(await drawSpots(d.page), "base64"),
	});
	await strip(d).locator(`li[title="${NAME}"][data-status="done"]`).waitFor();
}

async function attach(d: Device, name = NAME, secret = true) {
	const input = d.page.getByTestId("attach-file-input").first();
	await input.waitFor({ state: "attached" });
	await input.setInputFiles({
		name,
		mimeType: "image/png",
		buffer: await draw(d.page, secret),
	});
	await strip(d)
		.locator(`li[title="${name}"][data-status="done"]`)
		.last()
		.waitFor();
}

interface Draft {
	rev: number;
	text: string;
	state: string;
	conflicts: { id: string }[];
}
export const draftUrl = (thread: string) =>
	`/api/v1/threads/${thread}/composer-draft`;
export const draft = (d: Device, thread: string) =>
	d.api<Draft>("GET", draftUrl(thread), undefined);

/** 等服务端的主草稿里正好有这几张上传好的图片（按文件名）。 */
async function synced(d: Device, thread: string, names: string[]) {
	await until(
		async () => {
			const { state } = await draft(d, thread);
			if (state) lastDraft.set(thread, state);
			const items = state
				? (JSON.parse(state).attachments as {
						name: string;
						attachment?: object;
					}[])
				: [];
			return (
				items.length === names.length &&
				items.every((a, i) => a.name === names[i] && a.attachment)
			);
		},
		`草稿没有同步成 ${names.join("、")}`,
	);
}

/** 扣住这台设备的草稿保存；`release` 等到扣住了至少一次再放行，之后的不再拦。 */
async function holdSaves(d: Device, thread: string) {
	const held: Route[] = [];
	let through = false;
	await d.context.route(`**${draftUrl(thread)}`, (r) =>
		r.request().method() === "PUT" && !through
			? void held.push(r)
			: r.fallback(),
	);
	return {
		async release(missing: string) {
			await until(() => held.length > 0, missing);
			// 先放开再放行：放行途中发出的下一次保存也不能扣着
			through = true;
			for (const r of held) await r.continue();
		},
	};
}

/** 按 key 与附件 id 直接用接口发：旧页面、没同步的设备会这样发。返回错误码，发出去了返回空串。 */
async function sendIds(d: Device, thread: string, ids: string[]) {
	const res = await d.context.request.post(
		`${d.m.url}/api/v1/threads/${thread}/messages`,
		{
			headers: { Origin: d.m.url, "X-Oryn-CSRF": "1" },
			data: { message: "direct", key: crypto.randomUUID(), attachments: ids },
		},
	);
	return res.ok() ? "" : ((await res.json()) as { code: string }).code;
}

const idsOf = (state: string): string[] =>
	(
		(state ? JSON.parse(state).attachments : []) as {
			attachment?: { id: string };
		}[]
	).flatMap((a) => (a.attachment ? [a.attachment.id] : []));

/** 打字并点发送；附件块里有「asked」，假 agent 会弹选择框，选一项让回合结束。 */
async function type(d: Device, text: string) {
	await box(d).click();
	await box(d).press("End");
	await box(d).pressSequentially(text);
}
async function submit(d: Device) {
	await d.button(/^发送/).last().click();
}
/**
 * 恢复网络。`connected` 在页面重新连上控制面之后完成，发送之前要等它：浏览器在断网途中可能提前派发 online，真正恢复时就不再
 * 派发，页面按退避重连，这之前点发送只会提示「未连接到服务器」。
 */
async function goOnline(d: Device): Promise<{ connected: Promise<unknown> }> {
	const connected = d.page
		.waitForEvent("websocket", { timeout: 20_000 })
		.then((ws) => ws.waitForEvent("framereceived"));
	// 没等到时由等它的那一步报出来
	connected.catch(() => undefined);
	await d.context.setOffline(false);
	return { connected };
}
async function delivered(d: Device, thread: string, text: string) {
	await until(() => heard(d, thread, text), `agent 没有收到「${text}」`);
	const choice = d.button("alpha");
	await choice.waitFor({ timeout: 3_000 }).then(
		() => choice.click(),
		() => undefined,
	);
}

/** 拦得太宽同样是错：打过码之后，同一线程里无关的图仍能发到 agent。 */
async function unrelatedStillSends(d: Device, thread: string) {
	const { id } = await d.api<{ id: string }>(
		"POST",
		`/api/v1/attachments?name=${GREEN}&threadId=${thread}`,
		await draw(d.page, false),
	);
	const before = await countOf(d, thread, "plain");
	const code = await sendIds(d, thread, [id]);
	assert(code === "", `无关的图被拦了：${code}`);
	await until(
		async () => (await countOf(d, thread, "plain")) > before,
		"agent 没有收到无关的图",
	);
}

async function expect409(send: () => Promise<number>, what: string) {
	const status = await send();
	assert(status === 409, `${what}应当被拒（409），得到 ${status}`);
}

/** 只有附件 `id` 这一份的草稿内容，取自现在的草稿或冲突副本。 */
async function copyState(d: Device, thread: string, id: string) {
	const { state, conflicts } = await d.api<{
		state: string;
		conflicts: { state: string }[];
	}>("GET", draftUrl(thread), undefined);
	for (const s of [
		state,
		lastDraft.get(thread) ?? "",
		...conflicts.map((c) => c.state),
	]) {
		const items = (s ? JSON.parse(s).attachments : []) as {
			attachment?: { id: string };
		}[];
		const item = items.find((i) => i.attachment?.id === id);
		if (item) return { attachments: [item], tokens: [] };
	}
	throw new Error("草稿里没有这一份");
}

/** 每个线程最近一次看到的非空草稿：发送会清空草稿。 */
const lastDraft = new Map<string, string>();

export function redactionScenarios(): Scenario[] {
	const tool = (d: Device, name: string) =>
		d.page
			.getByRole("toolbar", { name: "编辑工具" })
			.getByRole("button", { name })
			.click();
	const canvas = (d: Device) => d.page.getByTestId("annotator-canvas");
	const open = async (d: Device, name: string) => {
		await d.button(`编辑 ${name}`).last().click();
		await canvas(d).waitFor();
	};
	const arrow = async (d: Device) => {
		await tool(d, "箭头");
		await dragOn(d.page, [0.6, 0.9], [0.9, 0.6]);
	};
	const crop = async (d: Device) => {
		await tool(d, "裁剪");
		await dragOn(d.page, [0.05, 0.05], [0.95, 0.95]);
	};
	/** 遮住整块要遮的内容。 */
	const redact = async (d: Device) => {
		await tool(d, "打码");
		await dragOn(d.page, [0, 0], [0.6, 0.6]);
	};
	const done = (d: Device) =>
		d.page.getByRole("dialog").getByRole("button", { name: "完成" }).click();
	const finish = async (d: Device) => {
		await done(d);
		await canvas(d).waitFor({ state: "detached" });
		// 别的设备上没上传的图一直标着出错，不算没处理完
		await until(
			async () =>
				(await strip(d)
					.locator(
						'li:is([data-status="preparing"], [data-status="uploading"])',
					)
					.count()) === 0,
			"附件一直没处理完",
		);
	};
	const annotate = async (
		d: Device,
		name: string,
		...ops: ((d: Device) => Promise<void>)[]
	) => {
		await open(d, name);
		for (const op of ops) await op(d);
		await finish(d);
	};
	/** 图片（data URL）解码后的像素摘要，带尺寸。 */
	const pixels = (page: Page, src: string): Promise<string> =>
		page.evaluate(async (url) => {
			const img = new Image();
			img.src = url;
			await img.decode();
			const c = document.createElement("canvas");
			c.width = img.naturalWidth;
			c.height = img.naturalHeight;
			const x = c.getContext("2d");
			if (!x) throw new Error("no 2d canvas");
			x.drawImage(img, 0, 0);
			const sum = await crypto.subtle.digest(
				"SHA-256",
				x.getImageData(0, 0, c.width, c.height).data,
			);
			return `${c.width}x${c.height} ${[...new Uint8Array(sum)].join()}`;
		}, src);
	/** 标注层屏幕上此刻画着的样子。 */
	const onScreen = async (d: Device) =>
		pixels(
			d.page,
			await canvas(d).evaluate((c) => (c as HTMLCanvasElement).toDataURL()),
		);
	/** agent 收到的原图与点「完成」前屏幕上画着的逐像素相同：没有发旧的版本，也没有少一笔。 */
	const expectAsDrawn = async (d: Device, thread: string, drawn: string) => {
		const got: string[] = [];
		for (const b of imagesOf(d, thread))
			if (b.subarray(1, 4).toString() === "PNG")
				got.push(
					await pixels(d.page, `data:image/png;base64,${b.toString("base64")}`),
				);
		assert(
			got.length > 0 && got.every((x) => x === drawn),
			"agent 收到的图和屏幕上画的不一样",
		);
	};
	const expectReceived = async (d: Device, thread: string, allowed: Seen[]) => {
		const got = await received(d, thread);
		assert(
			got.every((s) => allowed.includes(s)) &&
				allowed.every((s) => got.includes(s)),
			`agent 收到的图片是 [${got.join(", ")}]，应当只有 [${allowed.join(", ")}]`,
		);
	};
	/** 以另一台设备的身份留下一份内容不同的旧草稿：成为冲突副本。 */
	const conflict = (d: Device, thread: string, state: string) =>
		d.api("PUT", draftUrl(thread), {
			baseRev: 0,
			text: "旧副本",
			state,
			device: "old-device",
		});

	/** 遮住这一处。 */
	const cover = (spot: Spot) => async (d: Device) => {
		const [x0, y0, x1, y1] = SPOTS[spot].at;
		await tool(d, "打码");
		await dragOn(d.page, [x0 - 0.03, y0 - 0.03], [x1 + 0.03, y1 + 0.03]);
	};
	/** 打开附件条上最后一张叫这个名字的图片的「查看」。 */
	const review = async (d: Device, name: string) => {
		await d.button(`查看 ${name} 为什么不发送`).last().click();
		const dialog = d.page.getByRole("dialog", { name: "这份图片先不发送" });
		await dialog.getByRole("img", { name: "要发送的这份" }).waitFor();
		return dialog;
	};
	const expectSpots = async (d: Device, thread: string, allowed: string[]) => {
		const got: string[] = [];
		for (const b of imagesOf(d, thread)) got.push(await lookSpots(d.page, b));
		assert(
			got.every((s) => allowed.includes(s)) &&
				allowed.every((s) => got.includes(s)),
			`agent 收到的图片还露着 [${got.map((s) => s || "无").join(", ")}]，应当是 [${allowed.map((s) => s || "无").join(", ")}]`,
		);
	};
	/** 草稿里这一份（从后数第一张）的附件 id。 */
	const lastId = async (d: Device, thread: string) => {
		const ids = idsOf((await draft(d, thread)).state);
		return ids.at(-1) ?? "";
	};
	const refused = async (d: Device, thread: string, id: string, why: string) =>
		assert((await sendIds(d, thread, [id])) === "attachment_withheld", why);
	/** 一张有三处内容的图，两台设备上都是原图。 */
	const spotsOnBoth = async (openDevice: () => Promise<Device>) => {
		const a = await openDevice();
		const thread = await a.newThread();
		await a.goto(`/t/${thread}`);
		await attachSpots(a);
		await synced(a, thread, [NAME]);
		await a.page.reload();
		await chip(a, NAME).waitFor();
		const b = await openDevice();
		await b.goto(`/t/${thread}`);
		await chip(b, NAME).waitFor();
		return { a, b, thread };
	};
	/** A 只遮 X、B 只遮 Y，都从原图开始。完成后两台的输入框里都是这两份。 */
	const splitRedactions = async (openDevice: () => Promise<Device>) => {
		const s = await spotsOnBoth(openDevice);
		await open(s.b, NAME);
		await annotate(s.a, NAME, cover("X"));
		await synced(s.a, s.thread, [COPY]);
		const x = await lastId(s.a, s.thread);
		await cover("Y")(s.b);
		await finish(s.b);
		await synced(s.b, s.thread, [COPY, COPY]);
		const y = await lastId(s.b, s.thread);
		assert(x !== y, "两份副本是同一个附件");
		for (const d of [s.a, s.b]) {
			await until(
				async () => (await strip(d).getByText(PARTIAL).count()) === 2,
				"两份都应标出缺了另一次打码",
			);
		}
		return { ...s, x, y };
	};
	const BOTH = COPY.replace(".png", "-annotated.png");

	/** 三处内容的图放进协调对话的草稿：协调对话走助手文件库。 */
	const seedLibrary = async (d: Device, thread: string) => {
		const file = await d.api<{ id: string }>(
			"POST",
			`/api/v1/assistant/files?name=${NAME}&threadId=${thread}`,
			Buffer.from(await drawSpots(d.page), "base64"),
		);
		const { rev } = await draft(d, thread);
		await d.api("PUT", draftUrl(thread), {
			baseRev: rev,
			device: "csp-probe",
			text: "",
			state: JSON.stringify({
				attachments: [
					{ key: `lib-${rev}`, name: NAME, size: 1, libraryFile: file },
				],
				tokens: [],
			}),
		});
	};
	/** A、B 各遮一处，两台的输入框里都标着「先不发送」。返回 B 上标着的张数。 */
	const heldOnBoth = async (
		openDevice: () => Promise<Device>,
		path: string,
	) => {
		const a = await openDevice();
		await a.goto(path);
		await chip(a, NAME).waitFor();
		const b = await openDevice();
		await b.goto(path);
		await chip(b, NAME).waitFor();
		await open(b, NAME);
		await annotate(a, NAME, cover("X"));
		await chip(a, COPY).first().waitFor();
		await cover("Y")(b);
		await finish(b);
		await until(
			async () => (await strip(b).getByText(PARTIAL).count()) > 0,
			"本机的副本没有标出缺了另一次打码",
		);
		// 另一台的副本随草稿过来之后再数
		await b.page.waitForTimeout(1_500);
		return { a, b, held: await strip(b).locator("li").count() };
	};
	const chips = (d: Device) => strip(d).locator("li").count();
	/** 发文字：没有发出的都留着、说明了，刷新与另一台设备上同样看得到；没送出去时整份还在。 */
	const keepsUnsent = async (
		{ a, b, held }: { a: Device; b: Device; held: number },
		path: string,
	) => {
		let prompts = 0;
		await b.page.routeWebSocket(/./, (ws) => {
			const server = ws.connectToServer();
			ws.onMessage((raw) => {
				const m = typeof raw === "string" ? JSON.parse(raw) : {};
				if (m.type === "cmd" && m.frame?.type === "prompt") prompts++;
				if (m.type === "cmd" && m.frame?.message?.includes("lost-"))
					ws.send(
						JSON.stringify({
							type: "res",
							threadId: m.threadId,
							id: m.id,
							response: {
								type: "response",
								id: m.id,
								command: m.frame.type,
								success: false,
								error: "probe",
							},
						}),
					);
				else server.send(raw);
			});
		});
		await b.page.reload();
		await strip(b).waitFor();
		await until(async () => (await chips(b)) === held, "刷新后少了图");
		await type(b, "lost-b");
		await submit(b);
		await b.page.getByRole("alert").first().waitFor();
		assert(
			(await box(b).inputValue()).endsWith("lost-b"),
			"没送出去，文字不见了",
		);
		assert((await chips(b)) === held, "没送出去，图变了");
		// 只删这几个字：图片占位删掉就等于移除那张图
		for (const _ of "lost-b") await box(b).press("Backspace");
		await type(b, "words-b");
		await submit(b);
		const left = b.page
			.getByRole("status")
			.filter({ hasText: "没有随消息发送" });
		await left.waitFor();
		assert((await left.textContent())?.includes(COPY), "没有说明是哪张");
		await b.page.getByText("words-b").first().waitFor();
		await until(async () => (await box(b).inputValue()) === "", "文字没有清掉");
		assert((await chips(b)) === held, "发出文字后，没发出的图少了或多了");
		// 只剩不能发的图：发不出空消息
		assert(
			await b.button(/^发送/).last().isDisabled(),
			"只有不能发的图时仍可点发送",
		);
		if (!b.touch) await box(b).press("Enter");
		await b.page.reload();
		await strip(b).waitFor();
		await until(async () => (await chips(b)) === held, "发完刷新后图不对");
		assert((await box(b).inputValue()) === "", "发出的文字又回来了");
		await until(
			async () =>
				(await chips(a)) === held && (await box(a).inputValue()) === "",
			"另一台设备上的草稿不对",
		);
		await a.goto(path);
		await strip(a).waitFor();
		await until(async () => (await chips(a)) === held, "另一台重开后图不对");
		assert(prompts === 2, `应当只提交两次，实际 ${prompts} 次`);
	};

	return [
		{
			name: "打码：没存上的草稿刷新后放回，里面的原图仍不可发送",
			async run(openDevice) {
				const { a, b, thread } = await spotsOnBoth(openDevice);
				const url = `**${draftUrl(thread)}`;
				await a.context.route(url, (r) =>
					r.request().method() === "PUT" ? r.abort() : r.fallback(),
				);
				await type(a, "offline-a");
				await annotate(b, NAME, cover("X"));
				await synced(b, thread, [COPY]);
				await a.context.unroute(url);
				await a.page.reload();
				const copies = a.page.getByTestId("composer-conflicts");
				await copies.getByText("offline-a").waitFor();
				await chip(a, COPY).waitFor();
				await a.button("替换当前").first().click();
				await chip(a, NAME).getByText(HELD).waitFor();
				await submit(a);
				await delivered(a, thread, "offline-a");
				await expectSpots(a, thread, []);
			},
		},
		{
			name: "打码：两台设备各遮一处，补遮并确认之后才发送",
			async run(openDevice) {
				const { a, b, thread, x, y } = await splitRedactions(openDevice);
				for (const id of [x, y])
					await refused(a, thread, id, "缺一处的副本没有被拒");
				await type(b, "partial-b");
				await submit(b);
				await delivered(b, thread, "partial-b");
				assert(imagesOf(a, thread).length === 0, "缺一处的副本发出去了");

				// B 在自己那份上补遮 X：默认按钮就是回去补遮，补完仍要确认
				await b.page.reload();
				await box(b).waitFor();
				await conflict(
					b,
					thread,
					JSON.stringify(await copyState(b, thread, y)),
				);
				await b.button("替换当前").first().click();
				await chip(b, COPY).getByText(PARTIAL).waitFor();
				const first = await review(b, COPY);
				assert(
					(await first.getByRole("img").count()) === 2,
					"没有并排显示两份",
				);
				const back = first.getByRole("button", { name: "返回补遮" });
				assert(
					await back.evaluate((el) => el === document.activeElement),
					"默认按钮不是「返回补遮」",
				);
				await back.click();
				await canvas(b).waitFor();
				await cover("X")(b);
				await finish(b);
				await synced(b, thread, [BOTH]);
				const both = await lastId(b, thread);
				await chip(b, BOTH).getByText(PARTIAL).waitFor();
				await refused(b, thread, both, "没有确认就能发送");
				const dialog = await review(b, BOTH);
				await dialog.getByRole("button", { name: CONFIRM }).click();
				await strip(b).getByText(PARTIAL).waitFor({ state: "detached" });
				await type(b, "both-b");
				await submit(b);
				await delivered(b, thread, "both-b");
				await expectSpots(a, thread, ["Z"]);
				for (const id of [x, y])
					await refused(a, thread, id, "确认一份把别的副本也放行了");
				await unrelatedStillSends(a, thread);
			},
		},
		{
			name: "打码：先不发送的图，发文字后留在输入框（线程）",
			async run(openDevice) {
				const seed = await openDevice();
				const thread = await seed.newThread();
				await seed.goto(`/t/${thread}`);
				await attachSpots(seed);
				await synced(seed, thread, [NAME]);
				const path = `/t/${thread}`;
				const s = await heldOnBoth(openDevice, path);
				await keepsUnsent(s, path);
				await delivered(s.b, thread, "words-b");
				await expectSpots(s.b, thread, []);
			},
		},
		{
			name: "打码：首页里打码的图，新建线程后发出的就是遮好的那份",
			async run(openDevice) {
				const d = await openDevice();
				await d.goto("/");
				await attachSpots(d);
				await open(d, NAME);
				await cover("X")(d);
				const drawn = await onScreen(d);
				await finish(d);
				await chip(d, COPY).waitFor();
				await type(d, "home-masked");
				await submit(d);
				await d.page.waitForURL(/\/t\//);
				await d.page.getByText("home-masked").first().waitFor();
				const sent = d.page.locator("main img").last();
				await sent.waitFor();
				const src = await sent.evaluate((i) => (i as HTMLImageElement).src);
				assert(
					(await pixels(d.page, src)) === drawn,
					"首条消息里的图和屏幕上画的不一样",
				);
			},
		},
		{
			name: "打码：先不发送的图，新建线程后留在首页",
			async run(openDevice) {
				const url = "/api/v1/composer/home-draft";
				const a = await openDevice();
				const { rev } = await a.api<Draft>("GET", url, undefined);
				await a.api("PUT", url, {
					baseRev: rev,
					device: "csp-probe",
					text: "",
					state: "",
				});
				await a.goto("/");
				await attach(a);
				await attach(a, GREEN, false);
				let shot = "";
				await until(async () => {
					const { state } = await a.api<Draft>("GET", url, undefined);
					const items = (state ? JSON.parse(state).attachments : []) as {
						name: string;
						attachment?: { id: string };
					}[];
					shot = items.find((i) => i.name === NAME)?.attachment?.id ?? "";
					return shot !== "" && items.length === 2;
				}, "首页草稿没有存上两张图");
				// 直接登记一次没画完的打码
				await a.api("POST", `${url}/withheld`, {
					refs: [shot],
					marks: [`w-probe-${shot}`],
					device: "csp-probe",
				});
				const b = await openDevice();
				await b.goto("/");
				for (const d of [a, b])
					await chip(d, NAME).getByText(UNFINISHED).waitFor();
				// 没建成：文字和两张图都在
				await b.context.route("**/api/v1/threads", (r) =>
					r.request().method() === "POST"
						? r.fulfill({
								status: 500,
								json: { code: "probe", message: "probe" },
							})
						: r.fallback(),
				);
				await type(b, "home-b");
				await submit(b);
				await b.page.getByRole("alert").first().waitFor();
				assert(
					(await box(b).inputValue()).includes("home-b"),
					"没建成，文字不见了",
				);
				assert((await chips(b)) === 2, "没建成，图变了");
				await b.context.unroute("**/api/v1/threads");
				await submit(b);
				await b.page.waitForURL(/\/t\//);
				await b.page.getByText("仍留在首页").first().waitFor();
				await b.page.getByText("home-b").first().waitFor();
				await b.page.getByText(GREEN).first().waitFor();
				assert(
					(await b.page.getByText(NAME, { exact: true }).count()) === 0,
					"打码的那张随首条消息发出了",
				);
				for (const d of [b, a]) {
					await d.goto("/");
					await chip(d, NAME).getByText(UNFINISHED).waitFor();
					assert((await chips(d)) === 1, "首页留下的图不对");
					assert(
						!(await box(d).inputValue()).includes("home-b"),
						"发出的文字还在首页",
					);
				}
				// 不留给后面的场景
				await strip(a)
					.getByRole("button", { name: `移除 ${NAME}` })
					.click();
				await until(async () => {
					const { state } = await a.api<Draft>("GET", url, undefined);
					return !state || JSON.parse(state).attachments.length === 0;
				}, "首页的图移除不掉");
			},
		},
		{
			name: "打码：先不发送的图，发文字后留在输入框（助手与 Space）",
			async run(openDevice, m) {
				const seed = await openDevice();
				const { thread } = await seed.api<{ thread: { id: string } }>(
					"POST",
					"/api/v1/assistant/conversations",
					{ prompt: "probe" },
				);
				for (const id of [thread.id, m.space]) {
					await seedLibrary(seed, id);
					await keepsUnsent(
						await heldOnBoth(openDevice, `/t/${id}`),
						`/t/${id}`,
					);
				}
			},
		},
		{
			name: "打码：确认框开着时另一台又遮了一处，旧确认与重放都不生效",
			async run(openDevice) {
				const { a, b, thread, y } = await splitRedactions(openDevice);
				const sent: string[] = [];
				await a.page.exposeFunction("probeSent", (body: string) => {
					sent.push(body);
				});
				// Playwright 读不到用 Request 对象发出的请求体，在页面里先留一份
				await a.page.addInitScript(() => {
					const real = window.fetch;
					window.fetch = async (input, init) => {
						if (
							input instanceof Request &&
							input.url.endsWith("/withheld/release")
						)
							await (
								window as unknown as {
									probeSent(body: string): Promise<void>;
								}
							).probeSent(await input.clone().text());
						return real(input, init);
					};
				});
				await a.page.reload();
				await chip(a, COPY).first().waitFor();
				// A 对着 X、Y 两份打开确认框
				const dialog = await review(a, COPY);
				/** 原样重放浏览器发过的第一次确认，返回状态码。 */
				const replay = async () => {
					const body = sent[0];
					assert(body, "没有抓到确认请求");
					const res = await a.context.request.post(
						`${a.m.url}${draftUrl(thread)}/withheld/release`,
						{
							headers: { Origin: a.m.url, "X-Oryn-CSRF": "1" },
							data: JSON.parse(body),
						},
					);
					return res.status();
				};
				// B 又从原图的分支上遮了 Z
				await b.page.reload();
				// 两份依次准备好、才各有标注按钮：只有一份时就点，补的是另一份
				await b.button(`编辑 ${COPY}`).nth(1).waitFor();
				// 草稿先扣着不存：A 的输入框换成 B 的版本时确认框会随那一份一起关掉
				const saves = await holdSaves(b, thread);
				await annotate(b, COPY, cover("Z"));
				await dialog.getByRole("button", { name: CONFIRM }).click();
				await dialog.getByText("刚才的确认没有生效").waitFor();
				await until(
					async () => (await dialog.getByRole("img").count()) >= 3,
					"没有换成最新情况",
				);
				for (let i = 0; i < 2; i++) await expect409(replay, "重放的旧确认");
				await refused(a, thread, y, "旧确认放行了缺 Z 的副本");
				assert(imagesOf(a, thread).length === 0, "旧确认之后有图发出去了");

				// 看过最新情况再确认：这一份如实发出，之后 B 再打码、重放这次确认都不放行
				sent.length = 0;
				await dialog.getByRole("button", { name: CONFIRM }).click();
				await dialog.waitFor({ state: "detached" });
				assert((await replay()) === 200, "重放已经生效的确认应当没有变化");
				await saves.release("B 没有保存草稿");
				await synced(b, thread, [COPY, BOTH]);
				await chip(b, BOTH).waitFor();
				await annotate(b, BOTH, cover("X"));
				await expect409(replay, "后来又打码之后重放的确认");
				await refused(a, thread, y, "后来的打码没有让它重新不可发送");

				// B 那份三处都遮了，只缺 A 的那一次：确认后 agent 收到的一处都不露
				const last = BOTH.replace(".png", "-annotated.png");
				const final = await review(b, last);
				await final.getByRole("button", { name: CONFIRM }).click();
				await final.waitFor({ state: "detached" });
				await type(b, "all-b");
				await submit(b);
				await delivered(b, thread, "all-b");
				await expectSpots(a, thread, [""]);
				await unrelatedStillSends(a, thread);
			},
		},
		{
			name: "打码：同一台设备连着补遮三次，不用确认",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attachSpots(a);
				let name = NAME;
				for (const spot of ["X", "Y", "Z"] as const) {
					await annotate(a, name, cover(spot));
					name = name.replace(".png", "-annotated.png");
					await chip(a, name).waitFor();
					assert(
						(await strip(a)
							.getByRole("button", { name: /^查看 / })
							.count()) === 0,
						`遮 ${spot} 之后要求确认`,
					);
				}
				await type(a, "thrice-a");
				await submit(a);
				await delivered(a, thread, "thrice-a");
				await expectSpots(a, thread, [""]);
			},
		},
		{
			name: "打码：第一份还在 agent 的排队区里时又遮了一处，撤回那张图",
			async run(openDevice) {
				const { a, b, thread } = await spotsOnBoth(openDevice);
				const old = (await draft(a, thread)).state;
				await annotate(a, NAME, cover("X"));
				await synced(a, thread, [COPY]);
				const x = await lastId(a, thread);
				// 假 agent 见到 ask 就停下等选择：之后发的消息排在它的队列里
				await a.api("POST", `/api/v1/threads/${thread}/messages`, {
					message: "ask first",
					key: crypto.randomUUID(),
				});
				const choice = a.button("alpha");
				await choice.waitFor();
				await type(a, "queued-a");
				await a.button("引导").last().click();
				const copies = () =>
					filesUnder(join(a.m.home, ".oryn", "attachments", thread)).filter(
						(f) => f.includes(x),
					).length;
				await until(() => copies() > 0, "第一份没有投递到 orb");
				await until(
					async () => (await draft(a, thread)).state === "",
					"发出后草稿没有清空",
				);

				await b.page.reload();
				await box(b).waitFor();
				await conflict(b, thread, old);
				await b.button("替换当前").first().click();
				await chip(b, NAME).waitFor();
				await annotate(b, NAME, cover("Y"));
				await until(() => copies() === 0, "orb 里还留着第一份");
				await choice.click();
				await delivered(a, thread, "queued-a");
				assert(
					heard(a, thread, "没有包含这张图的全部打码"),
					"消息里没有说明少了哪张图",
				);
				assert(imagesOf(a, thread).length === 0, "agent 收到了第一份");
				await refused(a, thread, x, "撤回之后又能直接发第一份");
				await unrelatedStillSends(a, thread);
			},
		},
		{
			name: "打码：画到一半放弃、刷新后放弃、刷新后补完",
			async run(openDevice) {
				const a = await openDevice();
				const start = async () => {
					const thread = await a.newThread();
					await a.goto(`/t/${thread}`);
					await attachSpots(a);
					await annotate(a, NAME, cover("X"));
					await synced(a, thread, [COPY]);
					await open(a, COPY);
					await cover("Y")(a);
					const id = await lastId(a, thread);
					await until(
						async () =>
							(await sendIds(a, thread, [id])) === "attachment_withheld",
						"画着打码的图没有被拒",
					);
					return thread;
				};
				const send = async (thread: string, text: string, seen: string) => {
					await type(a, text);
					await submit(a);
					await delivered(a, thread, text);
					await expectSpots(a, thread, [seen]);
				};

				const quit = await start();
				await a.page
					.getByRole("dialog")
					.getByRole("button", { name: "取消" })
					.click();
				await a.button("放弃打码，保留原图").click();
				await strip(a)
					.getByText(/先不发送/)
					.waitFor({ state: "detached" });
				await send(quit, "quit-a", "YZ");

				const left = await start();
				await a.page.reload();
				await chip(a, COPY).getByText(UNFINISHED).waitFor();
				const dialog = await review(a, COPY);
				await dialog.getByRole("button", { name: "放弃这次打码" }).click();
				await dialog.waitFor({ state: "detached" });
				await send(left, "left-a", "YZ");

				const redo = await start();
				await a.page.reload();
				await chip(a, COPY).getByText(UNFINISHED).waitFor();
				await annotate(a, COPY, cover("Y"));
				await strip(a)
					.getByText(/先不发送/)
					.waitFor({ state: "detached" });
				await send(redo, "redo-a", "Z");
			},
		},
		{
			name: "打码：另一台遮第二处的同时发送第一份",
			async run(openDevice) {
				const { a, b, thread } = await spotsOnBoth(openDevice);
				await open(b, NAME);
				await annotate(a, NAME, cover("X"));
				await synced(a, thread, [COPY]);
				const x = await lastId(a, thread);
				await type(a, "race-a");
				await Promise.all([submit(a), cover("Y")(b)]);
				await finish(b);
				await delivered(a, thread, "race-a").catch(() => undefined);
				// 先受理并交出的那一份只可能是遮了 X 的；B 的打码登记之后再也发不出去
				const before = imagesOf(a, thread).length;
				if (before > 0) await expectSpots(a, thread, ["YZ"]);
				await refused(a, thread, x, "B 打码之后第一份仍能发送");
				assert(imagesOf(a, thread).length === before, "打码之后又收到了图片");
				await unrelatedStillSends(a, thread);
			},
		},
		{
			name: "打码：另一台设备的草稿与冲突副本里的旧原图",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await synced(a, thread, [NAME]);
				await a.page.reload();
				await chip(a, NAME).waitFor();

				const b = await openDevice();
				await b.goto(`/t/${thread}`);
				await chip(b, NAME).waitFor();
				await b.context.setOffline(true);
				await type(b, "stale-b");

				// 旧草稿里还有一张无关的图
				await attach(a, GREEN, false);
				await synced(a, thread, [NAME, GREEN]);
				const old = (await draft(a, thread)).state;

				await annotate(a, NAME, arrow);
				await annotate(a, COPY, redact);
				await type(a, "redacted-a");
				await submit(a);
				await delivered(a, thread, "redacted-a");
				await expectReceived(a, thread, ["redacted", "plain"]);

				// B 联网后直接发：先收到记录就只发出文字，否则被服务端拒绝、标出原图
				await b.context.setOffline(false);
				await submit(b);
				await until(
					async () =>
						heard(b, thread, "stale-b") ||
						(await chip(b, NAME).getByText(HELD).isVisible()),
					"B 既没有发出文字，也没有标出原图",
				);
				await expectReceived(a, thread, ["redacted", "plain"]);
				assert(
					(await sendIds(b, thread, idsOf(old))) === "attachment_withheld",
					"服务端没有拒绝原图",
				);

				// A 用冲突副本替换当前再发
				await a.page.reload();
				await box(a).waitFor();
				await conflict(a, thread, old);
				await a.button("替换当前").first().click();
				await chip(a, NAME).getByText(HELD).waitFor();
				const plain = await countOf(a, thread, "plain");
				await type(a, " replaced-a");
				await submit(a);
				await delivered(a, thread, "replaced-a");
				await expectReceived(a, thread, ["redacted", "plain"]);
				assert(
					(await countOf(a, thread, "plain")) > plain,
					"一起放回来的无关图没有发出去",
				);
			},
		},
		{
			name: "打码：完成时草稿换成了另一台画了箭头的版本",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await synced(a, thread, [NAME]);
				await a.page.reload();
				await chip(a, NAME).waitFor();
				const b = await openDevice();
				await b.goto(`/t/${thread}`);
				await chip(b, NAME).waitFor();

				// A 的保存先扣着：打开标注层之后才放行，被服务端拒绝，输入框在标注层后面换成 B 的版本
				await a.context.setOffline(true);
				await type(a, "offline-a");
				await annotate(b, NAME, arrow);
				await synced(b, thread, [COPY]);
				const saves = await holdSaves(a, thread);
				const net = await goOnline(a);
				await open(a, NAME);
				await redact(a);
				await saves.release("A 没有保存草稿");
				await chip(a, COPY).waitFor({ state: "attached" });
				await finish(a);

				// 打码副本在输入框里、会发送；B 的箭头副本标出、不发送；提示与实际一致
				await a.page.getByText("打码副本加在了最后").waitFor();
				assert((await chip(a, COPY).count()) === 2, "输入框里没有打码副本");
				await chip(a, COPY).first().getByText(HELD).waitFor();
				await type(a, " final-a");
				await net.connected;
				await submit(a);
				await delivered(a, thread, "final-a");
				await expectReceived(a, thread, ["redacted"]);
				await type(b, "arrow-b");
				await submit(b);
				await expectReceived(a, thread, ["redacted"]);
			},
		},
		{
			name: "打码：原图→裁剪→箭头→打码，逐层的旧版本",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await attach(a, GREEN, false);
				const layers: string[] = [];
				let name = NAME;
				for (const op of [crop, arrow, redact]) {
					await synced(a, thread, [name, GREEN]);
					layers.push((await draft(a, thread)).state);
					// 刷新后条目来自草稿，替换时不会删掉上传，旧版本一直都在
					await a.page.reload();
					await chip(a, name).waitFor();
					await annotate(a, name, op);
					name = name.replace(".png", "-annotated.png");
				}
				await type(a, "layers-a");
				await submit(a);
				await delivered(a, thread, "layers-a");
				for (const [i, state] of layers.entries()) {
					const code = await sendIds(a, thread, idsOf(state));
					assert(
						code === "attachment_withheld",
						`第 ${i + 1} 层没有被拒：${code || "发出去了"}`,
					);
				}
				await expectReceived(a, thread, ["redacted", "plain"]);
			},
		},
		{
			name: "打码：两台设备各自标注，先打码后同步，再恢复其中一张",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await synced(a, thread, [NAME]);
				await a.page.reload();
				await chip(a, NAME).waitFor();
				const old = (await draft(a, thread)).state;
				const b = await openDevice();
				await b.goto(`/t/${thread}`);
				await chip(b, NAME).waitFor();
				await open(b, NAME);
				await b.context.setOffline(true);
				await arrow(b);

				// A 裁剪出自己的副本，再给它打码、发出；B 什么都没收到
				await annotate(a, NAME, crop);
				await open(a, COPY);
				await redact(a);
				const drawn = await onScreen(a);
				await finish(a);
				await type(a, "first-a");
				await submit(a);
				await delivered(a, thread, "first-a");

				// B 断网点「完成」：停下来说明，联网后再点；副本从一开始就不能发送
				await done(b);
				await b.page.getByText("没能保存图片的来源").waitFor();
				const net = await goOnline(b);
				await finish(b);
				await chip(b, COPY).getByText(HELD).waitFor();
				await synced(b, thread, [COPY]);
				const late = (await draft(b, thread)).state;
				assert(
					(await sendIds(b, thread, idsOf(late))) === "attachment_withheld",
					"后同步的副本没有被拒",
				);
				await expectReceived(a, thread, ["redacted"]);
				await expectAsDrawn(a, thread, drawn);

				// 恢复 B 的这一张：先看大图再确认；只有它能发，原图仍不能
				const dialog = await review(b, COPY);
				await dialog.getByRole("button", { name: CONFIRM }).click();
				await strip(b).getByText(HELD).waitFor({ state: "detached" });
				assert(
					(await sendIds(b, thread, idsOf(old))) === "attachment_withheld",
					"恢复一张把原图也放行了",
				);
				await type(b, "restored-b");
				await net.connected;
				await submit(b);
				await delivered(b, thread, "restored-b");
				await expectReceived(a, thread, ["redacted", "secret"]);
				await unrelatedStillSends(a, thread);
			},
		},
		{
			name: "打码：没连上时点发送，连上后自动发出，只发一次",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await synced(a, thread, [NAME]);
				const old = (await draft(a, thread)).state;
				await annotate(a, NAME, redact);
				await synced(a, thread, [COPY]);
				await type(a, "while-offline");

				// 网络通了，但一直取不到连接票据：页面停在还没重连的状态
				const ticket = "**/api/v1/ws-ticket";
				await a.context.route(ticket, (r) => r.abort());
				await a.context.setOffline(true);
				await a.context.setOffline(false);
				await submit(a);
				await a.page.getByText("恢复连接后发送").first().waitFor();
				assert((await box(a).inputValue()) === "", "等着发的还留在输入框里");
				assert(!heard(a, thread, "while-offline"), "没连上，消息却发出去了");
				await a.context.unroute(ticket);
				await delivered(a, thread, "while-offline");
				const users = filesUnder(join(a.m.home, ".oryn", "threads", thread))
					.filter((f) => f.endsWith(".jsonl"))
					.flatMap((f) => readFileSync(f, "utf8").split("\n"))
					.filter(
						(l) => l.includes('"role":"user"') && l.includes("while-offline"),
					);
				assert(users.length === 1, `agent 收到了 ${users.length} 次`);
				await expectReceived(a, thread, ["redacted"]);
				assert(
					(await sendIds(a, thread, idsOf(old))) === "attachment_withheld",
					"断线后原图被放行了",
				);
			},
		},
		{
			name: "打码：受理之后、交给 agent 之前才打码，只少那一张",
			async run(openDevice) {
				const a = await openDevice();
				await a.goto("/");
				await box(a).waitFor();
				const up = async (name: string, secret: boolean) => {
					const body = await draw(a.page, secret);
					const { id } = await a.api<{ id: string }>(
						"POST",
						`/api/v1/attachments?name=${name}`,
						body,
					);
					const image = {
						type: "image",
						mimeType: "image/png",
						data: body.toString("base64"),
						orynRef: id,
					};
					return { id, image };
				};
				const shot = await up(NAME, true);
				const green = await up("green.png", false);
				// 新 orb 起来之前消息一直等着：受理后马上登记
				const { thread } = await a.api<{ thread: { id: string } }>(
					"POST",
					"/api/v1/threads",
					{
						prompt: "accepted-first",
						images: [shot.image, green.image],
						attachments: [shot.id, green.id],
						executor: { kind: "new_orb", provider: "local", type: "small" },
					},
				);
				await a.api("POST", `${draftUrl(thread.id)}/withheld`, {
					refs: [shot.id],
					marks: ["w-late"],
					device: "probe",
				});
				await a.goto(`/t/${thread.id}`);
				const main = a.page.getByRole("main");
				await main.getByText("没有随这条消息发送").first().waitFor();
				await main.getByText(NAME).first().waitFor();
				// 新 orb 的家目录与探针的那台并列：找到这条线程自己的那一个
				const homes = join(a.m.home, "..", "..");
				const files = filesUnder(homes).filter((f) => f.includes(thread.id));
				const seen: Seen[] = [];
				for (const f of files) {
					if (/\.(png|jpe?g|webp)$/.test(f))
						seen.push(await look(a.page, readFileSync(f)));
					if (f.endsWith(".jsonl"))
						for (const m of readFileSync(f, "utf8").matchAll(
							/"data":"([A-Za-z0-9+/=]{40,})"/g,
						))
							seen.push(await look(a.page, Buffer.from(m[1] ?? "", "base64")));
				}
				assert(
					seen.length >= 2 && seen.every((s) => s === "plain"),
					`agent 收到的图片是 [${seen.join(", ")}]，应当只有无关的那张`,
				);
			},
		},
		{
			name: "打码：断网与保存失败时停下，不影响无关的图片",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await attach(a, "green.png", false);
				await a.context.setOffline(true);
				await open(a, NAME);
				await redact(a);
				await done(a);
				await a.page.getByText("没能保存图片的来源").waitFor();
				const net = await goOnline(a);
				const derive = "**/composer-draft/derivations";
				await a.context.route(derive, (r) => r.fulfill({ status: 500 }));
				await done(a);
				await a.page.getByText("没能保存图片的来源").waitFor();
				assert(await canvas(a).isVisible(), "没存上却关掉了标注层");
				await chip(a, NAME).waitFor({ state: "attached" });
				await a.context.unroute(derive);
				await finish(a);
				await type(a, "after-failure");
				await net.connected;
				await submit(a);
				await delivered(a, thread, "after-failure");
				await expectReceived(a, thread, ["redacted", "plain"]);
			},
		},
		{
			name: "打码：发出去的图不能再打码；箭头副本放进输入框后，打码前后说明历史里仍有原图",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await synced(a, thread, [NAME]);
				await type(a, "first");
				await submit(a);
				await delivered(a, thread, "first");
				// 消息里的大图（不是下面的附件小图）
				await a.button("打开图片 1").first().click();
				await a.button("编辑副本").click();
				await canvas(a).waitFor();
				await a.button("原图会怎样").click();
				await a.page.getByTestId("annotator-no-redact").waitFor();
				assert(
					(await a.page
						.getByRole("toolbar", { name: "编辑工具" })
						.getByRole("button", { name: "打码" })
						.count()) === 0,
					"已经发出的图上还有「打码」",
				);
				await arrow(a);
				await finish(a);
				const copy = "图片 1-annotated.png";
				await synced(a, thread, [copy]);
				const secret = await countOf(a, thread, "secret");

				await open(a, copy);
				await a.page
					.getByTestId("annotator-history")
					.getByText(IN_HISTORY)
					.waitFor();
				await redact(a);
				await finish(a);
				const after = a.page.getByTestId("redacted-history");
				await after.getByText(IN_HISTORY).waitFor();
				await a.page.getByTestId("redacted-scope").waitFor();
				await synced(a, thread, ["图片 1-annotated-annotated.png"]);
				await a.page.reload();
				await after.getByText(IN_HISTORY).waitFor();
				await type(a, "second");
				await submit(a);
				await delivered(a, thread, "second");
				assert(
					(await countOf(a, thread, "secret")) <= secret,
					"没遮的图又送到了 agent",
				);
				assert(
					(await countOf(a, thread, "redacted")) > 0,
					"打码副本没有发出去",
				);
			},
		},
		{
			name: "打码：一条消息多张图，「回到这里编辑」后打码一张再发",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await attach(a, "cat.png", false);
				await attach(a, "dog.png", false);
				await synced(a, thread, [NAME, "cat.png", "dog.png"]);
				await type(a, "several");
				await submit(a);
				await delivered(a, thread, "several");
				const secret = await countOf(a, thread, "secret");
				const plain = await countOf(a, thread, "plain");

				const row = a.page
					.locator('[class*="group/msg"]')
					.filter({ hasText: "several" })
					.first();
				// 假 agent 把附件说明原样复述，回复比一屏长：先像主人那样往上翻，转录才不再跟到底部
				await a.page.getByTestId("transcript").hover();
				await a.page.mouse.wheel(0, -200);
				await row.scrollIntoViewIfNeeded();
				if (!a.touch) await row.hover();
				await row.getByRole("button", { name: "消息操作" }).first().click();
				// 电脑上是下拉菜单的一项，手机上是操作面板里的按钮
				await a.page
					.getByRole("menuitem", { name: "回到这里编辑" })
					.or(a.page.getByRole("button", { name: "回到这里编辑" }))
					.click();
				await synced(a, thread, [NAME, "cat.png", "dog.png"]);
				await open(a, NAME);
				await a.page
					.getByTestId("annotator-history")
					.getByText(IN_HISTORY)
					.waitFor();
				await redact(a);
				await finish(a);
				await synced(a, thread, [COPY, "cat.png", "dog.png"]);
				await a.page.reload();
				await chip(a, COPY).waitFor();
				await a.page
					.getByTestId("redacted-history")
					.getByText(IN_HISTORY)
					.waitFor();
				await type(a, " edited");
				await submit(a);
				await delivered(a, thread, " edited");
				assert(
					(await countOf(a, thread, "secret")) <= secret,
					"没遮的原图又送到了 agent",
				);
				assert(
					(await countOf(a, thread, "plain")) === plain + 2,
					"无关的图没有都送到",
				);
				assert((await countOf(a, thread, "redacted")) > 0, "打码副本没有送到");
			},
		},
		{
			name: "打码：同一条里两张一样的图只遮一张，另一张也不发，看过后可以恢复",
			async run(openDevice) {
				const a = await openDevice();
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await attach(a, "same.png");
				await attach(a, "cat.png", false);
				await annotate(a, NAME, redact);
				await synced(a, thread, [COPY, "same.png", "cat.png"]);
				const [, same = ""] = idsOf(lastDraft.get(thread) ?? "");
				await chip(a, "same.png").getByText(HELD).waitFor();
				await refused(a, thread, same, "内容相同的那张还能发送");
				await type(a, "twins");
				await submit(a);
				await delivered(a, thread, "twins");
				await expectReceived(a, thread, ["redacted", "plain"]);

				// 没发出的那张留在输入框、刷新后还在；恢复后只再发它，别的不重复
				await chip(a, "same.png").getByText(HELD).waitFor();
				assert((await chips(a)) === 1, "应当只留下没发出的那一张");
				await synced(a, thread, ["same.png"]);
				await a.page.reload();
				await chip(a, "same.png").getByText(HELD).waitFor();
				const dialog = await review(a, "same.png");
				await dialog.getByRole("button", { name: CONFIRM }).click();
				await strip(a).getByText(HELD).waitFor({ state: "detached" });
				await type(a, "twin-left");
				await submit(a);
				await delivered(a, thread, "twin-left");
				await expectReceived(a, thread, ["redacted", "plain", "secret"]);
			},
		},
		{
			name: "打码：只画箭头、别的线程里的同名图照常发送",
			async run(openDevice) {
				const a = await openDevice();
				const first = await a.newThread();
				await a.goto(`/t/${first}`);
				await attach(a);
				await annotate(a, NAME, redact);
				const thread = await a.newThread();
				await a.goto(`/t/${thread}`);
				await attach(a);
				await annotate(a, NAME, arrow);
				await attach(a, NAME);
				await type(a, "plain-a");
				await submit(a);
				await delivered(a, thread, "plain-a");
				await expectReceived(a, thread, ["secret"]);
				const images = await received(a, thread);
				assert(images.length === 4, `应收到两张图各两份：${images.length}`);
			},
		},
	];
}
