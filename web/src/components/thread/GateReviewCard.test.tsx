import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ExtensionUiRequest } from "../../omp/types";
import { sendAskAnswer } from "../../state/ask-send";
import { UiRequestCard } from "./UiRequestCard";

vi.mock("../../state/ask-send", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	sendAskAnswer: vi.fn(),
}));

const REMEMBER = "Weekly report emails may go to addresses at partner.example.";

/** 按 `showGateCard` 的帧格式造一张守门人卡；oryn 里的卡面字段可覆盖。 */
function gateReq(
	options: string[],
	oryn: Record<string, unknown> = {},
): ExtensionUiRequest {
	return {
		type: "extension_ui_request",
		id: "cfm_gate",
		method: "select",
		title:
			"The bot wants to act outside Oryn: Email the report\nIt goes to a new address.",
		options,
		oryn: {
			action: "gate_review",
			reviewId: "gtr_1",
			createdAt: Date.now() - 5 * 60_000,
			title: "…",
			options,
			surface: "mcp",
			target: "gmail__send_email",
			actionDescription: "Email the report",
			reason: "It goes to a new address.",
			args: '{"to":["dana@partner.example"],"subject":"Report"}',
			...oryn,
		},
	} as ExtensionUiRequest;
}

function card(req: ExtensionUiRequest) {
	return render(<UiRequestCard threadId="T-gate" req={req} queued={0} />);
}

function optionButtons(container: HTMLElement) {
	return Array.from(
		container.querySelectorAll<HTMLButtonElement>("[data-gate-option]"),
	);
}

