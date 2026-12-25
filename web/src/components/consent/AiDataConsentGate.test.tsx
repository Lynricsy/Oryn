/**
 * 两种询问。iOS App：首次使用前整页拦住（不能 Esc / 点遮罩关闭）、按用途列出接收方，同意只记在本机、一次后不再问，
 * 拿不到清单时拦住并可重试。其它端：不出现 AI 数据共享同意框，只在助手联网还没有同意时询问，可以先关掉。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
	type AiDataConsent,
	aiDataConsentKey,
	IOS_CONSENT_STORAGE,
} from "../../api/ai-consent-queries";
import { host } from "../../lib/host";
import { AiDataConsentGate } from "./AiDataConsentGate";

const STATE: AiDataConsent = {
	recipients: [
		{
			id: "model:anthropic",
			name: "Anthropic",
			host: "api.anthropic.com",
			purposes: ["chat", "memory"],
		},
		{
			id: "memory-embed:api.voyageai.com",
			name: "Voyage AI",
			host: "api.voyageai.com",
			purposes: ["memory"],
		},
		{ id: "web:public", name: "Web", purposes: ["web"] },
	],
	consentedAt: null,
	consentedRecipientIds: [],
	required: true,
};
const NO_WEB: AiDataConsent = {
	...STATE,
	recipients: STATE.recipients.slice(0, 2),
	required: false,
};

const IOS_TITLE = "AI 功能会把你的数据发给这些服务";
const WEB_TITLE = "允许助手联网？";

let qc: QueryClient;
let puts: unknown[];
/** `PATCH settings/assistant` 的请求体。 */
let patches: unknown[];

/** failGets 是前几次 GET 回 500 的次数（模拟服务器读不到清单）。 */
function renderWith(
	state: AiDataConsent,
	{ ios = false, failGets = 0, failPuts = false } = {},
) {
	vi.spyOn(host, "platform", "get").mockReturnValue(ios ? "ios" : null);
	puts = [];
	patches = [];
	let current = state;
	let fails = failGets;
	const boom = () =>
		Response.json({ code: "internal", message: "boom" }, { status: 500 });
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) => {
			if (input.method === "PATCH") {
				const body = await input.json();
				patches.push(body);
				current = { ...current, required: false };
				return Response.json(body);
			}
			if (input.method === "PUT") {
				const body = (await input.json()) as {
					recipientIds?: string[];
					enabled?: boolean;
				};
				puts.push(body);
				if (!body.recipientIds)
					return Response.json({ consentedAt: 1, lastSyncAt: null });
				if (failPuts) return boom();
				current = {
					...current,
					consentedAt: 1,
					consentedRecipientIds: body.recipientIds,
					required: false,
				};
				return Response.json(current);
			}
			if (fails > 0) {
				fails--;
				return boom();
			}
			return Response.json(current);
		}),
	);
	qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<AiDataConsentGate />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 等 GET 应答落地再断言没有任何询问。 */
async function expectNoDialog() {
	await waitFor(() =>
		expect(qc.getQueryState(aiDataConsentKey)?.status).not.toBe("pending"),
	);
	expect(screen.queryByRole("dialog")).toBeNull();
}

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	localStorage.clear();
});

