/** 公开作品的卡：缩略图只认要公开的那一版，别的版本顶上来的不显示。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import "../../i18n";
import { AskExhibit } from "./AskExhibit";

beforeEach(() => {
	URL.createObjectURL = vi.fn(() => "blob:thumb");
	URL.revokeObjectURL = vi.fn();
});
afterEach(() => vi.unstubAllGlobals());

function show(reply: () => Response) {
	const asked = vi.fn(async (_: RequestInfo | URL) => reply());
	vi.stubGlobal("fetch", asked);
	const view = render(
		<QueryClientProvider client={new QueryClient()}>
			<AskExhibit show={{ is: "page", id: "art_1", version: 4, facts: [] }} />
		</QueryClientProvider>,
	);
	return {
		asked,
		img: () => view.container.querySelector("[data-ask-sheet] img"),
		icon: () => view.container.querySelector("[data-ask-sheet] svg"),
	};
}

const jpeg = (cache: string) => () =>
	new Response("jpeg", { headers: { "cache-control": cache } });

it("正好是这一版：显示图", async () => {
	const v = show(jpeg("private, max-age=31536000, immutable"));
	await waitFor(() => expect(v.img()).toHaveAttribute("src", "blob:thumb"));
	expect(String(v.asked.mock.calls[0]?.[0])).toBe(
		"/api/v1/artifacts/art_1/thumbnail?version=4",
	);
});

it.each([
	["更早一版顶上来的 200", jpeg("private, no-cache")],
	["没有缩略图", () => new Response("{}", { status: 404 })],
])("%s：只显示文件图标", async (_, reply) => {
	const v = show(reply);
	await waitFor(() => expect(v.asked).toHaveBeenCalled());
	await new Promise((r) => setTimeout(r, 20));
	expect(v.img()).toBeNull();
	expect(v.icon()).not.toBeNull();
});
