/**
 * 输入框 `#` 引用（M14）：`refToken` 的边界（中文后紧跟 `#` 也触发）；已绑定项目里键入 `#lo` 弹出候选，
 * Enter 选中后把 `#lo` 交给 `insertToken` 换成与 `@` 提及同一套的占位（`#12`，value 是 `pr://acme/widgets/12`）；
 * 跨仓库 / GitHub Enterprise 的标签与地址；未绑定项目不弹；Esc 只关菜单；防抖期间回车不会插入上一次查询的候选；
 * 手打的 `pr://` 地址画药丸底色。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { useRef, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import i18n from "../../i18n";
import { GLYPH } from "../../lib/composer-glyphs";
import { type MentionTokenSpec, pasteDisplay } from "../../lib/composer-tokens";
import {
	RefHighlight,
	RefMenu,
	refToken,
	refTokenSpec,
	useRefMenu,
} from "./RefMenu";

const BOUND = "prj_01JCZ8M3W4X5Y6Z7A8B9C0REF1";

const REF: Schemas["GitHubRef"] = {
	number: 12,
	kind: "pull",
	title: "Fix login redirect loop",
	state: "open",
	url: "https://github.com/acme/widgets/pull/12",
	updatedAt: 1,
};

/** 空查询（刚敲下 `#`）给出的最近项：与按查询词查到的不是同一个编号 */
const RECENT: Schemas["GitHubRef"] = {
	...REF,
	number: 128,
	title: "Recent unrelated issue",
	kind: "issue",
	url: "https://github.com/acme/widgets/issues/128",
};

type Inserted = {
	token: MentionTokenSpec;
	range: { start: number; end: number };
};

let requests: { method: string; path: string; query: string }[];

function Harness({
	projectId,
	onInsert,
}: {
	projectId: string | undefined;
	onInsert: (i: Inserted) => void;
}) {
	const [state, setState] = useState({ text: "", caret: 0 });
	const inputRef = useRef<HTMLTextAreaElement>(null);
	const refMenu = useRefMenu({
		projectId,
		repo: "acme/widgets",
		text: state.text,
		caret: state.caret,
		insertToken: (token, range) => {
			onInsert({ token, range });
			const shown = `${token.glyph}${token.label} `;
			setState(({ text }) => ({
				text: text.slice(0, range.start) + shown + text.slice(range.end),
				caret: range.start + shown.length,
			}));
		},
	});
	return (
		<div className="relative">
			{refMenu.open && (
				<RefMenu
					entries={refMenu.entries}
					active={refMenu.active}
					pending={refMenu.pending}
					onPick={refMenu.pick}
				/>
			)}
			<RefHighlight text={state.text} inputRef={inputRef} className="" />
			<textarea
				ref={inputRef}
				aria-label="input"
				value={state.text}
				onChange={(e) =>
					setState({
						text: e.target.value,
						caret: e.target.selectionStart ?? e.target.value.length,
					})
				}
				onKeyDown={(e) => {
					refMenu.onKeyDown(e);
				}}
			/>
		</div>
	);
}

function mount(projectId: string | undefined) {
	const onInsert = vi.fn<(i: Inserted) => void>();
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<Harness projectId={projectId} onInsert={onInsert} />
		</QueryClientProvider>,
	);
	const box = screen.getByLabelText("input") as HTMLTextAreaElement;
	const type = (value: string) =>
		fireEvent.change(box, {
			target: { value, selectionStart: value.length },
		});
	return { box, type, onInsert };
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
	requests = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			const url = new URL(req.url);
			requests.push({
				method: req.method,
				path: url.pathname,
				query: url.search,
			});
			if (url.pathname === `/api/v1/projects/${BOUND}/github/refs`)
				return Response.json({
					refs: url.searchParams.get("q") ? [REF] : [RECENT],
				});
			return Response.json(
				{ code: "not_found", message: "x" },
				{ status: 404 },
			);
		}),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("refToken", () => {
	it("光标前的 #查询；# 须在行首、空白、开括号 / 引号之后或紧跟非 ASCII 字符", () => {
		expect(refToken("see #12", 7)).toEqual({ start: 4, query: "12" });
		expect(refToken("#", 1)).toEqual({ start: 0, query: "" });
		expect(refToken("x\n#log more", 6)).toEqual({ start: 2, query: "log" });
		expect(refToken("修复#12", 5)).toEqual({ start: 2, query: "12" });
		expect(refToken("见（#3", 4)).toEqual({ start: 2, query: "3" });
		expect(refToken("(#3", 3)).toEqual({ start: 1, query: "3" });
		// 词内、仓库名与 URL 片段里的 # 不算
		expect(refToken("a#12", 4)).toBeNull();
		expect(refToken("C#", 2)).toBeNull();
		expect(refToken("acme/widgets#1", 14)).toBeNull();
		// 只看光标之前：光标后面还有别的词时，片段不在光标处结束就不算
		expect(refToken("#log more", 9)).toBeNull();
	});

	it("占位显示文本里的 #n 不算引用；占位之后另起的 # 照常", () => {
		const paste = pasteDisplay(1);
		const tokens = [
			{
				kind: "paste" as const,
				display: paste,
				n: 1,
				text: "x",
				wrapped: true,
			},
		];
		const text = `看 ${paste}`;
		// 没有占位表时细空格后的 #1 会被当成引用（修复前的行为）
		expect(refToken(text, text.length)).not.toBeNull();
		expect(refToken(text, text.length, tokens)).toBeNull();
		const more = `${text} #4`;
		expect(refToken(more, more.length, tokens)).toEqual({
			start: more.length - 2,
			query: "4",
		});
	});
});

