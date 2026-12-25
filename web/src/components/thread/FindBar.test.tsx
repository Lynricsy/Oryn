/** 查找条：计数与逐条跳转、没找到、读取失败可重试；定位到的行里收起的正文自动展开。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { registerRevealer } from "../transcript/reveal";
import { RowRevealedContext } from "../transcript/reveal-open";
import { UserText } from "../transcript/UserText";
import { FindBar } from "./FindBar";

const ID = "T-find";
let respond: (q: string) => Response;
let revealed: number[];
let unregister: () => void;

beforeEach(() => {
	revealed = [];
	unregister = registerRevealer(ID, (target) => {
		revealed.push(target.seq);
		return true;
	});
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: Request) =>
			respond(new URL(input.url).searchParams.get("q") ?? ""),
		),
	);
});
afterEach(() => {
	unregister();
	vi.unstubAllGlobals();
});

function open(onClose = () => {}) {
	const paneRef = { current: document.createElement("div") };
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<FindBar threadId={ID} paneRef={paneRef} top={0} onClose={onClose} />
		</QueryClientProvider>,
	);
	return screen.getByRole("textbox", { name: i18n.t("findBar.placeholder") });
}
const type = (el: HTMLElement, value: string) =>
	fireEvent.change(el, { target: { value } });
const count = (index: number, total: number) =>
	waitFor(() =>
		expect(screen.getByTestId("find-count")).toHaveTextContent(
			i18n.t("findBar.count", { index, count: total }),
		),
	);

it("先停在最近的一条；回车往下、Shift+回车往上，到头绕回；Esc 关闭", async () => {
	respond = () =>
		Response.json({
			hits: [
				{ entryId: "a", seq: 3 },
				{ entryId: "b", seq: 9 },
				{ entryId: "c", seq: 20 },
			],
			indexing: false,
		});
	const onClose = vi.fn();
	const input = open(onClose);
	expect(input).toHaveFocus();
	type(input, "部署");
	await count(3, 3);
	fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
	await count(2, 3);
	fireEvent.click(screen.getByRole("button", { name: i18n.t("findBar.next") }));
	await count(3, 3);
	fireEvent.keyDown(input, { key: "Enter" });
	await count(1, 3);
	await waitFor(() => expect(revealed.at(-1)).toBe(3));
	fireEvent.keyDown(input, { key: "Escape" });
	expect(onClose).toHaveBeenCalledOnce();
});

it("没有结果写没找到；读取失败写失败并能重试，不写没找到", async () => {
	respond = () => Response.json({ hits: [], indexing: false });
	const input = open();
	type(input, "甲");
	await screen.findByText(i18n.t("findBar.none"));

	respond = () =>
		Response.json({ code: "search_timeout", message: "x" }, { status: 503 });
	type(input, "乙");
	const retry = await screen.findByRole("button", {
		name: i18n.t("loadState.retry"),
	});
	expect(screen.queryByText(i18n.t("findBar.none"))).toBeNull();

	respond = () =>
		Response.json({ hits: [{ entryId: "a", seq: 3 }], indexing: false });
	fireEvent.click(retry);
	await count(1, 1);
});

it("定位到的消息自动展开收起的粘贴块", () => {
	const text = '看这个\n<ATT id="1">\n粘贴里的银杏叶\n</ATT>';
	const view = render(
		<RowRevealedContext.Provider value={false}>
			<UserText text={text} />
		</RowRevealedContext.Provider>,
	);
	expect(screen.queryByTestId("att-body")).toBeNull();
	view.rerender(
		<RowRevealedContext.Provider value={true}>
			<UserText text={text} />
		</RowRevealedContext.Provider>,
	);
	expect(screen.getByTestId("att-body")).toHaveTextContent("粘贴里的银杏叶");
});
