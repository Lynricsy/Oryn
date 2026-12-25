import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { Schemas } from "../../api/client";
import i18n from "../../i18n";
import { ConfigApply, copiesKey } from "./ConfigApply";

const T = "T-0193a1b2-0000-7000-8000-00000000a001";
const COPY: Schemas["ConfigCopy"] = {
	id: "cfc_1",
	path: "config.yml",
	outcome: "replaced",
	kind: "modified",
	size: 1,
	createdAt: 1,
	seen: true,
};
const preview = (revision: string): Schemas["ConfigApplyPreview"] => ({
	mode: "keys",
	changes: [
		{ current: "a: 2", next: "a: 3", conflict: true, secret: false },
		{ next: "b: 1", conflict: false, secret: false },
		{ next: "key: [REDACTED]", conflict: false, secret: true },
	],
	extras: [],
	skipped: [],
	deletions: 0,
	revision,
	reach: { projects: ["Oryn"], running: 2, later: 5 },
});

/** 依次用掉的应答，键是「方法 最后一段路径」 */
let replies: Record<string, (() => Response)[]>;
let sent: { method: string; body: unknown }[];

beforeEach(() => {
	sent = [];
	vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
		const req = new Request(input as RequestInfo, init);
		const key = `${req.method} ${new URL(req.url).pathname.split("/").at(-1)}`;
		if (req.method !== "GET") {
			const text = await req.text();
			sent.push({
				method: req.method,
				body: text ? JSON.parse(text) : undefined,
			});
		}
		const next = replies[key]?.shift();
		if (!next) throw new Error(`没有准备应答：${key}`);
		return next();
	});
});
afterEach(() => vi.restoreAllMocks());

const json =
	(body: unknown, status = 200) =>
	() =>
		Response.json(body, { status });
const conflict = (code: string) => json({ code, message: code }, 409);
const t = (key: string, args?: object) => i18n.t(key as never, args as never);

function mount(copy = COPY) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	const refreshed = vi.spyOn(client, "invalidateQueries");
	render(
		<QueryClientProvider client={client}>
			<ConfigApply threadId={T} copy={copy} />
		</QueryClientProvider>,
	);
	return refreshed;
}

const button = (key: string, args?: object) =>
	screen.findByRole("button", { name: t(key, args) as string });

test("先说明影响范围；这里也改过的默认不选、含密钥的不能选，只提交选中的", async () => {
	replies = {
		"GET apply": [json(preview("r1"))],
		"POST apply": [json({ id: "cfa_1", target: "global", createdAt: 1 })],
	};
	const refreshed = mount();
	await userEvent.click(await button("configCopies.apply.toGlobal"));
	expect(await screen.findByTestId("config-reach")).toHaveTextContent("Oryn");
	const boxes = screen.getAllByRole("checkbox");
	expect(boxes.map((b) => (b as HTMLInputElement).checked)).toEqual([
		false,
		true,
		false,
	]);
	expect(boxes[2]).toBeDisabled();
	expect(sent).toEqual([]);

	await userEvent.click(boxes[0] as HTMLElement);
	await userEvent.click(
		await button("configCopies.apply.submit", { count: 2 }),
	);
	await waitFor(() =>
		expect(screen.queryByTestId("config-apply")).not.toBeInTheDocument(),
	);
	expect(sent).toEqual([
		{
			method: "POST",
			body: { target: "global", revision: "r1", accept: [0, 1] },
		},
	]);
	expect(refreshed).toHaveBeenCalledWith({
		queryKey: copiesKey(T),
		exact: true,
	});
});

test("预览之后又变过：不算成功，换成最新的差异重新选", async () => {
	replies = {
		"GET apply": [json(preview("r1")), json(preview("r2"))],
		"POST apply": [
			conflict("config_changed"),
			json({ id: "cfa_1", target: "global", createdAt: 1 }),
		],
	};
	mount();
	await userEvent.click(await button("configCopies.apply.toGlobal"));
	await userEvent.click(
		await button("configCopies.apply.submit", { count: 1 }),
	);
	expect(
		await screen.findByText(t("errors.config_changed") as string),
	).toBeInTheDocument();
	await userEvent.click(
		await button("configCopies.apply.submit", { count: 1 }),
	);
	await waitFor(() => expect(sent).toHaveLength(2));
	expect(sent[1]?.body).toMatchObject({ revision: "r2" });
});

test("撤回时发现之后又改过：不整个盖回去，列出差异让主人选恢复哪几处", async () => {
	replies = {
		"DELETE cfa_1": [conflict("config_changed_since")],
		"GET cfa_1": [json(preview("u1"))],
		"POST cfa_1": [() => new Response(null, { status: 204 })],
	};
	mount({
		...COPY,
		applied: [
			{ id: "cfa_1", target: "project", projectName: "Oryn", createdAt: 1 },
		],
	});
	await userEvent.click(
		within(screen.getByTestId("config-applied")).getByRole("button"),
	);
	expect(
		await screen.findByText(t("configCopies.apply.changedSince") as string),
	).toBeInTheDocument();
	await userEvent.click(
		await button("configCopies.apply.submitUndo", { count: 1 }),
	);
	await waitFor(() =>
		expect(screen.queryByTestId("config-apply")).not.toBeInTheDocument(),
	);
	expect(sent.at(-1)).toEqual({
		method: "POST",
		body: { revision: "u1", accept: [1] },
	});
});
