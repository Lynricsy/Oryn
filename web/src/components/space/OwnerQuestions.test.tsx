/**
 * 提问卡：回答只结带着 id 的那一张、推荐项不预选、晚到的提交说明原因、问题里的引用能点开、答完能回看全部选项、另一个打开的页面跟着更新，以及
 * 侧栏外的收件箱入口能看到。数据走 mock 后端，WS 换成可手动触发的监听。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { Link, MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useRealtimeOwnerQuestionsSync } from "../../api/owner-question-queries";
import i18n from "../../i18n";
import { PRIMARY_BOT_ID } from "../../lib/bots";
import { M9_IDS, ownerQuestions, threads } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { InboxPage } from "../../pages/InboxPage";
import { clearAskDrafts } from "../../state/ask-drafts";
import { notificationsStore } from "../../state/notifications";
import { getThreadStore, indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { useBotWaiting } from "../assistant/bot-waiting";
import { TranscriptContext } from "../transcript/context";
import { MessageView } from "../transcript/MessageView";
import { OwnerQuestions } from "./OwnerQuestions";

const [choice, free] = ownerQuestions.map((q) => q.id) as [string, string];
let server: MockServer;
let posts: { url: string; body: unknown }[];
const listeners = new Set<() => void>();
const client = {
	onOwnerQuestionsChanged: (cb: () => void) => {
		listeners.add(cb);
		return () => listeners.delete(cb);
	},
};

beforeEach(() => {
	clearAskDrafts();
	posts = [];
	server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			// 引用的标题另发一次查询，不算作答
			if (req.method === "POST" && !req.url.endsWith("/refs/resolve"))
				posts.push({ url: req.url, body: await req.clone().json() });
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	cleanup();
	indexStore.setState({ threads: {} });
	listeners.clear();
	vi.unstubAllGlobals();
});

function Page() {
	useRealtimeOwnerQuestionsSync(client);
	return <OwnerQuestions threadId={M9_IDS.spaceChat} />;
}

/** 一个打开的页面：各有自己的查询缓存。 */
function openPage(ui = <Page />, url = "/") {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const { container } = render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[url]}>{ui}</MemoryRouter>
		</QueryClientProvider>,
	);
	const card = (id: string) =>
		container.querySelector<HTMLElement>(`[data-question-id="${id}"]`);
	const shown = async (id: string) => {
		await waitFor(() => expect(card(id)).not.toBeNull());
		return within(card(id) as HTMLElement);
	};
	/** 翻到下一张（一次只显示一张）。 */
	const next = async () => {
		const name = i18n.t("space.questions.next");
		fireEvent.click(await within(container).findByRole("button", { name }));
	};
	return { container, card, shown, next };
}

/** 全局助手的「等你」清单里有没有这张卡。 */
function Waiting() {
	const has = useBotWaiting(PRIMARY_BOT_ID)?.some(
		(w) => w.requestId === choice,
	);
	return <output>{has && "算进等你"}</output>;
}

const submit = () => i18n.t("common.submit");

/** 收件箱里问这句话的那张卡，来处带到哪里 */
async function inboxLink(question: string): Promise<string | null> {
	const card = await waitFor(() => {
		const found = [
			...document.querySelectorAll<HTMLElement>("[data-ask-card]"),
		].find((c) => c.textContent?.includes(question));
		if (!found) throw new Error(`收件箱里没有「${question}」`);
		return found;
	});
	return within(card).getAllByRole("link")[0]?.getAttribute("href") ?? null;
}

