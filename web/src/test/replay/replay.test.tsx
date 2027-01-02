/**
 * 可重放的合成事件回归测试（T58）：用手写帧重放五个容易在改动里悄悄坏掉的交互时序，断言焦点、阅读锚点与执行次数。
 * 框架见 `replay.tsx`；帧见 `frames/*.json`。
 */
import { act, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { openQuickAnswer } from "../../components/attention/QuickAnswerOverlay";
import i18n from "../../i18n";
import { getThreadStore } from "../../state/stores";
import { installClock, type ReplayClock } from "./clock";
import answeredElsewhere from "./frames/answered-elsewhere.json";
import approvalWhileComposing from "./frames/approval-while-composing.json";
import readWhileStreaming from "./frames/read-while-streaming.json";
import resumeAfterDrop from "./frames/resume-after-drop.json";
import switchThreads from "./frames/switch-threads.json";
import { userScrollTo, viewportTop } from "./layout";
import { endReplay, pressKey, replay } from "./replay";

let clock: ReplayClock;
beforeEach(() => {
	clock = installClock();
});
afterEach(() => endReplay(clock));

function composer(): HTMLTextAreaElement {
	return screen.getByRole("textbox", { name: i18n.t("composer.label") });
}

/** 组字确认上屏的回车：先是组字中的回车；WebKit 在 compositionend 之后还会补发一次 keyCode 229 的回车。 */
const COMPOSING_ENTER = { isComposing: true, keyCode: 229 };
const WEBKIT_LATE_ENTER = { isComposing: false, keyCode: 229 };

/** 在输入框里组字到一半。 */
function composeDraft(text: string) {
	const box = composer();
	act(() => box.focus());
	fireEvent.compositionStart(box);
	fireEvent.change(box, { target: { value: text } });
}

const quickCard = () =>
	document.querySelector("[data-quick-card]")?.getAttribute("data-quick-card");

describe("输入法组字时来了审批", () => {
	it("确认上屏的回车不提交审批，也不发出输入框内容；之后的普通回车只发送一次", async () => {
		const r = await replay(approvalWhileComposing, { clock, path: "/t/T-a" });
		await r.until("可以打字");
		composeDraft("先别删，等我看看");
		await r.until("审批已到");
		const card = screen.getByRole("dialog", { name: /想运行一条命令/ });
		expect(composer()).toHaveFocus();

		pressKey("Enter", COMPOSING_ENTER);
		// 部分引擎在组字途中报告 isComposing=false、没有 229
		pressKey("Enter");
		fireEvent.compositionEnd(composer());
		pressKey("Enter", WEBKIT_LATE_ENTER);
		await clock.advance(100);
		expect(r.prompts()).toEqual([]);
		expect(r.sent("ui.response")).toEqual([]);
		expect(composer()).toHaveValue("先别删，等我看看");
		expect(composer()).toHaveFocus();
		expect(card).toBeInTheDocument();

		pressKey("Enter");
		await clock.advance(100);
		expect(r.prompts()).toEqual(["先别删，等我看看"]);
		expect(r.sent("ui.response")).toEqual([]);
	});

	it("来的是文字提问：焦点留在正在组字的输入框", async () => {
		const r = await replay(approvalWhileComposing, { clock, path: "/t/T-a" });
		await r.until("可以打字");
		composeDraft("先别删，等我看看");
		await r.until("审批已到");
		await r.until("提问已到");
		expect(
			screen.getByRole("dialog", { name: "发布说明的标题" }),
		).toBeInTheDocument();
		expect(composer()).toHaveFocus();
	});

	it("快答浮层里焦点在作答按钮上：组字的回车不作答，普通回车作答一次", async () => {
		const r = await replay(answeredElsewhere, { clock, path: "/t/T-c" });
		await r.until("两件等你");
		composeDraft("本周完成");
		act(() => openQuickAnswer());
		const overlay = screen.getByRole("dialog", {
			name: i18n.t("attention.quick.title"),
		});
		act(() => within(overlay).getByRole("button", { name: /^允许/ }).focus());
		// 刚出现的审批先不接点击
		await clock.advance(500);

		pressKey("Enter", COMPOSING_ENTER);
		pressKey("Enter", WEBKIT_LATE_ENTER);
		await clock.advance(100);
		expect(r.answers).toEqual([]);
		expect(r.prompts()).toEqual([]);
		expect(quickCard()).toBe("thread:T-a");

		pressKey("Enter");
		await clock.advance(100);
		expect(r.answers).toEqual(["n-a"]);
		expect(r.prompts()).toEqual([]);
	});
});

describe("另一端先作答", () => {
	it("快答浮层原处说明、不自动换下一件，按键全程不调答题接口；关掉后焦点与草稿选区还在", async () => {
		const r = await replay(answeredElsewhere, { clock, path: "/t/T-c" });
		await r.until("两件等你");
		const box = composer();
		act(() => box.focus());
		fireEvent.change(box, { target: { value: "本周完成了三件事" } });
		box.setSelectionRange(2, 4);
		act(() => openQuickAnswer());
		const overlay = screen.getByRole("dialog", {
			name: i18n.t("attention.quick.title"),
		});
		expect(quickCard()).toBe("thread:T-a");

		await r.until("手机答了第一件");
		expect(quickCard()).toBeUndefined();
		expect(overlay).toHaveTextContent(i18n.t("attention.quick.gone.plain"));
		expect(overlay).toContainElement(document.activeElement as HTMLElement);
		pressKey("1");

		await r.until("手机答了第二件");
		expect(quickCard()).toBeUndefined();
		// 卡已撤下，数字键没有可答的对象
		pressKey("1");
		await r.finish();
		expect(r.answers).toEqual([]);
		expect(r.sent("ui.response")).toEqual([]);

		pressKey("Escape");
		expect(overlay).not.toBeInTheDocument();
		expect(box).toHaveFocus();
		expect(box).toHaveValue("本周完成了三件事");
		expect([box.selectionStart, box.selectionEnd]).toEqual([2, 4]);
	});
});

describe("回合流式输出时翻看旧记录", () => {
	const distanceToEnd = () => {
		const el = screen.getByTestId("transcript");
		return el.scrollHeight - el.clientHeight - el.scrollTop;
	};
	const jumpButton = () =>
		screen.queryByRole("button", { name: i18n.t("transcript.jumpToEnd") });

	it("往上翻之后，正文变长、过程收进折叠行、回合结束都不移动正在读的那一行", async () => {
		const r = await replay(readWhileStreaming, { clock, path: "/t/T-a" });
		await r.until("流式开始");
		expect(distanceToEnd()).toBe(0);

		userScrollTo(300);
		await clock.advance(0);
		// 以视口里第一条完整可见的消息为锚点
		const rows = [
			...document.querySelectorAll<HTMLElement>("[data-entry-id]"),
		].filter((row) => row.getBoundingClientRect().top >= 0);
		const anchor = `[data-entry-id="${rows[0]?.dataset.entryId}"]`;
		const top = viewportTop(anchor);
		const height = screen.getByTestId("transcript").scrollHeight;

		for (const label of ["正文在长", "过程在收起", "回合结束"]) {
			await r.until(label);
			expect(viewportTop(anchor), label).toBe(top);
			expect(jumpButton(), label).not.toBeNull();
			if (label === "正文在长")
				expect(screen.getByTestId("transcript").scrollHeight).toBeGreaterThan(
					height,
				);
		}

		fireEvent.click(jumpButton() as HTMLElement);
		await clock.advance(1000);
		expect(distanceToEnd()).toBe(0);
	});

	it("贴底时点开旧回合的折叠行：折叠行留在原处，之后的流式输出不把它推走", async () => {
		const r = await replay(readWhileStreaming, { clock, path: "/t/T-a" });
		await r.until("流式开始");
		expect(distanceToEnd()).toBe(0);
		const line = [
			...document.querySelectorAll<HTMLElement>("[data-fold-key]"),
		].at(-1) as HTMLElement;
		const anchor = `[data-fold-key="${line.dataset.foldKey}"]`;
		const top = viewportTop(anchor);
		const toggle = within(line).getByRole("button", { expanded: false });
		fireEvent.click(toggle);
		await clock.advance(0);
		expect(toggle).toHaveAttribute("aria-expanded", "true");
		expect(viewportTop(anchor)).toBe(top);
		for (const label of ["正文在长", "过程在收起", "回合结束"]) {
			await r.until(label);
			expect(viewportTop(anchor), label).toBe(top);
		}
	});
});

describe("断线后补帧", () => {
	const seqs = () =>
		getThreadStore("T-a")
			.getState()
			.entries.map((e) => e.seq);
	/** 转录里各消息行的序号（第 n 条的正文以「第 n 条」开头），按显示顺序。 */
	const shown = () =>
		(
			screen
				.getByTestId("transcript")
				.textContent?.match(/第[一二三四五六七八]条/g) ?? []
		).join("");

	it("补发与本地重叠、中途再断一次：每条只显示一行，seq 连续，续传从实际收到的最后一条开始", async () => {
		const r = await replay(resumeAfterDrop, { clock, path: "/t/T-a" });
		await r.until("第一次断线前");
		expect(seqs()).toEqual([1, 2, 3, 4, 5]);
		expect(shown()).toBe("第一条第二条第三条第四条第五条第六条");

		// 这次补发还差最后一批：先不露出半截，断线前看到的（含流式中的第六条）都还在
		await r.until("补到一半");
		expect(seqs()).toEqual([1, 2, 3, 4, 5]);
		expect(shown()).toBe("第一条第二条第三条第四条第五条第六条");

		await r.until("补完");
		expect(seqs()).toEqual([1, 2, 3, 4, 5, 6, 7, 8]);
		expect(shown()).toBe("第一条第二条第三条第四条第五条第六条第七条第八条");
		expect(r.sent("sub").map((m) => m.afterSeq)).toEqual([0, 5, 7]);
	});
});

describe("切到别的线程再切回", () => {
	it("输入框的草稿、选区与焦点恢复；另一条线程的输入框不沿用", async () => {
		const r = await replay(switchThreads, { clock, path: "/t/T-a" });
		await r.until("在 A 写草稿");
		const before = composer();
		act(() => before.focus());
		fireEvent.change(before, { target: { value: "周报：登录页已修复" } });
		before.setSelectionRange(3, 6);

		await r.go("/t/T-b");
		await r.until("在 B 看进度");
		expect(screen.getByTestId("transcript")).toHaveTextContent("正在复现。");
		expect(composer()).toHaveValue("");

		await r.go("/t/T-a");
		await r.until("回到 A");
		const after = composer();
		expect(after).not.toBe(before);
		expect(after).toHaveValue("周报：登录页已修复");
		expect([after.selectionStart, after.selectionEnd]).toEqual([3, 6]);
		expect(after).toHaveFocus();
	});
});