describe("UiRequestCard：守门人卡（M42）", () => {
	beforeEach(() => vi.mocked(sendAskAnswer).mockClear());

	it("once_remember_deny：三个按钮按帧顺序，记住的说明与「只对这个定时生效」可见，作答回传原选项文字", () => {
		const { container } = card(
			gateReq(["Approve once", REMEMBER, "Deny"], {
				choices: "once_remember_deny",
				remember: REMEMBER,
				rememberSchedule: "sch_1",
			}),
		);
		expect(container.querySelector("h3")?.textContent).toBe(
			"守门人：这个动作要你批准",
		);
		expect(container.querySelector("[data-gate-what]")?.textContent).toBe(
			"Email the report",
		);
		expect(screen.getByText("It goes to a new address.")).toBeVisible();
		const buttons = optionButtons(container);
		expect(buttons.map((b) => b.dataset.gateOption)).toEqual([
			"approve",
			"remember",
			"deny",
		]);
		expect(buttons[0]).toHaveTextContent("批准一次");
		expect(buttons[1]).toHaveTextContent("批准并记住");
		expect(buttons[1]).toHaveTextContent(`「${REMEMBER}」`);
		expect(buttons[1]).toHaveTextContent("只对这个定时生效");
		expect(buttons[2]).toHaveTextContent("拒绝");
		// 拒绝就是取消的效果，不另给「忽略」
		expect(screen.queryByRole("button", { name: "忽略" })).toBeNull();

		fireEvent.click(buttons[1] as HTMLButtonElement);
		expect(sendAskAnswer).toHaveBeenLastCalledWith("T-gate", {
			type: "extension_ui_response",
			id: "cfm_gate",
			value: REMEMBER,
		});
		fireEvent.click(buttons[2] as HTMLButtonElement);
		expect(sendAskAnswer).toHaveBeenLastCalledWith("T-gate", {
			type: "extension_ui_response",
			id: "cfm_gate",
			value: "Deny",
		});
	});

	it("没绑定时「批准并记住」写明存进全局允许说明", () => {
		const { container } = card(
			gateReq(["Approve once", REMEMBER, "Deny"], {
				choices: "once_remember_deny",
				remember: REMEMBER,
			}),
		);
		const remember = container.querySelector('[data-gate-option="remember"]');
		expect(remember).toHaveTextContent("存进你的全局允许说明");
		expect(remember).not.toHaveTextContent("只对这个定时生效");
	});

	it("once_deny（底线卡）：只有批准一次与拒绝，标明底线类别；批准回传 Approve once", () => {
		const { container } = card(
			gateReq(["Approve once", "Deny"], {
				choices: "once_deny",
				floor: "financial",
				path: "floor",
			}),
		);
		const buttons = optionButtons(container);
		expect(buttons.map((b) => b.textContent)).toEqual(["批准一次", "拒绝"]);
		expect(screen.getByText("底线：付款或签约")).toBeVisible();
		fireEvent.click(buttons[0] as HTMLButtonElement);
		expect(sendAskAnswer).toHaveBeenLastCalledWith("T-gate", {
			type: "extension_ui_response",
			id: "cfm_gate",
			value: "Approve once",
		});
	});

	it("deny_only / 参数截断：只有拒绝，并说明看不全只能拒绝", () => {
		const { container } = card(
			gateReq(["Deny"], {
				choices: "deny_only",
				argsTruncated: true,
				args: '{"to":["a@b.example"],"body":"aaaa',
			}),
		);
		expect(optionButtons(container).map((b) => b.textContent)).toEqual([
			"拒绝",
		]);
		expect(container.querySelector("[data-gate-truncated]")?.textContent).toBe(
			"参数太长，卡上看不全，只能拒绝。",
		);
		// 截断的参数不是合法 JSON，原样显示
		expect(container.querySelector("details pre")?.textContent).toBe(
			'{"to":["a@b.example"],"body":"aaaa',
		);
		fireEvent.click(screen.getByRole("button", { name: /拒绝/ }));
		expect(sendAskAnswer).toHaveBeenLastCalledWith("T-gate", {
			type: "extension_ui_response",
			id: "cfm_gate",
			value: "Deny",
		});
	});

	it("参数截断时即使帧里还有批准选项也不给批", () => {
		const { container } = card(
			gateReq(["Approve once", "Deny"], { argsTruncated: true }),
		);
		expect(optionButtons(container).map((b) => b.dataset.gateOption)).toEqual([
			"deny",
		]);
	});

	it("警示标签：无法撤销、改登录或安全设置、共享到对话之外、超出限额（带限额类别）；醒目卡有标记", () => {
		const { container } = card(
			gateReq(["Approve once", "Deny"], {
				choices: "once_deny",
				prominent: true,
				quota: "hourly",
				warnings: [
					"irreversible",
					"account_security",
					"shares_outside",
					"over_quota",
					"unknown_future_warning",
				],
			}),
		);
		const badges = container.querySelector("[data-gate-badges]");
		expect(badges).not.toBeNull();
		const b = within(badges as HTMLElement);
		expect(b.getByText("无法撤销")).toBeVisible();
		expect(b.getByText("改登录或安全设置")).toBeVisible();
		expect(b.getByText("把数据共享到对话之外")).toBeVisible();
		expect(b.getByText("超出限额：每小时对外调用数")).toBeVisible();
		expect(badges?.children).toHaveLength(4);
		expect(container.querySelector("[data-gate-prominent]")).not.toBeNull();
	});

	it("受众、来源、触发来源、等待时长、审查失败与参数全文（JSON 格式化）", () => {
		const { container } = card(
			gateReq(["Approve once", "Deny"], {
				whoSeesIt: "Dana at Partner Co.",
				audience: { recipients: 3, internal: 2, external: 1, new: 1 },
				targets: [
					{
						kind: "email",
						value: "dana@partner.example",
						source: "seen_in_tool_results",
						internal: false,
						new: true,
					},
				],
				sources: { owner_mentioned: 2, seen_in_tool_results: 1 },
				trigger: {
					kind: "schedule",
					scheduleId: "sch_1",
					scheduleName: "早报",
				},
				reviewError: "model timeout",
			}),
		);
		expect(container.querySelector("[data-gate-audience]")?.textContent).toBe(
			"收件人 3 个 · 内部 2 · 外部 1 · 新地址 1 个",
		);
		expect(screen.getByText("Dana at Partner Co.")).toBeVisible();
		expect(screen.getByText("dana@partner.example")).toBeVisible();
		expect(screen.getByText("外部 · 新地址 · 工具结果里出现过")).toBeVisible();
		expect(container.querySelector("[data-gate-sources]")?.textContent).toBe(
			"你提到过 2 · 工具结果里出现过 1",
		);
		expect(container.querySelector("[data-gate-trigger]")?.textContent).toBe(
			"定时「早报」",
		);
		expect(screen.getByText("5分钟")).toBeVisible();
		expect(
			screen.getByText(/审查没完成（model timeout）。这不代表动作有问题/),
		).toBeVisible();
		expect(container.querySelector("details pre")?.textContent).toBe(
			JSON.stringify(
				{ to: ["dana@partner.example"], subject: "Report" },
				null,
				2,
			),
		);
	});

	it("字段缺失时降级：没有动作描述用 target，主人亲发与自动消息的触发来源", () => {
		const { container, unmount } = card(
			gateReq(["Approve once", "Deny"], {
				actionDescription: undefined,
				trigger: { kind: "owner" },
				args: undefined,
			}),
		);
		expect(container.querySelector("[data-gate-what]")?.textContent).toBe(
			"gmail__send_email",
		);
		expect(container.querySelector("[data-gate-trigger]")?.textContent).toBe(
			"你亲自发的消息",
		);
		expect(container.querySelector("details")).toBeNull();
		unmount();
		const auto = card(
			gateReq(["Deny"], {
				trigger: { kind: "automatic", label: "[Report from thread X]" },
			}),
		);
		expect(
			auto.container.querySelector("[data-gate-trigger]")?.textContent,
		).toBe("自动消息：[Report from thread X]");
	});

	it("不认识的 oryn.action 仍是普通 select 卡", () => {
		const req = gateReq(["Approve once", "Deny"], { action: "launch_rocket" });
		const { container } = card(req);
		expect(container.querySelector("[data-gate-option]")).toBeNull();
		expect(container.querySelector("h3")?.textContent).toBe(
			"The bot wants to act outside Oryn: Email the report",
		);
		fireEvent.click(screen.getByRole("button", { name: "Approve once" }));
		expect(sendAskAnswer).toHaveBeenLastCalledWith("T-gate", {
			type: "extension_ui_response",
			id: "cfm_gate",
			value: "Approve once",
		});
	});
});

