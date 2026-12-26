/**
 * 光标在空输入框里时用数字键回答提问（`state/ask-keys.ts`）：选中后回车才确认；接着打别的字时数字补回输入框；
 * 已有草稿、组字、刚弹出、按住不放、审批类卡片都不接。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type { ExtensionUiRequest } from "../../omp/types";
import { clearAskDrafts } from "../../state/ask-drafts";
import { clearAskSends } from "../../state/ask-send";
import {
	getComposerDraft,
	patchComposerDraft,
	resetComposerDrafts,
} from "../../state/composer-drafts";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { UiRequestCard } from "../thread/UiRequestCard";
import { Composer } from "./Composer";

const { answerUi, cmd } = vi.hoisted(() => ({
	answerUi: vi.fn(),
	cmd: vi.fn(),
}));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (_: string, frame: unknown) => {
			cmd(frame);
			return new Promise(() => undefined);
		},
		answerUi: (_: string, response: unknown) => {
			answerUi(response);
			return new Promise(() => undefined);
		},
		cancelUnsettled: () => undefined,
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
		onBrowserRelayState: () => () => undefined,
		onBrowserRelayClients: () => () => undefined,
	},
	OmpCommandError: class extends Error {},
	neverSent: () => false,
	commandKey: () => "k",
}));

const T = "T-0193a1b2-0000-7000-8000-0000000000d1";
const FORM = `<form>
	<fieldset><legend>重试上限</legend>
		<label><input type="radio" name="cap" value="keep" checked> 保留 5 分钟</label>
		<label><input type="radio" name="cap" value="same"> 一起改成 15 秒</label></fieldset>
	<fieldset><legend>换哪些地方</legend>
		<label><input type="checkbox" name="where" value="main"> 主连接</label>
		<label><input type="checkbox" name="where" value="side"> 旁路连接</label></fieldset></form>`;
const SINGLE = `<form><fieldset><legend>用哪个</legend>
	<label><input type="radio" name="db" value="sqlite" checked> SQLite</label>
	<label><input type="radio" name="db" value="pg"> Postgres</label></fieldset></form>`;

let now = 0;
let seq = 0;
const later = (ms: number) => {
	now += ms;
};
beforeEach(() => {
	resetThreadStores();
	resetComposerDrafts();
	clearAskDrafts();
	clearAskSends();
	answerUi.mockReset();
	cmd.mockReset();
	now = 10_000;
	vi.spyOn(performance, "now").mockImplementation(() => now);
});
afterEach(() => vi.restoreAllMocks());

/** 卡片与输入框同在一页；`settle` 为假时停在刚弹出的那一刻。 */
function mount(req: Record<string, unknown>, settle = true) {
	const full = {
		type: "extension_ui_request",
		id: `q${seq++}`,
		...req,
	} as unknown as ExtensionUiRequest;
	const view = render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<div data-ask-keys="" data-testid="reading">
					<button type="button">展开</button>
				</div>
				<input aria-label="查找" />
				<UiRequestCard threadId={T} req={full} queued={0} />
				<Composer threadId={T} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	act(() => getThreadStore(T).getState().patchLocal({ running: true }));
	input().focus();
	if (settle) later(1000);
	return view;
}
const input = () =>
	screen.getByRole<HTMLTextAreaElement>("textbox", {
		name: i18n.t("composer.label"),
	});
const option = (name: string) =>
	screen.getByRole<HTMLInputElement>(/连接/.test(name) ? "checkbox" : "radio", {
		// 推荐项的名字后面带着「推荐」
		name: new RegExp(`^${name}`),
	});
/** 像浏览器那样：keydown 没被拦才有 beforeinput，再没被拦才真的写进去。 */
function press(key: string, init: KeyboardEventInit = {}) {
	const el = document.activeElement ?? document.body;
	const go = fireEvent.keyDown(el, { key, ...init });
	if (!go || key.length > 1 || !(el instanceof HTMLTextAreaElement)) return;
	put(el, key);
}
function put(el: HTMLTextAreaElement, data: string) {
	const go = fireEvent(
		el,
		new InputEvent("beforeinput", {
			data,
			inputType: "insertText",
			bubbles: true,
			cancelable: true,
		}),
	);
	if (go) fireEvent.change(el, { target: { value: el.value + data } });
}
const type = (text: string, gap = 80) => {
	for (const c of text) {
		press(c);
		later(gap);
	}
};
/** 输入法组字：期间按键都带 229，结束时一次写入。 */
async function compose(text: string) {
	const el = input();
	fireEvent.keyDown(el, { key: "Process", keyCode: 229 });
	fireEvent.compositionStart(el);
	fireEvent.change(el, { target: { value: el.value + text } });
	fireEvent.compositionEnd(el);
	await act(() => new Promise((r) => setTimeout(r, 5)));
}
const sent = () => answerUi.mock.calls.map(([r]) => r);

