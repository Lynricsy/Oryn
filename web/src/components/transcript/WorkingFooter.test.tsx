import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import type { Thread } from "../../api/client";
import "../../i18n";
import { getThreadStore } from "../../state/stores";
import { WaitingBar } from "../composer/WaitingBar";
import { WorkingFooter } from "./WorkingFooter";

const TID = "T-footer";
afterEach(cleanup);

function show(error?: Thread["error"], state: Thread["state"] = "error") {
	act(() =>
		getThreadStore(TID)
			.getState()
			.patchLocal({
				agentStatus: "exited",
				thread: { id: TID, state, error } as Thread,
				waiting: ["a", "b"].map((key) => ({
					key,
					text: key,
					dispatched: false,
				})) as never,
			}),
	);
	render(
		<>
			<WorkingFooter threadId={TID} />
			<WaitingBar threadId={TID} />
		</>,
	);
}

describe("agent 退出之后", () => {
	it("没能启动、不会自动重启：不说等待重启，消息写明点「重试」后继续发送", async () => {
		show({ kind: "agent_failed", reason: "x" });
		expect(screen.queryByText(/等待重启/)).toBeNull();
		expect(
			await screen.findByText("2 条消息已保留，点「重试」后按顺序继续发送"),
		).toBeInTheDocument();
	});

	it("还会重启：照旧显示等待重启与继续发送", async () => {
		show(undefined, "idle");
		expect(screen.getByText("agent 已退出，等待重启…")).toBeInTheDocument();
		expect(
			await screen.findByText("2 条消息还没送出，会继续发送"),
		).toBeInTheDocument();
	});

	it("就绪过之后重启用尽：说明发送消息会重新启动", () => {
		show();
		expect(screen.queryByText(/等待重启/)).toBeNull();
		expect(screen.getByText(/发送消息会重新启动它/)).toBeInTheDocument();
	});
});