describe("refTokenSpec", () => {
	it("同仓库只写 #N；跨仓库写 仓库名#N；GitHub Enterprise 的地址带主机名", () => {
		expect(refTokenSpec(REF, "Acme/Widgets")).toEqual({
			kind: "mention",
			glyph: GLYPH.pr,
			label: "#12",
			value: "pr://acme/widgets/12",
			category: "vcs",
		});
		expect(refTokenSpec(RECENT, "acme/other")).toMatchObject({
			glyph: GLYPH.issue,
			label: "widgets#128",
			value: "issue://acme/widgets/128",
		});
		expect(
			refTokenSpec(
				{
					...RECENT,
					number: 5,
					url: "https://ghe.example.com/acme/widgets/issues/5",
				},
				"acme/widgets",
			),
		).toMatchObject({
			label: "widgets#5",
			value: "issue://ghe.example.com/acme/widgets/5",
		});
		// 不知道绑定仓库时也写仓库名
		expect(refTokenSpec(REF).label).toBe("widgets#12");
	});
});

describe("useRefMenu", () => {
	it("已绑定项目：#lo 选中后交给 insertToken 换成 PR 占位，菜单关闭", async () => {
		const { box, type, onInsert } = mount(BOUND);
		type("看看 #lo");
		const option = await screen.findByRole("option", { name: /#12/ });
		expect(option).toHaveTextContent("Fix login redirect loop");
		expect(
			requests.some(
				(r) =>
					r.path === `/api/v1/projects/${BOUND}/github/refs` &&
					new URLSearchParams(r.query).get("q") === "lo",
			),
		).toBe(true);
		await act(async () => {
			fireEvent.keyDown(box, { key: "Enter" });
		});
		expect(onInsert).toHaveBeenCalledWith({
			token: {
				kind: "mention",
				glyph: GLYPH.pr,
				label: "#12",
				value: "pr://acme/widgets/12",
				category: "vcs",
			},
			range: { start: 3, end: 6 },
		});
		expect(box.value).toBe(`看看 ${GLYPH.pr}#12 `);
		expect(screen.queryByTestId("ref-menu")).toBeNull();
		// 占位不是 URL 文本：没有手打地址的底色
		expect(screen.queryByTestId("ref-highlight")).toBeNull();
	});

	it("issue 候选插入 issue 占位；紧跟中文的 # 也弹出菜单", async () => {
		const { box, type, onInsert } = mount(BOUND);
		type("修复#");
		await screen.findByRole("option", { name: /#128/ });
		await act(async () => {
			fireEvent.keyDown(box, { key: "Enter" });
		});
		expect(onInsert.mock.calls[0]?.[0]).toEqual({
			token: expect.objectContaining({
				glyph: GLYPH.issue,
				label: "#128",
				value: "issue://acme/widgets/128",
			}),
			range: { start: 2, end: 3 },
		});
	});

	it("防抖期间 #12 立即回车：不插入空查询候选里的 #128；候选到齐后回车才插入", async () => {
		const { box, type, onInsert } = mount(BOUND);
		type("看 #");
		await screen.findByRole("option", { name: /#128/ });
		type("看 #12");
		await act(async () => {
			fireEvent.keyDown(box, { key: "Enter" });
		});
		expect(onInsert).not.toHaveBeenCalled();
		expect(box.value).toBe("看 #12");
		await screen.findByRole("option", { name: /#12/ });
		await act(async () => {
			fireEvent.keyDown(box, { key: "Enter" });
		});
		expect(onInsert.mock.calls[0]?.[0].token.value).toBe(
			"pr://acme/widgets/12",
		);
	});

	it("未绑定项目：键入 # 不出现菜单", async () => {
		const { type } = mount(undefined);
		type("#");
		await act(() => new Promise((r) => setTimeout(r, 300)));
		expect(screen.queryByTestId("ref-menu")).toBeNull();
		expect(requests.some((r) => r.path.includes("/github/refs"))).toBe(false);
	});

	it("菜单打开时 Esc 只关菜单不清空输入；再输入又会打开", async () => {
		const { box, type } = mount(BOUND);
		type("#lo");
		await screen.findByRole("option", { name: /#12/ });
		fireEvent.keyDown(box, { key: "Escape" });
		expect(screen.queryByTestId("ref-menu")).toBeNull();
		expect(box.value).toBe("#lo");
		type("#log");
		await waitFor(() =>
			expect(screen.getByTestId("ref-menu")).toBeInTheDocument(),
		);
	});

	it("Esc 收起后删掉再敲回同样的文本，菜单重新弹出", async () => {
		const { box, type } = mount(BOUND);
		type("#log");
		await screen.findByTestId("ref-menu");
		fireEvent.keyDown(box, { key: "Escape" });
		expect(screen.queryByTestId("ref-menu")).toBeNull();
		type("#lo");
		type("#log");
		await waitFor(() =>
			expect(screen.getByTestId("ref-menu")).toBeInTheDocument(),
		);
	});

	it("手打的 pr:// 地址画药丸底色", () => {
		const { type } = mount(undefined);
		type("见 pr://acme/widgets/12 和 issue://7");
		const marks = screen.getByTestId("ref-highlight").querySelectorAll("mark");
		expect([...marks].map((m) => m.getAttribute("data-ref-url"))).toEqual([
			"pr://acme/widgets/12",
			"issue://7",
		]);
	});
});
