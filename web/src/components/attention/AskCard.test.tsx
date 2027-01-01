/** 换配置那张卡：这次批准真的收下了才写「同意换成……」，别处先处理了就照实说。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import "../../i18n";
import type { WaitingEntry } from "../../lib/inbox";
import { makeOrb } from "../../mock/fixtures";
import { clearAskDrafts } from "../../state/ask-drafts";
import { clearHeldAnswers } from "../../state/held-answers";
import { indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { AskCard } from "./AskCard";

const T = "T-0193a1b2-0000-7000-8000-0000000006a1";
const ORB = "orb-01jcz8m3w4x5y6z7a8b9c0rsz1";
const resize: Schemas["OrbResize"] = {
	id: "rsz_01JD50RESIZE00000000000001",
	orbId: ORB,
	threadId: T,
	fromType: "medium",
	toType: "large",
	reason: "内存不够",
	state: "pending",
	mode: "live",
	createdAt: 0,
};
const orb = { ...makeOrb(ORB, [T]), resize };

beforeEach(() => act(() => indexStore.getState().upsertOrb(orb)));
afterEach(() => {
	vi.restoreAllMocks();
	toastsStore.setState({ toasts: [] });
	clearHeldAnswers();
	clearAskDrafts();
});

const json = (body: unknown, status = 200) =>
	new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});

it.each([
	[
		"收下了",
		() => json({ ...resize, state: "applying" }),
		["同意换成 large", false],
	],
	[
		"别处先处理了",
		() => json({ code: "resize_not_pending", message: "x" }, 409),
		["同意换成 large", true],
	],
	[
		"环境已经换了",
		() => json({ code: "resize_orb_replaced", message: "x" }, 409),
		["同意换成 large", true],
	],
	["没送到", () => json({ code: "internal", message: "x" }, 500), null],
] as const)("批准换配置：%s", async (_, reply, want) => {
	vi.spyOn(globalThis, "fetch").mockImplementation(async (input) =>
		(input as Request).method === "POST" ? reply() : json({}, 404),
	);
	const settled = vi.fn();
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>
				<AskCard
					entry={{ key: `resize:${resize.id}`, threadId: T, since: 0, resize }}
					now={0}
					where="page"
					onSettled={settled}
				/>
			</MemoryRouter>
		</QueryClientProvider>,
	);
	vi.spyOn(performance, "now").mockReturnValue(performance.now() + 1000);
	fireEvent.click(
		document.querySelector('[data-approval="approve"]') as HTMLElement,
	);
	if (want) await waitFor(() => expect(settled).toHaveBeenCalledWith(...want));
	else {
		await screen.findByRole("alert");
		expect(settled).not.toHaveBeenCalled();
	}
});

const html = (body: string) => `<form>${body}</form>`;
const radio = (name: string, title: string) =>
	`<fieldset><legend>${title}</legend><label><input type="radio" name="${name}" value="v1">今晚发</label><label><input type="radio" name="${name}" value="v2">等周一</label></fieldset>`;

/** 线程里 agent 用表单问的那张卡；交给服务端存着。 */
function form(body: string) {
	const request = {
		type: "extension_ui_request",
		id: "r1",
		method: "form",
		html: html(body),
		askTool: true,
	};
	vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
		const r = input as Request;
		if (!r.url.endsWith("/held-answers") || r.method !== "POST")
			return json({}, 404);
		const { key } = (await r.json()) as Schemas["HoldAnswerRequest"];
		return json({
			id: "h1",
			key,
			threadId: T,
			requestId: "r1",
			state: "held",
			heldAt: 0,
			sendAt: 3000,
			remainingMs: 3000,
		} satisfies Schemas["HeldAnswer"]);
	});
	const entry: WaitingEntry = {
		key: `thread:${T}`,
		threadId: T,
		since: 0,
		input: {
			id: "n1",
			kind: "input",
			threadId: T,
			title: "",
			body: "",
			url: `/t/${T}`,
			createdAt: 0,
			deliveries: [],
			request,
		},
	};
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<AskCard entry={entry} now={0} where="page" onSettled={vi.fn()} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}
const submit = () =>
	fireEvent.click(screen.getByRole("button", { name: /^提交/ }));
const said = () =>
	waitFor(() => {
		const el = document.querySelector("[data-ask-settled] p");
		expect(el).not.toBeNull();
		return el;
	});

it("表单里选了一个：还能撤回时写出选的是什么，不写「发出去了」", async () => {
	form(radio("when", "今晚发还是等周一？"));
	expect(screen.getByRole("article").getAttribute("aria-label")).toContain(
		"今晚发还是等周一？",
	);
	fireEvent.click(screen.getByRole("radio", { name: /等周一/ }));
	submit();
	expect(await said()).toHaveTextContent(/^你选了：等周一/);
});

it("表单里两题都答了：写几题", async () => {
	form(radio("a", "第一题") + radio("b", "第二题"));
	for (const r of screen.getAllByRole("radio", { name: /今晚发/ }))
		fireEvent.click(r);
	submit();
	expect(await said()).toHaveTextContent(/^2 题都答了/);
});

it("表单里写字的：写出写了什么", async () => {
	form('<label>叫什么<input type="text" name="n"></label>');
	fireEvent.change(screen.getByRole("textbox"), { target: { value: "阿橘" } });
	submit();
	expect(await said()).toHaveTextContent(/^你写了：阿橘/);
});
