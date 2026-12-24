import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import i18n from "../../i18n";
import { applyWithheld, resetWithheld } from "../../state/withheld";
import { RecallNotices } from "./RecallNotices";

const T = "T-01a2a210-0116-707e-9369-0ff293703b8e";
const recall = (
	key: string,
	status: Schemas["WithheldRecall"]["status"],
	subagentId?: string,
): Schemas["WithheldRecall"] => ({
	key,
	status,
	subagentId,
	message: `正文 ${key}`,
	images: ["shot.png"],
	inline: true,
	createdAt: 1,
});
const record = (recalls: Schemas["WithheldRecall"][]) => ({
	rev: 1,
	items: [],
	redactions: [],
	recalls,
});

beforeEach(resetWithheld);
afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
});

it("写明哪条消息、哪张图、送达了谁；结果变化时跟着变，不把没确认的说成已撤回", async () => {
	render(<RecallNotices threadId={T} />);
	expect(screen.queryByTestId("recall-notices")).toBeNull();
	act(() =>
		applyWithheld(
			T,
			record([recall("a", "pending"), recall("b", "unknown", "Scout")]),
		),
	);
	const rows = screen.getAllByRole("listitem");
	expect(rows[0]).toHaveTextContent(i18n.t("composer.recall.pending"));
	expect(rows[0]).toHaveTextContent("正文 a");
	expect(rows[0]).toHaveTextContent("shot.png");
	expect(rows[1]).toHaveTextContent("子 agent Scout");
	// 没有结果的不能收起
	expect(screen.getAllByRole("button")).toHaveLength(1);
	act(() => applyWithheld(T, record([recall("a", "read")])));
	expect(screen.getByRole("listitem")).toHaveTextContent(
		i18n.t("composer.recall.read", { agent: "agent" }),
	);
	act(() => applyWithheld(T, record([])));
	expect(screen.queryByTestId("recall-notices")).toBeNull();
});

it("看过后收起，服务端没收下时留着", async () => {
	let status = 500;
	const calls: string[] = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			calls.push(`${req.method} ${new URL(req.url).pathname}`);
			return status === 204
				? new Response(null, { status })
				: Response.json({ code: "internal", message: "x" }, { status });
		}),
	);
	applyWithheld(T, record([recall("a", "read")]));
	render(<RecallNotices threadId={T} />);
	const dismiss = () =>
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("composer.recall.dismiss") }),
		);
	dismiss();
	await waitFor(() => expect(calls).toHaveLength(1));
	expect(screen.getByRole("listitem")).toBeInTheDocument();
	status = 204;
	dismiss();
	await waitFor(() =>
		expect(screen.queryByTestId("recall-notices")).toBeNull(),
	);
	expect(calls[1]).toBe(`DELETE /api/v1/threads/${T}/composer-draft/recalls/a`);
});

it("环境里的副本还没删掉时一直列着、不能收起，不说成空消息", () => {
	applyWithheld(
		T,
		record([
			{ ...recall("copies", "copy"), message: "", images: ["shot.png"] },
		]),
	);
	render(<RecallNotices threadId={T} />);
	const row = screen.getByRole("listitem");
	expect(row).toHaveTextContent(i18n.t("composer.recall.copy"));
	expect(row).toHaveTextContent("shot.png");
	expect(row).not.toHaveTextContent(i18n.t("composer.recall.noText"));
	expect(screen.queryByRole("button")).toBeNull();
	act(() => applyWithheld(T, record([])));
	expect(screen.queryByTestId("recall-notices")).toBeNull();
});

it("消息、原图、环境里的副本分开写：只给了路径、副本删掉了都不说成看过或没看过", () => {
	render(<RecallNotices threadId={T} />);
	const rows = (list: Schemas["WithheldRecall"][]) => {
		act(() => applyWithheld(T, record(list)));
		return screen.getAllByRole("listitem");
	};
	const text = (k: "sentInline" | "sentPath" | "copyDeleted" | "copyLeft") =>
		i18n.t(`composer.recall.${k}`);
	const [inline, path, left] = rows([
		{ ...recall("a", "read"), copy: "deleted" },
		{ ...recall("b", "read"), inline: false, copy: "left" },
		{ ...recall("copies", "copy"), message: "", inline: false, copy: "left" },
	]);
	expect(inline).toHaveTextContent(text("sentInline"));
	expect(inline).toHaveTextContent(text("copyDeleted"));
	expect(path).toHaveTextContent(text("sentPath"));
	expect(path).not.toHaveTextContent(text("sentInline"));
	expect(path).toHaveTextContent(text("copyLeft"));
	expect(left).toHaveTextContent(i18n.t("composer.recall.copyHint"));
	expect(left).not.toHaveTextContent(text("sentPath"));
	// 只剩环境里的副本：删掉后自动消失，不能收起
	expect(screen.getAllByRole("button")).toHaveLength(2);
});
