/**
 * 打码保护（T28）在真实控制面上的双设备用例，由 `web-csp-probe.ts` 跑。原图左上角有一块品红色当作要遮住的内容；
 * 判断只看 agent 实际收到的图片像素——会话文件里的内联图片，加上投递到 orb 磁盘上的附件——不看附件 id，也不看界面。
 */
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Page, Route } from "playwright-core";
import type { Device, Scenario } from "./web-csp-probe";

type Point = readonly [number, number];

interface Kit {
	dragOn(page: Page, from: Point, to: Point): Promise<void>;
}

function assert(ok: unknown, why: string): asserts ok {
	if (!ok) throw new Error(why);
}

const NAME = "shot.png";
const COPY = "shot-annotated.png";
const HELD = "没有打码，不会发送";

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

/** agent 到现在为止收到的全部图片。 */
async function received(d: Device, thread: string): Promise<Seen[]> {
	const images: Buffer[] = [];
	for (const file of filesUnder(join(d.m.home, ".oryn", "threads", thread)))
		if (file.endsWith(".jsonl"))
			for (const m of readFileSync(file, "utf8").matchAll(
				/"data":"([A-Za-z0-9+/=]{40,})"/g,
			))
				images.push(Buffer.from(m[1] ?? "", "base64"));
	for (const file of filesUnder(join(d.m.home, ".oryn", "attachments", thread)))
		if (/\.(png|jpe?g|webp)$/.test(file)) images.push(readFileSync(file));
	const out: Seen[] = [];
	for (const b of images) out.push(await look(d.page, b));
	return out;
}

/** agent 收到的用户消息里有没有这段文字。 */
function heard(d: Device, thread: string, text: string): boolean {
	return filesUnder(join(d.m.home, ".oryn", "threads", thread)).some(
		(f) => f.endsWith(".jsonl") && readFileSync(f, "utf8").includes(text),
	);
}

async function until(ok: () => boolean | Promise<boolean>, why: string) {
	for (let i = 0; i < 100; i++) {
		if (await ok()) return;
		await Bun.sleep(150);
	}
	throw new Error(why);
}

const strip = (d: Device) => d.page.getByTestId("attachment-strip");
const chip = (d: Device, name: string) =>
	strip(d).locator(`li[title="${name}"]`);
const box = (d: Device) => d.page.locator("textarea").first();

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
	state: string;
	conflicts: { id: string }[];
}
const draftUrl = (thread: string) => `/api/v1/threads/${thread}/composer-draft`;
const draft = (d: Device, thread: string) =>
	d.api<Draft>("GET", draftUrl(thread), undefined);