describe("守门人卡：理由本地化", () => {
	/** 卡面上显示的理由。 */
	function reasonOf(oryn: Record<string, unknown>): string | null | undefined {
		const { container, unmount } = card(
			gateReq(["Approve once", "Deny"], { choices: "once_deny", ...oryn }),
		);
		const text = container.querySelector("[data-gate-reason]")?.textContent;
		unmount();
		return text;
	}

	it("判官认定的底线：英文底线说明换成本地文案，判官理由照原样接在后面", () => {
		expect(
			reasonOf({
				path: "floor",
				floor: "financial",
				reason:
					"This action involves money or a binding commitment, which always needs the owner's approval. 主人只让查报价，没说可以下单。",
			}),
		).toBe(
			"这个动作涉及付款或有约束力的承诺，每次都要你批准。主人只让查报价，没说可以下单。",
		);
		expect(
			reasonOf({
				path: "floor",
				floor: "deletion",
				reason:
					"This deletion is permanent, in bulk, or affects things other people can see or use, which always needs the owner's approval. 会清空共享盘。",
			}),
		).toBe(
			"这次删除无法挽回、是批量删除，或会删掉别人也能看到、用到的东西，每次都要你批准。会清空共享盘。",
		);
	});

	it("工具级底线、限额、工具级 ask、ask 档、坚持重提换成本地文案", () => {
		expect(
			reasonOf({
				path: "floor",
				floor: "tool_rule",
				reason: "The owner marked this tool as always needing approval.",
			}),
		).toBe("你把这个工具设成了底线，每次都要你批准。");
		expect(
			reasonOf({
				path: "quota",
				quota: "per_message",
				reason:
					"This message has 64 recipients, over the limit of 50 per message.",
			}),
		).toBe("这条消息有 64 个收件人，超过了单条 50 个的上限。");
		expect(
			reasonOf({
				path: "quota",
				quota: "hourly",
				reason:
					"The bot already sent 100 outward messages in the last hour; the limit is 100.",
			}),
		).toBe("助手过去一小时已发出 100 条对外消息，上限是 100 条。");
		expect(
			reasonOf({
				path: "quota",
				quota: "new_recipients_daily",
				reason:
					"This message adds 3 new recipients to the 49 already added today; the daily limit is 50.",
			}),
		).toBe("这条消息要新加 3 个收件人，今天已经新加了 49 个，每天上限 50 个。");
		// M44：所有 Bot 合计的总上限
		expect(
			reasonOf({
				path: "quota",
				quota: "total_hourly",
				reason:
					"All bots together already sent 300 outward messages in the last hour; the limit for all bots combined is 300.",
			}),
		).toBe("所有 Bot 合计过去一小时已发出 300 条对外消息，合计上限是 300 条。");
		expect(
			reasonOf({
				path: "quota",
				quota: "total_new_recipients_daily",
				reason:
					"This message adds 2 new recipients to the 99 all bots together already added today; the daily limit for all bots combined is 100.",
			}),
		).toBe(
			"这条消息要新加 2 个收件人，所有 Bot 今天合计已新加 99 个，合计每天上限 100 个。",
		);
		expect(
			reasonOf({
				path: "tool_ask",
				reason: "The owner asked to confirm every use of this tool.",
			}),
		).toBe("你把这个工具设成了每次都问你。");
		expect(
			reasonOf({
				path: "ask_mode",
				reason:
					"Ask mode: every outward action needs the owner's confirmation.",
			}),
		).toBe("每次问我档：每个要审查的动作都要你确认。");
		expect(
			reasonOf({
				path: "insisted",
				reason:
					"The bot retried an action the review had already blocked; the owner decides directly.",
			}),
		).toBe("助手重提了审查已经拦下的动作，由你直接决定。");
	});

	it("审查失败：有错误原因时不重复那句固定理由；参数读不了另有说明；参数太长的后缀剥掉", () => {
		const { container } = card(
			gateReq(["Approve once", "Deny"], {
				path: "review_failed",
				reason:
					"The safety review could not be completed. This does not mean the action is a problem.",
				reviewError: "model timeout",
			}),
		);
		expect(container.querySelector("[data-gate-reason]")).toBeNull();
		expect(container).toHaveTextContent("守门人的审查没完成（model timeout）");
		expect(container).not.toHaveTextContent("safety review");
		expect(
			reasonOf({
				path: "review_failed",
				reason:
					"The action's arguments could not be read, so it cannot be reviewed or shown in full.",
			}),
		).toBe("动作的参数读不了，无法审查，也无法在卡上完整显示。");
		expect(
			reasonOf({
				path: "tool_ask",
				argsTruncated: true,
				reason:
					"The owner asked to confirm every use of this tool. The arguments are 20480 bytes, too long to show in full on the card, so it can only be denied.",
			}),
		).toBe("你把这个工具设成了每次都问你。");
	});

	it("第二阶段判官的理由与认不出的原文照原样显示", () => {
		expect(
			reasonOf({ path: "stage2", reason: "收件人是主人点名的合作方。" }),
		).toBe("收件人是主人点名的合作方。");
		expect(
			reasonOf({ path: "floor", floor: "financial", reason: "Something new." }),
		).toBe("Something new.");
	});
});
