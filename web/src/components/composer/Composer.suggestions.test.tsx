/**
 * 输入框的常用语与习惯（M47）：空输入框上方的小条（常用语置顶 + 习惯，跟灰字去重）、点一下填入不发送、键盘在小条里移动与
 * Esc 回输入框；空草稿用习惯补位、草稿非空时本地前缀补全，Tab 接受；助手口吻的 Core 候选不显示；展示含习惯时登记一次
 * `shown`（同一组不重复），接受时回报 `feedback`；学习关着时都不上报。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { resetComposerDrafts } from "../../state/composer-drafts";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { Composer } from "./Composer";

const { cmd } = vi.hoisted(() => ({ cmd: vi.fn() }));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (...args: unknown[]) => cmd(...args),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000f2";

let learning = true;
let posts: { path: string; body: Record<string, unknown> }[] = [];
const SUGGESTIONS = {
	scope: "bot:bot_primary",
	phrases: ["继续", "总结一下"],
	habits: [
		{ text: "看日志", score: 3 },
		{ text: "跑测试", score: 2 },
	],
};

const fetchMock = vi.fn(
	async (input: RequestInfo | URL, init?: RequestInit) => {
		const req =
			input instanceof Request ? input : new Request(String(input), init);
		const url = new URL(req.url, "http://x");
		if (req.method === "POST") {
			const text = await req.text();
			posts.push({ path: url.pathname, body: text ? JSON.parse(text) : {} });
			return new Response(null, { status: 204 });
		}
		if (url.pathname === "/api/v1/composer/suggestions")
			return Response.json(SUGGESTIONS);
		if (url.pathname === "/api/v1/composer/settings")
			return Response.json({ learning, phrases: true });
		return Response.json({ code: "not_found", message: "" }, { status: 404 });
	},
);

function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<Composer threadId={A} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

function box(): HTMLTextAreaElement {
	return screen.getByRole("textbox", {
		name: i18n.t("composer.label"),
	}) as HTMLTextAreaElement;
}

function ghost(): string | null {
	return screen.queryByTestId("composer-ghost")?.textContent ?? null;
}

async function strip(): Promise<string[]> {
	const bar = await screen.findByTestId("composer-suggestions");
	return within(bar)
		.getAllByRole("button")
		.map((b) => b.textContent ?? "");
}

/** 等过登记展示的延迟（800ms）之后（tsconfig 的 lib 没有 `Promise.withResolvers`）。 */
function pastShownDelay(): Promise<void> {
	return new Promise((resolve) => setTimeout(resolve, 1000));
}

const posted = (path: string) =>
	posts.filter((p) => p.path === `/api/v1/composer/${path}`);

describe("Composer：常用语与习惯", () => {
	beforeEach(() => {
		cmd.mockReset();
		cmd.mockResolvedValue({});
		resetThreadStores();
		resetComposerDrafts();
		learning = true;
		posts = [];
		vi.stubGlobal("fetch", fetchMock);
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("空输入框：最高分习惯补位成灰字，小条是常用语 + 其余习惯；点一下填入、不发送，并回报这次展示", async () => {
		mount();
		expect(await strip()).toEqual(["继续", "总结一下", "跑测试"]);
		expect(ghost()).toBe("看日志");
		fireEvent.click(screen.getByRole("button", { name: /总结一下/ }));
		expect(box().value).toBe("总结一下");
		expect(screen.queryByTestId("composer-suggestions")).toBeNull();
		expect(cmd).not.toHaveBeenCalled();
		await waitFor(() => expect(posted("feedback")).toHaveLength(1));
		expect(posted("feedback")[0]?.body).toEqual({
			threadId: A,
			accepted: "总结一下",
			shown: ["看日志", "继续", "总结一下", "跑测试"],
		});
	});

	it("展示含习惯时登记一次 shown；同一组不重复登记", async () => {
		mount();
		await strip();
		await waitFor(() => expect(posted("shown")).toHaveLength(1), {
			timeout: 2000,
		});
		expect(posted("shown")[0]?.body).toEqual({
			threadId: A,
			shown: ["看日志", "继续", "总结一下", "跑测试"],
		});
		// 打字再删回空：还是同一组，不再登记
		fireEvent.change(box(), { target: { value: "x" } });
		fireEvent.change(box(), { target: { value: "" } });
		await pastShownDelay();
		expect(posted("shown")).toHaveLength(1);
	});

	it("草稿非空时从常用语与习惯里前缀补全，Tab 接受并回报；助手口吻的 Core 候选不显示", async () => {
		mount();
		await strip();
		act(() =>
			getThreadStore(A)
				.getState()
				.apply([
					{
						type: "frame",
						frame: {
							type: "oryn_composer_prediction",
							choices: ["要不要我继续？"],
						},
					},
				]),
		);
		expect(ghost()).toBe("看日志");
		fireEvent.change(box(), { target: { value: "跑测" } });
		expect(ghost()).toBe("跑测试");
		fireEvent.keyDown(box(), { key: "Tab" });
		expect(box().value).toBe("跑测试");
		await waitFor(() => expect(posted("feedback")).toHaveLength(1));
		expect(posted("feedback")[0]?.body).toMatchObject({ accepted: "跑测试" });
		expect(cmd).not.toHaveBeenCalled();
	});

	it("键盘：小条是一个 Tab 位，→ 移到下一条，Esc 回输入框", async () => {
		mount();
		await strip();
		const [first, second] = within(
			screen.getByTestId("composer-suggestions"),
		).getAllByRole("button");
		expect(first?.tabIndex).toBe(0);
		expect(second?.tabIndex).toBe(-1);
		first?.focus();
		fireEvent.keyDown(first as HTMLElement, { key: "ArrowRight" });
		expect(document.activeElement).toBe(second);
		expect(second?.tabIndex).toBe(0);
		fireEvent.keyDown(second as HTMLElement, { key: "Escape" });
		expect(document.activeElement).toBe(box());
	});

	it("学习关着：不登记展示，接受也不回报", async () => {
		learning = false;
		mount();
		await strip();
		await waitFor(() =>
			expect(
				fetchMock.mock.calls.some((c) =>
					String(c[0] instanceof Request ? c[0].url : c[0]).includes(
						"composer/settings",
					),
				),
			).toBe(true),
		);
		fireEvent.click(screen.getByRole("button", { name: /继续/ }));
		await pastShownDelay();
		expect(posts).toEqual([]);
	});
});