/** 等服务端的主草稿里正好有这几张上传好的图片（按文件名）。 */
async function synced(d: Device, thread: string, names: string[]) {
	await until(
		async () => {
			const { state } = await draft(d, thread);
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
async function delivered(d: Device, thread: string, text: string) {
	await until(() => heard(d, thread, text), `agent 没有收到「${text}」`);
	const choice = d.button("alpha");
	await choice.waitFor({ timeout: 3_000 }).then(
		() => choice.click(),
		() => undefined,
	);
}

export function redactionScenarios({ dragOn }: Kit): Scenario[] {
	const tool = (d: Device, name: string) =>
		d.page
			.getByRole("toolbar", { name: "标注工具" })
			.getByRole("button", { name })
			.click();
	const canvas = (d: Device) => d.page.getByTestId("annotator-canvas");
	const open = async (d: Device, name: string) => {
		await d.button(`标注 ${name}`).last().click();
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
		await strip(d).locator('li:not([data-status="done"])').waitFor({
			state: "detached",
		});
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

	return [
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
				const old = (await draft(a, thread)).state;

				const b = await openDevice();
				await b.goto(`/t/${thread}`);
				await chip(b, NAME).waitFor();
				await b.context.setOffline(true);
				await type(b, "stale-b");

				await annotate(a, NAME, arrow);
				await annotate(a, COPY, redact);
				await type(a, "redacted-a");
				await submit(a);
				await delivered(a, thread, "redacted-a");
				await expectReceived(a, thread, ["redacted"]);

				// B 联网后直接发：先收到记录就只发出文字，否则被服务端拒绝、标出原图
				await b.context.setOffline(false);
				await submit(b);
				await until(
					async () =>
						heard(b, thread, "stale-b") ||
						(await chip(b, NAME).getByText(HELD).isVisible()),
					"B 既没有发出文字，也没有标出原图",
				);
				await expectReceived(a, thread, ["redacted"]);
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
				await type(a, " replaced-a");
				await submit(a);
				await delivered(a, thread, "replaced-a");
				await expectReceived(a, thread, ["redacted"]);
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
				const held: Route[] = [];
				const put = `**${draftUrl(thread)}`;
				await a.context.route(put, (r) =>
					r.request().method() === "PUT" ? void held.push(r) : r.fallback(),
				);
				await a.context.setOffline(false);
				await open(a, NAME);
				await redact(a);
				await until(() => held.length > 0, "A 没有保存草稿");
				for (const r of held.splice(0)) await r.continue();
				await a.context.unroute(put);
				await chip(a, COPY).waitFor({ state: "attached" });
				await finish(a);

				// 打码副本在输入框里、会发送；B 的箭头副本标出、不发送；提示与实际一致
				await a.page.getByText("打码副本加在了最后").waitFor();
				assert((await chip(a, COPY).count()) === 2, "输入框里没有打码副本");
				await chip(a, COPY).first().getByText(HELD).waitFor();
				await type(a, " final-a");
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
				const layers: string[] = [];
				let name = NAME;
				for (const op of [crop, arrow, redact]) {
					await synced(a, thread, [name]);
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
				await expectReceived(a, thread, ["redacted"]);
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
				await annotate(a, COPY, redact);
				await type(a, "first-a");
				await submit(a);
				await delivered(a, thread, "first-a");

				// B 断网点「完成」：停下来说明，联网后再点；副本从一开始就不能发送
				await done(b);
				await b.page.getByText("没能保存图片的来源").waitFor();
				await b.context.setOffline(false);
				await finish(b);
				await chip(b, COPY).getByText(HELD).waitFor();
				await synced(b, thread, [COPY]);
				const late = (await draft(b, thread)).state;
				assert(
					(await sendIds(b, thread, idsOf(late))) === "attachment_withheld",
					"后同步的副本没有被拒",
				);
				await expectReceived(a, thread, ["redacted"]);

				// 恢复 B 的这一张：先看大图再确认；只有它能发，原图仍不能
				await b.button(`恢复发送 ${COPY}`).click();
				const dialog = b.page.getByRole("dialog", {
					name: "恢复发送这张图片？",
				});
				await dialog.getByRole("img", { name: COPY }).waitFor();
				await dialog.getByRole("button", { name: "恢复这一张" }).click();
				await strip(b).getByText(HELD).waitFor({ state: "detached" });
				assert(
					(await sendIds(b, thread, idsOf(old))) === "attachment_withheld",
					"恢复一张把原图也放行了",
				);
				await type(b, "restored-b");
				await submit(b);
				await delivered(b, thread, "restored-b");
				await expectReceived(a, thread, ["redacted", "secret"]);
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
				await a.context.setOffline(false);
				const derive = "**/composer-draft/derivations";
				await a.context.route(derive, (r) => r.fulfill({ status: 500 }));
				await done(a);
				await a.page.getByText("没能保存图片的来源").waitFor();
				assert(await canvas(a).isVisible(), "没存上却关掉了标注层");
				await chip(a, NAME).waitFor({ state: "attached" });
				await a.context.unroute(derive);
				await finish(a);
				await type(a, "after-failure");
				await submit(a);
				await delivered(a, thread, "after-failure");
				await expectReceived(a, thread, ["redacted", "plain"]);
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
