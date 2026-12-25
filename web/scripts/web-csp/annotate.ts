/** 图片标注（T28）：各种来源的图片都能打开标注，输入框里的裁剪、箭头、打码后发出去的就是打过码的那份。 */
import type { Page } from "playwright-core";
import {
	assert,
	type Device,
	pixels,
	type Scenario,
	samplePng,
} from "./device.ts";

/** 在标注画布上按比例坐标拖一下。 */
export async function dragOn(
	page: Page,
	from: readonly [number, number],
	to: readonly [number, number],
) {
	const canvas = page.getByTestId("annotator-canvas");
	await canvas.scrollIntoViewIfNeeded();
	// 标注层打开时有缩放动画：动画停下之前量的位置会偏几个像素，从角上起笔就遮不到边
	await canvas.evaluate((c) =>
		Promise.allSettled(
			(c.closest("[role=dialog]")?.getAnimations() ?? []).map(
				(a) => a.finished,
			),
		),
	);
	const box = await canvas.boundingBox();
	assert(box, "标注画布没有显示");
	const at = (p: readonly [number, number]) =>
		[box.x + p[0] * box.width, box.y + p[1] * box.height] as const;
	const touch = await page.evaluate(() => navigator.maxTouchPoints > 0);
	if (!touch) {
		await page.mouse.move(...at(from));
		await page.mouse.down();
		await page.mouse.move(...at(to), { steps: 4 });
		await page.mouse.up();
		return;
	}
	const kinds = page.evaluate(
		() =>
			new Promise<string>((done) =>
				addEventListener("pointerdown", (e) => done(e.pointerType), {
					once: true,
					capture: true,
				}),
			),
	);
	const cdp = await page.context().newCDPSession(page);
	const points = [0, 0.25, 0.5, 0.75, 1].map((f) => {
		const [x, y] = at([
			from[0] + (to[0] - from[0]) * f,
			from[1] + (to[1] - from[1]) * f,
		]);
		return { x, y };
	});
	for (const [i, p] of points.entries())
		await cdp.send("Input.dispatchTouchEvent", {
			type: i === 0 ? "touchStart" : "touchMove",
			touchPoints: [p],
		});
	await cdp.send("Input.dispatchTouchEvent", {
		type: "touchEnd",
		touchPoints: [],
	});
	await cdp.detach();
	assert((await kinds) === "touch", "拖画没有走触摸事件");
}

const NAME = "shot.png";
const COPY = "shot-annotated.png";

async function attachImage(d: Device) {
	const input = d.page.getByTestId("attach-file-input").first();
	await input.waitFor({ state: "attached" });
	await input.setInputFiles({
		name: NAME,
		mimeType: "image/png",
		buffer: await samplePng(d.page, 400, 300),
	});
	await d.button(`标注 ${NAME}`).waitFor();
}

/** 等上传好的附件随草稿同步到服务端：刷新的页面与另一台设备从那里取。 */
async function draftSynced(d: Device, thread: string) {
	const url = `${d.m.url}/api/v1/threads/${thread}/composer-draft`;
	for (let i = 0; i < 75; i++) {
		const text = await (await d.context.request.get(url)).text();
		if (/"attachment\\?":/.test(text)) return;
		await Bun.sleep(200);
	}
	throw new Error("附件没有随草稿同步到服务端");
}

/** 裁掉四周一成、画箭头、把左上四分之一打码，点「完成」；`masks` 为假时是输入框以外的图，没有打码。 */
async function annotate(d: Device, masks = true) {
	const canvas = d.page.getByTestId("annotator-canvas");
	const alert = d.page.getByRole("dialog").getByRole("alert");
	await canvas.or(alert).first().waitFor();
	if (await alert.isVisible())
		throw new Error(`标注没有打开：${await alert.textContent()}`);
	const tool = (name: string) =>
		d.page
			.getByRole("toolbar", { name: "标注工具" })
			.getByRole("button", { name })
			.click();
	await tool("裁剪");
	await dragOn(d.page, [0.1, 0.1], [0.9, 0.9]);
	await tool("箭头");
	await dragOn(d.page, [0.6, 0.9], [0.9, 0.6]);
	if (masks) {
		await tool("打码");
		await dragOn(d.page, [0, 0], [0.5, 0.5]);
	}
	await d.page
		.getByRole("dialog")
		.getByRole("button", { name: "完成" })
		.click();
	await canvas.waitFor({ state: "detached" });
}

async function closeAnnotator(d: Device) {
	await d.page
		.getByRole("dialog")
		.getByRole("button", { name: "取消" })
		.click();
}

/** 发送，返回浏览器真正发给服务端的那一帧。 */
async function send(d: Device, text: string): Promise<string> {
	const sent = Promise.withResolvers<string>();
	const cdp = await d.context.newCDPSession(d.page);
	await cdp.send("Network.enable");
	cdp.on("Network.webSocketFrameSent", (e) => {
		if (e.response.payloadData.includes(text))
			sent.resolve(e.response.payloadData);
	});
	const box = d.page.locator("textarea").first();
	await box.click();
	await box.press("End");
	await box.pressSequentially(text);
	await d.button(/^发送/).last().click();
	const timeout = Bun.sleep(15_000).then(() => {
		throw new Error("没有发出消息");
	});
	const frame = await Promise.race([sent.promise, timeout]);
	await cdp.detach();
	// 线程附件的说明里有「unless asked」，fakeomp 见到 ask 就弹选择框：选一项，让回合结束
	if (frame.includes('"orynAttachments"')) await d.button("alpha").click();
	await d.button(/^发送/).last().waitFor();
	return frame;
}