it("空输入框里按数字选中、不打字；光标留在输入框，回车才提交", () => {
	mount({ method: "form", html: SINGLE });
	expect(input()).toHaveAttribute(
		"placeholder",
		i18n.t("composer.placeholderAsk"),
	);
	press("2");
	expect(option("Postgres")).toBeChecked();
	expect(input()).toHaveValue("");
	expect(input()).toHaveFocus();
	expect(sent()).toEqual([]);
	press("Enter");
	expect(sent()).toEqual([expect.objectContaining({ data: { db: "pg" } })]);
	expect(cmd).not.toHaveBeenCalled();
});

it("往上翻把提问折起来之后：数字照常打进输入框，选过的也不能用回车交出去", () => {
	const { container } = mount({ method: "form", html: SINGLE });
	press("2");
	container.setAttribute("data-dock", "folded");
	press("Enter");
	(document.activeElement as HTMLElement).blur();
	press("1");
	press("Enter");
	expect(option("Postgres")).toBeChecked();
	expect(sent()).toEqual([]);
	input().focus();
	press("1");
	expect(input()).toHaveValue("1");
});

it("推荐项一开始就勾着：没按过数字，光按回车不提交", () => {
	mount({ method: "form", html: SINGLE });
	press("Enter");
	expect(sent()).toEqual([]);
});

it("「10 分钟」一个字都不丢，选择也撤回", () => {
	mount({ method: "form", html: SINGLE });
	type("2");
	expect(option("Postgres")).toBeChecked();
	later(3000);
	type("10 分钟");
	expect(input()).toHaveValue("10 分钟");
	expect(option("Postgres")).toBeChecked();
	expect(screen.getByText(i18n.t("ui.askTyped"))).toBeInTheDocument();
	press("2");
	expect(input()).toHaveValue("10 分钟2");
});

it("第一次就打「10 分钟」：选项回到原来的推荐项", () => {
	mount({ method: "form", html: SINGLE });
	type("2 个都要");
	expect(input()).toHaveValue("2 个都要");
	expect(option("SQLite")).toBeChecked();
	press("Enter");
	expect(sent()).toEqual([]);
});

it("按了数字后用输入法接着打：数字补在前面，选择撤回", async () => {
	mount({ method: "form", html: SINGLE });
	press("2");
	later(200);
	await compose("分钟");
	expect(input()).toHaveValue("2分钟");
	expect(option("SQLite")).toBeChecked();
});

it("组字中的数字交给输入法选词", () => {
	mount({ method: "form", html: SINGLE });
	const el = input();
	fireEvent.compositionStart(el);
	fireEvent.keyDown(el, { key: "2", keyCode: 229, isComposing: true });
	put(el, "2");
	expect(option("SQLite")).toBeChecked();
});

it("停顿之后再打字，选择保留、文字照常进输入框", () => {
	mount({ method: "form", html: SINGLE });
	press("2");
	later(2000);
	type("因为");
	expect(option("Postgres")).toBeChecked();
	expect(input()).toHaveValue("因为");
});

it.each([
	["文字", { text: "先" }],
	["引用", { quote: { text: "上文" } }],
])("输入框里已有%s时照常打字", (_, patch) => {
	mount({ method: "form", html: SINGLE });
	act(() => patchComposerDraft(T, patch));
	press("2");
	expect(option("SQLite")).toBeChecked();
	expect(getComposerDraft(T).text).toMatch(/2$/);
});

it("卡片刚弹出时不接，数字照常进输入框", () => {
	mount({ method: "form", html: SINGLE }, false);
	later(300);
	press("2");
	expect(option("SQLite")).toBeChecked();
	expect(input()).toHaveValue("2");
});

