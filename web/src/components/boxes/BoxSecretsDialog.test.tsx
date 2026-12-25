/** app 的密钥对话框：隐藏的值删掉就找不回来，要先确认；明文的值直接删，并能撤销；读不到时不说「还没有密钥」。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Box, BoxApp } from "../../api/box-queries";
import i18n from "../../i18n";
import { toastsStore } from "../../state/toasts";
import { ConfirmHost } from "../ui/ConfirmHost";
import { Toasts } from "../ui/Toasts";
import { SecretsDialog } from "./BoxDialogs";

const t = i18n.t.bind(i18n);
const box = { id: "box_1", name: "web" } as Box;
const app = { name: "shop", live: true } as unknown as BoxApp;

let calls: { method: string; name: string; body?: unknown }[];
let down: boolean;

beforeEach(() => {
	calls = [];
	down = false;
	vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
		const req = input instanceof Request ? input : new Request(String(input));
		const name = new URL(req.url).pathname.split("/").at(-1) ?? "";
		if (req.method === "GET")
			return down
				? Response.json(
						{ code: "internal", message: "database is locked" },
						{ status: 500 },
					)
				: Response.json({
						secrets: [
							{ name: "DATABASE_URL", secret: true, updatedAt: 1 },
							{ name: "MODE", secret: false, value: "prod", updatedAt: 1 },
						],
					});
		calls.push({
			method: req.method,
			name,
			...(req.method === "PUT" ? { body: await req.json() } : {}),
		});
		return Response.json({ name, secret: false, updatedAt: 2 });
	});
});

afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
	toastsStore.setState({ toasts: [] });
});

function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<SecretsDialog box={box} app={app} onClose={() => {}} />
				<ConfirmHost />
				<Toasts />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const remove = async (name: string) =>
	fireEvent.click(
		await screen.findByRole("button", {
			name: t("boxes.secrets.remove", { name }),
		}),
	);

it("删除隐藏的密钥先确认，写明密钥与应用；取消后还在", async () => {
	mount();
	await remove("DATABASE_URL");
	const title = t("boxes.secrets.deleteTitle", {
		name: "DATABASE_URL",
		app: "shop",
	});
	expect(screen.getByRole("dialog", { name: title })).toBeVisible();
	fireEvent.click(screen.getByTestId("confirm-cancel"));
	await waitFor(() =>
		expect(screen.queryByRole("dialog", { name: title })).toBeNull(),
	);
	expect(calls).toEqual([]);

	await remove("DATABASE_URL");
	fireEvent.click(screen.getByTestId("confirm-ok"));
	await waitFor(() =>
		expect(calls).toEqual([{ method: "DELETE", name: "DATABASE_URL" }]),
	);
});

it("删除明文变量不确认，撤销后按原值写回", async () => {
	mount();
	await remove("MODE");
	fireEvent.click(
		await screen.findByRole("button", { name: t("boxes.secrets.undo") }),
	);
	await waitFor(() =>
		expect(calls).toEqual([
			{ method: "DELETE", name: "MODE" },
			{ method: "PUT", name: "MODE", body: { value: "prod", secret: false } },
		]),
	);
});

it("删除后又写入同名的新值：先前的撤销不再出现，不会盖掉新值", async () => {
	mount();
	await remove("MODE");
	await screen.findByRole("button", { name: t("boxes.secrets.undo") });
	fireEvent.change(
		screen.getByRole("textbox", { name: t("boxes.secrets.name") }),
		{ target: { value: "MODE" } },
	);
	fireEvent.click(screen.getByRole("button", { name: t("boxes.secrets.add") }));
	await waitFor(() => expect(calls.at(-1)?.method).toBe("PUT"));
	expect(
		screen.queryByRole("button", { name: t("boxes.secrets.undo") }),
	).toBeNull();
});

it("读取失败时给重试，不说还没有密钥", async () => {
	down = true;
	mount();
	const retry = await screen.findByRole("button", {
		name: t("loadState.retry"),
	});
	expect(screen.queryByText(t("boxes.secrets.empty"))).toBeNull();
	down = false;
	fireEvent.click(retry);
	expect(await screen.findByText("DATABASE_URL")).toBeVisible();
});