/** 服务端收下的图：内联副本与附件都必须是打过码的那份，且没有原图。 */
async function checkSent(d: Device, frame: string) {
	const images = [...frame.matchAll(/"data":"([A-Za-z0-9+/=]{40,})"/g)].map(
		(m) => Buffer.from(m[1] ?? "", "base64"),
	);
	const ids =
		/"(?:orynAttachments|orynFiles)":(\[[^\]]*\])/.exec(frame)?.[1] ?? "[]";
	const library = frame.includes('"orynFiles"');
	for (const id of JSON.parse(ids) as string[]) {
		const url = library
			? `/api/v1/assistant/files/${id}/content`
			: `/api/v1/attachments/${id}/content`;
		const res = await d.context.request.get(d.m.url + url);
		assert(res.ok(), `读不到发出的附件 ${id}：HTTP ${res.status()}`);
		images.push(await res.body());
	}
	assert(images.length > 0, "发出的消息里没有图片");
	for (const bytes of images) {
		const p = await pixels(d.page, bytes, [
			[0.02, 0.02],
			[0.25, 0.25],
			[0.25, 0.75],
		]);
		const [corner, block, plain] = p.at;
		assert(
			Math.abs(p.width - 320) <= 4 && Math.abs(p.height - 240) <= 4,
			`发出的图没有裁剪：${p.width}×${p.height}`,
		);
		for (const c of [corner, block])
			assert(
				c && Math.max(...c.slice(0, 3)) < 40 && c[3] === 255,
				`打码处不是不透明的实色：${c}`,
			);
		assert(plain && Math.min(...plain.slice(0, 3)) > 200, `画面不对：${plain}`);
	}
}

export const annotateScenarios: Scenario[] = [
	{
		name: "标注：刚上传、没刷新过的图片，再标注聊天里的那张",
		async run(open) {
			const d = await open();
			await d.goto(`/t/${await d.newThread()}`);
			await attachImage(d);
			await d.button(`标注 ${NAME}`).click();
			await annotate(d);
			await d.button(`标注 ${COPY}`).waitFor();
			await checkSent(d, await send(d, "fresh"));

			await d.page.locator("main img").last().click();
			await d.button("标注副本").click();
			await annotate(d, false);
			await d
				.button(`标注 ${NAME.replace(".png", "-annotated-annotated.png")}`)
				.waitFor();
		},
	},
	{
		name: "标注：刷新后、另一台设备传来的图片",
		async run(open) {
			const a = await open();
			const thread = await a.newThread();
			await a.goto(`/t/${thread}`);
			await attachImage(a);
			await draftSynced(a, thread);
			await a.page.reload();
			await a.button(`标注 ${NAME}`).click();
			await a.page.getByTestId("annotator-canvas").waitFor();
			await closeAnnotator(a);

			const b = await open();
			// 读不到图：说明原因，「完成」点不动，原图还在草稿里、没有被换掉
			const content = "**/api/v1/attachments/*/content*";
			await b.context.route(content, (r) => r.fulfill({ status: 502 }));
			await b.goto(`/t/${thread}`);
			await b.button(`标注 ${NAME}`).click();
			const dialog = b.page.getByRole("dialog");
			await dialog.getByRole("alert").waitFor();
			const why = await dialog.getByRole("alert").textContent();
			assert(why?.includes("502"), `没有说明读取失败的原因：${why}`);
			assert(
				await dialog.getByRole("button", { name: "完成" }).isDisabled(),
				"图没读到时仍可以点「完成」",
			);
			await closeAnnotator(b);
			await b.context.unroute(content);

			await b.button(`标注 ${NAME}`).click();
			await annotate(b);
			await checkSent(b, await send(b, "other"));
		},
	},
	{
		name: "标注：文件库里的图片（Space 对话）",
		async run(open, m) {
			const d = await open();
			// 协调对话里能内联的图片不进文件库；库里的图片经草稿放进输入区（分享到助手、内联预算用完时就是这样）
			const file = await d.api<{ id: string }>(
				"POST",
				`/api/v1/assistant/files?name=${NAME}&threadId=${m.space}`,
				await samplePng(d.page, 400, 300),
			);
			const { rev } = await d.api<{ rev: number }>(
				"GET",
				`/api/v1/threads/${m.space}/composer-draft`,
				undefined,
			);
			const item = {
				key: `lib-${rev}`,
				name: NAME,
				size: 1,
				libraryFile: file,
			};
			await d.api("PUT", `/api/v1/threads/${m.space}/composer-draft`, {
				baseRev: rev,
				device: "csp-probe",
				text: "",
				state: JSON.stringify({ attachments: [item], tokens: [] }),
			});
			await d.goto(`/t/${m.space}`);
			await d.button(`标注 ${NAME}`).click();
			await annotate(d);
			await checkSent(d, await send(d, "library"));
		},
	},
];
