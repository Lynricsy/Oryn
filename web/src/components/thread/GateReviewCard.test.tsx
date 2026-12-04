import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ExtensionUiRequest } from "../../omp/types";
import { answerUi } from "../../state/actions";
import { UiRequestCard } from "./UiRequestCard";

vi.mock("../../state/actions", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	answerUi: vi.fn(),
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
	beforeEach(() => vi.mocked(answerUi).mockClear());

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
		expect(answerUi).toHaveBeenLastCalledWith("T-gate", {
			type: "extension_ui_response",
			id: "cfm_gate",
			value: REMEMBER,
		});
		fireEvent.click(buttons[2] as HTMLButtonElement);
		expect(answerUi).toHaveBeenLastCalledWith("T-gate", {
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
		expect(answerUi).toHaveBeenLastCalledWith("T-gate", {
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
		expect(answerUi).toHaveBeenLastCalledWith("T-gate", {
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
		expect(answerUi).toHaveBeenLastCalledWith("T-gate", {
			type: "extension_ui_response",
			id: "cfm_gate",
			value: "Approve once",
		});
	});
});
