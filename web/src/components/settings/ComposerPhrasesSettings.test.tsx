/**
 * 设置 → 输入 → 常用语与习惯（M47），走 mock 控制面（`MockComposer`）：两个开关写设置、清空学习记录先确认、常用语的新增
 * （字数提示、超长不能保存、重复给本地文案）、上移与删除（先确认），以及收到 `composer.changed` 后重拉。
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
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useRealtimeComposerSync } from "../../api/composer-queries";
import i18n from "../../i18n";
import { confirmStore, settleConfirm } from "../../lib/confirm";
import { MockComposer } from "../../mock/composer";
import ComposerPhrasesSettings from "./ComposerPhrasesSettings";

let mock: MockComposer;
let requests: { method: string; path: string }[];

const fetchMock = vi.fn(
	async (input: RequestInfo | URL, init?: RequestInit) => {
		const req =
			input instanceof Request ? input : new Request(String(input), init);
		const url = new URL(req.url, "http://x");
		const p = url.pathname.replace(/^\/api\/v1\//, "");
		requests.push({ method: req.method, path: p });
		return (
			(await mock.handle(req, p, req.method)) ??
			Response.json({ code: "not_found", message: "" }, { status: 404 })
		);
	},
);

let changed: (() => void) | null = null;
const fakeClient = {
	onComposerChanged: (cb: () => void) => {
		changed = cb;
		return () => {
			changed = null;
		};
	},
};

function Sync({ children }: { children: ReactNode }): ReactNode {
	useRealtimeComposerSync(fakeClient);
	return children;
}

function mount() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<Sync>
				<ComposerPhrasesSettings />
			</Sync>
		</QueryClientProvider>,
	);
}

const t = i18n.t.bind(i18n);

async function rows(): Promise<string[]> {
	const list = await screen.findAllByTestId("composer-phrase-row");
	return list.map((r) => r.querySelector("[title]")?.textContent ?? "");
}

async function confirm(): Promise<void> {
	await waitFor(() => expect(confirmStore.getState().pending).not.toBeNull());
	act(() => settleConfirm(true));
}

describe("设置：常用语与习惯", () => {
	beforeEach(() => {
		requests = [];
		mock = new MockComposer({ threads: new Map(), broadcast: () => undefined });
		vi.stubGlobal("fetch", fetchMock);
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("两个开关读写设置；说明写明不进模型与 90 天过期；清空学习记录先确认", async () => {
		mount();
		const learning = await screen.findByRole("switch", {
			name: t("composerSettings.learning"),
		});
		await waitFor(() => expect(learning).not.toBeDisabled());
		expect(learning).toBeChecked();
		expect(
			screen.getByText(t("composerSettings.learningHint")),
		).toHaveTextContent(/不会发给模型.*90 天/);
		fireEvent.click(learning);
		await waitFor(() =>
			expect(
				requests.some(
					(r) => r.method === "PUT" && r.path === "composer/settings",
				),
			).toBe(true),
		);
		const phrases = screen.getByRole("switch", {
			name: t("composerSettings.phrases"),
		});
		fireEvent.click(phrases);
		await waitFor(() => expect(phrases).not.toBeChecked());
		expect(learning).not.toBeChecked();

		fireEvent.click(
			screen.getByRole("button", { name: t("composerSettings.clearAction") }),
		);
		expect(confirmStore.getState().pending?.title).toBe(
			t("composerSettings.clearConfirm"),
		);
		await confirm();
		expect(
			await screen.findByText(t("composerSettings.cleared")),
		).toBeInTheDocument();
		expect(requests).toContainEqual({
			method: "DELETE",
			path: "composer/habits",
		});
	});

	it("新增常用语：字数提示、超长不能保存、重复给本地文案，成功后排在最后", async () => {
		mount();
		expect(await rows()).toEqual(["继续", "先跑一下测试", "总结一下改了什么"]);
		fireEvent.click(
			screen.getByRole("button", { name: t("composerSettings.add") }),
		);
		const dialog = await screen.findByRole("dialog");
		const input = within(dialog).getByRole("textbox");
		const save = within(dialog).getByRole("button", {
			name: t("common.save"),
		});
		fireEvent.change(input, { target: { value: "长".repeat(121) } });
		expect(save).toBeDisabled();
		expect(
			within(dialog).getByText(
				t("composerSettings.errors.tooLong", { max: 120 }),
			),
		).toBeInTheDocument();
		fireEvent.change(input, { target: { value: "「继续」" } });
		expect(
			within(dialog).getByText(
				t("composerSettings.charCount", { n: 4, max: 120 }),
			),
		).toBeInTheDocument();
		fireEvent.click(save);
		expect(
			await within(dialog).findByText(t("composerSettings.errors.exists")),
		).toBeInTheDocument();
		fireEvent.change(input, { target: { value: "部署到预发" } });
		fireEvent.click(save);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(await rows()).toEqual([
			"继续",
			"先跑一下测试",
			"总结一下改了什么",
			"部署到预发",
		]);
	});

	it("上移重排、删除先确认", async () => {
		mount();
		await rows();
		const second = (await screen.findAllByTestId("composer-phrase-row"))[1];
		fireEvent.click(
			within(second as HTMLElement).getByRole("button", {
				name: t("composerSettings.moveUp"),
			}),
		);
		await waitFor(async () =>
			expect(await rows()).toEqual([
				"先跑一下测试",
				"继续",
				"总结一下改了什么",
			]),
		);
		const first = (await screen.findAllByTestId("composer-phrase-row"))[0];
		fireEvent.click(
			within(first as HTMLElement).getByRole("button", {
				name: t("composerSettings.more"),
			}),
		);
		fireEvent.click(
			await screen.findByRole("menuitem", { name: t("common.delete") }),
		);
		await confirm();
		await waitFor(async () =>
			expect(await rows()).toEqual(["继续", "总结一下改了什么"]),
		);
	});

	it("收到 composer.changed 后重拉（别的设备改了常用语）", async () => {
		mount();
		await rows();
		await mock.handle(
			new Request("http://x/api/v1/composer/phrases", {
				method: "POST",
				body: JSON.stringify({ text: "别处加的" }),
			}),
			"composer/phrases",
			"POST",
		);
		act(() => changed?.());
		await waitFor(async () => expect(await rows()).toContain("别处加的"));
	});
});
