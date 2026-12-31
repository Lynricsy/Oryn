/** 旁问卡：一直写明有没有转给主任务；没转的能改成引导，已转的不给按钮。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import i18n from "../../i18n";
import { realtime } from "../../realtime/socket";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { applyFrame } from "../../state/thread-reducer";
import { AsideCard } from "./AsideCard";
import { TranscriptContext } from "./context";

const T = "T-aside";

function show(aside: Partial<Schemas["ThreadAside"]>, readOnly = false) {
	const full: Schemas["ThreadAside"] = {
		id: "asd_1",
		afterSeq: 1,
		question: "为什么用游标",
		answer: "",
		request: "",
		status: "done",
		handling: "none",
		createdAt: 1,
		...aside,
	};
	getThreadStore(T).setState({ asides: { asd_1: full } });
	render(
		<TranscriptContext.Provider
			value={{
				threadId: T,
				toolResults: new Map(),
				liveTools: {},
				subagents: {},
				openSubagent: vi.fn(),
				forkFrom: vi.fn(),
				rewindTo: vi.fn(),
				labelEntry: vi.fn(),
				readOnly,
			}}
		>
			<AsideCard id="asd_1" />
		</TranscriptContext.Provider>,
	);
}

const steer = () =>
	screen.queryByRole("button", { name: i18n.t("aside.steer") });

beforeEach(() => {
	vi.restoreAllMocks();
	resetThreadStores();
});

it("没转给主任务的可以改成引导：带上旁问的 id，重复点不会再发", async () => {
	let done = () => {};
	const cmd = vi
		.spyOn(realtime, "cmd")
		.mockImplementation(() => new Promise((r) => (done = () => r({}))));
	show({ answer: "因为快" });
	expect(screen.getByText(i18n.t("aside.handling.none"))).toBeInTheDocument();
	fireEvent.click(steer() as HTMLElement);
	fireEvent.click(steer() as HTMLElement);
	expect(cmd).toHaveBeenCalledTimes(1);
	expect(cmd).toHaveBeenCalledWith(T, {
		type: "prompt",
		message: "为什么用游标",
		streamingBehavior: "steer",
		orynAsideSteer: "asd_1",
	});
	await act(async () => done());
});

it("已转、退回、在答和只读时没有「改成引导」", () => {
	for (const [aside, readOnly] of [
		[{ handling: "sent" }, false],
		[{ handling: "returned", status: "failed" }, false],
		[{ status: "running" }, false],
		[{}, true],
	] as const) {
		document.body.innerHTML = "";
		show(aside, readOnly);
		expect(steer()).toBeNull();
	}
});

it("终态已经去掉实际的转交块，回答里的示例仍应可读", () => {
	show({ answer: "示例：`<inject>换一个</inject>`。已转告", handling: "sent" });
	expect(screen.getByTestId("aside-card")).toHaveTextContent("换一个");
});

it("增量接在回答后面；写给主任务的那一段不当成回答显示", () => {
	show({ status: "running", answer: "好，" });
	act(() =>
		getThreadStore(T).setState((s) =>
			applyFrame(s, {
				type: "oryn_aside_delta",
				id: "asd_1",
				delta: "照改。<inject>改用 B</inj",
			}),
		),
	);
	expect(screen.getByText("好，照改。")).toBeInTheDocument();
	expect(screen.queryByText(/改用 B/)).toBeNull();
});