it("按住不放只算一次，回车按住也只确认一次", () => {
	mount({ method: "form", html: FORM });
	press("2");
	press("2", { repeat: true });
	expect(option("一起改成 15 秒")).toBeChecked();
	expect(input()).toHaveValue("");
	press("Enter");
	press("Enter", { repeat: true });
	expect(option("主连接")).not.toBeChecked();
	press("1");
	expect(option("主连接")).toBeChecked();
	expect(sent()).toEqual([]);
});

it("没有这一项的数字照常打字", () => {
	mount({ method: "form", html: SINGLE });
	press("9");
	expect(input()).toHaveValue("9");
	expect(option("SQLite")).toBeChecked();
});

it("多题多选：回车逐题往下，最后再按一次才提交；多选再按一次取消", () => {
	mount({ method: "form", html: FORM });
	press("1");
	// 回车去下一题，组合键在输入框里也不提交：哪个都不标
	expect(screen.getByRole("button", { name: "提交" }).textContent).toBe("提交");
	press("Enter");
	press("1");
	press("2");
	press("1");
	expect(option("主连接")).not.toBeChecked();
	expect(option("旁路连接")).toBeChecked();
	later(3000);
	press("Enter");
	expect(sent()).toEqual([]);
	// 都答过一遍，提交按钮上才标回车；读屏听得到再按就提交
	expect(screen.getByText(i18n.t("ui.askReview"))).toBeInTheDocument();
	expect(screen.getByRole("button", { name: "提交" })).toHaveTextContent(
		"提交↵",
	);
	press("Enter");
	expect(sent()).toEqual([
		expect.objectContaining({ data: { cap: "keep", where: ["side"] } }),
	]);
});

it("旧版提问（askDialog）只有一题时同样可用", () => {
	mount({
		method: "askDialog",
		questions: [
			{
				id: "q",
				question: "用哪个",
				options: [{ label: "甲" }, { label: "乙" }],
			},
		],
	});
	press("2");
	expect(option("乙")).toBeChecked();
	press("Enter");
	expect(sent()).toHaveLength(1);
});

it("焦点在对话正文或空白处有效，在查找框里不管", () => {
	mount({ method: "form", html: SINGLE });
	act(() => screen.getByLabelText("查找").focus());
	press("2");
	expect(option("SQLite")).toBeChecked();
	act(() => screen.getByLabelText("查找").blur());
	press("2");
	expect(option("Postgres")).toBeChecked();
	press("1");
	expect(option("SQLite")).toBeChecked();
	// 回车落在正文里的按钮上时归按钮
	act(() => screen.getByRole("button", { name: "展开" }).focus());
	press("Enter");
	expect(sent()).toEqual([]);
});

it.each([
	[
		"工具审批",
		{
			method: "select",
			title: "Allow tool: bash\nrm -rf /",
			options: ["Approve", "Deny"],
		},
	],
	["确认", { method: "confirm", title: "删除", message: "删掉吗" }],
])("%s不接数字键与回车", (_, req) => {
	mount(req);
	press("1");
	expect(input()).toHaveValue("1");
	act(() => patchComposerDraft(T, { text: "" }));
	press("Enter");
	act(() => input().blur());
	press("1");
	press("Enter");
	expect(sent()).toEqual([]);
});

it("提交途中不再接按键", () => {
	mount({ method: "form", html: SINGLE });
	press("2");
	press("Enter");
	press("1");
	press("Enter");
	expect(sent()).toHaveLength(1);
});

const TWO = `<form>
	<fieldset><legend>重试上限</legend>
		<label><input type="radio" name="cap" value="keep" checked> 保留 5 分钟</label>
		<label><input type="radio" name="cap" value="same"> 一起改成 15 秒</label></fieldset>
	<fieldset><legend>用哪个</legend>
		<label><input type="radio" name="db" value="sqlite" checked> SQLite</label>
		<label><input type="radio" name="db" value="pg"> Postgres</label></fieldset></form>`;

it("下一题的推荐项没选过，连按回车不会替主人答", () => {
	mount({ method: "form", html: TWO });
	press("2");
	press("Enter");
	press("Enter");
	press("Enter");
	expect(sent()).toEqual([]);
	press("1");
	press("Enter");
	press("Enter");
	expect(sent()).toHaveLength(1);
});

