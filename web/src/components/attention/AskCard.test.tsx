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
import { makeOrb } from "../../mock/fixtures";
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
	const post = vi
		.spyOn(globalThis, "fetch")
		.mockImplementation(async (input) =>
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
