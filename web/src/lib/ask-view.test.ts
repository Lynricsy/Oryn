/** 一件等主人的事变成的那张卡：点几次、什么后果、露出什么。 */
import { describe, expect, it } from "vitest";
import i18n from "../i18n";
import { type AskView, askLine, askViewOf, fitsHome } from "./ask-view";
import type { WaitingEntry } from "./inbox";

const NOW = 1_800_000_000_000;

function card(request: object, extra: object = {}): AskView {
	const entry = {
		key: "k",
		threadId: "T-a",
		since: NOW,
		card: {
			kind: "confirm",
			botId: "bot_primary",
			threadId: "T-a",
			requestId: "r",
			title: "",
			summary: "",
			createdAt: NOW,
			request,
			...extra,
		},
	} as unknown as WaitingEntry;
	return askViewOf(entry, i18n.t, NOW);
}

const confirm = (face: object, extra?: object) =>
	card(
		{
			type: "extension_ui_request",
			id: "r",
			method: "confirm",
			title: "Allow the assistant to run x?",
			message: "raw english",
			oryn: {
				action: "x",
				card: { object: "", facts: [], reason: "", ...face },
			},
		},
		extra,
	);

const tool = (title: string, options = ["Approve", "Deny"]) =>
	card({
		type: "extension_ui_request",
		id: "r",
		method: "select",
		title,
		options,
	});

const twice = (v: AskView) => (v.body.is === "act" ? v.body.twice : "不是批准");

describe("点几次", () => {
	it.each([
		["删了找不回", { kind: "api_call", recover: "none" }, "red", "delete"],
		["删定时", { kind: "schedule_delete", object: "a" }, "red", "delete"],
		["付款", { kind: "alipay_pay", reason: "payment" }, "red", "pay"],
		[
			"公开作品",
			{ kind: "api_call", op: "publishArtifact", reason: "api_condition" },
			"red",
			"publish",
		],
		[
			"后果算不出来",
			{ kind: "api_call", op: "updateSshHost", reason: "api_sensitive" },
			"amber",
			"settings",
		],
		["新建定时", { kind: "schedule_create" }, undefined, "schedule"],
	])("%s", (_, face, want, mark) => {
		const v = confirm(face);
		expect(twice(v)).toBe(want);
		expect(v.mark).toBe(mark);
	});

	it("命令：命中高危规则点两次，其余一次", () => {
		const bad = tool(
			"Allow tool: bash\nReason: Critical pattern detected\nCommand: rm -rf ~",
		);
		const plain = tool("Allow tool: bash\nCommand: git status");
		expect([twice(bad), twice(plain)]).toEqual(["red", undefined]);
		expect(plain.exhibits).toContainEqual({
			is: "command",
			text: "git status",
		});
	});
});

it("按钮写现在还剩几条，少了的另写一句；出卡时的英文不露出来", () => {
	const v = confirm(
		{
			kind: "api_call",
			op: "clearDoneProjectTodos",
			target: { kind: "project", id: "prj_1", name: "Oryn" },
			effect: { count: 440, unit: "todo", samples: ["a"] },
			recover: "none",
		},
		{ remaining: 400 },
	);
	expect(v.body).toMatchObject({ yes: "清除 400 条", no: "不清" });
	expect(v.footnotes?.map((f) => f.text)).toEqual([
		"刚才别处清了 40 条，还剩 400 条",
	]);
	// 送达时 Bot 才刚拿到批准，不能写成已经清完
	expect(v.body).toMatchObject({ done: "同意清除 400 条" });
	expect(JSON.stringify(v)).not.toMatch(/raw english|Allow the assistant/);
});

it("公开作品带上那一版的缩略图；没有版本号就只列要公开什么", () => {
	const publish = (nums?: object) =>
		confirm({
			kind: "api_call",
			op: "publishArtifact",
			target: { kind: "artifact", id: "art_1", name: "说明" },
			facts: [
				{ key: "publish", value: "x", code: "follow", ...(nums && { nums }) },
			],
		}).exhibits[0];
	expect(publish({ version: 4 })).toMatchObject({
		is: "page",
		id: "art_1",
		version: 4,
	});
	expect(publish()).toMatchObject({ is: "facts" });
});