it("换到下一题后再打字：只撤回这一题，上一题的选择留着", () => {
	mount({ method: "form", html: TWO });
	press("2");
	press("Enter");
	later(100);
	type("2x");
	expect(input()).toHaveValue("2x");
	expect(option("一起改成")).toBeChecked();
	expect(option("SQLite")).toBeChecked();
});

it("按了数字又去点了别的题，再回来打字：两题的选择都留着，数字不混进文字", () => {
	mount({ method: "form", html: FORM });
	press("2");
	act(() => option("旁路连接").focus());
	fireEvent.click(option("旁路连接"));
	act(() => input().focus());
	type("x");
	expect(input()).toHaveValue("x");
	expect(option("一起改成")).toBeChecked();
	expect(option("旁路连接")).toBeChecked();
});

it("在卡里连按回车也不会替主人答下一题的推荐项", () => {
	mount({ method: "form", html: TWO });
	act(() => option("一起改成").focus());
	fireEvent.click(option("一起改成"));
	press("Enter");
	press("Enter");
	press("Enter");
	expect(
		screen.getByRole("button", { name: i18n.t("common.submit") }),
	).not.toHaveFocus();
	press("1");
	press("Enter");
	expect(
		screen.getByRole("button", { name: i18n.t("common.submit") }),
	).toHaveFocus();
});

it("按了数字后马上换行或粘贴：数字补回，选择撤回", () => {
	const view = mount({ method: "form", html: SINGLE });
	press("2");
	fireEvent(
		input(),
		new InputEvent("beforeinput", {
			inputType: "insertLineBreak",
			bubbles: true,
			cancelable: true,
		}),
	);
	expect(input()).toHaveValue("2\n");
	expect(option("SQLite")).toBeChecked();
	view.unmount();
	resetComposerDrafts();
	mount({ method: "form", html: SINGLE });
	press("2");
	fireEvent.paste(input(), {
		clipboardData: { files: [], items: [], types: [], getData: () => "" },
	});
	expect(input()).toHaveValue("2");
	expect(option("SQLite")).toBeChecked();
});

it("在卡里按住回车：停在提交按钮上，不连着提交；焦点在「不回答」上按数字不选", () => {
	mount({ method: "form", html: TWO });
	act(() => option("SQLite").focus());
	press("2");
	expect(option("Postgres")).toBeChecked();
	press("Enter");
	const submit = screen.getByRole("button", { name: i18n.t("common.submit") });
	expect(submit).toHaveFocus();
	expect(fireEvent.keyDown(submit, { key: "Enter", repeat: true })).toBe(false);
	expect(fireEvent.keyDown(submit, { key: "Enter" })).toBe(true);
	screen.getByRole("button", { name: i18n.t("ui.declineAsk") }).focus();
	press("1");
	expect(option("Postgres")).toBeChecked();
});

it("收在折叠块里的选项先展开；主人又折起来就照常打字", () => {
	mount({
		method: "form",
		html: `<form><details><summary>更多</summary>${SINGLE.replace(/<\/?form>/g, "")}</details></form>`,
	});
	const fold = option("Postgres").closest("details") as HTMLDetailsElement;
	expect(fold.open).toBe(true);
	fold.open = false;
	press("2");
	expect(input()).toHaveValue("2");
	expect(sent()).toEqual([]);
});

it("密钥面板盖住表单时，数字照常打字", () => {
	mount({ method: "form", html: SINGLE });
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("ui.insertSecret") }),
	);
	input().focus();
	press("2");
	expect(input()).toHaveValue("2");
});

it("旧版多题：汇总页一打开再按回车就提交", () => {
	mount({
		method: "askDialog",
		questions: [
			{ id: "a", question: "甲？", options: [{ label: "SQLite" }] },
			{ id: "b", question: "乙？", options: [{ label: "Postgres" }] },
		],
	});
	option("SQLite").focus();
	press("1");
	press("Enter");
	press("1");
	press("Enter");
	expect(sent()).toEqual([]);
	press("Enter", { repeat: true });
	expect(sent()).toEqual([]);
	press("Enter");
	expect(sent()).toHaveLength(1);
});
