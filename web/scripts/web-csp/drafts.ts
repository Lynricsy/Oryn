/** 输入框草稿在真实控制面上的刷新用例：还没送到服务端的改动，刷新之后都在。 */
import { assert, type Device, type Scenario } from "./device.ts";
import { box, draft, draftUrl, until } from "./redaction.ts";

const LONG = "写了很久的一段，\n还有第二行。";

const holds = (d: Device, thread: string, text: string, when: string) =>
	until(
		async () =>
			(await box(d).inputValue()) === text &&
			(await draft(d, thread)).text === text,
		`${when}：输入框与服务端不都是「${text}」`,
	);

export const draftScenarios: Scenario[] = [
	{
		name: "草稿：改完马上刷新，写的都在",
		async run(open) {
			const d = await open();
			const thread = await d.newThread();
			await d.goto(`/t/${thread}`);
			await box(d).waitFor();
			for (const wait of [0, 150, 400]) {
				const text = `${wait} ${LONG}`;
				await box(d).fill(text);
				await d.page.waitForTimeout(wait);
				await d.page.reload();
				await holds(d, thread, text, `改完 ${wait} 毫秒后刷新`);
			}
		},
	},
	{
		name: "草稿：保存在途时又改，刷新后是最后写的",
		async run(open) {
			const d = await open();
			const thread = await d.newThread();
			await d.goto(`/t/${thread}`);
			await box(d).waitFor();
			const url = `**${draftUrl(thread)}`;
			for (const last of [`${LONG}又加了一句`, "删到只剩这些", ""]) {
				let sent = false;
				await d.context.route(url, async (r) => {
					if (r.request().method() !== "PUT") return r.fallback();
					// 服务端收下了，应答在刷新之前没有回来
					await r.fetch().catch(() => null);
					sent = true;
				});
				await box(d).fill(LONG);
				await until(() => sent, "没有保存过");
				await box(d).fill(last);
				await d.page.reload();
				await d.context.unroute(url);
				await holds(d, thread, last, "刷新之后");
				const { conflicts } = await draft(d, thread);
				assert(conflicts.length === 0, "和自己存上的那版冲突了");
			}
		},
	},
];