it("连服务：标题只留名字，卡上写要连的地址", () => {
	const v = card({
		type: "extension_ui_request",
		id: "r",
		method: "confirm",
		title: "授权 MCP 服务器「Linear」",
		message: "长说明",
		oryn: {
			action: "request_mcp_authorization",
			mcpKey: "k",
			serverUrl: "https://mcp.linear.app/mcp",
		},
	});
	expect(v.title).toBe("连接 Linear");
	expect(v.exhibits).toEqual([
		{ is: "link", name: "Linear", url: "https://mcp.linear.app/mcp" },
	]);
	expect(v.body).toMatchObject({ is: "go" });
});

it("几题连着问：列表里写第一题和一共几题", () => {
	const ask = card({
		type: "extension_ui_request",
		id: "r",
		method: "ask",
		questions: [
			{ id: "a", question: "放哪？", options: [{ label: "x" }] },
			{ id: "b", question: "多久？", options: [{ label: "y" }] },
		],
	});
	expect(askLine(ask)).toEqual({ text: "放哪？", count: 2 });
});

it("删线程：标题不重复名字，要删的那条摆在下面", () => {
	const v = confirm({
		kind: "api_call",
		op: "deleteThread",
		object: "删除线程 · 旧清单",
		target: { kind: "thread", id: "T-x", name: "旧清单" },
		recover: "none",
	});
	expect(v.title).not.toContain("旧清单");
	expect(v.exhibits).toEqual([{ is: "thread", id: "T-x", name: "旧清单" }]);
});

it("定时的后果：只跑一次的不写「每次」", () => {
	const note = (face: object) =>
		confirm({ kind: "schedule_create", ...face }).note?.text;
	expect(note({ at: NOW })).not.toContain("每次");
	expect(note({ repeat: "0 9 * * 1", tz: "Asia/Shanghai" })).toContain("每次");
});

it.each([
	["没过期", 60_000, false],
	["过期了", -60_000, true],
])("截止和「别处清了几条」两句都写：%s", (_, ahead, expired) => {
	const v = confirm(
		{
			kind: "api_call",
			op: "clearDoneProjectTodos",
			target: { kind: "project", id: "prj_1", name: "Oryn" },
			effect: { count: 440, unit: "todo", samples: [] },
			recover: "none",
			deadline: NOW + ahead,
		},
		{ remaining: 400 },
	);
	expect(v.footnotes).toHaveLength(2);
	expect(v.footnotes?.[0]?.expired).toBe(expired);
	expect(v.footnotes?.[0]?.text).toContain(expired ? "作废了" : "前批准有效");
	expect(v.footnotes?.[1]?.text).toContain("还剩 400 条");
	// 过期后没有批准按钮
	expect(v.body.is === "act" && v.body.approve !== undefined).toBe(!expired);
});

describe("agent 用表单提的单选题", () => {
	const ask = (
		quickAnswer: object | undefined,
		request: object = {},
	): AskView =>
		askViewOf(
			{
				key: "thread:T",
				threadId: "T",
				since: 0,
				input: {
					id: "n1",
					kind: "input",
					threadId: "T",
					request: {
						type: "extension_ui_request",
						id: "r1",
						method: "form",
						html: "<form></form>",
						...request,
					},
					quickAnswer,
				},
			} as never,
			i18n.t,
			0,
		);
	const quick = (question: string, labels = ["今晚发", "等周一"]) => ({
		ask: true,
		question,
		options: labels.map((label, i) => ({ i, label })),
	});

	it("短的点一下就答，手机首页也就地答；不回答按原来的请求退回去", () => {
		const view = ask(quick("今晚发还是等周一？"));
		expect(fitsHome(view)).toBe(true);
		const { body } = view;
		if (body.is !== "questions") throw new Error(body.is);
		expect(body.reply([{ selected: ["等周一"], text: "" }])).toEqual({
			via: "option",
			id: "n1",
			option: 1,
		});
		expect(body.reply([{ selected: [], text: "周日" }])).toEqual({
			via: "written",
			id: "n1",
			text: "周日",
		});
		expect(body.dismiss).toMatchObject({
			via: "ui",
			response: { id: "r1", cancelled: true },
		});
	});

	it("服务端没给选项的（带图、多题）、题目或选项长的，仍是表单", () => {
		expect(ask(undefined).body.is).toBe("form");
		expect(ask(quick("长".repeat(200))).body.is).toBe("form");
		expect(ask(quick("选哪个？", ["长".repeat(60)])).body.is).toBe("form");
	});

	it("不是 agent 提的表单（扩展自己弹的）不变成一点就答", () => {
		expect(ask({ ...quick("继续？"), ask: undefined }).body.is).toBe("form");
	});
});