describe("iOS App 的 AI 数据共享同意", () => {
	it("按用途列出接收方，不能关闭；同意记在本机，重新打开、新增服务商都不再问", async () => {
		renderWith(STATE, { ios: true });
		const dialog = await screen.findByRole("dialog", { name: IOS_TITLE });
		const chat = dialog.querySelector('[data-purpose="chat"]') as HTMLElement;
		const memory = dialog.querySelector(
			'[data-purpose="memory"]',
		) as HTMLElement;
		const web = dialog.querySelector('[data-purpose="web"]') as HTMLElement;
		expect(chat).toHaveTextContent("Anthropic");
		expect(chat).toHaveTextContent("api.anthropic.com");
		expect(chat).not.toHaveTextContent("Voyage AI");
		expect(memory).toHaveTextContent("Anthropic");
		expect(memory).toHaveTextContent("Voyage AI");
		expect(web).toHaveTextContent("公网网站");
		expect(screen.getByRole("link", { name: "隐私政策" })).toHaveAttribute(
			"href",
			"https://docs.oryn.best/privacy/",
		);
		expect(screen.queryByRole("button", { name: "关闭" })).toBeNull();
		fireEvent.keyDown(window, { key: "Escape" });
		expect(screen.getByRole("dialog")).toBeInTheDocument();

		fireEvent.click(screen.getByRole("button", { name: "同意并继续" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(puts).toEqual([{ recipientIds: ["web:public"] }]);

		cleanup();
		renderWith(
			{
				...NO_WEB,
				recipients: [
					...NO_WEB.recipients,
					{ id: "model:deepseek", name: "DeepSeek", purposes: ["chat"] },
				],
			},
			{ ios: true },
		);
		await expectNoDialog();
	});

	it("没有助手联网时，同意不写服务器", async () => {
		renderWith(NO_WEB, { ios: true });
		fireEvent.click(await screen.findByRole("button", { name: "同意并继续" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(puts).toEqual([]);
	});

	it("服务器写不进去也不影响本机的同意，联网改为单独询问", async () => {
		renderWith(STATE, { ios: true, failPuts: true });
		fireEvent.click(await screen.findByRole("button", { name: "同意并继续" }));
		expect(
			await screen.findByRole("dialog", { name: WEB_TITLE }),
		).toBeInTheDocument();
		expect(localStorage.getItem(IOS_CONSENT_STORAGE)).not.toBeNull();
	});

	it("升级前同意过的不再问，并记到本机：之后服务器读不到清单也不拦", async () => {
		renderWith(
			{
				...NO_WEB,
				consentedAt: 1700000000000,
				consentedRecipientIds: ["model:anthropic"],
			},
			{ ios: true },
		);
		await waitFor(() =>
			expect(localStorage.getItem(IOS_CONSENT_STORAGE)).toBe("1700000000000"),
		);
		expect(screen.queryByRole("dialog")).toBeNull();

		cleanup();
		renderWith(NO_WEB, { ios: true, failGets: 9 });
		await expectNoDialog();
	});

	it("健康数据缺省不勾；勾了才另记一份同意", async () => {
		renderWith(STATE, { ios: true });
		const box = await screen.findByRole("checkbox", { name: /健康数据/ });
		expect(box).not.toBeChecked();
		fireEvent.click(box);
		fireEvent.click(screen.getByRole("button", { name: "同意并继续" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(puts).toEqual([{ enabled: true }, { recipientIds: ["web:public"] }]);
	});

	it("不同意：说明 AI 功能不可用，只能更换服务器，返回可再次同意", async () => {
		renderWith(STATE, { ios: true });
		fireEvent.click(await screen.findByRole("button", { name: "不同意" }));
		expect(
			screen.getByRole("dialog", { name: "不同意就无法使用 AI 功能" }),
		).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: "更换服务器…" }),
		).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "返回" }));
		expect(
			screen.getByRole("button", { name: "同意并继续" }),
		).toBeInTheDocument();
		expect(puts).toEqual([]);
		expect(localStorage.getItem(IOS_CONSENT_STORAGE)).toBeNull();
	});

	it("还没同意又读不到清单：拦住，重试成功后显示同意框", async () => {
		renderWith(STATE, { ios: true, failGets: 1 });
		await screen.findByRole("dialog", {
			name: "读不到会收到数据的 AI 服务",
		});
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		expect(
			await screen.findByRole("dialog", { name: IOS_TITLE }),
		).toBeInTheDocument();
	});
});

describe("网页与其它客户端", () => {
	it("没有任何同意记录也不出现 AI 数据共享同意框；读不到清单时不拦", async () => {
		renderWith(NO_WEB);
		await expectNoDialog();
		cleanup();
		renderWith(STATE, { failGets: 9 });
		await expectNoDialog();
	});

	it("助手联网还没有同意：只问联网，允许后只记 web:public", async () => {
		renderWith(STATE);
		const dialog = await screen.findByRole("dialog", { name: WEB_TITLE });
		expect(dialog).toHaveTextContent("公网网站");
		expect(dialog).not.toHaveTextContent("Anthropic");
		fireEvent.click(screen.getByRole("button", { name: "允许联网" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(puts).toEqual([{ recipientIds: ["web:public"] }]);
	});

	it("暂不允许：不记同意，关掉助手联网，重新读到的状态不再要求询问", async () => {
		renderWith(STATE);
		fireEvent.click(await screen.findByRole("button", { name: "暂不允许" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(puts).toEqual([]);
		await waitFor(() => expect(patches).toEqual([{ webAccess: false }]));
	});
});
