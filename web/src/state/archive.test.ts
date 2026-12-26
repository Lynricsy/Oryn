import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Thread } from "../api/client";
import i18n from "../i18n";
import { archiveThread } from "./archive";
import { indexStore } from "./stores";
import { toastsStore } from "./toasts";

const patches: unknown[] = [];

beforeEach(() => {
	patches.length = 0;
	toastsStore.setState({ toasts: [] });
	vi.stubGlobal("fetch", async (r: Request) => {
		const body = (await r.json()) as { archived: boolean };
		patches.push(body);
		return Response.json({
			id: "T-1",
			title: "发版",
			archivedAt: body.archived ? 1 : undefined,
		});
	});
});
afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
});

it.each([
	["归档时才标的：一并撤掉", undefined, { archived: false, shipped: false }],
	["之前就标过的：交付记录留着", 5, { archived: false }],
])("撤销「归档为已交付」，%s", async (_name, shippedAt, undo) => {
	indexStore
		.getState()
		.setAll([{ id: "T-1", title: "发版", shippedAt } as unknown as Thread], 1);
	await archiveThread(i18n.t, "T-1", { shipped: true });
	const [toast] = toastsStore.getState().toasts;
	expect(toast?.text).toBe("已归档「发版」");
	toast?.action?.run();
	await vi.waitFor(() => expect(patches).toHaveLength(2));
	expect(patches[1]).toEqual(undo);
});
