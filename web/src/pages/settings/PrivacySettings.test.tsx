/**
 * 设置 → 隐私与数据：列出接收方；助手联网的同意可撤回、可再允许；iOS App 另有本机同意可撤回；没有接收方时给空态；
 * 隐私政策链接；健康数据的同意单独开关。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
	type AiDataConsent,
	IOS_CONSENT_STORAGE,
} from "../../api/ai-consent-queries";
import type { HealthSettings } from "../../api/health-queries";
import { host } from "../../lib/host";
import { answerConfirm } from "../../test/confirm";
import PrivacySettings from "./PrivacySettings";

const CONSENTED: AiDataConsent = {
	recipients: [
		{
			id: "model:openai",
			name: "OpenAI",
			host: "api.openai.com",
			purposes: ["chat"],
		},
		{ id: "web:public", name: "Web", purposes: ["web"] },
	],
	consentedAt: Date.UTC(2026, 10, 27, 8),
	consentedRecipientIds: ["model:openai", "web:public"],
	required: false,
};

const NO_HEALTH: HealthSettings = {
	consentedAt: null,
	lastSyncAt: null,
	metrics: [],
};

let deletes: number;
let puts: unknown[];
let healthPuts: unknown[];

function renderWith(state: AiDataConsent, health = NO_HEALTH) {
	deletes = 0;
	puts = [];
	healthPuts = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			if (new URL(input.url).pathname.endsWith("/settings/health")) {
				if (input.method !== "PUT") return Response.json(health);
				healthPuts.push(await input.json());
				return Response.json(NO_HEALTH);
			}
			if (input.method === "DELETE") {
				deletes++;
				return Response.json({
					...state,
					consentedAt: null,
					consentedRecipientIds: [],
					required: true,
				});
			}
			if (input.method === "PUT") {
				puts.push(await input.json());
				return Response.json(state);
			}
			return Response.json(state);
		}),
	);
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>
				<PrivacySettings />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 设置页里的一个分组。 */
function group(id: string) {
	const el = document.getElementById(id);
	if (!el) throw new Error(`没有分组 ${id}`);
	return within(el);
}

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	localStorage.clear();
});

describe("PrivacySettings", () => {
	it("网页：列出接收方，没有 AI 数据共享的同意；助手联网撤回先确认再 DELETE，之后可再允许", async () => {
		renderWith(CONSENTED);
		expect(await screen.findByText("OpenAI")).toBeInTheDocument();
		expect(screen.getByText("api.openai.com")).toBeInTheDocument();
		const ai = group("ai-consent");
		expect(ai.getByText(/2026.* 同意$/)).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "隐私政策" })).toHaveAttribute(
			"href",
			"https://docs.oryn.best/privacy/",
		);
		expect(ai.queryByText("这台设备上的 App")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "撤回同意" }));
		expect((await answerConfirm(true)).title).toBe("撤回助手联网的同意？");
		await waitFor(() => expect(deletes).toBe(1));
		expect(await ai.findByText("尚未同意")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "撤回同意" })).toBeNull();
		fireEvent.click(ai.getByRole("button", { name: "允许联网" }));
		await waitFor(() =>
			expect(puts).toEqual([{ recipientIds: ["web:public"] }]),
		);
	});

	it("iOS App：撤回本机的同意时一并清空服务器上的记录", async () => {
		vi.spyOn(host, "platform", "get").mockReturnValue("ios");
		localStorage.setItem(
			IOS_CONSENT_STORAGE,
			String(Date.UTC(2026, 10, 28, 8)),
		);
		renderWith(CONSENTED);
		await screen.findByText("这台设备上的 App");
		const ai = group("ai-consent");
		const [app] = ai.getAllByRole("button", { name: "撤回同意" });
		fireEvent.click(app as HTMLElement);
		expect((await answerConfirm(true)).title).toBe("撤回 AI 数据共享的同意？");
		await waitFor(() => expect(ai.getAllByText("尚未同意")).toHaveLength(2));
		expect(deletes).toBe(1);
		expect(localStorage.getItem(IOS_CONSENT_STORAGE)).toBeNull();
	});

	it("健康数据：撤回先确认（说明会删除数据），取消时不动", async () => {
		renderWith(CONSENTED, {
			consentedAt: Date.UTC(2026, 11, 20, 8),
			lastSyncAt: Date.UTC(2026, 11, 21, 8),
			metrics: ["steps", "sleep"],
		});
		const toggle = await screen.findByRole("switch", {
			name: "允许 Bot 使用健康数据",
		});
		const health = group("health-data");
		expect(health.getByText(/有数据：步数、睡眠$/)).toBeInTheDocument();

		fireEvent.click(toggle);
		expect((await answerConfirm(false)).title).toBe("撤回健康数据的同意？");
		expect(healthPuts).toEqual([]);
		expect(toggle).toBeChecked();

		fireEvent.click(toggle);
		await answerConfirm(true);
		await waitFor(() => expect(healthPuts).toEqual([{ enabled: false }]));
		expect(await health.findByText("尚未同意")).toBeInTheDocument();
		expect(health.queryByText("从 iPhone 同步")).toBeNull();
		expect(deletes).toBe(0);
	});

	it("没有接收方：空态说明", async () => {
		renderWith({
			recipients: [],
			consentedAt: null,
			consentedRecipientIds: [],
			required: false,
		});
		expect(
			await screen.findByText("当前配置不会把数据发给第三方 AI 服务。"),
		).toBeInTheDocument();
	});
});