describe("OwnerQuestions", () => {
	it("推荐项不预选；提交带卡片 id，只结这一张；另一个打开的页面同步撤掉", async () => {
		const a = openPage();
		const b = openPage();
		const card = await a.shown(choice);
		await b.shown(choice);
		const radios = card.getAllByRole<HTMLInputElement>("radio");
		expect(radios.map((r) => r.checked)).toEqual([false, false]);
		expect(card.getByText(i18n.t("ui.recommended"))).toBeTruthy();
		const btn = card.getByRole<HTMLButtonElement>("button", { name: submit() });
		expect(btn.disabled).toBe(true);
		fireEvent.click(radios[1] as HTMLElement);
		fireEvent.click(btn);
		await waitFor(() => expect(a.card(choice)).toBeNull());
		expect(posts).toHaveLength(1);
		expect(posts[0]?.url).toContain(`/owner-questions/${choice}/answer`);
		expect(posts[0]?.body).toEqual({
			threadId: M9_IDS.spaceChat,
			selected: [1],
			text: "",
		});
		// 结掉的换成下一张，它仍待答
		await a.shown(free);
		for (const cb of listeners) cb();
		await waitFor(() => expect(b.card(choice)).toBeNull());
		await b.shown(free);
	});

	it("从通知点进来直接停在那一张，之后照常翻看；那张已经结掉时显示还在等的", async () => {
		const a = openPage(<Page />, `/space/x?question=oqs_done,${free}`);
		await a.shown(free);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("space.questions.prev") }),
		);
		await a.shown(choice);
		cleanup();
		const b = openPage(<Page />, "/space/x?question=oqs_gone");
		await b.shown(choice);
	});

	it("系统通知只带线程地址：`latest` 翻到最近一条没解决的提问通知里的卡，通知晚到也算", async () => {
		const a = openPage(<Page />, "/space/x?question=latest");
		await a.shown(choice);
		const base = {
			kind: "input" as const,
			title: "",
			body: "",
			url: `/t/${M9_IDS.spaceChat}`,
			threadId: M9_IDS.spaceChat,
			createdAt: 1,
			deliveries: [],
		};
		act(() =>
			notificationsStore.setState({
				items: [
					{ ...base, id: "ntf_3", questionIds: [choice], resolvedAt: 2 },
					{ ...base, id: "ntf_2", questionIds: [free] },
					{ ...base, id: "ntf_1", questionIds: [choice] },
				],
			}),
		);
		await a.shown(free);
		act(() => notificationsStore.setState({ items: [] }));
	});

	it("系统通知打开 Bot 的对话时没有参数：翻到最近一条通知里的卡，主人翻走后不再跳回", async () => {
		const bot = { threadId: M9_IDS.main, spaceId: undefined };
		server.ownerQuestions.open.splice(
			0,
			9,
			...ownerQuestions.map((q) => ({ ...q, ...bot })),
		);
		notificationsStore.setState({
			items: [
				{
					id: "ntf_1",
					kind: "input",
					title: "",
					body: "",
					url: `/t/${M9_IDS.main}`,
					threadId: M9_IDS.main,
					createdAt: 1,
					deliveries: [],
					questionIds: [free],
				},
			],
		});
		const page = openPage(
			<>
				<Link to="/assistant/x" state={{ orynIntent: true }}>
					打开
				</Link>
				<OwnerQuestions threadId={M9_IDS.main} />
			</>,
		);
		// 冷启动
		await page.shown(free);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("space.questions.prev") }),
		);
		await page.shown(choice);
		fireEvent.click(screen.getByText("打开"));
		await page.shown(free);
		act(() => notificationsStore.setState({ items: [] }));
	});

	it("数字键选中选项但不提交；写到一半翻走再回来还在；看着的那张不因别的卡结掉而换走", async () => {
		const a = openPage();
		const card = await a.shown(choice);
		fireEvent.keyDown(card.getAllByRole("radio")[0] as HTMLElement, {
			key: "2",
		});
		expect(
			card.getAllByRole<HTMLInputElement>("radio").map((r) => r.checked),
		).toEqual([false, true]);
		expect(posts).toHaveLength(0);
		await a.next();
		const second = await a.shown(free);
		fireEvent.change(second.getByRole("textbox"), { target: { value: "v1" } });
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("space.questions.prev") }),
		);
		const back = await a.shown(choice);
		expect(back.getAllByRole<HTMLInputElement>("radio")[1]?.checked).toBe(true);
		await a.next();
		await a.shown(free);
		// 别处结掉了第一张
		server.ownerQuestions.open.shift();
		for (const cb of listeners) cb();
		await waitFor(() =>
			expect(
				screen.queryByRole("button", { name: i18n.t("space.questions.prev") }),
			).toBeNull(),
		);
		const still = await a.shown(free);
		expect(still.getByRole<HTMLInputElement>("textbox").value).toBe("v1");
	});

	it("写到一半时在别处结掉：文字可以取回；写下的内容刷新后仍在", async () => {
		const a = openPage();
		await a.shown(choice);
		await a.next();
		const card = await a.shown(free);
		fireEvent.change(card.getByRole("textbox"), {
			target: { value: "写了一半的回答" },
		});
		expect(JSON.stringify({ ...sessionStorage })).not.toContain("写了一半");
		expect(screen.queryByTestId("owner-question-lost")).toBeNull();
		server.ownerQuestions.open.pop();
		for (const cb of listeners) cb();
		const lost = await screen.findByTestId("owner-question-lost");
		expect(lost).toHaveTextContent("写了一半的回答");
		fireEvent.click(
			within(lost).getByRole("button", { name: i18n.t("queue.lostDiscard") }),
		);
		expect(screen.queryByTestId("owner-question-lost")).toBeNull();
	});

	it("翻页留着，但不写盘，取回时不能放进输入框", async () => {
		const last = server.ownerQuestions.open.pop();
		if (!last) throw new Error("缺少样例");
		server.ownerQuestions.open.push({
			...last,
			question: "数据库密码是什么？",
		});
		const a = openPage();
		await a.shown(choice);
		await a.next();
		const card = await a.shown(free);
		fireEvent.change(card.getByRole("textbox"), {
			target: { value: "s3cret" },
		});
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("space.questions.prev") }),
		);
		await a.shown(choice);
		await a.next();
		expect(
			(await a.shown(free)).getByRole<HTMLInputElement>("textbox").value,
		).toBe("s3cret");
		expect(JSON.stringify({ ...sessionStorage })).not.toContain("s3cret");
		server.ownerQuestions.open.pop();
		for (const cb of listeners) cb();
		const lost = await screen.findByTestId("owner-question-lost");
		expect(
			within(lost).queryByRole("button", {
				name: i18n.t("queue.lostToComposer"),
			}),
		).toBeNull();
	});

	it("提交途中翻走再回来：还是同一次提交，不能改也不能再交；没等到应答的，取回时说明可能已收下", async () => {
		const base = fetch;
		let lose = () => {};
		vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
			const res = await base(input);
			if (!(input instanceof Request) || !input.url.endsWith("/answer"))
				return res;
			// 服务端已收下，应答丢在路上
			await new Promise<void>((resolve) => {
				lose = resolve;
			});
			throw new TypeError("Failed to fetch");
		});
		const a = openPage();
		await a.shown(choice);
		await a.next();
		const card = await a.shown(free);
		fireEvent.change(card.getByRole("textbox"), { target: { value: "v2" } });
		fireEvent.click(card.getByRole("button", { name: submit() }));
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("space.questions.prev") }),
		);
		await a.shown(choice);
		await a.next();
		expect((await a.shown(free)).getByRole("textbox")).toBeDisabled();
		await waitFor(() => expect(posts).toHaveLength(1));
		await act(async () => lose());
		const lost = await screen.findByTestId("owner-question-lost");
		expect(lost).toHaveTextContent("v2");
		expect(lost).toHaveTextContent("没能确认");
	});

	it("别的页面已经答过：晚到的提交不成功，说明原因并撤掉卡片", async () => {
		const a = openPage();
		const b = openPage();
		await a.next();
		await b.next();
		const mine = await a.shown(free);
		const late = await b.shown(free);
		fireEvent.click(
			mine.getByRole("button", { name: i18n.t("space.questions.dismiss") }),
		);
		await waitFor(() => expect(a.card(free)).toBeNull());
		fireEvent.change(late.getByRole("textbox"), { target: { value: "v2" } });
		fireEvent.click(late.getByRole("button", { name: submit() }));
		await waitFor(() => expect(b.card(free)).toBeNull());
		expect(toastsStore.getState().toasts.map((t) => t.text)).toContain(
			i18n.t("errors.question_dismissed"),
		);
	});

	it("问题里的引用能点开；网页图片只留成链接，内嵌 HTML 仍是文字", async () => {
		server.ownerQuestions.open.splice(1, 1, {
			...(ownerQuestions[1] as (typeof ownerQuestions)[number]),
			question:
				"看 [发布说明](https://example.com/notes) 与 ![x](https://e.com/a.png) <img src=x>",
			options: [
				{ label: "用 [旧稿](https://e.com/old)" },
				{ label: "1. 新写", description: "见 pr://oryn-demo/webapp/12" },
			],
		});
		const page = openPage();
		await page.next();
		const card = await page.shown(free);
		const href = (name: string) =>
			card.getByRole("link", { name }).getAttribute("href");
		expect(href("发布说明")).toBe("https://example.com/notes");
		expect(href("x")).toBe("https://e.com/a.png");
		expect(href("旧稿")).toBe("https://e.com/old");
		expect(page.container.querySelector("img, li")).toBeNull();
		expect(card.getByText(/<img src=x>/)).toBeTruthy();
		// 选项的文字是回答的凭据，原样送回
		fireEvent.click(card.getAllByRole("radio")[0] as HTMLElement);
		fireEvent.click(card.getByRole("button", { name: submit() }));
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).toMatchObject({ selected: [0] });
	});

	it("题干里的任务清单不占数字键：按 1 选中第一个选项", async () => {
		server.ownerQuestions.open.splice(0, 1, {
			...(ownerQuestions[0] as (typeof ownerQuestions)[number]),
			question: "- [x] 已完成\n- [ ] 还没做\n\n接着做哪个？",
		});
		const page = openPage();
		const card = await page.shown(choice);
		const radios = card.getAllByRole<HTMLInputElement>("radio");
		fireEvent.keyDown(radios[1] as HTMLElement, { key: "1" });
		expect(radios.map((r) => r.checked)).toEqual([true, false]);
	});

	it("Bot 挂的提问：标题写它的名字，选项里文件库的图片直接显示，收件箱带到它的对话", async () => {
		const file = (n: number) =>
			`~/library/threads/${M9_IDS.main}/afl_${String(n).padStart(26, "0")}/draft.png`;
		server.ownerQuestions.open.splice(0, 9, {
			...(ownerQuestions[0] as (typeof ownerQuestions)[number]),
			threadId: M9_IDS.main,
			spaceId: undefined,
			question: "挑一张草稿",
			options: [1, 2].map((n) => ({
				label: `草稿 ${n} ![草稿 ${n}](<${file(n)}>)`,
				description: "",
			})),
			recommended: undefined,
		});
		const page = openPage(<OwnerQuestions threadId={M9_IDS.main} />);
		const card = await page.shown(choice);
		expect(await screen.findByText("全局助手的提问")).toBeTruthy();
		const pics = card.getAllByRole<HTMLImageElement>("img");
		expect(pics.map((p) => new URL(p.src).pathname)).toEqual(
			[1, 2].map(
				(n) =>
					`/api/v1/assistant/files/afl_${String(n).padStart(26, "0")}/content`,
			),
		);
		const main = threads.find((x) => x.id === M9_IDS.main);
		if (main) indexStore.setState({ threads: { [main.id]: main } });
		openPage(<Waiting />);
		expect(await screen.findByText("算进等你")).toBeTruthy();
		openPage(<InboxPage />);
		expect(await inboxLink("挑一张草稿")).toMatch(
			new RegExp(`^/assistant/.+\\?question=${choice}$`),
		);
	});

	it("回答之后能在对话里看到当时的全部选项，标出选中的", () => {
		const threadId = "T-questions-record";
		const asked = [
			{ label: "不算", description: "和侧栏一致" },
			{ label: "算上", description: "和运行历史一致" },
		];
		const entry = (seq: number, message: unknown) => ({
			seq,
			entryId: `e${seq}`,
			type: "message",
			payload: { type: "message", message },
		});
		getThreadStore(threadId).setState({
			entries: [
				entry(1, {
					role: "assistant",
					content: [
						{
							type: "toolCall",
							id: "c1",
							name: "ask_owner",
							arguments: { question: "算不算？", options: asked },
						},
					],
				}),
				entry(2, {
					role: "toolResult",
					toolCallId: "c1",
					toolName: "ask_owner",
					content: [
						{
							type: "text",
							text: `{"status":"awaiting_owner","questionId":"${choice}"}`,
						},
					],
				}),
				// 名额已满：报错里列出还在等的卡，不能把这次的选项当成那张卡的
				entry(3, {
					role: "assistant",
					content: [
						{
							type: "toolCall",
							id: "c2",
							name: "ask_owner",
							arguments: { question: "别的？", options: [{ label: "别的" }] },
						},
					],
				}),
				entry(4, {
					role: "toolResult",
					toolCallId: "c2",
					toolName: "ask_owner",
					isError: true,
					content: [
						{ type: "text", text: `{"waiting":[{"questionId":"${choice}"}]}` },
					],
				}),
			] as never,
		});
		const text = `[Oryn question ${choice} · automatic] answered by the owner\nnote\n${JSON.stringify({ question: "算不算？", selected: ["算上"], text: "<img src=x>" })}`;
		const { container } = render(
			<QueryClientProvider client={new QueryClient()}>
				<MemoryRouter>
					<TranscriptContext.Provider
						value={{
							threadId,
							toolResults: new Map(),
							liveTools: {},
							subagents: {},
							openSubagent: () => {},
							forkFrom: () => {},
							rewindTo: () => {},
							labelEntry: () => {},
						}}
					>
						<MessageView
							message={{ role: "user", content: [{ type: "text", text }] }}
							live={false}
						/>
					</TranscriptContext.Provider>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		// 结果默认收成一行，点开看原问题与回答
		fireEvent.click(
			within(screen.getByTestId("oryn-message")).getByRole("button", {
				expanded: false,
			}),
		);
		const items = within(screen.getByTestId("question-result")).getAllByRole(
			"listitem",
		);
		expect(items.map((li) => li.dataset.selected)).toEqual([undefined, "true"]);
		expect(items[0]?.textContent).toContain("和侧栏一致");
		expect(container.querySelector("img")).toBeNull();
		expect(screen.getByText("<img src=x>")).toBeTruthy();
	});

	it("收件箱列出待答的提问并带到 Space 页", async () => {
		openPage(<InboxPage />);
		expect(await inboxLink("要用什么标题")).toMatch(
			new RegExp(`^/space/${M9_IDS.space}\\?question=oqs_`),
		);
	});
});
